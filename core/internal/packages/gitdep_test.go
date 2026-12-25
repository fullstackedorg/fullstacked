package packages

import (
	"context"
	"crypto/tls"
	"encoding/json"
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
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/transport"
)

// works is owner/works on the GitHub that serveGithub serves: its commits, by
// the content of their index.js.
//
//	main:    one (tag v1.0.0) - two (annotated tag v1.1.0) - three (tag v2.0.0) - works
//	feature: one - feature
//	(none):  one - lost
var works map[string]string

// serveGithub answers in place of github.com, with owner/works, a package,
// owner/a, which depends on its feature branch, and owner/empty, a repository without a commit.
func serveGithub(t *testing.T) *types.Context {
	t.Helper()
	repositories := t.TempDir()
	author := &object.Signature{Name: "Test", Email: "test@example.com"}

	// a package that depends on a branch of works
	dependent, err := git.PlainInit(filepath.Join(repositories, "owner", "a"), false)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repositories, "owner", "a"), "package.json",
		`{"name":"a","version":"1.0.0","dependencies":{"works":"github:owner/works#feature/a"}}`)
	write(t, filepath.Join(repositories, "owner", "a"), ".gitignore", "node_modules\n")
	dependentTree, err := dependent.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := dependentTree.AddGlob("."); err != nil {
		t.Fatal(err)
	}
	if _, err := dependentTree.Commit("a", &git.CommitOptions{Author: author}); err != nil {
		t.Fatal(err)
	}

	directory := filepath.Join(repositories, "owner", "works")
	repository, err := git.PlainInit(directory, false, git.WithDefaultBranch("refs/heads/main"))
	if err != nil {
		t.Fatal(err)
	}
	worktree, err := repository.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	works = map[string]string{}
	commit := func(name string) plumbing.Hash {
		t.Helper()
		write(t, directory, "package.json", `{"name":"works","version":"1.0.0"}`)
		write(t, directory, "index.js", name)
		if err := worktree.AddGlob("."); err != nil {
			t.Fatal(err)
		}
		hash, err := worktree.Commit(name, &git.CommitOptions{Author: author})
		if err != nil {
			t.Fatal(err)
		}
		works[name] = hash.String()
		return hash
	}
	tag := func(name string, hash plumbing.Hash, options *git.CreateTagOptions) {
		t.Helper()
		if _, err := repository.CreateTag(name, hash, options); err != nil {
			t.Fatal(err)
		}
	}
	branch := func(name string, from plumbing.Hash) {
		t.Helper()
		options := &git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName(name), Hash: from, Create: true}
		if err := worktree.Checkout(options); err != nil {
			t.Fatal(err)
		}
	}

	one := commit("one")
	tag("v1.0.0", one, nil)
	tag("v1.0", one, nil) // not a version
	tag("v1.1.0", commit("two"), &git.CreateTagOptions{Tagger: author, Message: "1.1.0"})
	tag("v2.0.0", commit("three"), nil)
	commit("works")
	branch("feature/a", one)
	commit("feature")
	branch("lost", one)
	commit("lost")
	if err := worktree.Checkout(&git.CheckoutOptions{Branch: "refs/heads/main"}); err != nil {
		t.Fatal(err)
	}
	if err := repository.Storer.RemoveReference("refs/heads/lost"); err != nil {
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

func readLock(t *testing.T, dir string) PackageLock {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	lock := PackageLock{}
	if err := json.Unmarshal(content, &lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

// the ref is what installs, stays in package.json, and its commit is in the
// lockfile, which an install then follows
func TestInstall_GitDependencyRef(t *testing.T) {
	ctx := serveGithub(t)
	for fragment, want := range map[string]string{
		"":                       "works",
		"#v1.0.0":                "one",
		"#v1.1.0":                "two", // annotated
		"#main":                  "works",
		"#feature/a":             "feature",
		"#feature%2Fa":           "feature",
		"#" + works["two"]:       "two",
		"#" + works["two"][:10]:  "two",
		"#semver:^1.0.0":         "two",
		"#semver:1.0.0 || 0.9.0": "one",
		"#semver:%5E1.0.0":       "two",
		"#semver:*":              "three",
	} {
		t.Run(fragment, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "package.json", `{"name":"app"}`)
			check := func(step string) {
				t.Helper()
				if got := readIndex(t, dir, "node_modules/works"); got != want {
					t.Errorf("%s: %q, want %q", step, got, want)
				}
				resolved := "git+ssh://git@github.com/owner/works.git#" + works[want]
				if got := readLock(t, dir).Packages["node_modules/works"].Resolved; got != resolved {
					t.Errorf("%s: resolved %q, want %q", step, got, resolved)
				}
			}

			if got := installGit(ctx, dir, "https://github.com/owner/works.git"+fragment); got != "" {
				t.Fatal(got)
			}
			check("by name")
			pkg := PackageJSON{}
			content, _ := os.ReadFile(filepath.Join(dir, "package.json"))
			json.Unmarshal(content, &pkg)
			if got := pkg.Dependencies["works"]; got != "github:owner/works"+fragment {
				t.Errorf("package.json: %q", got)
			}

			os.RemoveAll(filepath.Join(dir, "node_modules"))
			if got := installGit(ctx, dir); got != "" {
				t.Fatal(got)
			}
			check("from the lockfile")

			os.RemoveAll(filepath.Join(dir, "node_modules"))
			os.Remove(filepath.Join(dir, "package-lock.json"))
			if got := installGit(ctx, dir); got != "" {
				t.Fatal(got)
			}
			check("from package.json")
		})
	}
}

func TestInstall_GitDependencyRefErrors(t *testing.T) {
	ctx := serveGithub(t)
	for fragment, want := range map[string]string{
		"nothing":               `no tag, branch or commit "nothing"`,
		strings.Repeat("1", 40): "no tag, branch or commit",
		"semver:^3.0.0":         "no matching version found for owner/works@^3.0.0",
		"path:packages/a":       "unsupported reference",
		"v1.0.0::path:a":        "unsupported reference",
		"%zz":                   "invalid reference",
	} {
		dir := t.TempDir()
		write(t, dir, "package.json", `{"name":"app"}`)
		if got := installGit(ctx, dir, "github:owner/works#"+fragment); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", fragment, got, want)
		}
	}
}

// what lockfiles may have: no commit, from before it was recorded, or one that
// no branch has anymore
func TestInstall_GitDependencyResolved(t *testing.T) {
	ctx := serveGithub(t)
	dir := t.TempDir()
	for _, test := range []struct{ resolved, want string }{
		{"https://github.com/owner/works", "works"},
		{"git+ssh://git@github.com/owner/works.git#" + works["one"], "one"}, // the same version
		{"git+ssh://git@github.com/owner/works.git#" + works["lost"], "lost"},
	} {
		writeLock(t, dir, map[string]LockDependency{
			"node_modules/works": {Version: "1.0.0", Resolved: test.resolved},
		})
		if got := installGit(ctx, dir); got != "" {
			t.Errorf("%s: %s", test.resolved, got)
		}
		if got := readIndex(t, dir, "node_modules/works"); got != test.want {
			t.Errorf("%s: %q, want %q", test.resolved, got, test.want)
		}
	}
}

// two commits have the same version: each dependent gets its own
func TestInstall_GitDependencySameVersion(t *testing.T) {
	ctx := serveGithub(t)
	dir := t.TempDir()
	write(t, dir, "package.json", `{"name":"app","dependencies":{
		"a":"github:owner/a",
		"works":"github:owner/works#v1.0.0"
	}}`)
	if got := installGit(ctx, dir); got != "" {
		t.Fatal(got)
	}
	if got := files(t, filepath.Join(dir, "node_modules")); !equal(got, []string{
		".package-lock.json",
		"a/node_modules/works/index.js", "a/node_modules/works/package.json", "a/package.json",
		"works/index.js", "works/package.json",
	}) {
		t.Errorf("node_modules: %v", got)
	}
	if got := readIndex(t, dir, "node_modules/works"); got != "one" {
		t.Errorf("works: %q", got)
	}
	if got := readIndex(t, dir, "node_modules/a/node_modules/works"); got != "feature" {
		t.Errorf("works of a: %q", got)
	}
}
