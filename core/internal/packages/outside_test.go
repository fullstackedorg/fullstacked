package packages

import (
	"archive/tar"
	"compress/gzip"
	"fullstackedorg/fullstacked/types"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A project writes its own lockfile and names the packages: an install writes
// and removes nothing outside of it.

// a workspace with an app and a folder outside of it
func outsideApp(t *testing.T) (app string, outside string, ctx *types.Context) {
	t.Helper()
	workspace := t.TempDir()
	app, outside = filepath.Join(workspace, "app"), filepath.Join(workspace, "outside")
	for _, dir := range []string{filepath.Join(app, "node_modules"), outside} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "file"), []byte("SECRET"), 0644); err != nil {
		t.Fatal(err)
	}
	return app, outside, &types.Context{Directories: types.ContextDirectories{Root: app}}
}

// untouched checks that outside only has its file
func untouched(t *testing.T, outside string) {
	t.Helper()
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 1 {
		t.Errorf("the folder outside changed: %v %v", entries, err)
	}
	if contents, _ := os.ReadFile(filepath.Join(outside, "file")); string(contents) != "SECRET" {
		t.Errorf("the file outside changed: %q", contents)
	}
}

// failure is the error an install or uninstall ends with, "" for none
func failure(run func(onProgress ProgressCallback)) string {
	message := ""
	run(func(p Progress) {
		if p.Stage == "Error" {
			message = p.Error
		}
	})
	return message
}

func expectOutside(t *testing.T, message string) {
	t.Helper()
	if !strings.Contains(message, "outside of the project") {
		t.Errorf("isn't refused: %q", message)
	}
}

func TestLockfileNamesAFolderOutside(t *testing.T) {
	registry := newReifyRegistry(t)
	for _, location := range []string{"../outside/new", "../outside", "node_modules/../../outside/new"} {
		app, outside, ctx := outsideApp(t)
		writeLock(t, app, map[string]LockDependency{location: registry.dep("a", "1.0.0")})
		expectOutside(t, failure(func(onProgress ProgressCallback) {
			install(ctx, app, nil, false, 5, false, onProgress)
		}))
		untouched(t, outside)
	}
}

func TestHiddenLockfileNamesAFolderOutside(t *testing.T) {
	registry := newReifyRegistry(t)
	app, outside, ctx := outsideApp(t)
	writeLock(t, app, map[string]LockDependency{"node_modules/a": registry.dep("a", "1.0.0")})
	// what is installed and not in the lockfile is removed
	if err := writeHiddenLockfile(app, &PackageLock{Packages: map[string]LockDependency{"../outside": registry.dep("b", "1.0.0")}}); err != nil {
		t.Fatal(err)
	}
	failure(func(onProgress ProgressCallback) { install(ctx, app, nil, false, 5, false, onProgress) })
	untouched(t, outside)
}

func TestUninstallNamesAFolderOutside(t *testing.T) {
	app, outside, ctx := outsideApp(t)
	expectOutside(t, failure(func(onProgress ProgressCallback) {
		uninstall(ctx, app, []string{"../../outside"}, onProgress)
	}))
	untouched(t, outside)
}

// A package's folder becomes a link while its files arrive.
func TestSwapDuringAnInstall(t *testing.T) {
	app, outside, ctx := outsideApp(t)
	target := filepath.Join(app, "node_modules", "a")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zipped := gzip.NewWriter(w)
		archive := tar.NewWriter(zipped)
		send := func(name string) {
			archive.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0600, Size: 3, Typeflag: tar.TypeReg})
			archive.Write([]byte("new"))
			archive.Flush()
			zipped.Flush()
			w.(http.Flusher).Flush()
		}
		send("first")
		// the next one is read once this one is on disk
		for range 500 {
			if _, err := os.Stat(filepath.Join(target, "first")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := os.Rename(target, target+"-away"); err != nil {
			t.Error(err)
		}
		var err error
		if runtime.GOOS == "windows" {
			err = exec.Command("cmd", "/c", "mklink", "/J", target, outside).Run()
		} else {
			err = os.Symlink(outside, target)
		}
		if err != nil {
			t.Error(err)
		}
		send("second")
		archive.Close()
		zipped.Close()
	}))
	defer server.Close()

	writeLock(t, app, map[string]LockDependency{
		"node_modules/a": {Version: "1.0.0", Resolved: server.URL + "/a.tgz"},
	})
	expectOutside(t, failure(func(onProgress ProgressCallback) {
		install(ctx, app, nil, false, 5, false, onProgress)
	}))
	untouched(t, outside)
}
