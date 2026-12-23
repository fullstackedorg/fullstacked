package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
)

func TestDeleteRemoteBranch(t *testing.T) {
	remoteDir := t.TempDir()
	remote, err := git.PlainInit(remoteDir, true)
	if err != nil {
		t.Fatal(err)
	}
	authorDir := t.TempDir()
	author, err := git.PlainInit(authorDir, false)
	if err != nil {
		t.Fatal(err)
	}
	first := commitFile(t, author, authorDir, "v1")
	if _, err := author.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{remoteDir}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"other", "feature/deep", "packed", "stays"} {
		ref := plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), first)
		if err := author.Storer.SetReference(ref); err != nil {
			t.Fatal(err)
		}
	}
	if err := author.Push(&git.PushOptions{RemoteName: "origin"}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	local, err := CustomCloneContext(context.Background(), nil, dir, &git.CloneOptions{URL: remoteDir})
	if err != nil {
		t.Fatal(err)
	}
	// Windows deletes no folder with a file open
	t.Cleanup(func() { local.Close() })
	// one is known in packed-refs only, as after git gc
	packed := plumbing.NewRemoteReferenceName("origin", "packed")
	if err := os.Remove(filepath.Join(dir, ".git", filepath.FromSlash(packed.String()))); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	line := first.String() + " " + packed.String() + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "packed-refs"), []byte(line), 0644); err != nil {
		t.Fatal(err)
	}
	if err := local.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName("other"), first)); err != nil {
		t.Fatal(err)
	}

	ctx, stream := mockStreamContext(t, dir)
	remove := func(branch string) error {
		s, err := deleteRemoteBranch(ctx, dir, "", branch)
		if err != nil {
			return err
		}
		return runStream(t, ctx, stream, s)
	}
	has := func(repository *git.Repository, name plumbing.ReferenceName) bool {
		_, err := repository.Reference(name, false)
		return err == nil
	}

	for _, name := range []string{"other", "feature/deep", "packed"} {
		tracking := plumbing.NewRemoteReferenceName("origin", name)
		if !has(local, tracking) {
			t.Fatalf("%s isn't known before", tracking)
		}
		if err := remove(name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if has(remote, plumbing.NewBranchReferenceName(name)) {
			t.Errorf("%s is still on origin", name)
		}
		if has(local, tracking) {
			t.Errorf("%s is still known here", tracking)
		}
	}
	if !has(local, plumbing.NewBranchReferenceName("other")) {
		t.Error("the local branch went too")
	}
	if !has(remote, plumbing.NewBranchReferenceName("stays")) {
		t.Error("another branch went too")
	}

	// deleted by someone else since the last fetch
	if err := remote.Storer.RemoveReference(plumbing.NewBranchReferenceName("stays")); err != nil {
		t.Fatal(err)
	}
	if err := remove("stays"); err == nil || !strings.Contains(err.Error(), "origin has no branch named stays") {
		t.Errorf("a branch origin doesn't have: %v", err)
	}
	if has(local, plumbing.NewRemoteReferenceName("origin", "stays")) {
		t.Error("origin/stays is still known here")
	}

	for _, name := range []string{"", "*", "a b", "a:b", "../x"} {
		if err := remove(name); err == nil {
			t.Errorf("%q was taken", name)
		}
	}
}
