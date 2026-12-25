package git

// lfs_fs.go shows go-git the worktree as git sees it through the LFS filter:
// a file tracked by LFS that holds its content reads as its pointer. Status
// then matches the pointer in the index, and add stages the same pointer.
//
// The index records the size and mtime of the file on disk, like git does
// (lfsSync), so git and git-lfs see the files unchanged too. go-git then
// always reads LFS files to compare them, and gets their pointer from the
// index while their stat still matches: no hashing of unchanged content.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fullstackedorg/fullstacked/types"

	"github.com/go-git/go-billy/v6"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/gitattributes"
	"github.com/go-git/go-git/v6/plumbing/format/index"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

type lfsFS struct {
	billy.Filesystem // writes and everything else go straight to base
	base             billy.Filesystem
	store            lfsStore
	matcher          gitattributes.Matcher

	// the index when the repository was opened
	objects      storer.EncodedObjectStorer
	entries      map[string]*index.Entry
	indexModTime time.Time

	hashed *hashedPointers
}

// hashedPointers saves hashing a large file again while it is unchanged
type hashedPointers struct {
	mutex    sync.Mutex
	pointers map[string]hashedPointer
}

type hashedPointer struct {
	size    int64
	modTime time.Time
	pointer lfsPointer
}

// openRepository opens the repository at directory, with its worktree seen
// through the LFS filter when its .gitattributes use it.
func openRepository(ctx *types.Context, directory string) (*git.Repository, error) {
	var repository *git.Repository
	var err error
	if USE_CUSTOM_FS {
		repository, err = CustomOpen(ctx, directory)
	} else {
		repository, err = git.PlainOpen(directory)
	}
	if err != nil {
		return nil, err
	}

	lfs, err := newLFSFS(repository)
	if err != nil {
		_ = repository.Close()
		return nil, err
	}
	if lfs == nil {
		return repository, nil
	}

	// same storage, worktree through the filter
	return git.Open(repository.Storer, lfs)
}

// lfsOf returns the LFS filter a repository was opened with, if any
func lfsOf(repository *git.Repository) *lfsFS {
	worktree, err := repository.Worktree()
	if err != nil {
		return nil
	}
	lfs, _ := worktree.Filesystem().(*lfsFS)
	return lfs
}

// newLFSFS returns nil when no .gitattributes of the repository
// sends files through the LFS filter.
func newLFSFS(repository *git.Repository) (*lfsFS, error) {
	worktree, err := repository.Worktree()
	if errors.Is(err, git.ErrIsBareRepository) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	storage, ok := repository.Storer.(*filesystem.Storage)
	if !ok {
		return nil, nil
	}

	base := worktree.Filesystem()
	if lfs, ok := base.(*lfsFS); ok {
		base = lfs.base
	}

	idx, err := repository.Storer.Index()
	if err != nil {
		idx = &index.Index{}
	}

	matcher, err := lfsMatcher(idx, base, storage.Filesystem())
	if err != nil || matcher == nil {
		return nil, err
	}

	entries := make(map[string]*index.Entry, len(idx.Entries))
	for _, entry := range idx.Entries {
		entries[entry.Name] = entry
	}

	return &lfsFS{
		Filesystem:   base,
		base:         base,
		store:        lfsStore{fs: storage.Filesystem()},
		matcher:      matcher,
		objects:      repository.Storer,
		entries:      entries,
		indexModTime: idx.ModTime,
		hashed:       &hashedPointers{pointers: map[string]hashedPointer{}},
	}, nil
}

// lfsMatcher reads the .gitattributes files of the index (and the root one,
// even untracked) and .git/info/attributes, in git's order of precedence.
// It returns nil when none of them mention the LFS filter.
func lfsMatcher(idx *index.Index, worktree billy.Filesystem, dotGit billy.Filesystem) (gitattributes.Matcher, error) {
	dirs := map[string]bool{"": true}
	for _, entry := range idx.Entries {
		if path.Base(entry.Name) == ".gitattributes" {
			dir := path.Dir(entry.Name)
			if dir == "." {
				dir = ""
			}
			dirs[dir] = true
		}
	}

	// deeper files override the ones above them
	sorted := make([]string, 0, len(dirs))
	for dir := range dirs {
		sorted = append(sorted, dir)
	}
	depth := func(dir string) int {
		if dir == "" {
			return 0
		}
		return strings.Count(dir, "/") + 1
	}
	sort.Slice(sorted, func(i, j int) bool {
		if depth(sorted[i]) != depth(sorted[j]) {
			return depth(sorted[i]) < depth(sorted[j])
		}
		return sorted[i] < sorted[j]
	})

	type attributesFile struct {
		domain []string
		data   []byte
	}
	files := []attributesFile{}
	usesLFS := false

	read := func(fsys billy.Filesystem, name string, domain []string) error {
		data, err := readFile(fsys, name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		files = append(files, attributesFile{domain: domain, data: data})
		usesLFS = usesLFS || bytes.Contains(data, []byte("filter=lfs"))
		return nil
	}

	for _, dir := range sorted {
		var domain []string
		if dir != "" {
			domain = strings.Split(dir, "/")
		}
		if err := read(worktree, path.Join(dir, ".gitattributes"), domain); err != nil {
			return nil, err
		}
	}
	if err := read(dotGit, path.Join("info", "attributes"), nil); err != nil {
		return nil, err
	}

	if !usesLFS {
		return nil, nil
	}

	stack := []gitattributes.MatchAttribute{}
	for _, file := range files {
		attributes, err := gitattributes.ReadAttributes(bytes.NewReader(file.data), file.domain, len(file.domain) == 0)
		if err != nil {
			return nil, err
		}
		for i, attribute := range attributes {
			if attribute.Pattern == nil { // macro
				continue
			}
			if pattern, changed := wildmatchToGlob(attribute.Name); changed {
				attributes[i].Pattern = gitattributes.ParsePattern(pattern, file.domain)
			}
		}
		stack = append(stack, attributes...)
	}

	return gitattributes.NewMatcher(stack), nil
}

// go-git matches attribute patterns with filepath.Match, which lacks the
// bracket syntax git has beyond it: POSIX classes, that `git lfs track`
// writes for spaces (public/logo[[:space:]]copy.svg), and [!...] for [^...].
var wildmatchClasses = strings.NewReplacer(
	"[:space:]", " \t\n\r\f\v",
	"[:blank:]", " \t",
	"[:alpha:]", "a-zA-Z",
	"[:digit:]", "0-9",
	"[:alnum:]", "a-zA-Z0-9",
	"[:upper:]", "A-Z",
	"[:lower:]", "a-z",
	"[:xdigit:]", "0-9a-fA-F",
	"[!", "[^",
)

func wildmatchToGlob(pattern string) (string, bool) {
	glob := wildmatchClasses.Replace(pattern)
	return glob, glob != pattern
}

func readFile(fsys billy.Filesystem, name string) ([]byte, error) {
	file, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func splitPath(name string) []string {
	return strings.Split(strings.Trim(filepath.ToSlash(name), "/"), "/")
}

// tracked reports whether the file goes through the LFS filter
func (l *lfsFS) tracked(name string) bool {
	results, _ := l.matcher.Match(splitPath(name), []string{"filter"})
	filter, ok := results["filter"]
	return ok && filter.IsValueSet() && filter.Value() == "lfs"
}

// pointerOnDisk reads the file as a pointer, when it is one
func (l *lfsFS) pointerOnDisk(name string) (lfsPointer, bool) {
	info, err := l.base.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > lfsMaxPointerSize {
		return lfsPointer{}, false
	}
	data, err := readFile(l.base, name)
	if err != nil {
		return lfsPointer{}, false
	}
	return parseLFSPointer(data)
}

// pointer of a file tracked by LFS: the file itself when it is a
// pointer, else the sha256 and size of its content
func (l *lfsFS) pointer(name string) (lfsPointer, error) {
	if pointer, ok := l.pointerOnDisk(name); ok {
		return pointer, nil
	}

	info, err := l.base.Lstat(name)
	if err != nil {
		return lfsPointer{}, err
	}

	if pointer, ok := l.indexPointer(name, info); ok {
		return pointer, nil
	}

	l.hashed.mutex.Lock()
	cached, ok := l.hashed.pointers[name]
	l.hashed.mutex.Unlock()
	if ok && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		return cached.pointer, nil
	}

	file, err := l.base.Open(name)
	if err != nil {
		return lfsPointer{}, err
	}
	defer file.Close()

	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return lfsPointer{}, err
	}
	pointer := lfsPointer{Oid: hex.EncodeToString(hash.Sum(nil)), Size: size}

	l.hashed.mutex.Lock()
	l.hashed.pointers[name] = hashedPointer{size: info.Size(), modTime: info.ModTime(), pointer: pointer}
	l.hashed.mutex.Unlock()

	return pointer, nil
}

// indexPointer reads the pointer of a file unchanged since the index
// recorded it, from the blob in the index, like git's stat check: same
// size and mtime, and not modified within the index's last write (racy).
func (l *lfsFS) indexPointer(name string, info fs.FileInfo) (lfsPointer, bool) {
	entry, ok := l.entries[strings.Trim(filepath.ToSlash(name), "/")]
	if !ok || entry.Size != uint32(info.Size()) || !entry.ModifiedAt.Equal(info.ModTime()) {
		return lfsPointer{}, false
	}
	if l.indexModTime.IsZero() || !info.ModTime().Before(l.indexModTime) {
		return lfsPointer{}, false
	}

	return l.blobPointer(entry.Hash)
}

// blobPointer reads a blob of the repository as a pointer, when it is one
func (l *lfsFS) blobPointer(hash plumbing.Hash) (lfsPointer, bool) {
	object, err := l.objects.EncodedObject(plumbing.BlobObject, hash)
	if err != nil || object.Size() > lfsMaxPointerSize {
		return lfsPointer{}, false
	}
	reader, err := object.Reader()
	if err != nil {
		return lfsPointer{}, false
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return lfsPointer{}, false
	}
	return parseLFSPointer(data)
}

// refreshEntry records in the index entry the size and mtime of its file
// when the file holds the content the entry commits, as git does after
// running the LFS filter. It reports whether the entry changed.
func (l *lfsFS) refreshEntry(entry *index.Entry) bool {
	info, err := l.base.Lstat(entry.Name)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if entry.Size == uint32(info.Size()) && entry.ModifiedAt.Equal(info.ModTime()) {
		return false
	}

	committed, ok := l.blobPointer(entry.Hash)
	if !ok {
		return false
	}
	pointer, err := l.pointer(entry.Name)
	if err != nil || pointer != committed {
		return false
	}

	entry.Size = uint32(info.Size())
	entry.ModifiedAt = info.ModTime()
	return true
}

// smudge writes the stored content of the pointer to the file. On a failed
// write the file gets its pointer back.
func (l *lfsFS) smudge(name string, pointer lfsPointer) error {
	object, err := l.store.open(pointer.Oid)
	if err != nil {
		return err
	}
	defer object.Close()

	// O_TRUNC on the existing file keeps its mode (executable)
	file, err := l.base.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, object)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}

	if err != nil {
		if file, restoreErr := l.base.OpenFile(name, os.O_WRONLY|os.O_TRUNC, 0); restoreErr == nil {
			_, _ = file.Write(pointer.bytes())
			_ = file.Close()
		}
	}

	return err
}

// asPointer adjusts the info of a file tracked by LFS that holds its
// content to the size of its pointer, the size go-git hashes it with
func (l *lfsFS) asPointer(name string, info fs.FileInfo) fs.FileInfo {
	if !info.Mode().IsRegular() || !l.tracked(name) {
		return info
	}
	if _, isPointer := l.pointerOnDisk(name); isPointer {
		return info
	}
	return pointerInfo{FileInfo: info, size: lfsPointerSize(info.Size())}
}

type pointerInfo struct {
	fs.FileInfo
	size int64
}

func (i pointerInfo) Size() int64 {
	return i.size
}

type pointerDirEntry struct {
	fs.DirEntry
	info func() (fs.FileInfo, error)
}

func (e pointerDirEntry) Info() (fs.FileInfo, error) {
	return e.info()
}

// pointerFile is a read-only file of pointer content
type pointerFile struct {
	*bytes.Reader
	name string
	info fs.FileInfo
}

func (f *pointerFile) Name() string                       { return f.name }
func (f *pointerFile) Stat() (fs.FileInfo, error)         { return f.info, nil }
func (f *pointerFile) Close() error                       { return nil }
func (f *pointerFile) Write([]byte) (int, error)          { return 0, billy.ErrReadOnly }
func (f *pointerFile) WriteAt([]byte, int64) (int, error) { return 0, billy.ErrReadOnly }
func (f *pointerFile) Truncate(int64) error               { return billy.ErrReadOnly }

func (l *lfsFS) Open(name string) (billy.File, error) {
	return l.OpenFile(name, os.O_RDONLY, 0)
}

func (l *lfsFS) OpenFile(name string, flag int, perm fs.FileMode) (billy.File, error) {
	writing := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
	if writing || !l.tracked(name) {
		return l.base.OpenFile(name, flag, perm)
	}

	info, err := l.base.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return l.base.OpenFile(name, flag, perm)
	}
	if _, isPointer := l.pointerOnDisk(name); isPointer {
		return l.base.OpenFile(name, flag, perm)
	}

	pointer, err := l.pointer(name)
	if err != nil {
		return nil, err
	}
	content := pointer.bytes()
	return &pointerFile{
		Reader: bytes.NewReader(content),
		name:   name,
		info:   pointerInfo{FileInfo: info, size: int64(len(content))},
	}, nil
}

func (l *lfsFS) Stat(name string) (fs.FileInfo, error) {
	info, err := l.base.Stat(name)
	if err != nil {
		return nil, err
	}
	return l.asPointer(name, info), nil
}

func (l *lfsFS) Lstat(name string) (fs.FileInfo, error) {
	info, err := l.base.Lstat(name)
	if err != nil {
		return nil, err
	}
	return l.asPointer(name, info), nil
}

func (l *lfsFS) ReadDir(dir string) ([]fs.DirEntry, error) {
	entries, err := l.base.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	for i, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		name := path.Join(filepath.ToSlash(dir), entry.Name())
		if !l.tracked(name) {
			continue
		}
		entry := entry
		entries[i] = pointerDirEntry{
			DirEntry: entry,
			info: func() (fs.FileInfo, error) {
				info, err := entry.Info()
				if err != nil {
					return nil, err
				}
				return l.asPointer(name, info), nil
			},
		}
	}

	return entries, nil
}

func (l *lfsFS) Capabilities() billy.Capability {
	return billy.Capabilities(l.base)
}
