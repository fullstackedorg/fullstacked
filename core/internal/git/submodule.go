package git

import (
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/client"
)

// submoduleUpdate is `git submodule update [--init] [--recursive]` in the
// default checkout mode: every initialized submodule (every one with init)
// ends on the commit the superproject records, HEAD detached.
//   - init registers the submodules of .gitmodules first, like `git submodule init`
//   - a submodule already on its commit is left as it is, local changes included
//   - a submodule fetches only when it lacks the commit
//   - recursive does the same in each submodule, init included
//
// Each submodule authenticates for its own host; the tunnel and the remote's
// extra headers only reach the superproject remote's own host.
func submoduleUpdate(directory string, init bool, recursive bool, tunnel string) *types.ResponseStream {
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			dir, err := OpenGitDirectory(ctx, directory)
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}
			defer dir.Close()
			dir.Tunnel = tunnel

			repository, err := dir.Repository()
			if err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			remoteHost := ""
			if urlStr, err := dir.GetUrl(); err == nil {
				remoteHost = hostOf(urlStr)
			}

			update := submoduleUpdater{
				ctx:        ctx,
				dir:        dir,
				remoteHost: remoteHost,
				init:       init,
				recursive:  recursive,
				progress:   &GitStream{ctx: ctx, streamId: streamId},
			}
			if err := update.repository(repository, ""); err != nil {
				store.StreamError(ctx, streamId, err)
				return
			}

			store.StreamChunk(ctx, streamId, nil, true)
		},
	}
}

type submoduleUpdater struct {
	ctx        *types.Context
	dir        *GitDirectory
	remoteHost string
	init       bool
	recursive  bool
	progress   io.Writer
}

// repository updates the submodules of r; prefix is r's path from the top
func (u submoduleUpdater) repository(r *git.Repository, prefix string) error {
	worktree, err := r.Worktree()
	if err != nil {
		return err
	}

	submodules, err := worktree.Submodules()
	if err != nil {
		return err
	}

	// like `git submodule init`, before any update
	if u.init {
		rawURLs, err := gitmodulesURLs(worktree)
		if err != nil {
			return err
		}
		for _, submodule := range submodules {
			err := submodule.Init()
			if errors.Is(err, git.ErrSubmoduleAlreadyInitialized) {
				continue
			}
			if err != nil {
				return err
			}
			// go-git resolves relative urls itself, wrongly against a
			// Windows path: .git/config gets git's own resolution
			c := submodule.Config()
			resolved := c.URL
			if raw, ok := rawURLs[c.Name]; ok {
				resolved = resolveSubmoduleURL(r, raw)
			}
			if err := setSubmoduleURL(r, c.Name, resolved); err != nil {
				return err
			}
			fmt.Fprintf(u.progress, "Submodule '%s' (%s) registered for path '%s'\n",
				c.Name, resolved, path.Join(prefix, c.Path))
		}
		// listed again: initialized ones take their url from .git/config
		submodules, err = worktree.Submodules()
		if err != nil {
			return err
		}
	}

	cfg, err := r.Config()
	if err != nil {
		return err
	}

	for _, submodule := range submodules {
		c := submodule.Config()
		displayPath := path.Join(prefix, c.Path)

		// without init, uninitialized submodules are skipped
		if _, ok := cfg.Submodules[c.Name]; !ok {
			continue
		}

		if err := u.submodule(r, submodule, displayPath); err != nil {
			return fmt.Errorf("Unable to checkout submodule path '%s': %w", displayPath, err)
		}

		if !u.recursive {
			continue
		}

		subRepository, err := submodule.Repository()
		if err != nil {
			return fmt.Errorf("Failed to recurse into submodule path '%s': %w", displayPath, err)
		}
		err = u.repository(subRepository, displayPath)
		_ = subRepository.Close()
		if err != nil {
			return err
		}
	}

	return nil
}

// submodule checks the submodule of parent out on its recorded commit
func (u submoduleUpdater) submodule(parent *git.Repository, submodule *git.Submodule, displayPath string) error {
	status, err := submodule.Status()
	if err != nil {
		return err
	}
	if status.Expected.IsZero() {
		return errors.New("no commit recorded")
	}
	if status.Current == status.Expected {
		return nil
	}

	r, err := submodule.Repository()
	if err != nil {
		return err
	}
	// a repository just created has go-git's url, which mangles local
	// paths on Windows (C:\ becomes file:C:%5C): the one .git/config
	// holds takes its place
	if _, err := r.Head(); err != nil {
		err = setOrigin(r, resolveSubmoduleURL(parent, submodule.Config().URL))
		if err != nil {
			_ = r.Close()
			return err
		}
	}
	_, err = r.Object(plumbing.AnyObject, status.Expected)
	hasCommit := err == nil
	subURL := ""
	if remote, err := r.Remote(git.DefaultRemoteName); err == nil && len(remote.Config().URLs) > 0 {
		subURL = remote.Config().URLs[0]
	}
	_ = r.Close()

	if hasCommit {
		err = submodule.Update(&git.SubmoduleUpdateOptions{NoFetch: true})
	} else {
		err = u.fetchAndUpdate(submodule, subURL)
	}
	if err != nil {
		return err
	}

	fmt.Fprintf(u.progress, "Submodule path '%s': checked out '%s'\n", displayPath, status.Expected)
	return nil
}

func (u submoduleUpdater) fetchAndUpdate(submodule *git.Submodule, subURL string) error {
	remoteHost := hostOf(subURL) == u.remoteHost

	options := git.SubmoduleUpdateOptions{}
	clientOpts, err := u.dir.getClientOptionsFor(u.ctx, subURL, remoteHost, false)
	if err != nil {
		return err
	}
	options.ClientOptions = clientOpts

	err = submodule.Update(&options)

	if errNeedsFreshAuth(err) {
		var clientOpts []client.Option
		clientOpts, err = u.dir.getClientOptionsFor(u.ctx, subURL, remoteHost, true)
		if err == nil {
			options.ClientOptions = clientOpts
			err = submodule.Update(&options)
		}
	}

	if errNeedsFreshAuth(err) {
		invalidateAuth(u.ctx, subURL)
	}

	return err
}

// gitmodulesURLs reads the submodule urls of .gitmodules as written
func gitmodulesURLs(worktree *git.Worktree) (map[string]string, error) {
	urls := map[string]string{}
	f, err := worktree.Filesystem().Open(".gitmodules")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return urls, nil
		}
		return nil, err
	}
	data, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	modules := config.NewModules()
	if err := modules.Unmarshal(data); err != nil {
		return nil, err
	}
	for name, submodule := range modules.Submodules {
		urls[name] = submodule.URL
	}
	return urls, nil
}

func setSubmoduleURL(r *git.Repository, name string, urlStr string) error {
	cfg, err := r.Config()
	if err != nil {
		return err
	}
	submodule, ok := cfg.Submodules[name]
	if !ok {
		return fmt.Errorf("submodule %s is not initialized", name)
	}
	submodule.URL = urlStr
	return r.SetConfig(cfg)
}

func setOrigin(r *git.Repository, urlStr string) error {
	cfg, err := r.Config()
	if err != nil {
		return err
	}
	remote, ok := cfg.Remotes[git.DefaultRemoteName]
	if !ok {
		return errors.New("submodule has no origin")
	}
	remote.URLs = []string{urlStr}
	return r.SetConfig(cfg)
}

// resolveSubmoduleURL resolves a relative submodule URL (./ or ../) against
// the superproject's origin, as git does
func resolveSubmoduleURL(r *git.Repository, subURL string) string {
	if !strings.HasPrefix(subURL, "./") && !strings.HasPrefix(subURL, "../") {
		return subURL
	}
	remote, err := r.Remote(git.DefaultRemoteName)
	if err != nil || len(remote.Config().URLs) == 0 {
		return subURL
	}
	return joinSubmoduleURL(remote.Config().URLs[0], subURL)
}

// scp-like remotes: [user@]host:path, a host of two letters or more
// (C:\path is a Windows drive)
var scpLike = regexp.MustCompile(`^(?:[^@/\\]+@)?[^/\\:]{2,}:`)

// joinSubmoduleURL joins a relative submodule URL to its superproject's
// remote: URLs and scp-like remotes with /, local paths with the
// system's separators
func joinSubmoduleURL(base string, rel string) string {
	if strings.Contains(base, "://") {
		if u, err := url.Parse(base); err == nil {
			u.Path = path.Join(u.Path, rel)
			return u.String()
		}
	}
	if loc := scpLike.FindStringIndex(base); loc != nil {
		return base[:loc[1]] + path.Join(base[loc[1]:], rel)
	}
	return filepath.Join(filepath.FromSlash(base), filepath.FromSlash(rel))
}

func hostOf(urlStr string) string {
	u, err := url.Parse(urlStr)
	if err != nil {
		return ""
	}
	return u.Host
}
