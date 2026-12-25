package router

import (
	"fullstackedorg/fullstacked/internal/bundle"
	"fullstackedorg/fullstacked/internal/config"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/git"
	"fullstackedorg/fullstacked/internal/packages"
	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/internal/stream"
	"fullstackedorg/fullstacked/internal/typescript"
	"fullstackedorg/fullstacked/types"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// A project runs a folder of its own, then puts a link to another folder in
// its place: the running child stays where it started.

type swapTest struct {
	t         *testing.T
	workspace string
	app       string // the project's root
	outside   string // same folders and files, with SECRET in them

	mu      sync.Mutex
	streams map[[2]uint32]chan []byte // what a stream sends
}

func newSwapTest(t *testing.T) *swapTest {
	workspace := t.TempDir()
	s := &swapTest{
		t:         t,
		workspace: workspace,
		app:       filepath.Join(workspace, "app"),
		outside:   filepath.Join(workspace, "outside"),
		streams:   map[[2]uint32]chan []byte{},
	}
	s.project("app/on/the/way", "OWN")
	s.project("outside", "SECRET")
	s.project("outside/the/way", "SECRET")

	previous := store.OnStreamData
	store.OnStreamData = func(ctxId uint8, streamId uint32, size int) {
		// read at once, like the hosts: an error replaces what isn't read yet
		if chunk, err := store.GetCorePayload(ctxId, types.CoreResponseStream, streamId, size); err == nil {
			s.chunks(ctxId, streamId) <- chunk
		}
	}
	t.Cleanup(func() { store.OnStreamData = previous })
	return s
}

// project writes a project whose files hold contents, and one in its sub folder
func (s *swapTest) project(directory string, contents string) {
	s.t.Helper()
	for _, root := range []string{directory + "/sub", directory} {
		root = filepath.Join(s.workspace, root)
		// not the git command, which a phone doesn't have
		repository, err := gogit.PlainInit(root, false)
		if err != nil {
			s.t.Fatal(err)
		}
		defer repository.Close()
		for file, text := range map[string]string{
			"file":             contents,
			"index.ts":         "console.log('" + contents + "');\nconst n: string = '" + contents + "'; export { n };",
			"package.json":     `{"name":"` + strings.ToLower(contents) + `"}`,
			"tsconfig.json":    `{"compilerOptions":{"listFiles":true,"noEmit":true,"noLib":true,"types":[]},"files":["index.ts"]}`,
			".git/config.json": `{"key":"` + contents + `"}`,
		} {
			if err := os.WriteFile(filepath.Join(root, file), []byte(text), 0o644); err != nil {
				s.t.Fatal(err)
			}
		}
		worktree, err := repository.Worktree()
		if err != nil {
			s.t.Fatal(err)
		}
		if _, err := worktree.Add("file"); err != nil {
			s.t.Fatal(err)
		}
		author := &object.Signature{Name: "t", Email: "t@localhost", When: time.Now()}
		if _, err := worktree.Commit(contents, &gogit.CommitOptions{Author: author}); err != nil {
			s.t.Fatal(err)
		}
	}
}

// swap puts a link to target where folder was: a junction on Windows, which
// needs no right
func (s *swapTest) swap(folder string, target string) {
	s.t.Helper()
	if err := os.Rename(folder, folder+"-away"); err != nil {
		s.t.Fatal(err)
	}
	s.link(target, folder)
}

func (s *swapTest) link(target string, name string) {
	s.t.Helper()
	var err error
	if runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", name, target).Run()
	} else {
		err = os.Symlink(target, name)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *swapTest) start(root string, build string) uint8 {
	id := store.NewContext(root, build, false)
	s.t.Cleanup(func() { store.EndContext(id) })
	return id
}

func (s *swapTest) call(ctxId uint8, module types.CoreModule, fn uint8, data ...types.SerializableData) (string, bool) {
	s.t.Helper()
	payload := []byte{ctxId, 0, module, fn, 0}
	for _, d := range data {
		serialized, err := serialization.Serialize(d)
		if err != nil {
			s.t.Fatal(err)
		}
		payload = append(payload, serialized...)
	}
	response, err := CallWithResponse(ctxId, payload)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(response[1:]), response[0] != types.CoreResponseError
}

// run runs a folder of ctxId, false when it is refused
func (s *swapTest) run(ctxId uint8, directory string, options ...types.SerializableData) (uint8, bool) {
	s.t.Helper()
	response, ok := s.call(ctxId, types.Core, uint8(Run), append([]types.SerializableData{directory}, options...)...)
	if !ok {
		return 0, false
	}
	data, err := serialization.Deserialize([]byte(response), 0)
	if err != nil {
		s.t.Fatal(err)
	}
	number, err := strconv.Atoi(string(data.Data.(types.DeserializedRawObject).Data))
	if err != nil {
		s.t.Fatal(err)
	}
	id := uint8(number)
	s.t.Cleanup(func() { store.EndContext(id) })
	return id, true
}

func (s *swapTest) chunks(ctxId uint8, streamId uint32) chan []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := [2]uint32{uint32(ctxId), streamId}
	if s.streams[key] == nil {
		s.streams[key] = make(chan []byte, 1024)
	}
	return s.streams[key]
}

// streamed is call for what answers with a stream: all it sends
func (s *swapTest) streamed(ctxId uint8, module types.CoreModule, fn uint8, data ...types.SerializableData) (string, bool) {
	s.t.Helper()
	response, ok := s.call(ctxId, module, fn, data...)
	if !ok {
		return response, false
	}
	return s.open(ctxId, s.streamId(response)), true
}

func (s *swapTest) streamId(response string) uint32 {
	s.t.Helper()
	id, err := serialization.Deserialize([]byte(response), 0)
	if err != nil {
		s.t.Fatal(err)
	}
	return uint32(id.Data.(float64))
}

func (s *swapTest) open(ctxId uint8, streamId uint32) string {
	s.t.Helper()
	if response, ok := s.call(ctxId, types.Stream, stream.Open, float64(streamId)); !ok {
		s.t.Fatalf("stream open: %s", response)
	}
	received := ""
	for {
		select {
		case chunk := <-s.chunks(ctxId, streamId):
			received += string(chunk[1:])
			if chunk[0] == 1 || chunk[0] == 2 {
				return received
			}
		case <-time.After(5 * time.Second):
			return received + " (still open)"
		}
	}
}

// stays checks that no module takes ctxId out, to outside or elsewhere
func (s *swapTest) stays(ctxId uint8) {
	s.t.Helper()
	before := s.snapshot()

	for name, call := range map[string]func() (string, bool){
		"readFile":         func() (string, bool) { return s.call(ctxId, types.Fs, fs.ReadFile, "/file") },
		"stat":             func() (string, bool) { return s.call(ctxId, types.Fs, fs.Stats, "/file") },
		"readdir":          func() (string, bool) { return s.call(ctxId, types.Fs, fs.ReadDir, "/", false) },
		"mkdir":            func() (string, bool) { return s.call(ctxId, types.Fs, fs.Mkdir, "/new") },
		"rm":               func() (string, bool) { return s.call(ctxId, types.Fs, fs.Rm, "/file") },
		"writeFile":        func() (string, bool) { return s.call(ctxId, types.Fs, fs.WriteFile, "/file", "WRITTEN") },
		"writeFile a new":  func() (string, bool) { return s.call(ctxId, types.Fs, fs.WriteFile, "/new", "WRITTEN") },
		"appendFile":       func() (string, bool) { return s.call(ctxId, types.Fs, fs.AppendFile, "/file", "WRITTEN") },
		"rename":           func() (string, bool) { return s.call(ctxId, types.Fs, fs.Rename, "/file", "/moved") },
		"copy":             func() (string, bool) { return s.call(ctxId, types.Fs, fs.Copy, "/file", "/copy") },
		"createReadStream": func() (string, bool) { return s.call(ctxId, types.Fs, fs.CreateReadStream, "/file", 0.0, -1.0, 1024.0) },
		"createWriteStream": func() (string, bool) {
			sent, _ := s.streamed(ctxId, types.Fs, fs.CreateWriteStream, "/new")
			return sent, false
		},
		"git head":    func() (string, bool) { return s.call(ctxId, types.Git, git.Head, "/") },
		"git status":  func() (string, bool) { return s.call(ctxId, types.Git, git.Status, "/") },
		"git init":    func() (string, bool) { return s.call(ctxId, types.Git, git.Init, "/repo", "") },
		"install":     func() (string, bool) { return s.streamed(ctxId, types.Packages, packages.Install, "/") },
		"uninstall":   func() (string, bool) { return s.streamed(ctxId, types.Packages, packages.Uninstall, "/", "x") },
		"bundle":      func() (string, bool) { return s.streamed(ctxId, types.Bundle, bundle.BundleDir, "/") },
		"bundle file": func() (string, bool) { return s.call(ctxId, types.Bundle, bundle.BundleFile, "/index.ts") },
		"transform":   func() (string, bool) { return s.streamed(ctxId, types.Bundle, bundle.PrepareTransform, "/") },
		"run":         func() (string, bool) { return s.call(ctxId, types.Core, uint8(Run), "/") },
		"run a folder": func() (string, bool) {
			return s.call(ctxId, types.Core, uint8(Run), "/sub")
		},
	} {
		if response, ok := call(); ok || !strings.Contains(response, "outside of the project") {
			s.t.Errorf("%s isn't refused: %q", name, response)
		}
	}
	if response, ok := s.call(ctxId, types.Config, config.Get, "key"); ok {
		s.t.Errorf("config.get isn't refused: %q", response)
	}
	if response, ok := s.call(ctxId, types.Config, config.Set, "key", "WRITTEN"); ok {
		s.t.Errorf("config.set isn't refused: %q", response)
	}
	missing, _ := s.call(ctxId, types.Fs, fs.Exists, "/missing")
	if exists, _ := s.call(ctxId, types.Fs, fs.Exists, "/file"); exists != missing {
		s.t.Error("exists tells about what is outside")
	}
	if printed, _ := s.streamed(ctxId, types.Typescript, typescript.Tsc, "/", 80.0); strings.Contains(printed, "index.ts") {
		s.t.Errorf("tsc reads outside: %q", printed)
	}
	for _, page := range []string{"/", "/file", "/index.ts"} {
		if status, _, contents := HandleRequest(ctxId, page, nil); status != 404 {
			s.t.Errorf("a page gets %s: %d %.200q", page, status, contents)
		}
	}

	for file, contents := range s.snapshot() {
		if before[file] != contents {
			s.t.Errorf("%s changed: %q", file, contents)
		}
		delete(before, file)
	}
	for file := range before {
		s.t.Errorf("%s is gone", file)
	}
}

// snapshot is every file of the workspace
func (s *swapTest) snapshot() map[string]string {
	files := map[string]string{}
	filepath.WalkDir(s.workspace, func(file string, entry os.DirEntry, err error) error {
		if err == nil {
			contents, _ := os.ReadFile(file)
			files[file] = string(contents)
		}
		return nil
	})
	return files
}

// works checks that ctxId reads and writes its own files
func (s *swapTest) works(ctxId uint8) {
	s.t.Helper()
	if contents, ok := s.call(ctxId, types.Fs, fs.ReadFile, "file"); !ok || !strings.Contains(contents, "OWN") {
		s.t.Errorf("readFile: %q", contents)
	}
	if response, ok := s.call(ctxId, types.Fs, fs.WriteFile, "written", "OWN"); !ok {
		s.t.Errorf("writeFile: %q", response)
	}
	if response, ok := s.call(ctxId, types.Git, git.Status, "/"); !ok {
		s.t.Errorf("git status: %q", response)
	}
	if response, ok := s.call(ctxId, types.Config, config.Get, "key"); !ok || !strings.Contains(response, "OWN") {
		s.t.Errorf("config: %q", response)
	}
	if status, _, _ := HandleRequest(ctxId, "/file", nil); status != 200 {
		s.t.Errorf("a page: %d", status)
	}
	if printed, _ := s.streamed(ctxId, types.Typescript, typescript.Tsc, ".", 80.0); !strings.Contains(printed, "index.ts") {
		s.t.Errorf("tsc: %q", printed)
	}
}

func TestSwappedRoot(t *testing.T) {
	for name, test := range map[string]struct{ folder, target string }{
		"the folder":                   {"app/on/the/way", "outside"},
		"a folder on the way":          {"app/on", "outside"},
		"another folder of the parent": {"app/on/the/way", "app/other"},
	} {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			s := newSwapTest(t)
			s.project("app/other", "SECRET")
			parent := s.start(s.app, s.app)
			child, _ := s.run(parent, "on/the/way")
			transform, _ := s.run(parent, "on/the/way", nil, false, "transform")
			grandchild, _ := s.run(child, "sub")
			s.works(child)
			s.works(grandchild)
			if status, _, page := HandleRequest(transform, "/index.ts", nil); status != 200 || !strings.Contains(string(page), "OWN") {
				t.Errorf("transform mode: %d %q", status, page)
			}

			s.swap(filepath.Join(s.workspace, test.folder), filepath.Join(s.workspace, test.target))
			for name, ctx := range map[string]uint8{"child": child, "transform": transform, "grandchild": grandchild} {
				t.Run(name, func(t *testing.T) {
					s.t = t
					s.stays(ctx)
				})
			}
			s.t = t
		})
	}
}

// the build directory a host chose elsewhere is one more root
func TestSwappedBuildDirectory(t *testing.T) {
	s := newSwapTest(t)
	build := filepath.Join(s.workspace, "build")
	s.project("build", "OWN")
	project := s.start(s.app, build)
	if contents, ok := s.call(project, types.Fs, fs.ReadFile, "build:/file"); !ok || !strings.Contains(contents, "OWN") {
		t.Errorf("a build directory elsewhere: %q", contents)
	}
	if status, _, contents := HandleRequest(project, "/file", nil); status != 200 || string(contents) != "OWN" {
		t.Errorf("a page of the build directory: %d %q", status, contents)
	}

	s.swap(build, s.outside)
	if contents, ok := s.call(project, types.Fs, fs.ReadFile, "build:/file"); ok {
		t.Errorf("reads outside: %q", contents)
	}
	if response, ok := s.call(project, types.Fs, fs.WriteFile, "build:/file", "WRITTEN"); ok {
		t.Errorf("writes outside: %q", response)
	}
	if status, _, contents := HandleRequest(project, "/file", nil); status != 404 {
		t.Errorf("a page reads outside: %q", contents)
	}
}

// what a build or a checkout does while the project runs
func TestReplacedRoot(t *testing.T) {
	s := newSwapTest(t)
	parent := s.start(s.app, s.app)
	child, _ := s.run(parent, "on/the/way")
	way := filepath.Join(s.app, "on", "the", "way")

	if err := os.RemoveAll(way); err != nil {
		t.Fatal(err)
	}
	if contents, ok := s.call(child, types.Fs, fs.ReadFile, "file"); ok {
		t.Errorf("a file of a folder that is gone: %q", contents)
	}
	s.project("app/on/the/way", "OWN")
	s.works(child)

	if err := os.Rename(filepath.Join(s.app, "on"), filepath.Join(s.app, "before")); err != nil {
		t.Fatal(err)
	}
	if response, ok := s.call(child, types.Fs, fs.Mkdir, "/"); !ok {
		t.Errorf("mkdir of its own root: %q", response)
	}
	s.project("app/on/the/way", "OWN")
	s.works(child)
}

// a root the user reaches through a link: the project it leads to
func TestRootThroughALink(t *testing.T) {
	s := newSwapTest(t)
	alias := filepath.Join(s.workspace, "alias")
	s.link(s.app, alias)
	project := s.start(alias, alias)
	child, ok := s.run(project, "on/the/way")
	if !ok {
		t.Fatal("run is refused")
	}
	s.works(child)
	grandchild, ok := s.run(child, "sub")
	if !ok {
		t.Fatal("run is refused in a child")
	}
	s.works(grandchild)
	if status, _, _ := HandleRequest(project, "/on/the/way/file", nil); status != 200 {
		t.Errorf("a page: %d", status)
	}

	s.link(s.outside, filepath.Join(s.app, "out-there"))
	if _, ok := s.run(project, "out-there"); ok {
		t.Error("runs a folder through a link that leads outside")
	}
}

// The CLI itself goes anywhere, the project it runs stays in its folder.
func TestSwapFromTheCLI(t *testing.T) {
	s := newSwapTest(t)
	cli := store.NewHostContext(s.app, s.app, false)
	t.Cleanup(func() { store.EndContext(cli) })
	child, _ := s.run(cli, "on/the/way")
	s.swap(filepath.Join(s.app, "on", "the", "way"), s.outside)
	if contents, ok := s.call(cli, types.Fs, fs.ReadFile, "on/the/way/file"); !ok || !strings.Contains(contents, "SECRET") {
		t.Errorf("the CLI: %q", contents)
	}
	s.stays(child)

	// the user runs what the link leads to
	if there, ok := s.run(cli, "on/the/way"); !ok {
		t.Error("the CLI runs through a link")
	} else if contents, ok := s.call(there, types.Fs, fs.ReadFile, "file"); !ok {
		t.Errorf("a project the CLI runs through a link: %q", contents)
	}
}

// A stream opens when the page says: the links are the ones of that moment.
func TestSwapBeforeAStreamOpens(t *testing.T) {
	for name, start := range map[string]func(s *swapTest, ctxId uint8) (string, bool){
		"write": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Fs, fs.CreateWriteStream, "folder/new")
		},
		"install": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Packages, packages.Install, "folder")
		},
		"uninstall": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Packages, packages.Uninstall, "folder", "x")
		},
		"bundle": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Bundle, bundle.BundleDir, "folder")
		},
		"transform": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Bundle, bundle.PrepareTransform, "folder")
		},
		"tsc": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Typescript, typescript.Tsc, "folder", 80.0)
		},
		"clone": func(s *swapTest, id uint8) (string, bool) {
			return s.call(id, types.Git, git.Clone, "./on/the/way", "folder/new")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSwapTest(t)
			s.project("app/folder", "OWN")
			// nothing to install: no network
			project := s.start(s.app, s.app)
			response, ok := start(s, project)
			if !ok {
				t.Fatalf("refused before the swap: %q", response)
			}
			s.swap(filepath.Join(s.app, "folder"), s.outside)
			before := s.snapshot()
			sent := s.open(project, s.streamId(response))
			if name != "tsc" && !strings.Contains(sent, "outside of the project") {
				t.Errorf("isn't refused: %q", sent)
			}
			if name == "tsc" && strings.Contains(sent, "index.ts") {
				t.Errorf("tsc reads outside: %q", sent)
			}
			for file, contents := range s.snapshot() {
				if before[file] != contents {
					t.Errorf("%s changed: %q", file, contents)
				}
			}
		})
	}
}
