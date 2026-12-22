package config

import (
	"encoding/json"
	"errors"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"strings"
	"sync"

	formatconfig "github.com/go-git/go-git/v6/plumbing/format/config"
)

type ConfigFn = uint8

const (
	Get    ConfigFn = 0
	Set    ConfigFn = 1
	List   ConfigFn = 2
	Delete ConfigFn = 3
)

var configMutex sync.Mutex

// localDir holds the settings of a folder whose git directory is elsewhere (a
// worktree, a submodule). Like .git, git ignores it: see saveConfig.
const localDir = ".fullstacked"

// gitDir is the git directory of root: .git, or where the .git file leads
func gitDir(root string) string {
	dotGit := filepath.Join(root, ".git")
	info, err := os.Stat(dotGit)
	if err != nil || info.IsDir() {
		return dotGit
	}
	content, err := os.ReadFile(dotGit)
	if err != nil {
		return dotGit
	}
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(line), "gitdir:") {
			continue
		}
		dir := strings.TrimSpace(line[len("gitdir:"):])
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		return filepath.Clean(dir)
	}
	return dotGit
}

// isInside tells whether dir is in root, its links followed, whoever asks: the
// CLI and a project find the settings of a folder at the same place.
func isInside(root string, dir string) bool {
	project := &types.Context{Directories: types.ContextDirectories{Root: root}}
	return path.CheckInside(project, dir) == nil
}

// configFile is where the settings of ctx are, an error when a link of the
// project leads them outside.
func configFile(ctx *types.Context) (string, error) {
	if ctx == nil || ctx.Directories.Root == "" {
		return "", errors.New("cannot determine config file path: context or root directory is empty")
	}
	root := ctx.Directories.Root
	dir := gitDir(root)
	if !isInside(root, dir) {
		dir = filepath.Join(root, localDir)
	}
	file := filepath.Join(dir, "config.json")
	return file, path.CheckInside(ctx, file)
}

// previousConfigFile is where the settings of ctx were while they followed a
// .git that leads outside, "" when there is none it may read: a project can
// write any path in its .git, so the folder must be the one git made for it.
func previousConfigFile(ctx *types.Context) string {
	root := ctx.Directories.Root
	dir := gitDir(root)
	if isInside(root, dir) || !(path.ReadsAbove(ctx) || isGitDirOf(dir, root)) {
		return ""
	}
	return filepath.Join(dir, "config.json")
}

// isGitDirOf tells whether a git directory names root as its own, which only
// someone who can write there does: a worktree's has the path of the .git file
// in gitdir, a submodule's has its folder in core.worktree.
func isGitDirOf(dir string, root string) bool {
	leadsTo := func(name string, expected string) bool {
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		named, err := os.Stat(name)
		if err != nil {
			return false
		}
		info, err := os.Stat(expected)
		return err == nil && os.SameFile(named, info)
	}

	if content, err := os.ReadFile(filepath.Join(dir, "gitdir")); err == nil {
		return leadsTo(strings.TrimSpace(string(content)), filepath.Join(root, ".git"))
	}

	file, err := os.Open(filepath.Join(dir, "config"))
	if err != nil {
		return false
	}
	defer file.Close()
	gitConfig := formatconfig.New()
	if err := formatconfig.NewDecoder(file).Decode(gitConfig); err != nil {
		return false
	}
	worktree := gitConfig.Section("core").Option("worktree")
	return worktree != "" && leadsTo(worktree, root)
}

func GetConfig(ctx *types.Context, key string) string {
	if ctx == nil {
		return ""
	}
	configMutex.Lock()
	defer configMutex.Unlock()

	conf, err := loadConfig(ctx)
	if err != nil {
		return ""
	}
	return conf[key]
}

func loadConfig(ctx *types.Context) (map[string]string, error) {
	if ctx == nil || ctx.Directories.Root == "" {
		return map[string]string{}, nil
	}
	file, err := configFile(ctx)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		// until something is set, which saves them all in the new place
		if previous := previousConfigFile(ctx); previous != "" {
			data, err = os.ReadFile(previous)
		}
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	conf := map[string]string{}
	if json.Unmarshal(data, &conf) != nil || conf == nil {
		return map[string]string{}, nil
	}
	return conf, nil
}

func saveConfig(ctx *types.Context, conf map[string]string) error {
	file, err := configFile(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if filepath.Base(dir) == localDir {
		// the settings stay on the device: git ignores the folder, this file included
		ignore := filepath.Join(dir, ".gitignore")
		if _, err := os.Lstat(ignore); os.IsNotExist(err) {
			if err := os.WriteFile(ignore, []byte("*\n"), 0644); err != nil {
				return err
			}
		}
	}
	data, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(file, data, 0644)
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	configMutex.Lock()
	defer configMutex.Unlock()

	switch header.Fn {
	case Get:
		response.Type = types.CoreResponseData
		if len(data) == 0 || data[0].Data == nil {
			response.Data = nil
			return nil
		}
		key, ok := data[0].Data.(string)
		if !ok || key == "" {
			response.Data = nil
			return nil
		}
		conf, err := loadConfig(ctx)
		if err != nil {
			return err
		}
		val, exists := conf[key]
		if !exists {
			response.Data = nil
			return nil
		}
		response.Data = val
		return nil

	case Set:
		if len(data) == 0 || data[0].Data == nil {
			return errors.New("config set requires a key")
		}
		key, ok := data[0].Data.(string)
		if !ok || key == "" {
			return errors.New("config key must be a non-empty string")
		}

		if len(data) < 2 || data[1].Data == nil {
			return errors.New("config set requires a string value")
		}
		val, ok := data[1].Data.(string)
		if !ok {
			return errors.New("config value must be a string")
		}

		conf, err := loadConfig(ctx)
		if err != nil {
			return err
		}
		conf[key] = val
		if err := saveConfig(ctx, conf); err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = true
		return nil

	case List:
		conf, err := loadConfig(ctx)
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = conf
		return nil

	case Delete:
		if len(data) == 0 || data[0].Data == nil {
			response.Type = types.CoreResponseData
			response.Data = true
			return nil
		}
		key, ok := data[0].Data.(string)
		if !ok || key == "" {
			response.Type = types.CoreResponseData
			response.Data = true
			return nil
		}

		conf, err := loadConfig(ctx)
		if err != nil {
			return err
		}
		delete(conf, key)
		if err := saveConfig(ctx, conf); err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = true
		return nil
	}

	return errors.New("unknown config function")
}
