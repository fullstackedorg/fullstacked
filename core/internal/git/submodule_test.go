package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v6"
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

// Clone, pull and checkout leave every submodule, nested ones included, at
// the commit the repository records.
func TestSubmodulesRecursive(t *testing.T) {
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
	leafFile := filepath.Join(localDir, "lib", "mid", "leaf", "leaf.txt")

	s, err := clone(topRemote, localDir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if got := readTestFile(t, leafFile); got != "v1" {
		t.Fatalf("after clone leaf.txt is %q, want v1", got)
	}

	// every level moves to a new commit
	commitPush(leaf, "leaf.txt", "v2")
	gitCLI(t, mid, "submodule", "update", "--remote", "leaf")
	commitPush(mid, "", "")
	gitCLI(t, top, "submodule", "update", "--remote", "--recursive", "lib/mid")
	commitPush(top, "", "")

	s, err = pull(localDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if got := readTestFile(t, leafFile); got != "v2" {
		t.Fatalf("after pull leaf.txt is %q, want v2", got)
	}

	// a local change in a submodule at its commit does not block a pull
	if err := os.WriteFile(leafFile, []byte("edited"), 0644); err != nil {
		t.Fatal(err)
	}
	s, err = pull(localDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull with local change: %v", err)
	}
	if err := os.WriteFile(leafFile, []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}

	s, err = checkout(localDir, "v1", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("checkout v1: %v", err)
	}
	if got := readTestFile(t, leafFile); got != "v1" {
		t.Fatalf("after checkout v1 leaf.txt is %q, want v1", got)
	}

	// a clone without its submodules (older runtimes) gets them on pull
	oldDir := filepath.Join(t.TempDir(), "old")
	oldRepo, err := CustomCloneContext(context.Background(), oldDir, &git.CloneOptions{URL: topRemote})
	if err != nil {
		t.Fatal(err)
	}
	_ = oldRepo.Close()
	s, err = pull(oldDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("pull of an older clone: %v", err)
	}
	if got := readTestFile(t, filepath.Join(oldDir, "lib", "mid", "leaf", "leaf.txt")); got != "v2" {
		t.Fatalf("after pull of an older clone leaf.txt is %q, want v2", got)
	}
}
