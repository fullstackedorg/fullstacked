package fullstacked

import (
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/microsoft/TypeScript/tsc/internal/tspath"
	"github.com/microsoft/TypeScript/tsc/internal/vfs"
)

// modules adds packages the core provides to every node_modules: tsc finds them
// from any folder, and before an installed package of the same name, as the
// bundler does. The root of the disk always has a node_modules, for the
// projects without one.
type modules struct {
	vfs.FS
	// by path under node_modules, "fullstacked/package.json", in lowercase: tsc
	// looks for files in lowercase where the disk ignores the case
	files map[string]string
	// the same for folders, with what they have
	folders map[string]vfs.Entries
	// the paths as they are written
	names map[string]string
	// where they are for tsc, so that a file has one path whichever
	// node_modules it was found through. It has the files' hash: an incremental
	// build (tsc -b) made with other files is out of date.
	home string
}

const homes = "bundled:///"

func withModules(disk vfs.FS, files map[string]string) vfs.FS {
	if len(files) == 0 {
		return disk
	}
	m := &modules{FS: disk, files: map[string]string{}, folders: map[string]vfs.Entries{}, names: map[string]string{}}
	hash := fnv.New64a()
	for _, file := range slices.Sorted(maps.Keys(files)) {
		io.WriteString(hash, file+"\x00"+files[file]+"\x00")
		m.files[strings.ToLower(file)] = files[file]
		folder := m.add(file, func(entries *vfs.Entries, name string) {
			entries.Files = append(entries.Files, name)
		})
		for folder != "" {
			folder = m.add(folder, func(entries *vfs.Entries, name string) {
				if !slices.Contains(entries.Directories, name) {
					entries.Directories = append(entries.Directories, name)
				}
			})
		}
	}
	m.home = fmt.Sprintf("%s%x/node_modules/", homes, hash.Sum64())
	return m
}

// add puts a file or a folder in the folder it is in, and returns that folder
func (m *modules) add(path string, to func(entries *vfs.Entries, name string)) string {
	m.names[strings.ToLower(path)] = path
	folder, name := splitName(path)
	entries := m.folders[strings.ToLower(folder)]
	to(&entries, name)
	m.folders[strings.ToLower(folder)] = entries
	return folder
}

func splitName(file string) (folder string, name string) {
	i := strings.LastIndex(file, "/")
	return file[:max(i, 0)], file[i+1:]
}

// provided is the path under node_modules, in lowercase, of a file or a folder of
// a package the core provides, false for any other.
func (m *modules) provided(path string) (string, bool) {
	const nodeModules = "/node_modules/"
	i := strings.LastIndex(path, nodeModules)
	if i == -1 || strings.HasPrefix(path, homes) && !strings.HasPrefix(path, m.home) {
		return "", false
	}
	name := strings.ToLower(strings.TrimSuffix(path[i+len(nodeModules):], "/"))
	first, _, _ := strings.Cut(name, "/")
	_, ok := m.folders[first]
	return name, ok && first != ""
}

func (m *modules) FileExists(path tspath.RootedFilePath) bool {
	if name, ok := m.provided(string(path)); ok {
		_, exists := m.files[name]
		return exists
	}
	return m.FS.FileExists(path)
}

func (m *modules) ReadFile(path tspath.RootedFilePath) (string, bool) {
	if name, ok := m.provided(string(path)); ok {
		contents, exists := m.files[name]
		return contents, exists
	}
	return m.FS.ReadFile(path)
}

func (m *modules) DirectoryExists(path tspath.RootedDirectoryPath) bool {
	if name, ok := m.provided(string(path)); ok {
		_, exists := m.folders[name]
		return exists
	}
	if folder := path.AsPath(); folder.BaseName() == "node_modules" && isDiskRoot(folder.Directory()) {
		return true
	}
	return m.FS.DirectoryExists(path)
}

func isDiskRoot(path tspath.RootedDirectoryPath) bool {
	return path.AsPath().Directory() == path
}

func (m *modules) GetAccessibleEntries(path tspath.RootedDirectoryPath) vfs.Entries {
	if name, ok := m.provided(string(path)); ok {
		return m.folders[name]
	}
	return m.FS.GetAccessibleEntries(path)
}

func (m *modules) Stat(path tspath.RootedPath) vfs.FileInfo {
	if name, ok := m.provided(string(path)); ok {
		_, base := splitName(name)
		if contents, exists := m.files[name]; exists {
			return moduleInfo{name: base, size: int64(len(contents))}
		}
		if _, exists := m.folders[name]; exists {
			return moduleInfo{name: base, mode: fs.ModeDir}
		}
		return nil
	}
	return m.FS.Stat(path)
}

func (m *modules) Realpath(path tspath.RootedPath) tspath.RootedPath {
	if name, ok := m.provided(string(path)); ok {
		if written, ok := m.names[name]; ok {
			name = written
		}
		return tspath.RootedPath(m.home + name)
	}
	return m.FS.Realpath(path)
}

func (m *modules) WriteFile(path tspath.RootedFilePath, data string) error {
	if _, ok := m.provided(string(path)); ok {
		return vfs.ErrPermission
	}
	return m.FS.WriteFile(path, data)
}

func (m *modules) AppendFile(path tspath.RootedFilePath, data string) error {
	if _, ok := m.provided(string(path)); ok {
		return vfs.ErrPermission
	}
	return m.FS.AppendFile(path, data)
}

type moduleInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (i moduleInfo) Name() string       { return i.name }
func (i moduleInfo) Size() int64        { return i.size }
func (i moduleInfo) Mode() fs.FileMode  { return i.mode }
func (i moduleInfo) ModTime() time.Time { return time.Unix(0, 0) } // none is a missing file to tsc -b
func (i moduleInfo) IsDir() bool        { return i.mode.IsDir() }
func (i moduleInfo) Sys() any           { return nil }
