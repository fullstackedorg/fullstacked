package git

import (
	"bufio"
	"strings"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

const excludeFile = "info/exclude"

// openWorktree is repository.Worktree with what .git/info/exclude ignores.
// go-git means to read that file, but its worktree refuses any path in .git,
// so a file ignored only there would be committed by `add .`.
func openWorktree(repository *git.Repository) (*git.Worktree, error) {
	worktree, err := repository.Worktree()
	if err != nil {
		return nil, err
	}
	worktree.Excludes = append(worktree.Excludes, readExcludes(repository)...)
	return worktree, nil
}

func readExcludes(repository *git.Repository) []gitignore.Pattern {
	storage, ok := repository.Storer.(*filesystem.Storage)
	if !ok {
		return nil
	}
	file, err := storage.Filesystem().Open(excludeFile)
	if err != nil {
		return nil
	}
	defer file.Close()

	patterns := []gitignore.Pattern{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "#") {
			patterns = append(patterns, gitignore.ParsePattern(line, nil))
		}
	}
	return patterns
}
