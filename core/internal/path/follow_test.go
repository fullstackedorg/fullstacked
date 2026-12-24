package path

import (
	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func link(t *testing.T, target string, name string) {
	t.Helper()
	if err := os.Symlink(filepath.FromSlash(target), name); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("no right to create links: " + err.Error())
		}
		t.Fatal(err)
	}
}

// a workspace with an app, its directory and the context of the project
func app(t *testing.T) (string, string, *types.Context) {
	t.Helper()
	workspace := t.TempDir()
	root := filepath.Join(workspace, "app")
	for _, dir := range []string{"app/a/b", "app/out", "app-2", "outside"} {
		if err := os.MkdirAll(filepath.Join(workspace, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"secret", "app/own", "app-2/secret", "outside/secret"} {
		if err := os.WriteFile(filepath.Join(workspace, file), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := &types.Context{Directories: types.ContextDirectories{Root: root, Build: filepath.Join(root, "out")}}
	return workspace, root, ctx
}

func TestFollow(t *testing.T) {
	workspace, root, ctx := app(t)
	for name, target := range map[string]string{
		"relative":      "../secret",
		"absolute":      filepath.Join(workspace, "secret"),
		"folder":        "../outside",
		"up":            "..",
		"missing":       "../not-yet",
		"sibling":       "../app-2/secret", // its path starts like the root's
		"a/b/top":       "../..",
		"chain":         "relative",
		"chainFolder":   "a/b/top/../secret", // a/b/top/.. is above the root
		"loop":          "loop",
		"in":            "own",
		"inAbsolute":    filepath.Join(root, "own"),
		"inFolder":      "a/b",
		"inMissing":     "a/not-yet",
		"outAndBack":    "../app/own",
		"a/b/inFromSub": "../../own",
	} {
		link(t, target, filepath.Join(root, name))
	}

	outside := []string{"relative", "absolute", "folder", "folder/secret", "folder/new/file", "up", "up/secret",
		"missing", "sibling", "chain", "chainFolder", "a/b/top/relative", "/relative"}
	for _, name := range outside {
		if _, err := Follow(ctx, name); err == nil {
			t.Errorf("%s leads outside", name)
		}
	}
	for _, name := range []string{".", "own", "new/file", "in", "inAbsolute", "inFolder", "inFolder/new",
		"inMissing", "outAndBack", "a/b/inFromSub", "a/b/top/own", "up/../own", "loop"} {
		if _, err := Follow(ctx, name); err != nil {
			t.Errorf("%s stays inside: %s", name, err)
		}
	}

	// a link is removed and renamed itself, not what it leads to
	for _, name := range []string{"relative", "folder", "up"} {
		if _, err := FollowParent(ctx, name); err != nil {
			t.Errorf("%s itself: %s", name, err)
		}
	}
	if _, err := FollowParent(ctx, "folder/secret"); err == nil {
		t.Error("a file through a link is outside")
	}

	// the CLI itself goes where the user who runs it can, an app doesn't
	ctx.Host = true
	if _, err := Follow(ctx, "relative"); err != nil {
		t.Errorf("the CLI: %s", err)
	}
	process.Packaged = true
	defer func() { process.Packaged = false }()
	if _, err := Follow(ctx, "relative"); err == nil {
		t.Error("an app's shell leaves its folder")
	}
}

func TestFollowRoots(t *testing.T) {
	workspace, root, ctx := app(t)

	// the root may be a link itself
	linked := filepath.Join(workspace, "linked")
	link(t, "app", linked)
	link(t, filepath.Join(root, "own"), filepath.Join(root, "in"))
	link(t, "../secret", filepath.Join(root, "relative"))
	throughLink := &types.Context{Directories: types.ContextDirectories{Root: linked}}
	if _, err := Follow(throughLink, "in"); err != nil {
		t.Errorf("a linked root: %s", err)
	}
	if _, err := Follow(throughLink, "relative"); err == nil {
		t.Error("a linked root doesn't open what is above")
	}

	// a build directory of the project's own is no way out
	os.Remove(filepath.Join(root, "out"))
	link(t, "../outside", filepath.Join(root, "out"))
	if _, err := Follow(ctx, "build:/secret"); err == nil {
		t.Error("out leads outside")
	}
	// one the host chose elsewhere is read
	ctx.Directories.Build = filepath.Join(workspace, "outside")
	if _, err := Follow(ctx, "build:/secret"); err != nil {
		t.Errorf("a build directory elsewhere: %s", err)
	}
}

// A context keeps the places of its directories: a link put there since, or in
// place of a folder above, leads elsewhere.
func TestCheckInsideAfterASwap(t *testing.T) {
	workspace, root, _ := app(t)
	build := filepath.Join(workspace, "app-2")
	ctx := &types.Context{Directories: NewDirectories(root, build)}
	inside := func(name string, want bool) {
		t.Helper()
		if _, err := Follow(ctx, name); (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	swap := func(folder string) {
		t.Helper()
		if err := os.Rename(folder, folder+"-away"); err != nil {
			t.Fatal(err)
		}
		link(t, filepath.Join(workspace, "outside"), folder)
	}
	inside("own", true)
	inside("build:/secret", true)

	swap(build)
	inside("own", true)
	inside("build:/secret", false)
	swap(root)
	for _, name := range []string{"/", "own", "not-yet", "a/b"} {
		inside(name, false)
	}
	if _, err := FollowParent(ctx, "own"); err == nil {
		t.Error("removes a file through the link")
	}

	// a folder again, a new one: a build or a checkout made it
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	inside("own", true)
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	inside("own", true)
}

func TestDirectoriesInside(t *testing.T) {
	workspace, root, _ := app(t)
	link(t, "../outside", filepath.Join(root, "there"))
	link(t, "a/b", filepath.Join(root, "in"))
	link(t, "app", filepath.Join(workspace, "alias"))
	for _, root := range []string{root, filepath.Join(workspace, "alias")} {
		ctx := &types.Context{Directories: NewDirectories(root, root)}
		for name, inside := range map[string]bool{".": true, "a": true, "in": true, "not-yet": true, "there": false, "..": false} {
			directories, err := DirectoriesInside(ctx, filepath.Join(root, name))
			if (err == nil) != inside {
				t.Errorf("%s: %v", name, err)
			}
			child := &types.Context{Directories: directories}
			if err := CheckInside(child, filepath.Join(root, "a")); inside && name == "in" && err == nil {
				t.Error("a context of a/b reaches a")
			}
		}
	}
}

func BenchmarkFollow(b *testing.B) {
	root, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src", "lib"), 0755); err != nil {
		b.Fatal(err)
	}
	ctx := &types.Context{Directories: NewDirectories(root, root)}
	for b.Loop() {
		if _, err := Follow(ctx, "src/lib/file.ts"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestReal(t *testing.T) {
	workspace, root, ctx := app(t)
	link(t, "../outside", filepath.Join(root, "there"))
	link(t, "a/b", filepath.Join(root, "in"))
	link(t, "../../own", filepath.Join(root, "a/b/file"))
	link(t, "app", filepath.Join(workspace, "alias"))
	aliased := &types.Context{Directories: types.ContextDirectories{Root: filepath.Join(workspace, "alias")}}
	host := &types.Context{Host: true, Directories: ctx.Directories}

	for _, ctx := range []*types.Context{ctx, aliased, host} {
		for file, expected := range map[string]string{
			".":            "/",
			"own":          "/own",
			"/a/../own":    "/own",
			"in":           "/a/b",
			"in/file":      "/own",
			"there":        "",
			"there/secret": "",
			"not-there":    "",
		} {
			real, err := Real(ctx, file)
			if real != filepath.FromSlash(expected) || (err == nil) != (expected != "") {
				t.Errorf("%s: %q, %v", file, real, err)
			}
		}
	}
}

// CheckInside is for the paths a project's files name: nothing clamped them
func TestCheckInside(t *testing.T) {
	workspace, root, ctx := app(t)
	link(t, "../outside", filepath.Join(root, "there"))
	link(t, "a/b", filepath.Join(root, "in"))
	link(t, "app", filepath.Join(workspace, "alias"))

	check := func(ctx *types.Context, file string, inside bool) {
		t.Helper()
		if err := CheckInside(ctx, filepath.Join(workspace, file)); (err == nil) != inside {
			t.Errorf("%s: %v", file, err)
		}
	}
	for file, inside := range map[string]bool{
		"app":             true,
		"app/own":         true,
		"app/not-yet":     true,
		"app/in/not-yet":  true,
		"alias/own":       true, // the same folder by another name
		"app/there":       false,
		"alias/there":     false,
		"app/there/x":     false,
		"":                false,
		"secret":          false,
		"not-yet":         false,
		"app-2/secret":    false, // its path starts like the root's
		"alias/../secret": false,
	} {
		check(ctx, file, inside)
	}

	aliased := &types.Context{Directories: types.ContextDirectories{Root: filepath.Join(workspace, "alias")}}
	check(aliased, "app/own", true)
	check(aliased, "secret", false)

	elsewhere := &types.Context{Directories: types.ContextDirectories{Root: root, Build: filepath.Join(workspace, "app-2")}}
	check(elsewhere, "app-2/secret", true)

	// the CLI itself goes anywhere, an app's shell doesn't
	host := &types.Context{Host: true, Directories: ctx.Directories}
	check(host, "secret", true)
	check(nil, "secret", true)
	process.Packaged = true
	defer func() { process.Packaged = false }()
	check(host, "secret", false)
}
