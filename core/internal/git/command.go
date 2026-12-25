package git

import (
	"bytes"
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/types"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	formatconfig "github.com/go-git/go-git/v6/plumbing/format/config"
	formatdiff "github.com/go-git/go-git/v6/plumbing/format/diff"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/utils/binary"
	"github.com/go-git/go-git/v6/utils/diff"
	"github.com/sergi/go-diff/diffmatchpatch"
)

// What `fullstacked git` needs besides the operations of git.go. All of it is
// local: none of these reaches the remote.

// GitDiffOptions is what is compared, the index and the working tree without any
type GitDiffOptions struct {
	// HEAD and the index
	Staged bool `json:"staged,omitempty"`
	// a revision and the working tree (or the index, with Staged)
	From string `json:"from,omitempty"`
	// two revisions
	To string `json:"to,omitempty"`
	// a commit and its first parent
	Commit string `json:"commit,omitempty"`
	// only these files and folders, from the repository's root
	Paths []string `json:"paths,omitempty"`
}

type GitDiffFile struct {
	Path string `json:"path"`
	// added, deleted or modified
	Status    string `json:"status"`
	Binary    bool   `json:"binary,omitempty"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type GitDiff struct {
	Files []GitDiffFile `json:"files"`
	// a unified diff, what `git apply` reads
	Patch string `json:"patch"`
}

// fileVersion is a file as a commit, the index or the working tree has it
type fileVersion struct {
	path string
	hash plumbing.Hash
	mode filemode.FileMode
	read func() ([]byte, error)
}

func (f *fileVersion) Path() string            { return f.path }
func (f *fileVersion) Hash() plumbing.Hash     { return f.hash }
func (f *fileVersion) Mode() filemode.FileMode { return f.mode }

type versions map[string]*fileVersion

type filePatch struct {
	from, to *fileVersion
	binary   bool
	chunks   []formatdiff.Chunk
}

func (p *filePatch) IsBinary() bool             { return p.binary }
func (p *filePatch) Chunks() []formatdiff.Chunk { return p.chunks }

// Files are nil interfaces, not nil pointers, for a file that isn't there
func (p *filePatch) Files() (from, to formatdiff.File) {
	if p.from != nil {
		from = p.from
	}
	if p.to != nil {
		to = p.to
	}
	return from, to
}

type chunk struct {
	content   string
	operation formatdiff.Operation
}

func (c chunk) Content() string            { return c.content }
func (c chunk) Type() formatdiff.Operation { return c.operation }

type patch []formatdiff.FilePatch

func (p patch) FilePatches() []formatdiff.FilePatch { return p }
func (p patch) Message() string                     { return "" }

func diffFn(ctx *types.Context, directory string, options GitDiffOptions) (GitDiff, error) {
	result := GitDiff{Files: []GitDiffFile{}}

	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return result, err
	}
	defer dir.Close()

	from, to, err := dir.compared(options)
	if err != nil {
		return result, err
	}

	paths := []string{}
	for path := range from {
		paths = append(paths, path)
	}
	for path := range to {
		if from[path] == nil {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)

	files := patch{}
	for _, path := range paths {
		a, b := from[path], to[path]
		if a != nil && b != nil && a.hash == b.hash && a.mode == b.mode {
			continue
		}
		if !inPaths(path, options.Paths) {
			continue
		}
		filePatch, file, err := compareFile(a, b)
		if err != nil {
			return result, err
		}
		file.Path = path
		files = append(files, filePatch)
		result.Files = append(result.Files, file)
	}

	content := bytes.Buffer{}
	err = formatdiff.NewUnifiedEncoder(&content, formatdiff.DefaultContextLines).Encode(files)
	result.Patch = content.String()
	return result, err
}

func inPaths(path string, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	return slices.ContainsFunc(paths, func(p string) bool {
		return p == "." || path == p || strings.HasPrefix(path, strings.TrimSuffix(p, "/")+"/")
	})
}

func (r *GitDirectory) compared(options GitDiffOptions) (from, to versions, err error) {
	if options.Commit != "" {
		commit, err := r.commitAt(options.Commit)
		if err != nil {
			return nil, nil, err
		}
		from = versions{}
		if commit.NumParents() > 0 {
			parent, err := commit.Parent(0)
			if err != nil {
				return nil, nil, err
			}
			if from, err = treeFiles(parent); err != nil {
				return nil, nil, err
			}
		}
		to, err = treeFiles(commit)
		return from, to, err
	}

	if options.From != "" || options.Staged {
		revision := options.From
		if revision == "" {
			revision = "HEAD"
		}
		commit, err := r.commitAt(revision)
		if err != nil && options.From == "" && errors.Is(err, plumbing.ErrReferenceNotFound) {
			from = versions{} // no commit yet
		} else if err != nil {
			return nil, nil, err
		} else if from, err = treeFiles(commit); err != nil {
			return nil, nil, err
		}
	}

	if options.To != "" {
		commit, err := r.commitAt(options.To)
		if err != nil {
			return nil, nil, err
		}
		to, err = treeFiles(commit)
		return from, to, err
	}

	index, err := r.indexFiles()
	if err != nil || options.Staged {
		return from, index, err
	}
	if from == nil {
		from = index
	}
	to, err = r.worktreeFiles(index)
	return from, to, err
}

func (r *GitDirectory) commitAt(revision string) (*object.Commit, error) {
	hash, err := r.repository.ResolveRevision(plumbing.Revision(revision))
	if err != nil {
		return nil, fmt.Errorf("unknown revision %s: %w", revision, err)
	}
	return r.repository.CommitObject(*hash)
}

func treeFiles(commit *object.Commit) (versions, error) {
	iter, err := commit.Files()
	if err != nil {
		return nil, err
	}
	files := versions{}
	err = iter.ForEach(func(f *object.File) error {
		files[f.Name] = &fileVersion{f.Name, f.Hash, f.Mode, func() ([]byte, error) { return readBlob(&f.Blob) }}
		return nil
	})
	return files, err
}

func readBlob(blob *object.Blob) ([]byte, error) {
	reader, err := blob.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func (r *GitDirectory) indexFiles() (versions, error) {
	index, err := r.repository.Storer.Index()
	if err != nil {
		return nil, err
	}
	files := versions{}
	for _, entry := range index.Entries {
		if entry.Mode == filemode.Submodule {
			continue
		}
		files[entry.Name] = &fileVersion{entry.Name, entry.Hash, entry.Mode, func() ([]byte, error) {
			blob, err := r.repository.BlobObject(entry.Hash)
			if err != nil {
				return nil, err
			}
			return readBlob(blob)
		}}
	}
	return files, nil
}

// worktreeFiles are the files of the index as they are on the disk; files that
// git doesn't follow yet aren't compared
func (r *GitDirectory) worktreeFiles(index versions) (versions, error) {
	worktree, err := r.Worktree()
	if err != nil {
		return nil, err
	}
	status, err := worktree.Status()
	if err != nil {
		return nil, err
	}
	config, err := r.repository.Config()
	if err != nil {
		return nil, err
	}
	normalizeLines := config.Core.AutoCRLF == "true" || config.Core.AutoCRLF == "input"

	hasher := plumbing.FromObjectFormat(config.Extensions.ObjectFormat)

	files := versions{}
	for path, file := range index {
		change := git.Unmodified
		if s, ok := status[path]; ok {
			change = s.Worktree
		}
		if change == git.Unmodified {
			files[path] = file
			continue
		}
		if change == git.Deleted {
			continue
		}
		content, mode, err := readWorktreeFile(worktree, path, file.mode)
		if err != nil {
			return nil, err
		}
		if normalizeLines {
			content = bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
		}
		hash, err := hasher.Compute(plumbing.BlobObject, content)
		if err != nil {
			return nil, err
		}
		files[path] = &fileVersion{
			path,
			hash,
			mode,
			func() ([]byte, error) { return content, nil },
		}
	}
	return files, nil
}

func readWorktreeFile(worktree *git.Worktree, path string, was filemode.FileMode) ([]byte, filemode.FileMode, error) {
	fsys := worktree.Filesystem()
	info, err := fsys.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	mode, err := filemode.NewFromOSFileMode(info.Mode())
	if err != nil {
		return nil, 0, err
	}
	if mode == filemode.Symlink {
		target, err := fsys.Readlink(path)
		return []byte(target), mode, err
	}
	if filepath.Separator == '\\' {
		mode = was // Windows has no executable bit
	}
	file, err := fsys.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	return content, mode, err
}

func compareFile(from, to *fileVersion) (*filePatch, GitDiffFile, error) {
	result := &filePatch{from: from, to: to}
	file := GitDiffFile{Status: "modified"}
	if from == nil {
		file.Status = "added"
	} else if to == nil {
		file.Status = "deleted"
	}

	texts := [2]string{}
	for i, version := range []*fileVersion{from, to} {
		if version == nil {
			continue
		}
		content, err := version.read()
		if err != nil {
			return nil, file, fmt.Errorf("%s: %w", version.path, err)
		}
		isBinary, err := binary.IsBinary(bytes.NewReader(content))
		if err != nil {
			return nil, file, err
		}
		result.binary = result.binary || isBinary
		texts[i] = string(content)
	}
	if result.binary {
		file.Binary = true
		return result, file, nil
	}

	for _, d := range diff.Do(texts[0], texts[1]) {
		operation := formatdiff.Equal
		lines := strings.Count(d.Text, "\n")
		if !strings.HasSuffix(d.Text, "\n") {
			lines++
		}
		switch d.Type {
		case diffmatchpatch.DiffInsert:
			operation = formatdiff.Add
			file.Additions += lines
		case diffmatchpatch.DiffDelete:
			operation = formatdiff.Delete
			file.Deletions += lines
		}
		result.chunks = append(result.chunks, chunk{d.Text, operation})
	}
	return result, file, nil
}

// untrackedFolders names a folder (with a / at its end) in place of its files
// when git follows none of them, like git status does
func untrackedFolders(ctx *types.Context, directory string, untracked []string) ([]string, error) {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	index, err := dir.repository.Storer.Index()
	if err != nil {
		return nil, err
	}

	followed := map[string]bool{}
	for _, entry := range index.Entries {
		for i, c := range entry.Name {
			if c == '/' {
				followed[entry.Name[:i+1]] = true
			}
		}
	}
	named := map[string]bool{}
	for _, file := range untracked {
		name := file
		for i, c := range file {
			if c == '/' && !followed[file[:i+1]] {
				name = file[:i+1]
				break
			}
		}
		named[name] = true
	}
	return slices.AppendSeq([]string{}, maps.Keys(named)), nil
}

// GitLocalBranch is a branch of this repository, or what it last saw of one of
// the remote's
type GitLocalBranch struct {
	Name   string `json:"name"`
	Hash   string `json:"hash"`
	Remote bool   `json:"remote"`
}

func localBranches(ctx *types.Context, directory string) ([]GitLocalBranch, error) {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	refs, err := dir.repository.References()
	if err != nil {
		return nil, err
	}
	branches := []GitLocalBranch{}
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		name := ref.Name()
		if ref.Type() == plumbing.HashReference && (name.IsBranch() || name.IsRemote()) {
			branches = append(branches, GitLocalBranch{name.Short(), ref.Hash().String(), name.IsRemote()})
		}
		return nil
	})
	slices.SortFunc(branches, func(a, b GitLocalBranch) int { return strings.Compare(a.Name, b.Name) })
	return branches, err
}

// resetTo moves the current branch to a revision. soft leaves the index and the
// files as they are, mixed the files, hard neither.
func resetTo(ctx *types.Context, directory string, mode string, revision string) error {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return err
	}
	defer dir.Close()

	modes := map[string]git.ResetMode{"soft": git.SoftReset, "mixed": git.MixedReset, "hard": git.HardReset}
	resetMode, ok := modes[mode]
	if !ok {
		return fmt.Errorf("no reset mode %q", mode)
	}
	commit, err := dir.commitAt(revision)
	if err != nil {
		return err
	}
	worktree, err := dir.Worktree()
	if err != nil {
		return err
	}
	if err := worktree.Reset(&git.ResetOptions{Commit: commit.Hash, Mode: resetMode}); err != nil {
		return err
	}
	if resetMode != git.HardReset {
		return nil
	}
	return dir.lfsPull(ctx, nil)
}

// createBranch makes a branch at a revision (HEAD without one), without
// switching to it
func createBranch(ctx *types.Context, directory string, name string, revision string) error {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return err
	}
	defer dir.Close()

	ref := plumbing.NewBranchReferenceName(name)
	if err := ref.Validate(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, err := dir.repository.Reference(ref, false); err == nil {
		return fmt.Errorf("a branch named %s already exists", name)
	}
	if revision == "" {
		revision = "HEAD"
	}
	commit, err := dir.commitAt(revision)
	if err != nil {
		return err
	}
	return dir.repository.Storer.SetReference(plumbing.NewHashReference(ref, commit.Hash))
}

// deleteBranch refuses, unless forced, a branch whose commits aren't in HEAD
func deleteBranch(ctx *types.Context, directory string, name string, force bool) error {
	dir, err := OpenGitDirectory(ctx, directory)
	if err != nil {
		return err
	}
	defer dir.Close()

	branch, err := dir.repository.Reference(plumbing.NewBranchReferenceName(name), true)
	if err != nil {
		return fmt.Errorf("no branch named %s", name)
	}
	head, err := dir.repository.Head()
	if err != nil {
		return err
	}
	if head.Name() == branch.Name() {
		return fmt.Errorf("%s is the current branch", name)
	}
	if !force {
		commit, err := dir.repository.CommitObject(branch.Hash())
		if err != nil {
			return err
		}
		headCommit, err := dir.repository.CommitObject(head.Hash())
		if err != nil {
			return err
		}
		if merged, err := commit.IsAncestor(headCommit); err != nil {
			return err
		} else if !merged {
			return fmt.Errorf("the branch %s isn't merged: -D deletes it anyway", name)
		}
	}
	return dir.repository.Storer.RemoveReference(branch.Name())
}

// getConfig is a value of the repository's config, else of the user's own one
// for the CLI only: a project reads its folder. Nil when there is none.
func getConfig(ctx *types.Context, directory string, key string) (*string, error) {
	section, subsection, option, err := parseConfigKey(key)
	if err != nil {
		return nil, err
	}

	repo, err := openRepository(ctx, directory)
	if err == nil {
		defer repo.Close()
		config, err := repo.Config()
		if err != nil {
			return nil, err
		}
		if value := configValue(config.Raw, section, subsection, option); value != nil {
			return value, nil
		}
	} else if !errors.Is(err, git.ErrRepositoryNotExists) {
		return nil, err
	}

	if !ctx.Host {
		return nil, nil
	}
	file, err := userConfigFile()
	if err != nil {
		return nil, nil // a phone has no home folder
	}
	content, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw := formatconfig.New()
	if err := formatconfig.NewDecoder(bytes.NewReader(content)).Decode(raw); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return configValue(raw, section, subsection, option), nil
}

func configValue(raw *formatconfig.Config, section, subsection, option string) *string {
	if raw == nil || !raw.HasSection(section) {
		return nil
	}
	options := raw.Section(section).Options
	if subsection != "" {
		if !raw.Section(section).HasSubsection(subsection) {
			return nil
		}
		options = raw.Section(section).Subsection(subsection).Options
	}
	if !options.Has(option) {
		return nil
	}
	value := options.Get(option)
	return &value
}

func userConfigFile() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".gitconfig"), err
}

// setUserConfig adds the value at the end of the user's ~/.gitconfig, where the
// last one counts: the rest of the file, comments included, stays as it is.
func setUserConfig(ctx *types.Context, key string, value string) error {
	if !ctx.Host {
		return errors.New("a project has no global config")
	}
	section, subsection, option, err := parseConfigKey(key)
	if err != nil {
		return err
	}
	file, err := userConfigFile()
	if err != nil {
		return err
	}

	content := bytes.Buffer{}
	existing, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		content.WriteString("\n")
	}
	added := formatconfig.New().SetOption(section, subsection, option, value)
	if err := formatconfig.NewEncoder(&content).Encode(added); err != nil {
		return err
	}

	out, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = out.Write(content.Bytes())
	return errors.Join(err, out.Close())
}
