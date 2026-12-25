package fullstacked

import (
	"strings"
	"time"

	"github.com/microsoft/TypeScript/tsc/internal/tspath"
	"github.com/microsoft/TypeScript/tsc/internal/vfs"
)

// files is the disk as a context sees it: tsc only writes under its root, and
// only reads there too unless readAbove is set (a monorepo's tsconfig.json and
// node_modules are above the package tsc runs in).
type files struct {
	vfs.FS
	// the root, and the same folder once its symbolic links are resolved: tsc
	// uses both
	roots     []tspath.RootedDirectoryPath
	readAbove bool
	// an error for a path of the root whose links lead outside of it
	checkLinks func(path string) error
}

func newFiles(disk vfs.FS, root string, readAbove bool, checkLinks func(path string) error) *files {
	directory := tspath.RootedDirectoryPathFromAbsolute(root)
	return &files{
		FS: disk,
		roots: []tspath.RootedDirectoryPath{
			directory,
			tspath.RootedDirectoryPathFromPath(disk.Realpath(directory.AsPath())),
		},
		readAbove:  readAbove,
		checkLinks: checkLinks,
	}
}

// inside is the path under the root, false when it isn't
func (f *files) inside(path tspath.RootedPath) (string, bool) {
	for _, root := range f.roots {
		if f.CaseSensitivity().ContainsPath(root, path) {
			return string(path)[len(strings.TrimSuffix(string(root), "/")):], true
		}
	}
	return "", false
}

func (f *files) readable(path tspath.RootedPath) bool {
	if f.readAbove {
		return true
	}
	name, inside := f.inside(path)
	if !inside {
		return false
	}
	// a package npm linked stays readable, in a folder of the project
	if i := strings.Index(name, "/node_modules/"); i != -1 {
		path = path[:len(path)-len(name)+i]
	}
	return f.follows(path)
}

func (f *files) follows(path tspath.RootedPath) bool {
	return f.checkLinks == nil || f.checkLinks(string(path)) == nil
}

func (f *files) writable(path tspath.RootedPath) bool {
	_, inside := f.inside(path)
	return inside && f.follows(path)
}

func (f *files) FileExists(path tspath.RootedFilePath) bool {
	return f.readable(tspath.RootedPath(path)) && f.FS.FileExists(path)
}

func (f *files) ReadFile(path tspath.RootedFilePath) (string, bool) {
	if !f.readable(tspath.RootedPath(path)) {
		return "", false
	}
	return f.FS.ReadFile(path)
}

func (f *files) DirectoryExists(path tspath.RootedDirectoryPath) bool {
	return f.readable(path.AsPath()) && f.FS.DirectoryExists(path)
}

func (f *files) GetAccessibleEntries(path tspath.RootedDirectoryPath) vfs.Entries {
	if !f.readable(path.AsPath()) {
		return vfs.Entries{}
	}
	return f.FS.GetAccessibleEntries(path)
}

func (f *files) Stat(path tspath.RootedPath) vfs.FileInfo {
	if !f.readable(path) {
		return nil
	}
	return f.FS.Stat(path)
}

// Realpath keeps the path of a link that leads out of the root: a linked
// package stays readable where the project has it, as with fs.
func (f *files) Realpath(path tspath.RootedPath) tspath.RootedPath {
	if real := f.FS.Realpath(path); f.readable(real) {
		return real
	}
	return path
}

func (f *files) WriteFile(path tspath.RootedFilePath, data string) error {
	if !f.writable(tspath.RootedPath(path)) {
		return vfs.ErrPermission
	}
	return f.FS.WriteFile(path, data)
}

func (f *files) AppendFile(path tspath.RootedFilePath, data string) error {
	if !f.writable(tspath.RootedPath(path)) {
		return vfs.ErrPermission
	}
	return f.FS.AppendFile(path, data)
}

func (f *files) Remove(path tspath.RootedPath) error {
	if !f.writable(path) {
		return vfs.ErrPermission
	}
	return f.FS.Remove(path)
}

func (f *files) Chtimes(path tspath.RootedPath, accessed time.Time, modified time.Time) error {
	if !f.writable(path) {
		return vfs.ErrPermission
	}
	return f.FS.Chtimes(path, accessed, modified)
}
