package git

import (
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"fullstackedorg/fullstacked/internal/gittest"

	"github.com/go-git/go-git/v6/plumbing/transport"
)

// CloneRepo returns the error of the clone, and leaves nothing of it
func TestCloneRepoErrors(t *testing.T) {
	o := newOutsideTest(t)
	gittest.Run(t, o.root, "init", "--bare", "empty.git")
	status := func(code int) string {
		server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
			w.WriteHeader(code)
		}))
		t.Cleanup(server.Close)
		return server.URL + "/owner/repo.git"
	}

	for name, test := range map[string]struct {
		url  string
		want error
	}{
		"not found":    {status(nethttp.StatusNotFound), transport.ErrRepositoryNotFound},
		"unauthorized": {status(nethttp.StatusUnauthorized), transport.ErrAuthenticationRequired},
		"forbidden":    {status(nethttp.StatusForbidden), transport.ErrAuthorizationFailed},
		"empty":        {filepath.Join(o.root, "empty.git"), transport.ErrEmptyRemoteRepository},
	} {
		t.Run(name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "clone")
			if _, err := CloneRepo(o.ctx, test.url, nil, target); !errors.Is(err, test.want) {
				t.Errorf("error: %v, want %v", err, test.want)
			}
			if _, err := os.Stat(target); err == nil {
				t.Error("the clone left its folder")
			}
		})
	}

	clone, err := CloneRepo(o.ctx, filepath.Join(o.root, "repo.git"), nil, filepath.Join(t.TempDir(), "clone"))
	if err != nil {
		t.Fatal(err)
	}
	if err := clone.Close(); err != nil {
		t.Error(err)
	}
}

// A package in node_modules, whose folder became a link that leads outside.
func TestCloneRepoStaysInTheProject(t *testing.T) {
	o := newOutsideTest(t)
	o.link(filepath.Join(o.outside, "empty"), filepath.Join(o.root, "node_modules", "swapped"))
	url := filepath.Join(o.root, "repo.git")
	for name, inside := range map[string]bool{"package": true, "swapped": false, "swapped/new": false} {
		clone, err := CloneRepo(o.ctx, url, o.ctx, filepath.Join(o.root, "node_modules", name))
		if err == nil {
			_, err = clone.Checkout("")
			clone.Close()
		}
		if (err == nil) != inside {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := readTestFile(t, filepath.Join(o.root, "node_modules", "package", "own.txt")); got != "OWN" {
		t.Errorf("own.txt: %q", got)
	}
	if entries, err := os.ReadDir(filepath.Join(o.outside, "empty")); err != nil || len(entries) != 0 {
		t.Errorf("the folder outside changed: %v %v", entries, err)
	}
}
