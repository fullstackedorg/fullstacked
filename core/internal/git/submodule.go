package git

import (
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/types"
	"io"
	"net/url"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/client"
)

// updateSubmodules checks out every submodule at the commit the repository
// records, then theirs, like `git submodule update --init --recursive`.
// A submodule already holding that commit needs no network. remoteURL is the
// URL of the top repository: its tunnel and extra headers only reach its own
// host, and every submodule authenticates for its own host.
func updateSubmodules(
	ctx *types.Context,
	dir *GitDirectory,
	r *git.Repository,
	remoteURL string,
	progress io.Writer,
) error {
	return updateSubmodulesDepth(ctx, dir, r, hostOf(remoteURL), progress, int(git.DefaultSubmoduleRecursionDepth))
}

// updateSubmodulesOf runs updateSubmodules on the repository in directory
func updateSubmodulesOf(
	ctx *types.Context,
	dir *GitDirectory,
	directory string,
	remoteURL string,
	progress io.Writer,
) error {
	r, err := openRepository(directory)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()

	return updateSubmodules(ctx, dir, r, remoteURL, progress)
}

func updateSubmodulesDepth(
	ctx *types.Context,
	dir *GitDirectory,
	r *git.Repository,
	remoteHost string,
	progress io.Writer,
	depth int,
) error {
	if depth == 0 {
		return nil
	}

	worktree, err := r.Worktree()
	if err != nil {
		return err
	}

	submodules, err := worktree.Submodules()
	if err != nil {
		return err
	}

	for _, submodule := range submodules {
		name := submodule.Config().Path

		err := submodule.Init()
		if err != nil && !errors.Is(err, git.ErrSubmoduleAlreadyInitialized) {
			return fmt.Errorf("submodule %s: %w", name, err)
		}

		subURL, err := submoduleURL(submodule)
		if err != nil {
			return fmt.Errorf("submodule %s: %w", name, err)
		}

		if progress != nil {
			fmt.Fprintf(progress, "Submodule %s\n", name)
		}

		// like git, a submodule already at its commit is left as it is
		status, err := submodule.Status()
		if err == nil && !status.Current.IsZero() && status.Current == status.Expected {
			err = nil
		} else {
			// then offline: a submodule that has its commit needs no fetch
			err = submodule.Update(&git.SubmoduleUpdateOptions{NoFetch: true})
		}
		if err != nil {
			err = updateSubmodule(ctx, dir, submodule, subURL, hostOf(subURL) == remoteHost)
		}
		if err != nil {
			return fmt.Errorf("submodule %s: %w", name, err)
		}

		subRepository, err := submodule.Repository()
		if err != nil {
			return fmt.Errorf("submodule %s: %w", name, err)
		}
		err = updateSubmodulesDepth(ctx, dir, subRepository, remoteHost, progress, depth-1)
		_ = subRepository.Close()
		if err != nil {
			return err
		}
	}

	return nil
}

// updateSubmodule fetches the submodule and checks out its recorded commit
func updateSubmodule(
	ctx *types.Context,
	dir *GitDirectory,
	submodule *git.Submodule,
	subURL string,
	remoteHost bool,
) error {
	options := git.SubmoduleUpdateOptions{}

	clientOpts, err := dir.getClientOptionsFor(ctx, subURL, remoteHost, false)
	if err != nil {
		return err
	}
	options.ClientOptions = clientOpts

	err = submodule.Update(&options)

	if errNeedsFreshAuth(err) {
		var clientOpts []client.Option
		clientOpts, err = dir.getClientOptionsFor(ctx, subURL, remoteHost, true)
		if err == nil {
			options.ClientOptions = clientOpts
			err = submodule.Update(&options)
		}
	}

	if errNeedsFreshAuth(err) {
		invalidateAuth(ctx, subURL)
	}

	return err
}

// submoduleURL is the URL the submodule fetches from, a relative one
// resolved against the superproject's remote
func submoduleURL(submodule *git.Submodule) (string, error) {
	r, err := submodule.Repository()
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()

	remote, err := r.Remote(git.DefaultRemoteName)
	if err != nil {
		return "", err
	}

	urls := remote.Config().URLs
	if len(urls) == 0 {
		return "", errors.New("no remote url")
	}

	return urls[0], nil
}

func hostOf(urlStr string) string {
	u, err := url.Parse(urlStr)
	if err != nil {
		return ""
	}
	return u.Host
}
