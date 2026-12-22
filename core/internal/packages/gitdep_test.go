package packages

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"

	"github.com/go-git/go-billy/v6/osfs"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/backend"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/transport"
)

// serveGithub answers in place of github.com, with owner/works, a package,
// and owner/empty, a repository without a commit.
func serveGithub(t *testing.T) *types.Context {
	t.Helper()
	repositories := t.TempDir()
	works := filepath.Join(repositories, "owner", "works")
	repository, err := git.PlainInit(works, false)
	if err != nil {
		t.Fatal(err)
	}
	write(t, works, "package.json", `{"name":"works","version":"1.0.0"}`)
	write(t, works, "index.js", "works")
	worktree, err := repository.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := worktree.AddGlob("."); err != nil {
		t.Fatal(err)
	}
	author := &object.Signature{Name: "Test", Email: "test@example.com"}
	if _, err := worktree.Commit("works", &git.CommitOptions{Author: author}); err != nil {
		t.Fatal(err)
	}
	if _, err := git.PlainInit(filepath.Join(repositories, "owner", "empty"), true); err != nil {
		t.Fatal(err)
	}

	github := backend.New(transport.NewFilesystemLoader(osfs.New(repositories), false))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/owner/missing") {
			http.NotFound(w, r) // the backend's answer is a 500
			return
		}
		github.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}

	dir := t.TempDir()
	ctxId := store.NewHostContext(dir, dir, false)
	t.Cleanup(func() { store.EndContext(ctxId) })
	return store.Contexts[ctxId]
}

func installGit(ctx *types.Context, dir string, names ...string) string {
	failure := ""
	install(ctx, dir, names, false, 5, false, func(p Progress) {
		if p.Stage == "Error" {
			failure = p.Error
		}
	})
	return failure
}

var failingRepositories = map[string]string{
	"missing": transport.ErrRepositoryNotFound.Error(),
	"empty":   transport.ErrEmptyRemoteRepository.Error(),
}

// from the lockfile: a dependency that doesn't clone fails the install, which
// puts back what was there and is done again the next time
func TestInstall_GitDependencyFromLockfile(t *testing.T) {
	ctx := serveGithub(t)
	for name, want := range failingRepositories {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			dep := func(repository, version string) map[string]LockDependency {
				return map[string]LockDependency{
					"node_modules/dep": {Version: version, Resolved: "https://github.com/owner/" + repository},
				}
			}
			writeLock(t, dir, dep(name, "1.0.0"))
			for range 2 {
				if got := installGit(ctx, dir); !strings.Contains(got, want) {
					t.Errorf("install: %q, want %q", got, want)
				}
				if _, err := os.Stat(filepath.Join(dir, "node_modules", "dep")); err == nil {
					t.Error("the failed dependency is in node_modules")
				}
			}

			writeLock(t, dir, dep("works", "1.0.0"))
			if got := installGit(ctx, dir); got != "" {
				t.Fatal(got)
			}
			writeLock(t, dir, dep(name, "2.0.0"))
			if got := installGit(ctx, dir); !strings.Contains(got, want) {
				t.Errorf("update: %q, want %q", got, want)
			}
			if got := readIndex(t, dir, "node_modules/dep"); got != "works" {
				t.Errorf("the previous version isn't back: %q", got)
			}
		})
	}
}

// by name: package.json only gets what installs
func TestInstall_GitDependencyByName(t *testing.T) {
	ctx := serveGithub(t)
	dir := t.TempDir()
	write(t, dir, "package.json", `{"name":"app"}`)
	for name, want := range failingRepositories {
		if got := installGit(ctx, dir, "github:owner/"+name); !strings.Contains(got, want) {
			t.Errorf("install %s: %q, want %q", name, got, want)
		}
	}
	if content, _ := os.ReadFile(filepath.Join(dir, "package.json")); string(content) != `{"name":"app"}` {
		t.Errorf("package.json: %s", content)
	}

	if got := installGit(ctx, dir, "github:owner/works"); got != "" {
		t.Fatal(got)
	}
	if got := readIndex(t, dir, "node_modules/works"); got != "works" {
		t.Errorf("index.js: %q", got)
	}
}
