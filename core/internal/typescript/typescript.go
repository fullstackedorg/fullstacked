// Package typescript is TypeScript's compiler, compiled into the core from the
// core/typescript submodule (microsoft/TypeScript, locked on a stable release),
// and the fullstacked/typescript module. core/build/typescript/link.mjs must
// have run before the core builds.
package typescript

import (
	"bytes"
	"context"
	"io"

	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"

	ts "github.com/microsoft/TypeScript/tsc/cmd/fullstacked"
)

// The TypeScript module (fullstacked/typescript).
type TypescriptFn = uint8

const (
	// the TypeScript version in the core, e.g. "7.1.2"
	Version TypescriptFn = 0
	// run tsc (directory, args): a TscResult
	Tsc TypescriptFn = 1
)

type TscResult struct {
	// tsc's exit status: 0 when the project has no errors
	Status int `json:"status"`
	// what tsc printed
	Output string `json:"output"`
}

// CompilerVersion is the TypeScript version in the core, e.g. "7.1.2".
func CompilerVersion() string {
	return ts.Version()
}

// Run runs `tsc args...` in directory, writing what tsc prints to out, and
// returns tsc's exit status: 0 when the project has no errors.
func Run(ctx context.Context, directory string, args []string, out io.Writer) int {
	return ts.Tsc(ctx, args, ts.Options{
		Directory: directory,
		Stdout:    out,
		Stderr:    out,
	})
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	response.Type = types.CoreResponseData

	switch header.Fn {
	case Version:
		response.Data = CompilerVersion()
	case Tsc:
		directory := ctx.Directories.Root
		if len(data) > 0 {
			if d, ok := data[0].Data.(string); ok && d != "" {
				directory = path.ResolveWithContext(ctx, d)
			}
		}
		args := []string{}
		for i := 1; i < len(data); i++ {
			if s, ok := data[i].Data.(string); ok {
				args = append(args, s)
			}
		}
		out := &bytes.Buffer{}
		status := Run(context.Background(), directory, args, out)
		response.Data = TscResult{Status: status, Output: out.String()}
	}

	return nil
}
