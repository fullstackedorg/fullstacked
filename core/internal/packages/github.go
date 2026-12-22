package packages

import (
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/git"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// githubRepo is a dependency on a GitHub repository
type githubRepo struct {
	path     string // owner/repo
	fragment string // what follows #: a tag, a branch, a commit or semver:<range>
}

var githubPrefixes = []string{
	"github:",
	"https://github.com/",
	"git+https://github.com/",
	"git+ssh://git@github.com/",
	"git://github.com/",
}

// parseGithubRepo reads what package.json, package-lock.json or the user gives
// as the source of a package. A tarball on GitHub isn't a repository.
func parseGithubRepo(spec string) (githubRepo, bool) {
	spec, fragment, _ := strings.Cut(spec, "#")
	if strings.HasSuffix(spec, ".tgz") || strings.HasSuffix(spec, ".tar.gz") {
		return githubRepo{}, false
	}
	for _, prefix := range githubPrefixes {
		if name, ok := strings.CutPrefix(spec, prefix); ok {
			name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
			return githubRepo{path: name, fragment: fragment}, true
		}
	}
	return githubRepo{}, false
}

// spec is what package.json gets
func (repo githubRepo) spec() string {
	if repo.fragment == "" {
		return "github:" + repo.path
	}
	return "github:" + repo.path + "#" + repo.fragment
}

// resolved is what package-lock.json gets, the same as from npm
func (repo githubRepo) resolved(commit string) string {
	return "git+ssh://git@github.com/" + repo.path + ".git#" + commit
}

// clone writes the files of the repository at its fragment, and returns their
// commit. It stays in the directories of within, like git.CloneRepo.
func (repo githubRepo) clone(ctx *types.Context, within *types.Context, directory string) (string, error) {
	fragment, err := url.PathUnescape(repo.fragment)
	if err != nil {
		return "", fmt.Errorf("invalid reference in %s: %w", repo.spec(), err)
	}
	versionRange, isRange := strings.CutPrefix(fragment, "semver:")
	if !isRange && strings.Contains(fragment, ":") {
		return "", errors.New("unsupported reference in " + repo.spec()) // npm's path:<directory>
	}

	clone, err := git.CloneRepo(ctx, "https://github.com/"+repo.path, within, directory)
	if err != nil {
		return "", err
	}
	defer clone.Close()

	if !isRange {
		return clone.Checkout(fragment)
	}
	tags, err := clone.Tags()
	if err != nil {
		return "", err
	}
	tag, err := repo.tagInRange(tags, versionRange)
	if err != nil {
		return "", err
	}
	return clone.Checkout(tag)
}

// install puts the package in its folder. It clones beside it: a clone needs an
// empty folder, and the packages nested in this one are extracted meanwhile. The
// project may put links there while it clones: each step is checked.
func (repo githubRepo) install(ctx *types.Context, folder string) error {
	directory := filepath.Join(filepath.Dir(folder), "."+filepath.Base(folder)+"-git")
	// left by an install that was killed
	if err := fs.RmInside(ctx, directory); err != nil {
		return err
	}
	defer fs.RmInside(ctx, directory)

	if _, err := repo.clone(ctx, ctx, directory); err != nil {
		return err
	}
	if err := path.CheckInside(ctx, directory); err != nil {
		return err
	}
	packGitCheckout(directory)

	entries, err := fs.ReadDirFn(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		from, to := filepath.Join(directory, entry.Name), filepath.Join(folder, entry.Name)
		if err := errors.Join(path.CheckParentInside(ctx, from), path.CheckParentInside(ctx, to)); err != nil {
			return err
		}
		if err := fs.RenameFn(from, to); err != nil {
			return err
		}
	}
	return nil
}

// versionTag is the version a tag ends with, like in npm: v1.2.3, release-1.2.3
var versionTag = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:[-+].+)?)$`)

// tagInRange is the tag of the highest version in the range.
func (repo githubRepo) tagInRange(tags []string, versionRange string) (string, error) {
	tagOf := map[string]string{}
	meta := PackageMetadata{Name: repo.path, Versions: map[string]PackageVersion{}}
	for _, tag := range tags {
		match := versionTag.FindStringSubmatch(tag)
		if match == nil {
			continue
		}
		if _, err := semver.StrictNewVersion(match[1]); err != nil {
			continue
		}
		tagOf[match[1]] = tag
		meta.Versions[match[1]] = PackageVersion{Version: match[1]}
	}
	version, err := resolveVersion(meta, versionRange)
	if err != nil {
		return "", err
	}
	return tagOf[version.Version], nil
}
