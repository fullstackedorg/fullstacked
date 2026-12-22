package store

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"fullstackedorg/fullstacked/internal/process"
)

// A project sets its own initialDirectory: it starts in its folder only.
func TestInitialDirectory(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "app")
	outside := filepath.Join(workspace, "outside")
	for _, dir := range []string{filepath.Join(root, "sub", "deep"), outside} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	there := filepath.Join(root, "there")
	var err error
	if runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", there, outside).Run()
	} else {
		err = os.Symlink(outside, there)
	}
	if err != nil {
		t.Fatal(err)
	}

	configure := func(dir string, initialDirectory string) {
		t.Helper()
		content, _ := json.Marshal(map[string]string{"initialDirectory": initialDirectory})
		os.MkdirAll(filepath.Join(dir, ".git"), 0755)
		if err := os.WriteFile(filepath.Join(dir, ".git", "config.json"), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	startsIn := func(name string, id uint8, expected string) {
		t.Helper()
		defer EndContext(id)
		if got := Contexts[id].Directories.Root; got != expected {
			t.Errorf("%s starts in %s, not %s", name, got, expected)
		}
	}
	project := func(safe bool) uint8 { return NewContext(root, root, safe) }

	for _, outside := range []string{"..", "../", "../outside", "sub/../..", "/..", "there", "/there"} {
		configure(root, outside)
		startsIn(outside, project(false), root)
	}
	// absolute is in the project, like every path of its own
	configure(root, outside)
	startsIn("absolute", project(false), filepath.Join(root, outside))

	for name, expected := range map[string]string{"": root, ".": root, "/": root, "sub": filepath.Join(root, "sub"),
		"/sub": filepath.Join(root, "sub"), "sub/deep/": filepath.Join(root, "sub", "deep")} {
		configure(root, name)
		startsIn(name, project(false), expected)
		startsIn(name+", safe", project(true), root)
		startsIn(name+", from a host", NewHostContext(root, filepath.Join(workspace, "build"), false), expected)
	}

	// the directory's own config is followed from there
	configure(root, "sub")
	configure(filepath.Join(root, "sub"), "deep")
	startsIn("nested", project(false), filepath.Join(root, "sub", "deep"))
	configure(filepath.Join(root, "sub"), "..")
	startsIn("nested, back up", project(false), filepath.Join(root, "sub"))
	os.RemoveAll(filepath.Join(root, "sub", ".git"))

	// the CLI itself goes where its user can, an app's shell doesn't
	configure(root, "../outside")
	startsIn("the CLI", NewHostContext(root, root, false), outside)
	process.Packaged = true
	defer func() { process.Packaged = false }()
	startsIn("an app", NewHostContext(root, root, false), root)
	configure(root, "sub")
	startsIn("an app, inside", NewHostContext(root, root, false), filepath.Join(root, "sub"))
}
