package git

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-git/go-git/v6/plumbing/transport"

	"fullstackedorg/fullstacked/types"
)

// addAndCommit writes, adds and commits a file: the commit's hash
func addAndCommit(t *testing.T, ctx *types.Context, dir, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if err := add(ctx, dir, name); err != nil {
		t.Fatal(err)
	}
	hash, err := commit(ctx, dir, "adds "+name, GitAuthor{Name: "Test", Email: "test@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestDiffAndBranches(t *testing.T) {
	dir := t.TempDir()
	ctx, _ := mockStreamContext(t, dir)
	if err := initFn(ctx, dir, ""); err != nil {
		t.Fatal(err)
	}
	if s, err := status(ctx, dir); err != nil || s.Head.Branch != "main" || s.Head.Hash != "" {
		t.Fatalf("status without a commit: %+v, %v", s.Head, err)
	}
	first := addAndCommit(t, ctx, dir, "a.txt", "one\n")
	addAndCommit(t, ctx, dir, "b.txt", "b\n")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0644)

	diff, err := diffFn(ctx, dir, GitDiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Files) != 1 || diff.Files[0].Additions != 1 || !strings.Contains(diff.Patch, "\n+two\n") {
		t.Fatalf("diff: %+v", diff)
	}
	if diff, err = diffFn(ctx, dir, GitDiffOptions{Staged: true}); err != nil || len(diff.Files) != 0 {
		t.Fatalf("staged diff: %+v, %v", diff, err)
	}
	if diff, err = diffFn(ctx, dir, GitDiffOptions{Commit: first}); err != nil || diff.Files[0].Status != "added" {
		t.Fatalf("the first commit's diff: %+v, %v", diff, err)
	}

	if err := createBranch(ctx, dir, "old", first); err != nil {
		t.Fatal(err)
	}
	if err := createBranch(ctx, dir, "../out", ""); err == nil {
		t.Fatal("a branch took a name that leads elsewhere")
	}
	if err := deleteBranch(ctx, dir, "main", true); err == nil {
		t.Fatal("the current branch was deleted")
	}
	// soft: what the last commit added is staged again
	if err := resetTo(ctx, dir, "soft", "old"); err != nil {
		t.Fatal(err)
	}
	if s, err := status(ctx, dir); err != nil || len(s.Staged["added"]) != 1 || s.Head.Hash != first {
		t.Fatalf("status after a soft reset: %+v, %v", s, err)
	}
	if err := deleteBranch(ctx, dir, "old", false); err != nil {
		t.Fatal(err)
	}
}

// The user's saved credentials and ~/.gitconfig are the CLI's: a project gets
// neither.
func TestCredentialsAreTheCLIs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	dir := t.TempDir()
	cli, _ := mockStreamContext(t, dir)
	project := &types.Context{Directories: cli.Directories}

	auth := types.GitAuth{Username: "me@example.com", Password: "p:/@ss"}
	if err := setCredentials(project, "example.com", auth, true); err == nil {
		t.Fatal("a project saved credentials")
	}
	if err := setCredentials(cli, "example.com", auth, true); err != nil {
		t.Fatal(err)
	}
	if err := setUserConfig(cli, "user.name", "Me"); err != nil {
		t.Fatal(err)
	}

	// another run of the CLI
	next := &types.Context{Host: true, Directories: cli.Directories}
	saved, err := RequestAuth(next, "https://example.com/repo.git", true)
	if err != nil || *saved != auth {
		t.Fatalf("saved credentials: %+v, %v", saved, err)
	}
	if _, err := RequestAuth(next, "https://other.com/repo.git", true); err == nil || !strings.Contains(err.Error(), transport.ErrAuthenticationRequired.Error()) {
		t.Fatalf("another host: %v", err)
	}
	if auth, err := RequestAuth(project, "https://example.com/repo.git", true); err == nil {
		t.Fatalf("a project got %+v", auth)
	}
	if name, err := getConfig(next, dir, "user.name"); err != nil || name == nil || *name != "Me" {
		t.Fatalf("the CLI's user.name: %v", err)
	}
	if name, err := getConfig(project, dir, "user.name"); err != nil || name != nil {
		t.Fatalf("a project read ~/.gitconfig: %v, %v", name, err)
	}

	file, _ := credentialsFile()
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("others can read the credentials: %v", info.Mode())
	}
	if err := setCredentials(cli, "example.com", types.GitAuth{}, true); err != nil {
		t.Fatal(err)
	}
	if saved, err := savedCredentials("example.com"); err != nil || saved != nil {
		t.Fatalf("forgotten credentials: %+v, %v", saved, err)
	}
}
