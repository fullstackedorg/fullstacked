package agents

import (
	"context"
	"os/exec"
	"regexp"
	"time"
)

type Detected struct {
	// the harness's own CLI found on PATH
	Command string `json:"command"`
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

var versionPattern = regexp.MustCompile(`\d+\.\d+(\.\d+)?`)

// Detect finds the harness's own CLI on the computer (claude, codex, agy…),
// with its version: the user has it, and likely its sign-in.
func Detect(e Entry) (Detected, bool) {
	for _, command := range e.Detect {
		path, err := exec.LookPath(command)
		if err != nil {
			continue
		}
		d := Detected{Command: command, Path: path}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, path, "--version").Output()
		cancel()
		if err == nil {
			d.Version = versionPattern.FindString(string(out))
		}
		return d, true
	}
	return Detected{}, false
}
