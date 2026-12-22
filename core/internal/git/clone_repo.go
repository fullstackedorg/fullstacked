package git

import (
	"context"
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/types"
	"sort"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/storer"
)

// RepoClone is the repository of a package, with every branch and tag. Its
// files are written by Checkout.
type RepoClone struct {
	ctx        *types.Context
	url        string
	repository *git.Repository
}

// CloneRepo clones a package: its url is on GitHub and its directory the
// core's choice. The clone and its Checkout stay in the directories of within:
// ctx for a folder in node_modules, nil for a temporary one.
func CloneRepo(ctx *types.Context, urlStr string, within *types.Context, directory string) (*RepoClone, error) {
	if err := testHost(ctx, urlStr, "", "", nil); err != nil {
		return nil, err
	}

	exists := fs.ExistsFn(directory)
	clone := func(forcePrompt bool) (*git.Repository, error) {
		clientOpts, err := (&GitDirectory{}).getClientOptions(ctx, urlStr, forcePrompt)
		if err != nil {
			return nil, err
		}
		options := git.CloneOptions{URL: urlStr, NoCheckout: true, ClientOptions: clientOpts}
		if USE_CUSTOM_FS {
			return CustomCloneContext(context.Background(), within, directory, &options)
		}
		return git.PlainClone(directory, &options)
	}

	repository, err := clone(false)
	if errNeedsFreshAuth(err) {
		refused := err
		repository, err = clone(true)
		if err != nil {
			// no credentials given: what the remote said tells more
			err = errors.Join(refused, err)
		}
	}
	if errNeedsFreshAuth(err) {
		invalidateAuth(ctx, urlStr)
	}
	if err != nil {
		if !exists {
			fs.RmInside(within, directory)
		}
		return nil, err
	}
	return &RepoClone{ctx: ctx, url: urlStr, repository: repository}, nil
}

func (c *RepoClone) Close() error {
	return c.repository.Close()
}

// Tags lists the names of the tags, in their alphabetical order.
func (c *RepoClone) Tags() ([]string, error) {
	iter, err := c.repository.Tags()
	if err != nil {
		return nil, err
	}
	var tags []string
	for _, ref := range refIteratorToReferenceSlice(iter) {
		tags = append(tags, ref.Name().Short())
	}
	sort.Strings(tags)
	return tags, nil
}

// Checkout writes the files of ref, a tag, a branch or a commit, or those of
// the default branch when it is empty. It returns the commit.
func (c *RepoClone) Checkout(ref string) (string, error) {
	commit, err := c.commit(ref)
	if err != nil {
		return "", err
	}
	worktree, err := c.repository.Worktree()
	if err != nil {
		return "", err
	}
	err = worktree.Checkout(&git.CheckoutOptions{Hash: commit, Force: true})
	return commit.String(), err
}

func (c *RepoClone) commit(ref string) (plumbing.Hash, error) {
	names := []plumbing.ReferenceName{
		plumbing.NewTagReferenceName(ref),
		plumbing.NewRemoteReferenceName(git.DefaultRemoteName, ref),
	}
	if ref == "" {
		names = []plumbing.ReferenceName{plumbing.HEAD}
	}
	for _, name := range names {
		reference, err := storer.ResolveReference(c.repository.Storer, name)
		if err == nil {
			return c.peel(reference.Hash())
		}
	}

	if commit, err := c.repository.ResolveRevision(plumbing.Revision(ref)); err == nil {
		return *commit, nil
	}

	// a commit that no branch leads to anymore, which a lockfile may have
	if plumbing.IsHash(ref) && c.fetchCommit(ref) == nil {
		return plumbing.NewHash(ref), nil
	}
	return plumbing.ZeroHash, fmt.Errorf("%s has no tag, branch or commit %q", c.url, ref)
}

// peel is the commit that a reference to hash leads to: an annotated tag is an
// object of its own.
func (c *RepoClone) peel(hash plumbing.Hash) (plumbing.Hash, error) {
	tag, err := c.repository.TagObject(hash)
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return hash, nil
	}
	if err != nil {
		return plumbing.ZeroHash, err
	}
	commit, err := tag.Commit()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return commit.Hash, nil
}

func (c *RepoClone) fetchCommit(hash string) error {
	clientOpts, err := (&GitDirectory{}).getClientOptions(c.ctx, c.url, false)
	if err != nil {
		return err
	}
	return c.repository.Fetch(&git.FetchOptions{
		RefSpecs:      []config.RefSpec{config.RefSpec(hash + ":refs/heads/" + hash)},
		ClientOptions: clientOpts,
	})
}
