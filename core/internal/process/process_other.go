//go:build ios || android || !(unix || windows)

package process

import (
	"os/exec"
)

// phones and tablets start no process: they drive an agent host elsewhere
const supported = false
const caseInsensitiveEnv = false

func prepare(cmd *exec.Cmd) {}

type tree struct{}

func attach(cmd *exec.Cmd) (*tree, error) {
	return nil, ErrUnavailable
}

func (t *tree) terminate(force bool) {}

func (t *tree) release() {}
