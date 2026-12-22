package git

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fullstackedorg/fullstacked/types"
)

// What a project gets from repositories outside of its folder: nothing, however
// its .git, its remotes and its links name them.
type outsideTest struct {
	t       *testing.T
	root    string // the project
	outside string // what it must not reach
	ctx     *types.Context
	stream  *types.StoredStream
}

// newOutsideTest makes a workspace: outside/ has repo.git (a commit "SECRET"
// with secret.txt), work (a clone of it) and empty; app/ is the project, with
// its own app/repo.git and app/work, a clone of it.
func newOutsideTest(t *testing.T) *outsideTest {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	workspace := t.TempDir()
	o := &outsideTest{t: t, root: filepath.Join(workspace, "app"), outside: filepath.Join(workspace, "outside")}
	for dir, content := range map[string]string{o.root: "OWN", o.outside: "SECRET"} {
		o.mkdir(filepath.Join(dir, "empty"))
		bare, work := filepath.Join(dir, "repo.git"), filepath.Join(dir, "work")
		gitCLI(t, dir, "init", "--bare", "-b", "main", bare)
		gitCLI(t, dir, "clone", bare, work)
		o.write(filepath.Join(work, strings.ToLower(content)+".txt"), content)
		gitCLI(t, work, "add", "-A")
		gitCLI(t, work, "commit", "-m", content)
		gitCLI(t, work, "push", "origin", "HEAD:main")
	}
	o.ctx, o.stream = mockStreamContext(t, o.root)
	o.ctx.Host = false // a project, not the CLI
	return o
}

func (o *outsideTest) mkdir(dir string) {
	o.t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		o.t.Fatal(err)
	}
}

func (o *outsideTest) write(file string, content string) {
	o.t.Helper()
	o.mkdir(filepath.Dir(file))
	if err := os.WriteFile(file, []byte(content), 0644); err != nil {
		o.t.Fatal(err)
	}
}

// link makes a link to a folder: a junction on Windows, which needs no right
func (o *outsideTest) link(target string, name string) {
	o.t.Helper()
	o.mkdir(filepath.Dir(name))
	var err error
	if runtime.GOOS == "windows" {
		err = exec.Command("cmd", "/c", "mklink", "/J", name, target).Run()
	} else {
		err = os.Symlink(target, name)
	}
	if err != nil {
		o.t.Fatal(err)
	}
}

// call is what a page calls: its result, or its error
func (o *outsideTest) call(fn GitFn, args ...any) (any, error) {
	o.t.Helper()
	data := []types.DeserializedData{}
	for _, arg := range args {
		switch arg := arg.(type) {
		case string:
			data = append(data, types.DeserializedData{Type: types.STRING, Data: arg})
		case bool:
			data = append(data, types.DeserializedData{Type: types.BOOLEAN, Data: arg})
		case float64:
			data = append(data, types.DeserializedData{Type: types.NUMBER, Data: arg})
		case []byte:
			data = append(data, types.DeserializedData{Type: types.OBJECT, Data: types.DeserializedRawObject{Data: arg}})
		default:
			o.t.Fatalf("argument %T", arg)
		}
	}
	response := types.CoreCallResponse{}
	if err := Switch(o.ctx, types.CoreCallHeader{Fn: fn}, data, &response); err != nil {
		return nil, err
	}
	if response.Stream == nil {
		return response.Data, nil
	}
	o.ctx.StreamsMutex.Lock()
	o.stream.Buffer = []byte{}
	o.ctx.StreamsMutex.Unlock()
	err := runStream(o.t, o.ctx, o.stream, response.Stream)
	return string(o.stream.Buffer), err
}

func (o *outsideTest) refused(name string, fn GitFn, args ...any) {
	o.t.Helper()
	if result, err := o.call(fn, args...); err == nil || !strings.Contains(err.Error(), "outside of the project") {
		o.t.Errorf("%s isn't refused: %v, %v", name, result, err)
	}
}

func (o *outsideTest) works(name string, fn GitFn, args ...any) any {
	o.t.Helper()
	result, err := o.call(fn, args...)
	if err != nil {
		o.t.Errorf("%s: %v", name, err)
	}
	return result
}

// snapshot is every file and folder outside, with a hash of its content
func (o *outsideTest) snapshot() map[string]string {
	o.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(o.outside, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		files[file] = ""
		if entry.IsDir() {
			return nil
		}
		content, err := os.ReadFile(file)
		files[file] = fmt.Sprintf("%x", sha256.Sum256(content))
		return err
	})
	if err != nil {
		o.t.Fatal(err)
	}
	return files
}

// unchanged checks, once the test ran, that nothing outside changed
func (o *outsideTest) unchanged() {
	before := o.snapshot()
	o.t.Cleanup(func() {
		after := o.snapshot()
		for file, hash := range after {
			if was, ok := before[file]; !ok || was != hash {
				o.t.Errorf("written outside: %s", strings.TrimPrefix(file, o.outside))
			}
		}
		for file := range before {
			if _, ok := after[file]; !ok {
				o.t.Errorf("removed outside: %s", strings.TrimPrefix(file, o.outside))
			}
		}
	})
}

var author = []byte(`{"name":"Test","email":"test@example.com"}`)

func fileURL(file string) string {
	file = filepath.ToSlash(file)
	if !strings.HasPrefix(file, "/") {
		file = "/" + file // C:/
	}
	return "file://" + file
}

func TestOutsideClone(t *testing.T) {
	o := newOutsideTest(t)
	o.unchanged()
	remote := filepath.Join(o.outside, "repo.git")

	o.refused("clone a path", Clone, remote, "a")
	if runtime.GOOS != "windows" { // go-git reads no file:///C:/
		o.refused("clone a file url", Clone, fileURL(remote), "b")
	}
	o.refused("clone up from the project", Clone, filepath.Join(o.root, "..", "outside", "repo.git"), "c")
	o.refused("clone a worktree's repository", Clone, filepath.Join(o.outside, "work"), "d")
	o.refused("clone with a tunnel that doesn't exist", Clone, remote, "e", "no-tunnel")
	t.Chdir(o.root)
	o.refused("clone a relative path", Clone, "../outside/repo.git", "f")

	o.link(o.outside, filepath.Join(o.root, "there"))
	o.refused("clone through a link", Clone, filepath.Join(o.root, "there", "repo.git"), "g")
	o.write(filepath.Join(o.root, "file", ".git"), "gitdir: "+remote+"\n")
	o.refused("clone a .git file", Clone, filepath.Join(o.root, "file"), "h")
	gitCLI(t, o.root, "init", "--bare", "linked.git")
	os.RemoveAll(filepath.Join(o.root, "linked.git", "objects"))
	o.link(filepath.Join(remote, "objects"), filepath.Join(o.root, "linked.git", "objects"))
	o.write(filepath.Join(o.root, "linked.git", "refs", "heads", "main"), readTestFile(t, filepath.Join(remote, "refs", "heads", "main")))
	if _, err := o.call(Clone, filepath.Join(o.root, "linked.git"), "i"); err == nil {
		t.Error("clone linked objects isn't refused")
	}
	for _, name := range strings.Split("abcdefghi", "") {
		if _, err := os.Stat(filepath.Join(o.root, name)); err == nil {
			t.Errorf("clone %s left its folder", name)
		}
	}

	// into a folder that exists: the clone goes in <folder>/repo
	o.link(filepath.Join(o.outside, "empty"), filepath.Join(o.root, "folder", "repo"))
	o.refused("clone into a link", Clone, filepath.Join(o.root, "repo.git"), "folder")
}

func TestOutsideDotGit(t *testing.T) {
	gitdir := filepath.Join("outside", "work", ".git")
	for name, prepare := range map[string]func(o *outsideTest, project string){
		"absolute gitdir": func(o *outsideTest, project string) {
			o.write(filepath.Join(project, ".git"), "gitdir: "+filepath.Join(o.outside, "work", ".git")+"\n")
		},
		"relative gitdir": func(o *outsideTest, project string) {
			o.write(filepath.Join(project, ".git"), "gitdir: ../../"+filepath.ToSlash(gitdir))
		},
		"gitdir through a link": func(o *outsideTest, project string) {
			o.link(o.outside, filepath.Join(o.root, "there"))
			o.write(filepath.Join(project, ".git"), "gitdir: ../there/work/.git\n")
		},
		"absolute commondir": func(o *outsideTest, project string) {
			o.write(filepath.Join(project, ".git", "HEAD"), "ref: refs/heads/main\n")
			o.write(filepath.Join(project, ".git", "commondir"), filepath.Join(o.outside, "work", ".git"))
		},
		"relative commondir": func(o *outsideTest, project string) {
			o.write(filepath.Join(project, ".git", "HEAD"), "ref: refs/heads/main\n")
			o.write(filepath.Join(project, ".git", "commondir"), "../../../"+filepath.ToSlash(gitdir)+"\n")
		},
		"linked .git": func(o *outsideTest, project string) {
			o.link(filepath.Join(o.outside, "work", ".git"), filepath.Join(project, ".git"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOutsideTest(t)
			o.unchanged()
			project := filepath.Join(o.root, "project")
			o.write(filepath.Join(project, "new.txt"), "new")
			prepare(o, project)

			o.refused("log", Log, "project", 10.0)
			o.refused("head", Head, "project")
			o.refused("status", Status, "project")
			o.refused("add", Add, "project", ".")
			o.refused("commit", Commit, "project", "written", author)
			o.refused("reset", Reset, "project", true)
			o.refused("restore", Restore, "project", "secret.txt")
			o.refused("checkout", Checkout, "project", "stolen", true)
			o.refused("fetch", Fetch, "project")
			o.refused("push", Push, "project")
			o.refused("setConfig", SetConfig, "project", "user.name", "written")
			if has, _ := o.call(HasGit, "project"); has != false {
				t.Errorf("hasGit: %v", has)
			}
			if _, err := os.Stat(filepath.Join(project, "secret.txt")); err == nil {
				t.Error("secret.txt is in the project")
			}
		})
	}
}

// Links deeper in .git: go-git takes some errors for a missing object or
// reference, so only what it did tells.
func TestOutsideLinksInDotGit(t *testing.T) {
	for _, linked := range []string{"objects", "refs", "logs", "lfs"} {
		t.Run(linked, func(t *testing.T) {
			o := newOutsideTest(t)
			o.mkdir(filepath.Join(o.outside, "work", ".git", "lfs"))
			o.unchanged()
			head := readTestFile(t, filepath.Join(o.outside, "work", ".git", "refs", "heads", "main"))
			dotGit := filepath.Join(o.root, "work", ".git")
			if linked == "objects" {
				o.write(filepath.Join(dotGit, "refs", "heads", "main"), head)
			}
			os.RemoveAll(filepath.Join(dotGit, linked))
			o.link(filepath.Join(o.outside, "work", ".git", linked), filepath.Join(dotGit, linked))
			o.write(filepath.Join(o.root, "work", ".gitattributes"), "*.bin filter=lfs\n")
			o.write(filepath.Join(o.root, "work", "new.bin"), "new")

			if commits, err := o.call(Log, "work", 10.0); strings.Contains(fmt.Sprint(commits), "SECRET") {
				t.Errorf("log: %v, %v", commits, err)
			}
			if result, _ := o.call(Head, "work"); linked == "refs" && strings.Contains(fmt.Sprint(result), strings.TrimSpace(head)) {
				t.Errorf("head: %v", result)
			}
			o.call(Reset, "work", true)
			o.call(Add, "work", ".")
			o.call(Commit, "work", "written", author)
			o.call(Checkout, "work", "stolen", true)
			o.call(Fetch, "work")
			o.call(Push, "work")
			if _, err := os.Stat(filepath.Join(o.root, "work", "secret.txt")); err == nil {
				t.Error("secret.txt is in the project")
			}
		})
	}
}

// go-git reads alternates in .git only, wherever they lead
func TestOutsideAlternates(t *testing.T) {
	o := newOutsideTest(t)
	o.unchanged()
	head := strings.TrimSpace(readTestFile(t, filepath.Join(o.outside, "work", ".git", "refs", "heads", "main")))
	objects := filepath.Join(o.outside, "work", ".git", "objects")
	o.link(filepath.Dir(objects), filepath.Join(o.root, "work", ".git", "there"))
	for name, alternate := range map[string]string{
		"absolute": objects,
		"relative": "../../../../outside/work/.git/objects",
		"linked":   "/there/objects",
	} {
		o.write(filepath.Join(o.root, "work", ".git", "objects", "info", "alternates"), alternate+"\n")
		o.write(filepath.Join(o.root, "work", ".git", "refs", "heads", "main"), head+"\n")
		if commits, err := o.call(Log, "work", 10.0); err == nil {
			t.Errorf("%s: %v", name, commits)
		}
	}
}

func TestOutsideRemote(t *testing.T) {
	for name, configure := range map[string]func(o *outsideTest){
		"path": func(o *outsideTest) {
			gitCLI(o.t, filepath.Join(o.root, "work"), "remote", "set-url", "origin", filepath.Join(o.outside, "repo.git"))
		},
		"insteadOf": func(o *outsideTest) {
			gitCLI(o.t, filepath.Join(o.root, "work"), "config", "url."+filepath.Join(o.outside, "repo.git")+".insteadOf", filepath.Join(o.root, "repo.git"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOutsideTest(t)
			o.unchanged()
			configure(o)
			o.refused("fetch", Fetch, "work")
			o.refused("pull", Pull, "work")
			o.refused("pull with a tunnel that doesn't exist", Pull, "work", "no-tunnel")
			o.refused("branch", Branch, "work")
			o.refused("tags", Tags, "work")
			o.refused("checkout", Checkout, "work", "elsewhere")
			o.refused("push", Push, "work")
			o.refused("push with a tunnel that doesn't exist", Push, "work", "no-tunnel")
		})
	}
}

func TestOutsideSubmodule(t *testing.T) {
	o := newOutsideTest(t)
	work := filepath.Join(o.root, "work")
	gitCLI(t, work, "submodule", "add", filepath.Join(o.outside, "repo.git"), "sub")
	gitCLI(t, work, "commit", "-m", "submodule")
	gitCLI(t, work, "push", "origin", "HEAD:main")
	o.unchanged()

	o.works("clone", Clone, filepath.Join(o.root, "repo.git"), "clone")
	o.refused("submodule update", SubmoduleUpdate, "clone", true, true)
	if _, err := os.Stat(filepath.Join(o.root, "clone", "sub", "secret.txt")); err == nil {
		t.Error("the submodule is checked out")
	}

	// the submodule's repository is a link
	modules := filepath.Join(o.root, "clone", ".git", "modules")
	os.RemoveAll(modules)
	o.link(filepath.Join(o.outside, "work", ".git"), filepath.Join(modules, "sub"))
	o.refused("submodule update, linked module", SubmoduleUpdate, "clone", true, true)
}

// a link in the working tree, where git expects a folder
func TestOutsideWorktree(t *testing.T) {
	o := newOutsideTest(t)
	work := filepath.Join(o.root, "work")
	o.write(filepath.Join(work, "work", "secret.txt"), "OWN")
	o.works("add", Add, "work", ".")
	o.works("commit", Commit, "work", "folder", author)
	os.RemoveAll(filepath.Join(work, "work"))
	o.link(filepath.Join(o.outside, "work"), filepath.Join(work, "work"))
	o.unchanged()

	if _, err := o.call(Add, "work", "work/secret.txt"); err == nil {
		o.works("commit", Commit, "work", "stolen", author)
		cmd := exec.Command("git", "show", "HEAD:work/secret.txt")
		cmd.Dir = work
		if content, _ := cmd.Output(); strings.Contains(string(content), "SECRET") {
			t.Error("add read through a link")
		}
	}
	// whether these replace the link or fail, they write nothing outside
	o.call(Restore, "work", "work/secret.txt")
	o.call(Reset, "work", true)
}

func TestInsideStillWorks(t *testing.T) {
	o := newOutsideTest(t)
	work := filepath.Join(o.root, "work")
	remote := filepath.Join(o.root, "repo.git")
	gitCLI(t, work, "submodule", "add", "../repo.git", "sub")
	gitCLI(t, work, "commit", "-m", "submodule")
	gitCLI(t, work, "push", "origin", "HEAD:main")

	hasOwn := func(name string) {
		t.Helper()
		if got := readTestFile(t, filepath.Join(o.root, name, "own.txt")); got != "OWN" {
			t.Errorf("%s/own.txt: %q", name, got)
		}
	}
	o.works("clone", Clone, remote, "clone")
	hasOwn("clone")
	o.works("submodule update", SubmoduleUpdate, "clone", true, true)
	hasOwn("clone/sub")
	// git's own submodules have a .git file, which leads in the parent's .git
	o.works("log of a submodule", Log, "work/sub", 10.0)
	o.works("status of a submodule", Status, "work/sub")
	o.works("fetch of a submodule", Fetch, "work/sub")

	o.write(filepath.Join(o.root, "clone", "new.txt"), "new")
	o.works("add", Add, "clone", "new.txt")
	o.works("commit", Commit, "clone", "new", author)
	o.works("push", Push, "clone")
	o.works("pull", Pull, "work")
	if got := readTestFile(t, filepath.Join(work, "new.txt")); got != "new" {
		t.Errorf("pulled new.txt: %q", got)
	}
	o.works("fetch", Fetch, "work")
	o.works("branch", Branch, "work")

	// a worktree of a repository of the project
	gitCLI(t, work, "worktree", "add", filepath.Join(o.root, "tree"))
	o.works("log of a worktree", Log, "tree", 10.0)
	o.works("status of a worktree", Status, "tree")

	// links that stay inside
	o.link(work, filepath.Join(o.root, "linked"))
	o.works("status through a link", Status, "linked")
	o.write(filepath.Join(o.root, "linked-dir", "own.txt"), "OWN")
	o.link(filepath.Join(work, ".git"), filepath.Join(o.root, "linked-dir", ".git"))
	o.works("log of a linked .git", Log, "linked-dir", 10.0)

	// links that lead outside are files like others for git
	o.link(o.outside, filepath.Join(work, "there"))
	status, _ := o.works("status with a link", Status, "work").(GitStatus)
	if len(status.Untracked) != 1 || status.Untracked[0] != "there" {
		t.Errorf("status with a link: %v", status)
	}

	// the project's folder itself has another name
	alias := filepath.Join(filepath.Dir(o.root), "alias")
	o.link(o.root, alias)
	o.ctx.Directories.Root = alias
	o.works("log of a worktree, real path", Log, "tree", 10.0)
	o.works("clone, real path", Clone, remote, "clone-2")
}

// the CLI itself goes where its user can
func TestOutsideFromTheCLI(t *testing.T) {
	o := newOutsideTest(t)
	o.ctx.Host = true

	o.works("clone", Clone, filepath.Join(o.outside, "repo.git"), "clone")
	if got := readTestFile(t, filepath.Join(o.root, "clone", "secret.txt")); got != "SECRET" {
		t.Errorf("secret.txt: %q", got)
	}
	o.works("fetch", Fetch, "clone")
	gitCLI(t, filepath.Join(o.outside, "work"), "worktree", "add", filepath.Join(o.root, "tree"))
	o.works("log of a worktree", Log, "tree", 10.0)

	// which a project can't: the worktree's repository is outside
	o.ctx.Host = false
	o.refused("log of a worktree", Log, "tree", 10.0)
}
