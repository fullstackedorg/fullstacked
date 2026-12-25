// Package gittest makes the repositories that tests need. git itself writes
// them, so the core reads what users have. A device without the git command, a
// phone, gets the same from go-git: no test is skipped there.
//
// To run a test like a phone does: go test -c, then run it with an empty PATH.
package gittest

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	format "github.com/go-git/go-git/v6/plumbing/format/config"
	"github.com/go-git/go-git/v6/plumbing/format/index"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage"
	"github.com/go-git/go-git/v6/storage/filesystem"
	"github.com/go-git/go-git/v6/x/plumbing/worktree"
)

// Run is `git <args>` in dir, and returns what it prints. Without the git
// command, only what the tests use is there: another command fails the test.
func Run(t testing.TB, dir string, args ...string) string {
	t.Helper()
	var out string
	var err error
	if _, notFound := exec.LookPath("git"); notFound == nil {
		out, err = command(dir, args)
	} else {
		out, err = goGit(dir, args)
	}
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSuffix(out, "\n")
}

func command(dir string, args []string) (string, error) {
	cmd := exec.Command("git", append([]string{
		"-c", "protocol.file.allow=always",
		"-c", "user.name=Test",
		"-c", "user.email=test@example.com",
		"-c", "init.defaultBranch=main",
	}, args...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out) + stderr.String(), err
	}
	return string(out), nil
}

func goGit(dir string, args []string) (string, error) {
	name, args := args[0], args[1:]
	flag := func(flag string) bool {
		i := slices.Index(args, flag)
		if i >= 0 {
			args = slices.Delete(slices.Clone(args), i, i+1)
		}
		return i >= 0
	}

	switch name {
	case "init":
		bare := flag("--bare")
		if flag("-b") {
			args = args[1:] // main, like the default below
		}
		repository := args[0]
		if !filepath.IsAbs(repository) {
			repository = filepath.Join(dir, repository)
		}
		return "", initRepository(repository, bare)
	case "clone":
		return "", cloneEmpty(args[0], args[1])
	}

	r, err := git.PlainOpenWithOptions(dir, &git.PlainOpenOptions{DetectDotGit: true})
	if err != nil {
		return "", err
	}
	defer r.Close()

	switch name {
	case "add": // -A
		return "", addAll(r)
	case "commit":
		allowEmpty := flag("--allow-empty")
		return "", commit(r, args[1], allowEmpty) // -m
	case "tag":
		head, err := r.Head()
		if err != nil {
			return "", err
		}
		_, err = r.CreateTag(args[0], head.Hash(), nil)
		return "", err
	case "push":
		return "", push(r, args[0], args[1])
	case "remote": // set-url
		return "", editConfig(dir, func(c *format.Config) {
			c.Section("remote").Subsection(args[1]).SetOption("url", args[2])
		})
	case "config":
		flag("--local")
		if flag("--get-all") {
			return configValues(dir, args[0])
		}
		add := flag("--add")
		section, subsection, key := splitKey(args[0])
		return "", editConfig(dir, func(c *format.Config) {
			if add {
				c.AddOption(section, subsection, key, args[1])
			} else {
				c.SetOption(section, subsection, key, args[1])
			}
		})
	case "submodule":
		if args[0] == "add" {
			return "", addSubmodule(r, dir, args[1], args[2])
		}
		// update --remote [--recursive]: the submodules of a submodule aren't
		// initialized by submodule add, and git leaves those alone
		return "", updateSubmodule(filepath.Join(dir, args[len(args)-1]))
	case "worktree": // add
		return "", addWorktree(r, args[1])
	case "status": // --porcelain
		w, err := r.Worktree()
		if err != nil {
			return "", err
		}
		status, err := w.Status()
		if err != nil || status.IsClean() {
			return "", err
		}
		return status.String(), nil
	case "show": // HEAD:<file>
		return show(r, strings.TrimPrefix(args[0], "HEAD:"))
	case "rev-parse": // --absolute-git-dir
		return gitDir(dir)
	}
	return "", errors.New("not in gittest")
}

func initRepository(dir string, bare bool) error {
	r, err := git.PlainInit(dir, bare, git.WithDefaultBranch(plumbing.Main))
	if err != nil {
		return err
	}
	return r.Close()
}

// cloneEmpty clones a repository that has no commit yet, what tests start from
func cloneEmpty(url string, dir string) error {
	if err := initRepository(dir, false); err != nil {
		return err
	}
	r, err := git.PlainOpen(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := setOrigin(r, url); err != nil {
		return err
	}
	err = r.Fetch(&git.FetchOptions{ClientOptions: local})
	if !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return fmt.Errorf("not in gittest, a clone which isn't empty: %v", err)
	}
	// git's reflogs, which go-git has not
	return os.MkdirAll(filepath.Join(dir, ".git", "logs", "refs", "heads"), 0755)
}

func setOrigin(r *git.Repository, url string) error {
	cfg, err := r.Config()
	if err != nil {
		return err
	}
	cfg.Remotes["origin"] = &config.RemoteConfig{Name: "origin", URLs: []string{url}}
	cfg.Branches["main"] = &config.Branch{Name: "main", Remote: "origin", Merge: plumbing.Main}
	return r.SetConfig(cfg)
}

func addAll(r *git.Repository) error {
	w, err := r.Worktree()
	if err != nil {
		return err
	}
	submodules, err := w.Submodules()
	if err != nil {
		return err
	}
	// first: go-git takes a submodule on another commit for a file
	for _, submodule := range submodules {
		name := submodule.Config().Path
		if err := stageSubmodule(r, name, filepath.Join(w.Filesystem().Root(), name)); err != nil {
			return err
		}
	}
	return w.AddWithOptions(&git.AddOptions{All: true})
}

// stageSubmodule records the commit that the submodule in dir is on
func stageSubmodule(r *git.Repository, name string, dir string) error {
	submodule, err := git.PlainOpen(dir)
	if err != nil {
		return err
	}
	defer submodule.Close()
	head, err := submodule.Head()
	if err != nil {
		return err
	}
	idx, err := r.Storer.Index()
	if err != nil {
		return err
	}
	entry, err := idx.Entry(name)
	if errors.Is(err, index.ErrEntryNotFound) {
		entry, err = idx.Add(name)
	}
	if err != nil {
		return err
	}
	entry.Mode = filemode.Submodule
	entry.Hash = head.Hash()
	return r.Storer.SetIndex(idx)
}

func commit(r *git.Repository, message string, allowEmpty bool) error {
	w, err := r.Worktree()
	if err != nil {
		return err
	}
	_, err = w.Commit(message, &git.CommitOptions{
		Author:            &object.Signature{Name: "Test", Email: "test@example.com", When: time.Now()},
		AllowEmptyCommits: allowEmpty,
	})
	return err
}

// local opens the remotes, folders all of them, by their whole path. go-git's
// own loader starts at /, and walks through /data which Android lets no one list.
var local = []client.Option{client.WithLoader(folderLoader{})}

type folderLoader struct{}

func (folderLoader) Load(u *url.URL) (storage.Storer, error) {
	dir := filepath.FromSlash(u.Path)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		dir = filepath.Join(dir, ".git")
	}
	return filesystem.NewStorage(osfs.New(dir), cache.NewObjectLRUDefault()), nil
}

// push sends HEAD:<branch>, or a tag
func push(r *git.Repository, remote string, ref string) error {
	spec := "refs/tags/" + ref + ":refs/tags/" + ref
	if branch, ok := strings.CutPrefix(ref, "HEAD:"); ok {
		head, err := r.Head()
		if err != nil {
			return err
		}
		spec = head.Name().String() + ":refs/heads/" + branch
	}
	return r.Push(&git.PushOptions{
		RemoteName:    remote,
		RefSpecs:      []config.RefSpec{config.RefSpec(spec)},
		ClientOptions: local,
	})
}

// addSubmodule is git's layout: the submodule's repository in .git/modules,
// and a .git file which leads there
func addSubmodule(r *git.Repository, dir string, url string, name string) error {
	from := url
	if strings.HasPrefix(url, "../") {
		origin, err := r.Remote("origin")
		if err != nil {
			return err
		}
		from = filepath.Join(origin.Config().URLs[0], url)
	}

	storage := filesystem.NewStorage(osfs.New(filepath.Join(dir, ".git", "modules", name)), cache.NewObjectLRUDefault())
	submodule, err := git.Init(storage,
		git.WithWorkTree(osfs.New(filepath.Join(dir, name))), git.WithDefaultBranch(plumbing.Main))
	if err != nil {
		return err
	}
	defer submodule.Close()
	if err := setOrigin(submodule, from); err != nil {
		return err
	}
	if err := checkoutRemote(submodule, &git.CheckoutOptions{Branch: plumbing.Main, Create: true}); err != nil {
		return err
	}

	file, err := os.OpenFile(filepath.Join(dir, ".gitmodules"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(file, "[submodule %q]\n\tpath = %s\n\turl = %s\n", name, name, filepath.ToSlash(url))
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	err = editConfig(dir, func(c *format.Config) {
		c.Section("submodule").Subsection(name).SetOption("url", from).SetOption("active", "true")
	})
	if err != nil {
		return err
	}

	w, err := r.Worktree()
	if err != nil {
		return err
	}
	if _, err := w.Add(".gitmodules"); err != nil {
		return err
	}
	return stageSubmodule(r, name, filepath.Join(dir, name))
}

func updateSubmodule(dir string) error {
	r, err := git.PlainOpen(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	return checkoutRemote(r, &git.CheckoutOptions{})
}

// checkoutRemote fetches origin, and checks out its main branch
func checkoutRemote(r *git.Repository, options *git.CheckoutOptions) error {
	if err := r.Fetch(&git.FetchOptions{ClientOptions: local}); err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return err
	}
	main, err := r.Reference(plumbing.NewRemoteReferenceName("origin", "main"), true)
	if err != nil {
		return err
	}
	w, err := r.Worktree()
	if err != nil {
		return err
	}
	options.Hash = main.Hash()
	return w.Checkout(options)
}

func addWorktree(r *git.Repository, dir string) error {
	worktrees, err := worktree.New(r.Storer)
	if err != nil {
		return err
	}
	return worktrees.Add(osfs.New(dir), filepath.Base(dir))
}

func show(r *git.Repository, name string) (string, error) {
	head, err := r.Head()
	if err != nil {
		return "", err
	}
	commit, err := r.CommitObject(head.Hash())
	if err != nil {
		return "", err
	}
	file, err := commit.File(name)
	if err != nil {
		return "", err
	}
	return file.Contents()
}

func gitDir(dir string) (string, error) {
	dotGit := filepath.Join(dir, ".git")
	if info, err := os.Stat(dotGit); err != nil {
		return "", err
	} else if !info.IsDir() {
		content, err := os.ReadFile(dotGit)
		if err != nil {
			return "", err
		}
		dotGit = strings.TrimSpace(strings.TrimPrefix(string(content), "gitdir: "))
		if !filepath.IsAbs(dotGit) {
			dotGit = filepath.Join(dir, dotGit)
		}
	}
	return filepath.EvalSymlinks(dotGit)
}

// splitKey is section.key, or section.any.thing.key
func splitKey(name string) (section string, subsection string, key string) {
	first, last := strings.Index(name, "."), strings.LastIndex(name, ".")
	if first < last {
		subsection = name[first+1 : last]
	}
	return name[:first], subsection, name[last+1:]
}

func readConfig(dir string) (*format.Config, error) {
	content, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		return nil, err
	}
	c := format.New()
	return c, format.NewDecoder(bytes.NewReader(content)).Decode(c)
}

func editConfig(dir string, edit func(c *format.Config)) error {
	c, err := readConfig(dir)
	if err != nil {
		return err
	}
	edit(c)
	var content bytes.Buffer
	if err := format.NewEncoder(&content).Encode(c); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".git", "config"), content.Bytes(), 0644)
}

func configValues(dir string, name string) (string, error) {
	c, err := readConfig(dir)
	if err != nil {
		return "", err
	}
	section, subsection, key := splitKey(name)
	values := c.Section(section).OptionAll(key)
	if subsection != "" {
		values = c.Section(section).Subsection(subsection).OptionAll(key)
	}
	if len(values) == 0 {
		return "", errors.New("no such key")
	}
	return strings.Join(values, "\n"), nil
}
