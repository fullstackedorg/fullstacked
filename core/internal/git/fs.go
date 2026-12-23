// Package git provides Git operations.
// fs.go implements CustomFS (a billy.Filesystem using standard 'os' package functions)
// to avoid macOS sandbox permission issues with go-billy's default os.Root usage.
//
// It also keeps the git of a project in its folder. The .git folder is the
// project's to write, and what it holds names other places: gitdir, commondir,
// remotes, links. go-git reads and writes everything through a CustomFS, which
// opens nothing outside of the context's directories (path.CheckInside).
package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	corefs "fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"

	"github.com/go-git/go-billy/v6"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage/filesystem"
	"github.com/go-git/go-git/v6/storage/filesystem/dotgit"
)

// CustomFS is a billy.Filesystem implementation that uses the default Go os package functions.
type CustomFS struct {
	ctx     *types.Context // whose directories it stays in, nil for anywhere
	baseDir string
	parent  *CustomFS // the one it was opened from (Chroot), if any
}

// NewCustomFS creates a new CustomFS filesystem rooted at baseDir, an error
// when ctx can't go there.
func NewCustomFS(ctx *types.Context, baseDir string) (billy.Filesystem, error) {
	baseDir = filepath.Clean(baseDir)
	if err := path.CheckInside(ctx, baseDir); err != nil {
		return nil, err
	}
	return &CustomFS{ctx: ctx, baseDir: baseDir}, nil
}

// locate is the given path relative to the virtual filesystem root.
func (fsys *CustomFS) locate(name string) string {
	return filepath.Join(fsys.baseDir, filepath.Clean(filepath.Join("/", name)))
}

// resolve locates a path to open: its links stay in the context's directories.
func (fsys *CustomFS) resolve(name string) (string, error) {
	resolved := fsys.locate(name)
	return resolved, path.CheckInside(fsys.ctx, resolved)
}

// resolveEntry is resolve for what acts on a link itself, not on what it leads
// to: git reads, removes and renames the links of a repository.
func (fsys *CustomFS) resolveEntry(name string) (string, error) {
	resolved := fsys.locate(name)
	if resolved == fsys.baseDir {
		return resolved, nil // checked when it opened
	}
	return resolved, path.CheckParentInside(fsys.ctx, resolved)
}

// customFile wraps an *os.File to implement the billy.File interface.
type customFile struct {
	*os.File
	name string
}

func (f *customFile) Name() string {
	return f.name
}

// Basic interface implementation

func (fsys *CustomFS) Create(filename string) (billy.File, error) {
	return fsys.OpenFile(filename, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0666)
}

func (fsys *CustomFS) Open(filename string) (billy.File, error) {
	return fsys.OpenFile(filename, os.O_RDONLY, 0)
}

func (fsys *CustomFS) OpenFile(filename string, flag int, perm fs.FileMode) (billy.File, error) {
	resolved, err := fsys.resolve(filename)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		if err := os.MkdirAll(filepath.Dir(resolved), 0777); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(resolved, flag, perm)
	if err != nil {
		return nil, err
	}
	if filepath.Clean(filename) == alternatesFile && fsys.followsAlternates(f) {
		_ = f.Close()
		return nil, &os.PathError{Op: "open", Path: filename, Err: os.ErrNotExist}
	}
	return &customFile{File: f, name: filename}, nil
}

// alternatesFile lists other folders of objects, each of which may have its own
var alternatesFile = filepath.Join("objects", "info", "alternates")

// followsAlternates tells whether f, the alternates of this repository, is what
// led here. go-git opens a repository's alternates from it (Chroot), then theirs,
// without an end when they lead back to one of them: the stack overflow ends the
// whole app. Such a repository has no alternates the second time, like in git,
// and nothing is lost: they are searched from the first.
func (fsys *CustomFS) followsAlternates(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	for parent := fsys.parent; parent != nil; parent = parent.parent {
		parentInfo, err := parent.Stat(alternatesFile)
		if err == nil && os.SameFile(info, parentInfo) {
			return true
		}
	}
	return false
}

func (fsys *CustomFS) Stat(filename string) (fs.FileInfo, error) {
	resolved, err := fsys.resolve(filename)
	if err != nil {
		return nil, err
	}
	return os.Stat(resolved)
}

func (fsys *CustomFS) Rename(oldpath, newpath string) error {
	oldResolved, err := fsys.resolveEntry(oldpath)
	if err != nil {
		return err
	}
	newResolved, err := fsys.resolveEntry(newpath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(newResolved), 0777); err != nil {
		return err
	}
	return os.Rename(oldResolved, newResolved)
}

func (fsys *CustomFS) Remove(filename string) error {
	resolved, err := fsys.resolveEntry(filename)
	if err != nil {
		return err
	}
	return os.Remove(resolved)
}

func (fsys *CustomFS) Join(elem ...string) string {
	return filepath.Join(elem...)
}

// TempFile interface implementation

func (fsys *CustomFS) TempFile(dir, prefix string) (billy.File, error) {
	resolvedDir, err := fsys.resolve(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(resolvedDir, 0777); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(resolvedDir, prefix)
	if err != nil {
		return nil, err
	}
	relName, err := filepath.Rel(fsys.baseDir, f.Name())
	if err != nil {
		relName = f.Name()
	}
	return &customFile{File: f, name: relName}, nil
}

// Dir interface implementation

func (fsys *CustomFS) ReadDir(name string) ([]fs.DirEntry, error) {
	resolved, err := fsys.resolve(name)
	if err != nil {
		return nil, err
	}
	return os.ReadDir(resolved)
}

func (fsys *CustomFS) MkdirAll(filename string, perm fs.FileMode) error {
	resolved, err := fsys.resolve(filename)
	if err != nil {
		return err
	}
	return os.MkdirAll(resolved, perm)
}

// Symlink interface implementation

func (fsys *CustomFS) Lstat(filename string) (fs.FileInfo, error) {
	resolved, err := fsys.resolveEntry(filename)
	if err != nil {
		return nil, err
	}
	return os.Lstat(resolved)
}

// Symlink makes the links a repository has, wherever they lead: they are
// checked when something is opened through them.
func (fsys *CustomFS) Symlink(target, link string) error {
	linkResolved, err := fsys.resolveEntry(link)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(linkResolved), 0777); err != nil {
		return err
	}
	return os.Symlink(target, linkResolved)
}

func (fsys *CustomFS) Readlink(link string) (string, error) {
	resolved, err := fsys.resolveEntry(link)
	if err != nil {
		return "", err
	}
	target, err := os.Readlink(resolved)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(target), nil
}

// Chroot interface implementation

func (fsys *CustomFS) Chroot(name string) (billy.Filesystem, error) {
	baseDir := fsys.locate(name)
	if err := path.CheckInside(fsys.ctx, baseDir); err != nil {
		return nil, err
	}
	return &CustomFS{ctx: fsys.ctx, baseDir: baseDir, parent: fsys}, nil
}

func (fsys *CustomFS) Root() string {
	return fsys.baseDir
}

// Capable interface implementation

func (fsys *CustomFS) Capabilities() billy.Capability {
	return billy.AllCapabilities
}

// Change interface implementation

func (fsys *CustomFS) Chmod(name string, mode fs.FileMode) error {
	resolved, err := fsys.resolve(name)
	if err != nil {
		return err
	}
	return os.Chmod(resolved, mode)
}

func (fsys *CustomFS) Lchown(name string, uid, gid int) error {
	resolved, err := fsys.resolveEntry(name)
	if err != nil {
		return err
	}
	return os.Lchown(resolved, uid, gid)
}

func (fsys *CustomFS) Chown(name string, uid, gid int) error {
	resolved, err := fsys.resolve(name)
	if err != nil {
		return err
	}
	return os.Chown(resolved, uid, gid)
}

func (fsys *CustomFS) Chtimes(name string, atime time.Time, mtime time.Time) error {
	resolved, err := fsys.resolve(name)
	if err != nil {
		return err
	}
	return os.Chtimes(resolved, atime, mtime)
}

// localRemotes is the option of every request to a remote: one with a local
// path (or a file:// url) opens in the context's directories only. It goes by
// what go-git ends up opening, whatever the config says (url.<base>.insteadOf).
// The CLI's go anywhere, but through a CustomFS too: see followsAlternates.
func localRemotes(ctx *types.Context) client.Option {
	return client.WithLoader(transport.NewFilesystemLoader(disk{ctx: ctx}, false))
}

// disk is the whole disk, of which only ctx's directories open: the loader of
// local remotes takes nothing else from it than the folder of a repository.
type disk struct {
	billy.Filesystem
	ctx *types.Context
}

func (d disk) Chroot(name string) (billy.Filesystem, error) {
	dir, err := filepath.Abs(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	return NewCustomFS(d.ctx, dir)
}

// Custom Git helper operations

func CustomOpen(ctx *types.Context, path string) (*git.Repository, error) {
	return CustomOpenWithOptions(ctx, path, &git.PlainOpenOptions{})
}

func CustomOpenWithOptions(ctx *types.Context, path string, o *git.PlainOpenOptions) (*git.Repository, error) {
	if o == nil {
		o = &git.PlainOpenOptions{}
	}

	var err error
	path, err = replaceTildeWithHome(path)
	if err != nil {
		return nil, err
	}

	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}

	var dot, wt billy.Filesystem
	var fi os.FileInfo
	currPath := path

	for {
		fsRoot, err := NewCustomFS(ctx, currPath)
		if err != nil {
			return nil, err
		}

		pathinfo, err := fsRoot.Stat("/")
		if !errors.Is(err, os.ErrNotExist) {
			if pathinfo == nil {
				return nil, err
			}
			if !pathinfo.IsDir() && o.DetectDotGit {
				fsRoot, err = NewCustomFS(ctx, filepath.Dir(currPath))
				if err != nil {
					return nil, err
				}
			}
		}

		fi, err = fsRoot.Stat(git.GitDirName)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if o.DetectDotGit {
			if dir := filepath.Dir(currPath); dir != currPath {
				currPath = dir
				continue
			}
		}

		dot = fsRoot
		break
	}

	if fi != nil {
		wt, err = NewCustomFS(ctx, currPath)
		if err != nil {
			return nil, err
		}
		if fi.IsDir() {
			dot, err = wt.Chroot(git.GitDirName)
		} else {
			dot, err = dotGitFileToCustomFilesystem(ctx, currPath, wt)
		}
		if err != nil {
			return nil, err
		}
	}

	if _, err := dot.Stat(""); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, git.ErrRepositoryNotExists
		}
		return nil, err
	}

	dotGitCommon, err := dotGitCommonDirectory(ctx, dot)
	if err != nil {
		return nil, err
	}
	repositoryFs := dotgit.NewRepositoryFilesystem(dot, dotGitCommon)

	s := filesystem.NewStorage(repositoryFs, cache.NewObjectLRUDefault())

	r, err := git.Open(s, wt)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return r, nil
}

func CustomInit(ctx *types.Context, path string, isBare bool, options ...git.InitOption) (*git.Repository, error) {
	var err error
	if !filepath.IsAbs(path) {
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, err
		}
	}

	var wt, dot billy.Filesystem
	var initFn func(s *filesystem.Storage) (*git.Repository, error)

	if isBare {
		dot, err = NewCustomFS(ctx, path)
		if err != nil {
			return nil, err
		}
		initFn = func(s *filesystem.Storage) (*git.Repository, error) {
			return git.Init(s, options...)
		}
	} else {
		wt, err = NewCustomFS(ctx, path)
		if err != nil {
			return nil, err
		}
		dot, err = wt.Chroot(git.GitDirName)
		if err != nil {
			return nil, err
		}
		initFn = func(s *filesystem.Storage) (*git.Repository, error) {
			oo := make([]git.InitOption, 0, 1+len(options))
			oo = append(oo, git.WithWorkTree(wt))
			oo = append(oo, options...)
			return git.Init(s, oo...)
		}
	}

	s := filesystem.NewStorage(dot, cache.NewObjectLRUDefault())
	r, err := initFn(s)
	if err != nil {
		return nil, err
	}

	cfg, err := r.Config()
	if err != nil {
		_ = r.Close()
		return nil, err
	}

	err = r.Storer.SetConfig(cfg)
	if err != nil {
		_ = r.Close()
		return nil, err
	}

	return r, nil
}

// CustomCloneContext clones in a directory of ctx, nil for anywhere
func CustomCloneContext(cloneCtx context.Context, ctx *types.Context, path string, o *git.CloneOptions) (*git.Repository, error) {
	if o == nil {
		o = &git.CloneOptions{}
	}

	empty, err := checkTargetDirIsEmpty(path)
	if err != nil {
		return nil, err
	}
	if !empty {
		return nil, fmt.Errorf("%w %s", git.ErrTargetDirNotEmpty, path)
	}

	isBare := o.Bare
	if o.Mirror {
		isBare = true
	}

	_, preErr := os.Stat(path)
	dirPreexisted := !os.IsNotExist(preErr)

	var wt, dot billy.Filesystem
	if isBare {
		dot, err = NewCustomFS(ctx, path)
		if err != nil {
			return nil, err
		}
	} else {
		wt, err = NewCustomFS(ctx, path)
		if err != nil {
			return nil, err
		}
		dot, err = wt.Chroot(git.GitDirName)
		if err != nil {
			return nil, err
		}
	}

	s := filesystem.NewStorage(dot, cache.NewObjectLRUDefault())
	r, err := git.CloneContext(cloneCtx, s, wt, o)
	if err != nil {
		if r != nil && o.AllowEmptyRepo && errors.Is(err, transport.ErrEmptyRemoteRepository) {
			return r, startOnMain(r)
		}
		if r != nil {
			_ = r.Close()
		} else {
			_ = s.Close()
		}
		if dirPreexisted {
			_ = corefs.RmInside(ctx, filepath.Join(path, git.GitDirName))
		} else {
			_ = corefs.RmInside(ctx, path)
		}
		return nil, err
	}

	return r, startOnMain(r)
}

// startOnMain names the first branch of an empty clone like init does: go-git
// leaves it on master, and the git hosts' new repositories expect main.
func startOnMain(r *git.Repository) error {
	if _, err := r.Head(); !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return err
	}
	return r.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.Main))
}

func checkTargetDirIsEmpty(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	defer f.Close()

	_, err = f.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

func dotGitFileToCustomFilesystem(ctx *types.Context, path string, fsys billy.Filesystem) (billy.Filesystem, error) {
	f, err := fsys.Open(git.GitDirName)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}

	line := string(b)
	const prefix = "gitdir: "
	if !strings.HasPrefix(line, prefix) {
		return nil, fmt.Errorf("invalid gitdir file format")
	}

	gitdir := strings.Split(line[len(prefix):], "\n")[0]
	gitdir = strings.TrimSpace(gitdir)
	if filepath.IsAbs(gitdir) {
		return NewCustomFS(ctx, gitdir)
	}

	return NewCustomFS(ctx, fsys.Join(path, gitdir))
}

func dotGitCommonDirectory(ctx *types.Context, fsys billy.Filesystem) (billy.Filesystem, error) {
	f, err := fsys.Open("commondir")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}

	var commonDir billy.Filesystem
	if len(b) > 0 {
		path := strings.TrimSpace(string(b))
		if !filepath.IsAbs(path) {
			path = filepath.Join(fsys.Root(), path)
		}
		commonDir, err = NewCustomFS(ctx, path)
		if err != nil {
			return nil, err
		}
		if _, err := commonDir.Stat(""); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, git.ErrRepositoryIncomplete
			}
			return nil, err
		}
	}

	return commonDir, nil
}

func replaceTildeWithHome(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}
