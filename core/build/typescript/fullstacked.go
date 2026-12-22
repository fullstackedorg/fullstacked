// Package fullstacked is FullStacked's bridge to TypeScript's compiler.
//
// TypeScript's Go code lives in internal packages, which only code inside its own
// module may import. link.mjs copies this file into the TypeScript submodule, at
// core/typescript/tsc/cmd/fullstacked, before the core builds; the core then imports
// it as github.com/microsoft/TypeScript/tsc/cmd/fullstacked (see core/go.mod).
package fullstacked

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/microsoft/TypeScript/tsc/internal/bundled"
	"github.com/microsoft/TypeScript/tsc/internal/core"
	"github.com/microsoft/TypeScript/tsc/internal/execute"
	"github.com/microsoft/TypeScript/tsc/internal/tspath"
	"github.com/microsoft/TypeScript/tsc/internal/vfs"
	"github.com/microsoft/TypeScript/tsc/internal/vfs/osvfs"
)

// Version is the compiler's version, e.g. "7.1.2".
func Version() string {
	return core.Version()
}

// Options are where tsc runs and writes.
type Options struct {
	// Directory is the working directory: where tsc looks for tsconfig.json.
	Directory string
	Stdout    io.Writer
	Stderr    io.Writer
	// TTY turns on tsc's colors and its terminal width.
	TTY   bool
	Width int
	// Env reads an environment variable; nil reads the process's.
	Env func(name string) (string, bool)
}

// Tsc runs tsc's command line, as `tsc args...` would in Options.Directory, and
// returns its exit status.
func Tsc(ctx context.Context, args []string, options Options) int {
	result := execute.CommandLine(ctx, newSystem(options), args, nil)
	return int(result.Status)
}

type system struct {
	options            Options
	fs                 vfs.FS
	defaultLibraryPath tspath.RootedDirectoryPath
	cwd                tspath.RootedDirectoryPath
	start              time.Time
}

func newSystem(options Options) *system {
	if options.Stdout == nil {
		options.Stdout = io.Discard
	}
	if options.Stderr == nil {
		options.Stderr = options.Stdout
	}
	if options.Env == nil {
		options.Env = os.LookupEnv
	}
	return &system{
		options:            options,
		fs:                 bundled.WrapFS(osvfs.FS()),
		defaultLibraryPath: bundled.LibPath(),
		cwd:                tspath.RootedDirectoryPathFromAbsolute(options.Directory),
		start:              time.Now(),
	}
}

func (s *system) Writer() io.Writer                              { return s.options.Stdout }
func (s *system) ErrorWriter() io.Writer                         { return s.options.Stderr }
func (s *system) FS() vfs.FS                                     { return s.fs }
func (s *system) DefaultLibraryPath() tspath.RootedDirectoryPath { return s.defaultLibraryPath }
func (s *system) GetCurrentDirectory() tspath.RootedDirectoryPath {
	return s.cwd
}
func (s *system) WriteOutputIsTTY() bool { return s.options.TTY }
func (s *system) GetWidthOfTerminal() int {
	return s.options.Width
}
func (s *system) GetEnvironmentVariable(name string) (string, bool) {
	return s.options.Env(name)
}
func (s *system) Now() time.Time            { return time.Now() }
func (s *system) SinceStart() time.Duration { return time.Since(s.start) }

// Spawn would start a content mapper's process (a tsconfig plugin). The core
// never starts a program for a project, so plugins that need one are refused.
func (s *system) Spawn(command []string, dir string, stderr io.Writer) (io.ReadWriteCloser, error) {
	return nil, errors.New("FullStacked does not start TypeScript plugin processes")
}
