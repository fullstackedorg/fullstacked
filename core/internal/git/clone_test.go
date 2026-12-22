package git

import (
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v6/plumbing/transport"
)

// CloneRepo returns the error of the clone, and leaves nothing of it
func TestCloneRepoErrors(t *testing.T) {
	o := newOutsideTest(t)
	gitCLI(t, o.root, "init", "--bare", "empty.git")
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
			if err := CloneRepo(o.ctx, test.url, target, nil); !errors.Is(err, test.want) {
				t.Errorf("error: %v, want %v", err, test.want)
			}
			if _, err := os.Stat(target); err == nil {
				t.Error("the clone left its folder")
			}
		})
	}

	target := filepath.Join(t.TempDir(), "clone")
	if err := CloneRepo(o.ctx, filepath.Join(o.root, "repo.git"), target, nil); err != nil {
		t.Error(err)
	}
	if got := readTestFile(t, filepath.Join(target, "own.txt")); got != "OWN" {
		t.Errorf("own.txt: %q", got)
	}
}
