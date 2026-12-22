package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fullstackedorg/fullstacked/types"
)

// What a project reads and writes through config stays in its folder, wherever
// its .git leads.
type configTest struct {
	t       *testing.T
	root    string // the project
	outside string
}

func newConfigTest(t *testing.T) configTest {
	workspace := t.TempDir()
	c := configTest{t: t, root: filepath.Join(workspace, "app"), outside: filepath.Join(workspace, "outside")}
	c.write(filepath.Join(c.outside, "config.json"), `{"key":"SECRET"}`)
	c.write(filepath.Join(c.root, "index.ts"), "")
	return c
}

func (c configTest) write(file string, content string) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		c.t.Fatal(err)
	}
}

func (c configTest) read(file string) string {
	c.t.Helper()
	content, err := os.ReadFile(file)
	if err != nil {
		c.t.Fatal(err)
	}
	return string(content)
}

// link makes a link to a folder: a junction on Windows, which needs no right
func (c configTest) link(target string, name string) {
	c.t.Helper()
	var err error
	if runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", name, target).Run()
	} else {
		err = os.Symlink(target, name)
	}
	if err != nil {
		c.t.Fatal(err)
	}
}

func (c configTest) call(host bool, fn ConfigFn, args ...string) (any, error) {
	ctx := &types.Context{Host: host, Directories: types.ContextDirectories{Root: c.root}}
	data := []types.DeserializedData{}
	for _, arg := range args {
		data = append(data, types.DeserializedData{Type: types.STRING, Data: arg})
	}
	response := types.CoreCallResponse{}
	err := Switch(ctx, types.CoreCallHeader{Fn: fn}, data, &response)
	return response.Data, err
}

func (c configTest) expect(host bool, key string, value any) {
	c.t.Helper()
	if got, err := c.call(host, Get, key); err != nil || got != value {
		c.t.Errorf("%s is %v, %v, not %v", key, got, err, value)
	}
}

func (c configTest) set(host bool, key string, value string) {
	c.t.Helper()
	if _, err := c.call(host, Set, key, value); err != nil {
		c.t.Errorf("set %s: %v", key, err)
	}
}

func (c configTest) outsideUnchanged() {
	c.t.Helper()
	if got := c.read(filepath.Join(c.outside, "config.json")); got != `{"key":"SECRET"}` {
		c.t.Errorf("written outside: %s", got)
	}
}

func TestConfigOutside(t *testing.T) {
	for name, prepare := range map[string]func(c configTest){
		"relative gitdir": func(c configTest) { c.write(filepath.Join(c.root, ".git"), "gitdir: ../outside\n") },
		"absolute gitdir": func(c configTest) { c.write(filepath.Join(c.root, ".git"), "gitdir: "+c.outside) },
		"gitdir through a link": func(c configTest) {
			c.link(c.outside, filepath.Join(c.root, "there"))
			c.write(filepath.Join(c.root, ".git"), "gitdir: there\n")
		},
		"linked .git": func(c configTest) { c.link(c.outside, filepath.Join(c.root, ".git")) },
	} {
		t.Run(name, func(t *testing.T) {
			c := newConfigTest(t)
			prepare(c)
			c.expect(false, "key", nil)
			c.set(false, "key", "OWN")
			c.expect(false, "key", "OWN")
			if _, err := c.call(false, Delete, "key"); err != nil {
				t.Error(err)
			}
			c.expect(false, "key", nil)
			c.outsideUnchanged()
		})
	}
}

// links to the files themselves
func TestConfigLinks(t *testing.T) {
	c := newConfigTest(t)
	file := filepath.Join(c.root, ".git", "config.json")
	c.write(file, "")
	os.Remove(file)
	if err := os.Symlink(filepath.Join(c.outside, "config.json"), file); err != nil {
		t.Skip(err) // a right on Windows
	}
	for _, fn := range []ConfigFn{Get, Set, List, Delete} {
		if result, err := c.call(false, fn, "key", "WRITTEN"); err == nil || !strings.Contains(err.Error(), "outside of the project") {
			t.Errorf("function %d through a link isn't refused: %v, %v", fn, result, err)
		}
	}
	c.outsideUnchanged()
	c.expect(true, "key", "SECRET") // the CLI's own context
}

func TestConfigLinkedFolder(t *testing.T) {
	c := newConfigTest(t)
	c.write(filepath.Join(c.root, ".git"), "gitdir: ../outside\n")
	c.link(c.outside, filepath.Join(c.root, ".fullstacked"))
	if result, err := c.call(false, Get, "key"); err == nil {
		t.Errorf("read through a link: %v", result)
	}
	if _, err := c.call(false, Set, "key", "WRITTEN"); err == nil {
		t.Error("written through a link")
	}
	c.outsideUnchanged()
	if _, err := os.Stat(filepath.Join(c.outside, ".gitignore")); err == nil {
		t.Error("a .gitignore outside")
	}
}

// A worktree or a submodule that git made: its settings were in its git
// folder, and are carried over. No project can make such a folder outside, it
// names the project's own.
func TestConfigCarriesOver(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "protocol.file.allow=always", "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}

	for _, kind := range []string{"worktree", "submodule"} {
		t.Run(kind, func(t *testing.T) {
			c := newConfigTest(t)
			os.RemoveAll(c.root)
			workspace := filepath.Dir(c.root)
			main := filepath.Join(workspace, "main")
			git(workspace, "init", main)
			git(main, "commit", "--allow-empty", "-m", "first")
			if kind == "worktree" {
				git(main, "worktree", "add", c.root)
			} else {
				git(workspace, "init", "top")
				git(filepath.Join(workspace, "top"), "submodule", "add", main, "app")
				c.root = filepath.Join(workspace, "top", "app")
			}
			gitDir := git(c.root, "rev-parse", "--absolute-git-dir")
			settings := filepath.Join(gitDir, "config.json")
			c.write(settings, `{"theme":"dark","old":"yes"}`)

			c.expect(false, "theme", "dark")
			c.set(false, "new", "yes")
			c.expect(false, "theme", "dark")
			c.expect(false, "old", "yes")
			if _, err := c.call(false, Delete, "old"); err != nil {
				t.Error(err)
			}
			c.expect(false, "old", nil)
			if got := c.read(settings); got != `{"theme":"dark","old":"yes"}` {
				t.Errorf("written outside: %s", got)
			}
			// git doesn't see them, the CLI and the project see the same
			if status := git(c.root, "status", "--porcelain"); status != "" {
				t.Errorf("git status: %s", status)
			}
			c.expect(true, "new", "yes")
			c.set(true, "cli", "yes")
			c.expect(false, "cli", "yes")

			// another project that names the same folder isn't its own
			other := c
			other.root = filepath.Join(workspace, "other")
			c.write(filepath.Join(other.root, ".git"), "gitdir: "+gitDir+"\n")
			other.expect(false, "theme", nil)
		})
	}
}

// a git folder elsewhere in the project, like a submodule of its own
func TestConfigGitdirInside(t *testing.T) {
	c := newConfigTest(t)
	parent := c.root
	c.root = filepath.Join(parent, "sub")
	c.write(filepath.Join(c.root, ".git"), "gitdir: own-git\n")
	c.set(false, "key", "OWN")
	c.expect(false, "key", "OWN")
	if got := c.read(filepath.Join(c.root, "own-git", "config.json")); !strings.Contains(got, "OWN") {
		t.Errorf("config.json: %s", got)
	}
}
