package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetConfig(t *testing.T) {
	o := newOutsideTest(t)
	work := filepath.Join(o.root, "work")
	gitConfig := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"config", "--local"}, args...)...)
		cmd.Dir = work
		out, err := cmd.Output()
		if err != nil {
			t.Errorf("git config %v: %v", args, err)
		}
		return strings.TrimSuffix(string(out), "\n")
	}

	// what go-git has no field for, or reads in another way
	gitCLI(t, work, "config", "remote.origin.pushurl", "https://example.com/push.git")
	gitCLI(t, work, "config", "--add", "remote.origin.fetch", "+refs/notes/*:refs/notes/*")

	for _, set := range [][2]string{
		{"remote.origin.url", "https://example.com/a.git"},
		{"remote.origin.url", "https://example.com/b.git"}, // again
		{"remote.origin.lfsurl", "https://example.com/lfs"},
		{"remote.my.fork.url", "https://example.com/fork.git"},
		{"branch.main.remote", "my.fork"},
		{"branch.main.merge", "refs/heads/other"},
		{"branch.new.description", "two\nlines"},
		{"user.name", "First"},
		{"user.name", "Second"},
		{"user.email", "me@example.com"},
		{"user.name", ""},
		{"core.autocrlf", "input"},
		{"core.filemode", "false"},
		{"core.bare", "no"},
		{"commit.gpgSign", "true"},
		{"commit.gpgSign", "false"},
		{"protocol.version", "1"},
		{"submodule.sub.url", "https://example.com/sub.git"},
		{"url.https://example.com/.insteadOf", "ex:"},
		{"http.proxy", "http://localhost:1"},
		{"custom.key", `a "quoted" # value`},
	} {
		o.works("setConfig "+set[0], SetConfig, "work", set[0], set[1])
		if got := gitConfig("--get-all", set[0]); got != set[1] {
			t.Errorf("%s: %q, want %q", set[0], got, set[1])
		}
	}

	// the others stay as they were
	if got := gitConfig("--get-all", "remote.origin.pushurl"); got != "https://example.com/push.git" {
		t.Errorf("remote.origin.pushurl: %q", got)
	}
	if got := gitConfig("--get-all", "remote.origin.fetch"); got != "+refs/heads/*:refs/remotes/origin/*\n+refs/notes/*:refs/notes/*" {
		t.Errorf("remote.origin.fetch: %q", got)
	}
	o.works("status", Status, "work")
}

// the remote that is set is the one that is used
func TestSetConfigRemote(t *testing.T) {
	o := newOutsideTest(t)
	o.works("init", Init, "new", "https://example.com/not-this-one.git")
	o.works("setConfig", SetConfig, "new", "remote.origin.url", filepath.Join(o.root, "repo.git"))
	o.works("fetch", Fetch, "new")
	o.works("checkout", Checkout, "new", "main")
	if got := readTestFile(t, filepath.Join(o.root, "new", "own.txt")); got != "OWN" {
		t.Errorf("own.txt: %q", got)
	}
}

// a worktree has the config of its repository
func TestSetConfigWorktree(t *testing.T) {
	o := newOutsideTest(t)
	gitCLI(t, filepath.Join(o.root, "work"), "worktree", "add", filepath.Join(o.root, "tree"))
	o.works("setConfig", SetConfig, "tree", "user.name", "Tree")
	if config := readTestFile(t, filepath.Join(o.root, "work", ".git", "config")); !strings.Contains(config, "name = Tree") {
		t.Errorf("config: %s", config)
	}
}

// what go-git can't read would end every later operation
func TestSetConfigInvalid(t *testing.T) {
	o := newOutsideTest(t)
	file := filepath.Join(o.root, "work", ".git", "config")
	before := readTestFile(t, file)
	for key, value := range map[string]string{
		"name":                "no section",
		"remote.origin.fetch": "not a refspec",
		"branch.main.rebase":  "not a mode",
		"pack.window":         "not a number",
		"protocol.version":    "not a version",
		"user.na\nme":         "not a key",
	} {
		if _, err := o.call(SetConfig, "work", key, value); err == nil {
			t.Errorf("%q isn't refused", key)
		}
	}
	if after := readTestFile(t, file); after != before {
		t.Errorf("config changed: %s", after)
	}

	// none yet
	os.Remove(file)
	o.works("setConfig without a config", SetConfig, "work", "user.name", "First")
	if after := readTestFile(t, file); !strings.Contains(after, "name = First") {
		t.Errorf("config: %q", after)
	}
}
