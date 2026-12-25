package git

// lfs.go brings Git LFS to go-git, which has no support for it:
//   - after an operation that writes the worktree (clone, checkout, pull,
//     reset, restore, merge), lfsPull swaps the pointer files it left for
//     their content, downloading what the local store lacks
//   - add keeps the content of changed LFS files in the local store, while
//     go-git stages their pointer (lfs_fs.go)
//   - before push, lfsPush uploads the objects of the commits it sends
//
// https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"fullstackedorg/fullstacked/types"

	"github.com/go-git/go-billy/v6"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/format/index"
	"github.com/go-git/go-git/v6/plumbing/revlist"
	"github.com/go-git/go-git/v6/plumbing/transport"
)

const lfsPointerVersion = "https://git-lfs.github.com/spec/v1"

// git-lfs never writes or reads a pointer larger than this
const lfsMaxPointerSize = 1024

type lfsPointer struct {
	Oid  string `json:"oid"`
	Size int64  `json:"size"`
}

func (p lfsPointer) bytes() []byte {
	return []byte("version " + lfsPointerVersion + "\n" +
		"oid sha256:" + p.Oid + "\n" +
		"size " + strconv.FormatInt(p.Size, 10) + "\n")
}

// lfsPointerSize is the length of the pointer of a file of the given size
func lfsPointerSize(size int64) int64 {
	return int64(len(lfsPointer{Oid: strings.Repeat("0", 64), Size: size}.bytes()))
}

// parseLFSPointer reads a pointer file. Pointers with extensions are not
// supported and read as regular content.
func parseLFSPointer(data []byte) (lfsPointer, bool) {
	if len(data) > lfsMaxPointerSize {
		return lfsPointer{}, false
	}

	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 3 || lines[0] != "version "+lfsPointerVersion {
		return lfsPointer{}, false
	}

	oid, ok := strings.CutPrefix(lines[1], "oid sha256:")
	if !ok || len(oid) != 64 {
		return lfsPointer{}, false
	}
	if _, err := hex.DecodeString(oid); err != nil {
		return lfsPointer{}, false
	}

	sizeStr, ok := strings.CutPrefix(lines[2], "size ")
	if !ok {
		return lfsPointer{}, false
	}
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil || size < 0 {
		return lfsPointer{}, false
	}

	return lfsPointer{Oid: oid, Size: size}, true
}

// lfsStore holds downloaded objects in .git/lfs/objects/<oid[0:2]>/<oid[2:4]>/<oid>,
// the layout git-lfs uses, so both can share it.
type lfsStore struct {
	fs billy.Filesystem // the .git directory
}

func (s lfsStore) path(oid string) string {
	return path.Join("lfs", "objects", oid[0:2], oid[2:4], oid)
}

func (s lfsStore) has(p lfsPointer) bool {
	info, err := s.fs.Stat(s.path(p.Oid))
	return err == nil && info.Size() == p.Size
}

func (s lfsStore) open(oid string) (billy.File, error) {
	return s.fs.Open(s.path(oid))
}

// write stores the object read from r, if its content matches the pointer
func (s lfsStore) write(p lfsPointer, r io.Reader) error {
	if err := s.fs.MkdirAll(path.Join("lfs", "tmp"), 0755); err != nil {
		return err
	}
	tmp, err := s.fs.TempFile(path.Join("lfs", "tmp"), p.Oid)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()

	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), r)
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil && (size != p.Size || hex.EncodeToString(hash.Sum(nil)) != p.Oid) {
		err = fmt.Errorf("content does not match Git LFS object %s (size %d)", p.Oid, p.Size)
	}
	if err == nil {
		err = s.fs.MkdirAll(path.Dir(s.path(p.Oid)), 0755)
	}
	if err == nil {
		err = s.fs.Rename(tmpName, s.path(p.Oid))
	}
	if err != nil {
		_ = s.fs.Remove(tmpName)
	}
	return err
}

// lfsPullDirectory runs lfsPull on the repository at directory
func lfsPullDirectory(ctx *types.Context, directory string, tunnel string, proxy *GitProxy, progress io.Writer) error {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return err
	}
	defer dir.Close()

	dir.Tunnel = tunnel
	dir.Proxy = proxy

	return dir.lfsPull(ctx, progress)
}

// lfsPull replaces the LFS pointer files of the worktree with their content,
// downloading the objects missing from the local store. A file that cannot
// be downloaded keeps its pointer, and the error lists it.
func (r *GitDirectory) lfsPull(ctx *types.Context, progress io.Writer) error {
	return r.lfsSync(ctx, progress, true)
}

// lfsRefreshIndex records the size and mtime of the LFS files in the index,
// where go-git's add records the size of their pointer.
func (r *GitDirectory) lfsRefreshIndex() error {
	return r.lfsSync(nil, nil, false)
}

// lfsSync brings the LFS files of the index and the worktree in line, like
// git with git-lfs leaves them: with download, pointer files get their
// content; and the index records the size and mtime of each file holding
// the content it commits, so git sees them unchanged.
func (r *GitDirectory) lfsSync(ctx *types.Context, progress io.Writer, download bool) error {
	repository, err := r.Repository()
	if err != nil {
		return err
	}

	// built again from the current index: the operation that ran
	// before may have changed the .gitattributes files
	lfs, err := newLFSFS(repository)
	if err != nil || lfs == nil {
		return err
	}
	if opened := lfsOf(repository); opened != nil {
		lfs.hashed = opened.hashed
	}

	idx, err := repository.Storer.Index()
	if err != nil {
		return err
	}

	type pointerFile struct {
		entry   *index.Entry
		pointer lfsPointer
	}
	files := []pointerFile{}
	changed := false
	for _, entry := range idx.Entries {
		if entry.Mode != filemode.Regular && entry.Mode != filemode.Executable {
			continue
		}
		if !lfs.tracked(entry.Name) {
			continue
		}
		if pointer, ok := lfs.pointerOnDisk(entry.Name); ok {
			files = append(files, pointerFile{entry: entry, pointer: pointer})
			continue
		}
		if lfs.refreshEntry(entry) {
			changed = true
		}
	}

	failed := []string{}
	var downloadErr error
	if download && len(files) > 0 {
		missing := []lfsPointer{}
		seen := map[string]bool{}
		for _, f := range files {
			if !seen[f.pointer.Oid] && !lfs.store.has(f.pointer) {
				missing = append(missing, f.pointer)
			}
			seen[f.pointer.Oid] = true
		}

		if len(missing) > 0 {
			downloadErr = r.lfsDownload(ctx, lfs, missing, progress)
		}

		for _, f := range files {
			if !lfs.store.has(f.pointer) {
				failed = append(failed, f.entry.Name)
				continue
			}
			if err := lfs.smudge(f.entry.Name, f.pointer); err != nil {
				failed = append(failed, f.entry.Name)
				if downloadErr == nil {
					downloadErr = err
				}
				continue
			}
			if info, err := lfs.base.Lstat(f.entry.Name); err == nil {
				f.entry.Size = uint32(info.Size())
				f.entry.ModifiedAt = info.ModTime()
				changed = true
			}
		}
	}

	if changed {
		if err := repository.Storer.SetIndex(idx); err != nil {
			return err
		}
	}

	if len(failed) > 0 {
		listed := strings.Join(failed[:min(len(failed), 10)], ", ")
		if len(failed) > 10 {
			listed += ", …"
		}
		return fmt.Errorf(
			"%d Git LFS file(s) could not be downloaded and still hold their LFS pointer (%s): %w",
			len(failed), listed, downloadErr,
		)
	}

	return nil
}

// lfsDownload fetches the objects into the local store, and returns the
// first error met. Objects that downloaded stay stored.
func (r *GitDirectory) lfsDownload(ctx *types.Context, lfs *lfsFS, objects []lfsPointer, progress io.Writer) error {
	if progress == nil {
		progress = io.Discard
	}

	endpoint, err := r.lfsEndpoint(lfs)
	if err != nil {
		return err
	}

	var firstErr error
	done := 0
	for start := 0; start < len(objects); start += lfsBatchSize {
		batch := objects[start:min(start+lfsBatchSize, len(objects))]

		response, err := r.lfsBatch(ctx, endpoint, "download", batch)
		if err != nil {
			return err
		}

		for _, object := range response.Objects {
			err := r.lfsDownloadObject(ctx, lfs.store, endpoint, object)
			if err != nil && firstErr == nil {
				firstErr = err
			}
			done++
			fmt.Fprintf(progress, "Downloading LFS objects: %d%% (%d/%d)\r", done*100/len(objects), done, len(objects))
		}
	}
	fmt.Fprintf(progress, "Downloading LFS objects: 100%% (%d/%d), done.\n", done, len(objects))

	return firstErr
}

// lfsUpload sends the objects missing from the LFS server, and stops at
// the first error.
func (r *GitDirectory) lfsUpload(ctx *types.Context, lfs *lfsFS, objects []lfsPointer, progress io.Writer) error {
	if progress == nil {
		progress = io.Discard
	}

	endpoint, err := r.lfsEndpoint(lfs)
	if err != nil {
		return err
	}

	done := 0
	for start := 0; start < len(objects); start += lfsBatchSize {
		batch := objects[start:min(start+lfsBatchSize, len(objects))]

		response, err := r.lfsBatch(ctx, endpoint, "upload", batch)
		if err != nil {
			return err
		}

		for _, object := range response.Objects {
			if err := r.lfsUploadObject(ctx, lfs.store, endpoint, object); err != nil {
				return err
			}
			done++
			fmt.Fprintf(progress, "Uploading LFS objects: %d%% (%d/%d)\r", done*100/len(objects), done, len(objects))
		}
	}
	fmt.Fprintf(progress, "Uploading LFS objects: 100%% (%d/%d), done.\n", done, len(objects))

	return nil
}

// lfsPush uploads the LFS objects of the commits push is about to send, like
// git-lfs' pre-push hook: the pointers among the blobs the remote lacks.
// push sends every local branch (refs/heads/*:refs/heads/*).
func (r *GitDirectory) lfsPush(ctx *types.Context, progress io.Writer) error {
	repository, err := r.Repository()
	if err != nil {
		return err
	}

	lfs, err := newLFSFS(repository)
	if err != nil || lfs == nil {
		return err
	}

	haves := []plumbing.Hash{}
	remoteRefs, err := r.LsRemote(ctx, "origin")
	if err != nil && !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return err
	}
	for _, ref := range remoteRefs {
		if ref.Type() == plumbing.HashReference && repository.Storer.HasEncodedObject(ref.Hash()) == nil {
			haves = append(haves, ref.Hash())
		}
	}

	wants := []plumbing.Hash{}
	branches, err := repository.Branches()
	if err != nil {
		return err
	}
	_ = branches.ForEach(func(ref *plumbing.Reference) error {
		wants = append(wants, ref.Hash())
		return nil
	})

	hashes, err := revlist.Objects(repository.Storer, wants, haves)
	if err != nil {
		return err
	}

	pointers := []lfsPointer{}
	seen := map[string]bool{}
	for _, hash := range hashes {
		object, err := repository.Storer.EncodedObject(plumbing.AnyObject, hash)
		if err != nil {
			return err
		}
		if object.Type() != plumbing.BlobObject || object.Size() > lfsMaxPointerSize {
			continue
		}
		reader, err := object.Reader()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			return err
		}
		if pointer, ok := parseLFSPointer(data); ok && !seen[pointer.Oid] {
			seen[pointer.Oid] = true
			pointers = append(pointers, pointer)
		}
	}

	if len(pointers) == 0 {
		return nil
	}

	return r.lfsUpload(ctx, lfs, pointers, progress)
}

// lfsStoreAdded keeps the content of the changed LFS files add is about to
// stage in the local store, for push to upload: go-git stages their pointer.
func (r *GitDirectory) lfsStoreAdded(addPath string) error {
	repository, err := r.Repository()
	if err != nil {
		return err
	}

	lfs := lfsOf(repository)
	if lfs == nil {
		return nil
	}

	worktree, err := openWorktree(repository)
	if err != nil {
		return err
	}

	changes, err := worktree.Status()
	if err != nil {
		return err
	}

	addPath = strings.Trim(addPath, "/")
	for file, fileStatus := range changes {
		if fileStatus.Worktree == git.Unmodified || fileStatus.Worktree == git.Deleted {
			continue
		}
		if addPath != "." && file != addPath && !strings.HasPrefix(file, addPath+"/") {
			continue
		}
		if !lfs.tracked(file) {
			continue
		}
		// a pointer that never downloaded stages as it is
		if _, isPointer := lfs.pointerOnDisk(file); isPointer {
			continue
		}

		pointer, err := lfs.pointer(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if lfs.store.has(pointer) {
			continue
		}

		content, err := lfs.base.Open(file)
		if err != nil {
			return err
		}
		err = lfs.store.write(pointer, content)
		content.Close()
		if err != nil {
			return fmt.Errorf("cannot add %s to Git LFS: %w", file, err)
		}
	}

	return nil
}

type GitLFSFile struct {
	Path string `json:"path"`
	Oid  string `json:"oid"`
	Size int64  `json:"size"`
	// the worktree holds the content, not the pointer
	Downloaded bool `json:"downloaded"`
}

// lfsFiles lists the files of the index committed as LFS pointers, like
// `git lfs ls-files`
func lfsFiles(ctx *types.Context, directory string) ([]GitLFSFile, error) {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	repository, err := dir.Repository()
	if err != nil {
		return nil, err
	}

	files := []GitLFSFile{}

	lfs, err := newLFSFS(repository)
	if err != nil || lfs == nil {
		return files, err
	}

	idx, err := repository.Storer.Index()
	if err != nil {
		return nil, err
	}

	for _, entry := range idx.Entries {
		if entry.Mode != filemode.Regular && entry.Mode != filemode.Executable {
			continue
		}
		pointer, ok := lfs.blobPointer(entry.Hash)
		if !ok {
			continue
		}
		_, pointerOnDisk := lfs.pointerOnDisk(entry.Name)
		_, statErr := lfs.base.Lstat(entry.Name)
		files = append(files, GitLFSFile{
			Path:       entry.Name,
			Oid:        pointer.Oid,
			Size:       pointer.Size,
			Downloaded: statErr == nil && !pointerOnDisk,
		})
	}

	return files, nil
}
