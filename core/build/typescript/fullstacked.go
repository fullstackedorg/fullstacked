// Package fullstacked is FullStacked's bridge to TypeScript's compiler.
//
// TypeScript's Go code lives in internal packages, which only code inside its own
// module may import. link.mjs copies these files into the TypeScript submodule, at
// core/typescript/tsc/cmd/fullstacked, before the core builds; the core then imports
// it as github.com/microsoft/TypeScript/tsc/cmd/fullstacked (see core/go.mod).
package fullstacked

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/microsoft/TypeScript/tsc/internal/bundled"
	"github.com/microsoft/TypeScript/tsc/internal/core"
	"github.com/microsoft/TypeScript/tsc/internal/execute"
	"github.com/microsoft/TypeScript/tsc/internal/execute/tsc"
	"github.com/microsoft/TypeScript/tsc/internal/tsoptions"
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
	// Root is the only folder tsc writes in, and reads from unless ReadAbove.
	Root      string
	ReadAbove bool
	// CheckLinks is an error for a path of Root whose links lead outside of it.
	CheckLinks func(path string) error
	// Modules are files of packages tsc finds in any node_modules, by their path
	// in it.
	Modules map[string]string
	Stdout  io.Writer
	Stderr  io.Writer
	// TTY turns on tsc's colors and its terminal width.
	TTY   bool
	Width int
	// Env reads an environment variable; nil reads the process's.
	Env func(name string) (string, bool)
}

// Tsc runs tsc's command line, as `tsc args...` would in Options.Directory, and
// returns its exit status.
func Tsc(ctx context.Context, args []string, options Options) (status int) {
	system := newSystem(options)
	// tsc panics on some command lines (-b with a relative directory): that
	// ends the command, not the app the core runs in
	defer func() {
		if failure := recover(); failure != nil {
			fmt.Fprintln(system.ErrorWriter(), "tsc failed:", failure)
			status = int(tsc.ExitStatusNotImplemented)
		}
	}()
	if profiles(system, args) {
		fmt.Fprintln(system.ErrorWriter(), "--pprofDir is not available in FullStacked")
		return int(tsc.ExitStatusNotImplemented)
	}
	return int(execute.CommandLine(ctx, system, args, nil).Status)
}

// profiles is whether tsc would write Go profiles (--pprofDir), which it does
// without going through its file system.
func profiles(system *system, args []string) bool {
	command := tsoptions.ParseCommandLine(args, system.fs, system.cwd)
	return command.CompilerOptions().PprofDir != ""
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
	disk := newFiles(osvfs.FS(), options.Root, options.ReadAbove, options.CheckLinks)
	return &system{
		options:            options,
		fs:                 withModules(bundled.WrapFS(disk), options.Modules),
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
