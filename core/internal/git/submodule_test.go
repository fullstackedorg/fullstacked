package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fullstackedorg/fullstacked/types"
)

// gitCLI runs the git command line in dir; fixtures with submodules are
// written by git itself, so the runtime reads what users push
func gitCLI(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-c", "protocol.file.allow=always",
		"-c", "user.name=Test",
		"-c", "user.email=test@example.com",
		"-c", "init.defaultBranch=main",
	}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// runSubmoduleUpdate runs `git submodule update` and returns its output
func runSubmoduleUpdate(t *testing.T, ctx *types.Context, stream *types.StoredStream, dir string, init, recursive bool) (string, error) {
	t.Helper()
	ctx.StreamsMutex.Lock()
	stream.Buffer = []byte{}
	ctx.StreamsMutex.Unlock()
	err := runStream(t, ctx, stream, submoduleUpdate(dir, init, recursive, ""))
	return string(stream.Buffer), err
}

// clone, pull and checkout leave submodules alone, like git; submodule update
// follows `git submodule update [--init] [--recursive]`.
func TestSubmodules(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	root := t.TempDir()
	remote := func(name string) string {
		dir := filepath.Join(root, name+".git")
		gitCLI(t, root, "init", "--bare", "-b", "main", dir)
		return dir
	}
	work := func(name, remoteDir string) string {
		dir := filepath.Join(root, "work", name)
		gitCLI(t, root, "clone", remoteDir, dir)
		return dir
	}
	commitPush := func(dir, file, content string) {
		if file != "" {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
		gitCLI(t, dir, "add", "-A")
		gitCLI(t, dir, "commit", "-m", "update")
		gitCLI(t, dir, "push", "origin", "HEAD:main")
	}

	// top -> lib/mid (absolute url) -> leaf (relative url)
	leafRemote, midRemote, topRemote := remote("leaf"), remote("mid"), remote("top")
	leaf := work("leaf", leafRemote)
	commitPush(leaf, "leaf.txt", "v1")
	mid := work("mid", midRemote)
	gitCLI(t, mid, "submodule", "add", "../leaf.git", "leaf")
	commitPush(mid, "", "")
	top := work("top", topRemote)
	gitCLI(t, top, "submodule", "add", midRemote, "lib/mid")
	commitPush(top, "", "")
	gitCLI(t, top, "tag", "v1")
	gitCLI(t, top, "push", "origin", "v1")

	localDir := filepath.Join(t.TempDir(), "clone")
	ctx, stream := mockStreamContext(t, localDir)
	midFile := filepath.Join(localDir, "lib", "mid", ".gitmodules")
	leafFile := filepath.Join(localDir, "lib", "mid", "leaf", "leaf.txt")
	exists := func(name string) bool {
		_, err := os.Stat(name)
		return err == nil
	}

	s, err := clone(ctx, topRemote, localDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if exists(midFile) {
		t.Fatal("clone checked out a submodule")
	}

	// without --init, uninitialized submodules are skipped
	if out, err := runSubmoduleUpdate(t, ctx, stream, localDir, false, true); err != nil || out != "" {
		t.Fatalf("update without init: %q, %v", out, err)
	}
	if exists(midFile) {
		t.Fatal("update without init checked out a submodule")
	}

	// --init without --recursive: the first level only
	out, err := runSubmoduleUpdate(t, ctx, stream, localDir, true, false)
	if err != nil {
		t.Fatalf("update --init: %v", err)
	}
	if !strings.Contains(out, ") registered for path 'lib/mid'\n") ||
		!strings.Contains(out, "Submodule path 'lib/mid': checked out '") {
		t.Errorf("update --init printed %q", out)
	}
	if !exists(midFile) || exists(leafFile) {
		t.Fatal("update --init did not stop at the first level")
	}

	out, err = runSubmoduleUpdate(t, ctx, stream, localDir, true, true)
	if err != nil {
		t.Fatalf("update --init --recursive: %v", err)
	}
	if strings.Contains(out, "path 'lib/mid':") ||
		!strings.Contains(out, "leaf.git) registered for path 'lib/mid/leaf'") ||
		!strings.Contains(out, "Submodule path 'lib/mid/leaf': checked out '") {
		t.Errorf("update --init --recursive printed %q", out)
	}
	if got := readTestFile(t, leafFile); got != "v1" {
		t.Fatalf("after update leaf.txt is %q, want v1", got)
	}

	// every level moves to a new commit; pull leaves submodules behind
	commitPush(leaf, "leaf.txt", "v2")
	gitCLI(t, mid, "submodule", "update", "--remote", "leaf")
	commitPush(mid, "", "")
	gitCLI(t, top, "submodule", "update", "--remote", "--recursive", "lib/mid")
	commitPush(top, "", "")

	s, err = pull(ctx, localDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if got := readTestFile(t, leafFile); got != "v1" {
		t.Fatalf("pull moved a submodule: leaf.txt is %q", got)
	}

	if _, err := runSubmoduleUpdate(t, ctx, stream, localDir, true, true); err != nil {
		t.Fatalf("update after pull: %v", err)
	}
	if got := readTestFile(t, leafFile); got != "v2" {
		t.Fatalf("after update leaf.txt is %q, want v2", got)
	}

	// a submodule on its commit is left as it is, local changes included
	if err := os.WriteFile(leafFile, []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := runSubmoduleUpdate(t, ctx, stream, localDir, true, true); err != nil || out != "" {
		t.Fatalf("update with nothing to do: %q, %v", out, err)
	}
	if got := readTestFile(t, leafFile); got != "edited" {
		t.Fatalf("update touched a submodule on its commit: %q", got)
	}
	if err := os.WriteFile(leafFile, []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}

	// back to v1: every commit is local, no fetch needed
	s, err = checkout(ctx, localDir, "v1", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("checkout v1: %v", err)
	}
	if err := os.Rename(leafRemote, leafRemote+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := runSubmoduleUpdate(t, ctx, stream, localDir, true, true); err != nil {
		t.Fatalf("update after checkout v1: %v", err)
	}
	if got := readTestFile(t, leafFile); got != "v1" {
		t.Fatalf("after checkout v1 leaf.txt is %q, want v1", got)
	}
}

// relative submodule urls resolve like git's: URLs and scp-like remotes
// with /, local paths (Windows drives included) with the system's separators
func TestJoinSubmoduleURL(t *testing.T) {
	cases := [][3]string{
		{"https://h/owner/top.git", "../sub.git", "https://h/owner/sub.git"},
		{"https://h/owner/top.git", "./sub", "https://h/owner/top.git/sub"},
		{"git@github.com:owner/top.git", "../sub.git", "git@github.com:owner/sub.git"},
		{"file:///srv/top.git", "../sub.git", "file:///srv/sub.git"},
		{filepath.FromSlash("/srv/git/top.git"), "../sub.git", filepath.FromSlash("/srv/git/sub.git")},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, [3]string{`C:\Users\me\top.git`, "../sub.git", `C:\Users\me\sub.git`})
	}
	for _, c := range cases {
		if got := joinSubmoduleURL(c[0], c[1]); got != c[2] {
			t.Errorf("joinSubmoduleURL(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
