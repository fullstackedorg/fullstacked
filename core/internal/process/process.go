// Package process starts and supervises the programs the core runs for agents
// (docs/architecture.md#harness-processes): harnesses, on desktop hosts only.
//
// It has no bridge functions of its own. Its callers are the core's packages
// (the ACP client), which resolve a program from the harness catalog and check
// that this host can start one (Available), so a page never names a command.
package process

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrUnavailable is the answer on a host that can't start processes: every
// packaged app (iOS, Android, and the desktop apps).
var ErrUnavailable = errors.New("unavailable")

type Spec struct {
	// absolute path of the program
	Path string
	Args []string
	// KEY=VALUE pairs, over the core's own environment
	Env []string
	// the working directory, the session's project root
	Dir string
}

type Process struct {
	cmd *exec.Cmd

	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser

	tree *tree

	done     chan struct{}
	exitCode int
	err      error

	killing sync.Once
}

// Packaged is set by an app's host (main.go setPlatform): only the CLI starts
// programs, app stores don't let an app do it.
var Packaged = false

// Available tells whether this host can start programs: the CLI, on a
// desktop. Any context may, once it can.
func Available() error {
	return available()
}

func available() error {
	if !supported || Packaged {
		return ErrUnavailable
	}
	// a sandboxed Mac app can't execute what it downloads, and its children
	// inherit the sandbox
	if os.Getenv("APP_SANDBOX_CONTAINER_ID") != "" {
		return ErrUnavailable
	}
	return nil
}

// Start runs spec's program with its stdio as pipes, in a process group (a
// job object on Windows) so Kill reaches every process it started.
func Start(spec Spec) (*Process, error) {
	if err := available(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(spec.Path) {
		return nil, fmt.Errorf("process: %q is not an absolute path", spec.Path)
	}
	if spec.Dir == "" {
		return nil, errors.New("process: a working directory is required")
	}

	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = mergeEnv(os.Environ(), spec.Env)
	prepare(cmd)

	// our own pipes, not cmd's: Wait closes those before every read is done
	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		closeAll(stdinRead, stdinWrite)
		return nil, err
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		closeAll(stdinRead, stdinWrite, stdoutRead, stdoutWrite)
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinRead, stdoutWrite, stderrWrite

	err = cmd.Start()
	// the child holds its ends now
	closeAll(stdinRead, stdoutWrite, stderrWrite)
	if err != nil {
		closeAll(stdinWrite, stdoutRead, stderrRead)
		return nil, err
	}

	p := &Process{
		cmd:      cmd,
		Stdin:    stdinWrite,
		Stdout:   stdoutRead,
		Stderr:   stderrRead,
		done:     make(chan struct{}),
		exitCode: -1,
	}

	p.tree, err = attach(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		closeAll(stdinWrite, stdoutRead, stderrRead)
		return nil, err
	}

	go func() {
		p.err = cmd.Wait()
		if cmd.ProcessState != nil {
			p.exitCode = cmd.ProcessState.ExitCode()
		}
		close(p.done)
	}()

	return p, nil
}

func (p *Process) Pid() int {
	return p.cmd.Process.Pid
}

// Done is closed once the program exited.
func (p *Process) Done() <-chan struct{} {
	return p.done
}

// ExitCode is the program's exit code once Done, -1 when a signal ended it.
func (p *Process) ExitCode() int {
	<-p.done
	return p.exitCode
}

// Kill ends the program and every process it started: stdin closed and a
// polite signal first (SIGTERM; nothing on Windows), then, after grace, the
// whole tree is killed. It returns once the program exited.
func (p *Process) Kill(grace time.Duration) {
	p.killing.Do(func() {
		p.Stdin.Close()
		p.tree.terminate(false)
		select {
		case <-p.done:
		case <-time.After(grace):
		}
		// the program may be gone and its children still running
		p.tree.terminate(true)
		<-p.done
		p.tree.release()
		closeAll(p.Stdout, p.Stderr)
	})
}

// mergeEnv returns base with every KEY=VALUE of over replacing its KEY
// (case-insensitively on Windows, where Path and PATH are one variable)
func mergeEnv(base []string, over []string) []string {
	key := func(kv string) string {
		k, _, _ := strings.Cut(kv, "=")
		if caseInsensitiveEnv {
			return strings.ToUpper(k)
		}
		return k
	}
	replaced := map[string]bool{}
	for _, kv := range over {
		replaced[key(kv)] = true
	}
	merged := make([]string, 0, len(base)+len(over))
	for _, kv := range base {
		if !replaced[key(kv)] {
			merged = append(merged, kv)
		}
	}
	return append(merged, over...)
}

func closeAll(closers ...io.Closer) {
	for _, c := range closers {
		c.Close()
	}
}
