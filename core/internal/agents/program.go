package agents

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"fullstackedorg/fullstacked/internal/process"

	"github.com/Masterminds/semver/v3"
)

// Find is the harness's program that the user installed: on PATH, else in the
// folders the installers use. A terminal opened before an install, or a
// service, doesn't have those on its PATH.
func Find(e Entry) (string, bool) {
	if path, err := exec.LookPath(e.Command); err == nil && filepath.IsAbs(path) {
		return path, true
	}
	for _, folder := range installFolders() {
		if path, err := exec.LookPath(filepath.Join(folder, e.Command)); err == nil {
			return path, true
		}
	}
	return "", false
}

func installFolders() []string {
	folders := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		folders = append(folders,
			filepath.Join(home, ".local", "bin"), // Claude Code, Codex, Antigravity
			filepath.Join(home, ".opencode", "bin"),
		)
	}
	if local := os.Getenv("LOCALAPPDATA"); runtime.GOOS == "windows" && local != "" {
		folders = append(folders,
			filepath.Join(local, "agy", "bin"),
			filepath.Join(local, "Programs", "OpenAI", "Codex", "bin"),
		)
	}
	return folders
}

var versionPattern = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)

// programVersion is what the program answers to --version; empty when it
// doesn't tell
func programVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	return versionPattern.FindString(string(out))
}

// tooOld tells if the program is older than what its adapter works with
func (e Entry) tooOld(version string) bool {
	if e.Adapter == nil || e.Adapter.Minimum == "" {
		return false
	}
	has, err := semver.NewVersion(version)
	needs, _ := semver.NewVersion(e.Adapter.Minimum)
	return err == nil && has.LessThan(needs)
}

// Command is what starts the harness: its program, or its adapter given its
// program, fetched first when it isn't there yet
func Command(e Entry) (process.Spec, error) {
	program, found := Find(e)
	if !found {
		return process.Spec{}, fmt.Errorf("%s is not installed (%s)", e.Name, e.Install)
	}
	spec := process.Spec{Path: program, Args: append([]string{}, e.Args...)}
	for k, v := range e.Env {
		spec.Env = append(spec.Env, k+"="+v)
	}
	if e.Adapter == nil {
		return spec, nil
	}

	script, err := e.Adapter.Prepare()
	if err != nil {
		return process.Spec{}, fmt.Errorf("%s's adapter: %w", e.Name, err)
	}
	node, err := nodePath()
	if err != nil {
		return process.Spec{}, err
	}
	spec.Path = node
	spec.Args = append([]string{script}, spec.Args...)
	spec.Env = append(spec.Env, e.Adapter.Program+"="+program)
	return spec, nil
}
