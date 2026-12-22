package router

import (
	"fullstackedorg/fullstacked/internal/bundle"
	"fullstackedorg/fullstacked/internal/config"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/git"
	"fullstackedorg/fullstacked/internal/packages"
	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A cloned repository brings its links: whatever a project opens through one
// that leads outside of it is refused, by every module that takes a path.
func TestLinksDontLeadOutsideOfTheProject(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "app")
	outside := filepath.Join(workspace, "outside")
	secret := filepath.Join(outside, "secret.json")
	for file, contents := range map[string]string{
		"outside/secret.json":  `{"name":"SECRET"}`,
		"outside/package.json": `{"name":"SECRET"}`,
		"outside/index.ts":     `console.log("SECRET")`,
		"app/own.json":         `"OWN"`,
		"app/dir/file":         "OWN",
	} {
		file = filepath.Join(workspace, file)
		os.MkdirAll(filepath.Dir(file), 0o755)
		os.WriteFile(file, []byte(contents), 0o644)
	}
	// folders: a junction on Windows, which needs no right
	link := func(target string, name string) {
		t.Helper()
		name = filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(name), 0o755)
		var err error
		if runtime.GOOS == "windows" {
			err = exec.Command("cmd", "/c", "mklink", "/J", name, target).Run()
		} else {
			err = os.Symlink(target, name)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	link(outside, "out-there")
	link(outside, "dir/deep")
	link(outside, "project/node_modules")
	link(filepath.Join(root, "dir"), "inside")

	project := store.NewContext(root, filepath.Join(root, "out"), false)
	t.Cleanup(func() { store.EndContext(project) })
	cli := store.NewHostContext(root, filepath.Join(root, "out"), false)
	t.Cleanup(func() { store.EndContext(cli) })

	send := func(ctxId uint8, module types.CoreModule, fn uint8, data ...types.SerializableData) (string, bool) {
		t.Helper()
		payload := []byte{ctxId, 0, module, fn, 0}
		for _, d := range data {
			serialized, err := serialization.Serialize(d)
			if err != nil {
				t.Fatal(err)
			}
			payload = append(payload, serialized...)
		}
		response, err := CallWithResponse(ctxId, payload)
		if err != nil {
			t.Fatal(err)
		}
		return string(response[1:]), response[0] != types.CoreResponseError
	}
	refused := func(name string, module types.CoreModule, fn uint8, data ...types.SerializableData) {
		t.Helper()
		if response, ok := send(project, module, fn, data...); ok || !strings.Contains(response, "outside of the project") {
			t.Errorf("%s isn't refused: %q", name, response)
		}
	}

	through := "out-there/secret.json"
	refused("readFile", types.Fs, fs.ReadFile, through)
	refused("readFile, deeper", types.Fs, fs.ReadFile, "inside/deep/secret.json")
	refused("stat", types.Fs, fs.Stats, through)
	refused("readdir", types.Fs, fs.ReadDir, "out-there", false)
	refused("readdir, recursive", types.Fs, fs.ReadDir, "out-there", true)
	refused("mkdir", types.Fs, fs.Mkdir, "out-there/new")
	refused("rm", types.Fs, fs.Rm, through)
	refused("writeFile", types.Fs, fs.WriteFile, through, "WRITTEN")
	refused("writeFile, new", types.Fs, fs.WriteFile, "out-there/new", "WRITTEN")
	refused("appendFile", types.Fs, fs.AppendFile, through, "WRITTEN")
	refused("rename from", types.Fs, fs.Rename, through, "stolen")
	refused("rename to", types.Fs, fs.Rename, "own.json", through)
	refused("copy from", types.Fs, fs.Copy, through, "stolen")
	refused("copy to", types.Fs, fs.Copy, "own.json", through)
	refused("copy a folder with a link", types.Fs, fs.Copy, "dir", "stolen-dir")
	refused("createReadStream", types.Fs, fs.CreateReadStream, through, 0, -1, 1024)
	refused("run", types.Core, uint8(Run), "out-there")
	refused("git status", types.Git, git.Status, "out-there")
	refused("git init", types.Git, git.Init, "out-there/repo", "")
	refused("git clone", types.Git, git.Clone, "http://localhost/repo", "out-there/repo")
	refused("install", types.Packages, packages.Install, "out-there")
	refused("install in linked node_modules", types.Packages, packages.Install, "project")
	refused("bundle", types.Bundle, bundle.BundleDir, "out-there")
	refused("bundleFile", types.Bundle, bundle.BundleFile, "out-there/index.ts")

	missing, _ := send(project, types.Fs, fs.Exists, "missing")
	if exists, _ := send(project, types.Fs, fs.Exists, through); exists != missing {
		t.Errorf("exists tells about %s", through)
	}
	if status, _, contents := HandleRequest(project, "/"+through, nil); status != 404 {
		t.Errorf("a page gets %s: %s", through, contents)
	}

	if contents, _ := os.ReadFile(secret); string(contents) != `{"name":"SECRET"}` {
		t.Errorf("the file outside changed: %s", contents)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 3 {
		t.Errorf("the folder outside changed: %v", entries)
	}

	// links inside the project are followed, the CLI itself goes anywhere
	if contents, ok := send(project, types.Fs, fs.ReadFile, "inside/file"); !ok || !strings.Contains(contents, "OWN") {
		t.Errorf("a link inside: %q", contents)
	}
	if status, _, _ := HandleRequest(project, "/inside/file", nil); status != 200 {
		t.Errorf("a page through a link inside: %d", status)
	}
	if contents, ok := send(cli, types.Fs, fs.ReadFile, through); !ok || !strings.Contains(contents, "SECRET") {
		t.Errorf("the CLI: %q", contents)
	}

	// a link itself is renamed and removed, never what it leads to
	if response, ok := send(project, types.Fs, fs.Rename, "out-there", "moved"); !ok {
		t.Errorf("rename a link: %q", response)
	}
	if response, ok := send(project, types.Fs, fs.Rm, "moved"); !ok {
		t.Errorf("rm a link: %q", response)
	}
	if response, ok := send(project, types.Fs, fs.Rm, "dir"); !ok {
		t.Errorf("rm a folder with a link: %q", response)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Errorf("removed through a link: %s", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "moved")); err == nil {
		t.Error("the link is still there")
	}
}

// A project that sets its own initialDirectory and runs itself stays in its
// folder.
func TestInitialDirectoryIsNoWayOut(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "app")
	os.MkdirAll(root, 0o755)
	os.WriteFile(filepath.Join(workspace, "secret"), []byte("SECRET"), 0o644)

	send := func(ctxId uint8, module types.CoreModule, fn uint8, data ...types.SerializableData) []byte {
		t.Helper()
		payload := []byte{ctxId, 0, module, fn, 0}
		for _, d := range data {
			serialized, err := serialization.Serialize(d)
			if err != nil {
				t.Fatal(err)
			}
			payload = append(payload, serialized...)
		}
		response, err := CallWithResponse(ctxId, payload)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}

	project := store.NewContext(root, root, false)
	t.Cleanup(func() { store.EndContext(project) })
	if response := send(project, types.Config, config.Set, "initialDirectory", ".."); response[0] == types.CoreResponseError {
		t.Fatalf("config.set: %s", response[1:])
	}
	before := map[uint8]bool{}
	for id := range store.Contexts {
		before[id] = true
	}
	send(project, types.Core, uint8(Run), "/")
	for id, ctx := range store.Contexts {
		if before[id] {
			continue
		}
		defer store.EndContext(id)
		if ctx.Directories.Root != root {
			t.Errorf("runs in %s", ctx.Directories.Root)
		}
		if response := send(id, types.Fs, fs.ReadFile, "secret"); strings.Contains(string(response), "SECRET") {
			t.Error("reads above the project")
		}
	}
}
