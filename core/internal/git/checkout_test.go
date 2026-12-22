package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"

	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
)

var testSignature = &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()}

func commitFile(t *testing.T, repo *git.Repository, dir string, content string) plumbing.Hash {
	t.Helper()
	w, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Add("file.txt"); err != nil {
		t.Fatal(err)
	}
	hash, err := w.Commit(content, &git.CommitOptions{Author: testSignature})
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// mockStreamContext is a context of the CLI: the remotes of these tests are
// folders outside of dir, which a project can't reach (outside_test.go).
func mockStreamContext(t *testing.T, dir string) (*types.Context, *types.StoredStream) {
	t.Helper()
	ctxId := store.NewHostContext(dir, dir, false)
	ctx := store.Contexts[ctxId]
	t.Cleanup(func() { store.EndContext(ctxId) })

	oldOnStreamData := store.OnStreamData
	store.OnStreamData = func(ctxId uint8, streamId uint32, size int) {}
	t.Cleanup(func() { store.OnStreamData = oldOnStreamData })

	stream := &types.StoredStream{Opened: true, Buffer: []byte{}, Close: func(ctx *types.Context, streamId uint32) {}}
	ctx.StreamsMutex.Lock()
	ctx.Streams[1] = stream
	ctx.StreamsMutex.Unlock()
	return ctx, stream
}

func runStream(t *testing.T, ctx *types.Context, stream *types.StoredStream, s *types.ResponseStream) error {
	t.Helper()
	ctx.StreamsMutex.Lock()
	stream.Error = nil
	stream.Ended = false
	ctx.StreamsMutex.Unlock()
	s.Open(ctx, 1)
	if stream.Error == nil && !stream.Ended {
		t.Fatalf("stream neither ended nor errored")
	}
	if stream.Error != nil {
		return stream.Error.(error)
	}
	return nil
}

// Tags created on the remote after cloning (annotated or lightweight) must be
// fetched and checked out at the commit they point to.
func TestCheckoutTagsCreatedAfterClone(t *testing.T) {
	remoteDir := t.TempDir()
	if _, err := git.PlainInit(remoteDir, true); err != nil {
		t.Fatal(err)
	}

	authorDir := t.TempDir()
	authorRepo, err := git.PlainInit(authorDir, false)
	if err != nil {
		t.Fatal(err)
	}
	first := commitFile(t, authorRepo, authorDir, "v1")
	if _, err := authorRepo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{remoteDir}}); err != nil {
		t.Fatal(err)
	}
	if err := authorRepo.Push(&git.PushOptions{RemoteName: "origin"}); err != nil {
		t.Fatal(err)
	}

	localDir := t.TempDir()
	if _, err := CustomCloneContext(context.Background(), nil, localDir, &git.CloneOptions{URL: remoteDir}); err != nil {
		t.Fatal(err)
	}

	second := commitFile(t, authorRepo, authorDir, "v2")
	if _, err := authorRepo.CreateTag("v1.0.0", first, &git.CreateTagOptions{Tagger: testSignature, Message: "v1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := authorRepo.CreateTag("light", second, nil); err != nil {
		t.Fatal(err)
	}
	if err := authorRepo.Push(&git.PushOptions{
		RemoteName: "origin",
		RefSpecs:   []config.RefSpec{"refs/heads/*:refs/heads/*", "refs/tags/*:refs/tags/*"},
	}); err != nil {
		t.Fatal(err)
	}

	ctx, stream := mockStreamContext(t, localDir)

	for tag, want := range map[string]plumbing.Hash{"v1.0.0": first, "light": second} {
		s, err := checkout(ctx, localDir, tag, false, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := runStream(t, ctx, stream, s); err != nil {
			t.Fatalf("checkout %s: %v", tag, err)
		}
		head, err := HeadFn(nil, localDir)
		if err != nil {
			t.Fatal(err)
		}
		if head.Hash != want.String() {
			t.Errorf("checkout %s: HEAD is %s, want commit %s", tag, head.Hash, want)
		}
		content, _ := os.ReadFile(filepath.Join(localDir, "file.txt"))
		if wantContent := map[string]string{"v1.0.0": "v1", "light": "v2"}[tag]; string(content) != wantContent {
			t.Errorf("checkout %s: file.txt is %q, want %q", tag, content, wantContent)
		}
	}

	s, err := checkout(ctx, localDir, "does-not-exist", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if runStream(t, ctx, stream, s) == nil {
		t.Errorf("checkout of an unknown ref should fail")
	}
}

// fetch brings branches and tags pushed after the clone without moving HEAD.
func TestFetchAll(t *testing.T) {
	remoteDir := t.TempDir()
	if _, err := git.PlainInit(remoteDir, true); err != nil {
		t.Fatal(err)
	}
	authorDir := t.TempDir()
	authorRepo, err := git.PlainInit(authorDir, false)
	if err != nil {
		t.Fatal(err)
	}
	first := commitFile(t, authorRepo, authorDir, "v1")
	if _, err := authorRepo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{remoteDir}}); err != nil {
		t.Fatal(err)
	}
	if err := authorRepo.Push(&git.PushOptions{RemoteName: "origin"}); err != nil {
		t.Fatal(err)
	}
	localDir := t.TempDir()
	if _, err := CustomCloneContext(context.Background(), nil, localDir, &git.CloneOptions{URL: remoteDir}); err != nil {
		t.Fatal(err)
	}

	second := commitFile(t, authorRepo, authorDir, "v2")
	if _, err := authorRepo.CreateTag("v2.0.0", second, &git.CreateTagOptions{Tagger: testSignature, Message: "v2"}); err != nil {
		t.Fatal(err)
	}
	if err := authorRepo.Push(&git.PushOptions{
		RemoteName: "origin",
		RefSpecs:   []config.RefSpec{"refs/heads/*:refs/heads/*", "refs/tags/*:refs/tags/*"},
	}); err != nil {
		t.Fatal(err)
	}

	ctx, stream := mockStreamContext(t, localDir)
	if err := runStream(t, ctx, stream, fetch(ctx, localDir, "")); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	// a second fetch is already up to date and must not fail
	if err := runStream(t, ctx, stream, fetch(ctx, localDir, "")); err != nil {
		t.Fatalf("second fetch: %v", err)
	}

	repo, err := git.PlainOpen(localDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Tag("v2.0.0"); err != nil {
		t.Errorf("tag v2.0.0 was not fetched: %v", err)
	}
	head, _ := repo.Head()
	if head.Hash() != first {
		t.Errorf("fetch moved HEAD to %s", head.Hash())
	}
	branch := head.Name().Short()
	remoteRef, err := repo.Reference(plumbing.NewRemoteReferenceName("origin", branch), true)
	if err != nil || remoteRef.Hash() != second {
		t.Errorf("origin/%s not updated: %v", branch, err)
	}
}

// Creating a branch starts it at HEAD, so local changes (staged, unstaged and
// untracked) carry over to it untouched, like `git checkout -b`.
func TestCheckoutCreateKeepsLocalChanges(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	first := commitFile(t, repo, dir, "v1")
	initial, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged"), 0644); err != nil {
		t.Fatal(err)
	}
	w, _ := repo.Worktree()
	if _, err := w.Add("staged.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("unstaged"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("untracked"), 0644); err != nil {
		t.Fatal(err)
	}

	ctx, stream := mockStreamContext(t, dir)
	s, err := checkout(ctx, dir, "feature", true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); err != nil {
		t.Fatalf("checkout -b with local changes: %v", err)
	}

	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	if head.Name() != plumbing.NewBranchReferenceName("feature") || head.Hash() != first {
		t.Errorf("HEAD is %s at %s, want refs/heads/feature at %s", head.Name(), head.Hash(), first)
	}
	for file, want := range map[string]string{"file.txt": "unstaged", "staged.txt": "staged", "untracked.txt": "untracked"} {
		if content, _ := os.ReadFile(filepath.Join(dir, file)); string(content) != want {
			t.Errorf("%s is %q, want %q", file, content, want)
		}
	}
	status, err := w.Status()
	if err != nil {
		t.Fatal(err)
	}
	if s := status.File("staged.txt").Staging; s != git.Added {
		t.Errorf("staged.txt staging status is %q, want Added", s)
	}
	if s := status.File("file.txt").Worktree; s != git.Modified {
		t.Errorf("file.txt worktree status is %q, want Modified", s)
	}

	// switching to an existing branch with local changes is refused
	s, err = checkout(ctx, dir, initial.Name().Short(), false, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := runStream(t, ctx, stream, s); !errors.Is(err, git.ErrUnstagedChanges) {
		t.Errorf("checkout of an existing branch with local changes: got %v, want %v", err, git.ErrUnstagedChanges)
	}
	if head, _ := repo.Head(); head.Name() != plumbing.NewBranchReferenceName("feature") {
		t.Errorf("refused checkout moved HEAD to %s", head.Name())
	}
}
