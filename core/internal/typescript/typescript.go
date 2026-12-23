// Package typescript is TypeScript's compiler, compiled into the core from the
// core/typescript submodule (microsoft/TypeScript, locked on a stable release),
// and the fullstacked/typescript module. core/build/typescript/link.mjs must
// have run before the core builds.
package typescript

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"

	ts "github.com/microsoft/TypeScript/tsc/cmd/fullstacked"
)

// The TypeScript module (fullstacked/typescript).
type TypescriptFn = uint8

const (
	// the TypeScript version in the core, e.g. "7.1.2"
	Version TypescriptFn = 0
	// run tsc (directory, terminal columns, args...): "output" events with
	// what it prints, then "done" with its exit status. With columns (not 0),
	// the output is a terminal's, with colors. Closing the stream stops it.
	Tsc TypescriptFn = 1
)

// CompilerVersion is the TypeScript version in the core, e.g. "7.1.2".
func CompilerVersion() string {
	return ts.Version()
}

type Options struct {
	// where tsc runs
	Directory string
	// the only folder tsc writes in, and reads from unless ReadAbove
	Root      string
	ReadAbove bool
	// an error for a path of Root whose links lead outside of it
	CheckLinks func(path string) error
	// the terminal's width: 0 when the output isn't a terminal's
	Columns int
	Out     io.Writer
}

// Run runs `tsc args...` and returns its exit status: 0 when the project has
// no errors. With --watch, it runs until ctx is done.
func Run(ctx context.Context, args []string, options Options) int {
	rooted := make([]string, len(args))
	for i, arg := range args {
		rooted[i] = fromRoot(options.Root, arg)
	}
	return ts.Tsc(ctx, rooted, ts.Options{
		Directory:  options.Directory,
		Root:       options.Root,
		ReadAbove:  options.ReadAbove,
		CheckLinks: options.CheckLinks,
		Modules:    providedModules(),
		Stdout:     options.Out,
		Stderr:     options.Out,
		TTY:        options.Columns > 0,
		Width:      options.Columns,
	})
}

// fromRoot is an argument as tsc takes it: "/app" is a folder of the context's
// root, as everywhere in the runtime, unless it is a path under it already.
func fromRoot(root string, arg string) string {
	if !strings.HasPrefix(arg, "/") {
		return arg
	}
	relative, err := filepath.Rel(root, arg)
	if err == nil && filepath.IsLocal(relative) {
		return arg
	}
	return filepath.Join(root, arg)
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	switch header.Fn {
	case Version:
		response.Type = types.CoreResponseData
		response.Data = CompilerVersion()
	case Tsc:
		response.Type = types.CoreResponseStream
		response.Stream = tscStream(ctx, data)
	}
	return nil
}

func tscStream(ctx *types.Context, data []types.DeserializedData) *types.ResponseStream {
	directory := "."
	if len(data) > 0 {
		if d, ok := data[0].Data.(string); ok && d != "" {
			directory = d
		}
	}
	columns := 0.0
	if len(data) > 1 {
		columns, _ = data[1].Data.(float64)
	}
	args := []string{}
	for i := 2; i < len(data); i++ {
		if arg, ok := data[i].Data.(string); ok {
			args = append(args, arg)
		}
	}

	running, stop := context.WithCancel(context.Background())
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			go func() {
				defer stop()
				out := &output{send: func(text string) {
					store.StreamEvent(ctx, streamId, "output", []types.SerializableData{text}, false)
				}}
				status := Run(running, args, Options{
					Directory: path.ResolveWithContext(ctx, directory),
					Root:      ctx.Directories.Root,
					// the CLI itself, not a project it runs nor an app
					ReadAbove:  path.ReadsAbove(ctx),
					CheckLinks: func(p string) error { return path.CheckInside(ctx, filepath.FromSlash(p)) },
					Columns:    int(columns),
					Out:        out,
				})
				out.flush()
				if running.Err() == nil {
					store.StreamEvent(ctx, streamId, "done", []types.SerializableData{status}, true)
				}
			}()
		},
		Close: func(ctx *types.Context, streamId uint32) {
			stop()
		},
	}
}

// output sends what tsc prints, many small writes, a few milliseconds of it at
// a time.
type output struct {
	mutex   sync.Mutex
	text    strings.Builder
	waiting bool
	send    func(text string)
}

func (o *output) Write(p []byte) (int, error) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.text.Write(p)
	if !o.waiting {
		o.waiting = true
		time.AfterFunc(10*time.Millisecond, o.flush)
	}
	return len(p), nil
}

func (o *output) flush() {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.waiting = false
	if o.text.Len() > 0 {
		o.send(o.text.String())
		o.text.Reset()
	}
}
