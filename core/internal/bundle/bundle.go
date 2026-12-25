package bundle

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/internal/fs"
	fspath "fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/plugin"
	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	esbuild "github.com/evanw/esbuild/pkg/api"
)

//go:embed lib
var lib embed.FS

var libModules = map[string]string{
	"agent":               "/lib/agent/index.ts",
	"auth":                "/lib/auth/index.ts",
	"assert":              "/lib/assert/index.ts",
	"async_hooks":         "/lib/unavailable/index.ts",
	"buffer":              "/lib/buffer/index.ts",
	"bundle":              "/lib/bundle/index.ts",
	"child_process":       "/lib/unavailable/index.ts",
	"console":             "/lib/console/index.ts",
	"constants":           "/lib/constants/index.ts",
	"contexts":            "/lib/contexts/index.ts",
	"config":              "/lib/config/index.ts",
	"crypto":              "/lib/crypto/index.ts",
	"diagnostics_channel": "/lib/diagnostics_channel/index.ts",
	"dgram":               "/lib/dgram/index.ts",
	"dns":                 "/lib/dns/index.ts",
	"dns/promises":        "/lib/dns/promises.ts",
	"events":              "/lib/events/index.ts",
	"fetch":               "/lib/fetch/index.ts",
	"fs":                  "/lib/fs/index.ts",
	"fs/promises":         "/lib/fs/promises.ts",
	"fullstacked":         "/lib/fullstacked/index.ts",
	"git":                 "/lib/git/index.ts",
	"http":                "/lib/http/index.ts",
	"http2":               "/lib/http2/index.ts",
	"https":               "/lib/https/index.ts",
	"module":              "/lib/unavailable/index.ts",
	"net":                 "/lib/net/index.ts",
	"os":                  "/lib/os/index.ts",
	"packages":            "/lib/packages/index.ts",
	"path":                "/lib/path/index.ts",
	"parentWindow":        "/lib/parentWindow/index.ts",
	"perf_hooks":          "/lib/perf_hooks/index.ts",
	"pin":                 "/lib/pin/index.ts",
	"plugin":              "/lib/plugin/index.ts",
	"process":             "/lib/process/index.ts",
	"querystring":         "/lib/querystring/index.ts",
	"readline":            "/lib/readline/index.ts",
	"readline/promises":   "/lib/readline/promises.ts",
	"run":                 "/lib/run/index.ts",
	"stream":              "/lib/stream/index.ts",
	"stream/consumers":    "/lib/stream/consumers.ts",
	"stream/promises":     "/lib/stream/promises.ts",
	"stream/web":          "/lib/stream/web.ts",
	"string_decoder":      "/lib/string_decoder/index.ts",
	"sqlite":              "/lib/unavailable/index.ts",
	"timers":              "/lib/timers/index.ts",
	"timers/promises":     "/lib/timers/promises.ts",
	"tls":                 "/lib/tls/index.ts",
	"tunnel":              "/lib/tunnel/index.ts",
	"typescript":          "/lib/typescript/index.ts",
	"tty":                 "/lib/tty/index.ts",
	"url":                 "/lib/url/index.ts",
	"util":                "/lib/util/index.ts",
	"util/types":          "/lib/util/types.ts",
	"vm":                  "/lib/unavailable/index.ts",
	"v8":                  "/lib/unavailable/index.ts",
	"worker_threads":      "/lib/worker_threads/index.ts",
	"websocket":           "/lib/websocket/index.ts",
	"zlib":                "/lib/zlib/index.ts",

	"test": "/lib/test/index.ts",
}

// Lib modules reached only as fullstacked/<name>: their bare names are npm
// packages a project may use itself (import ts from "typescript").
var libPrefixOnly = map[string]bool{
	"agent":      true,
	"typescript": true,
}

// https://github.com/evanw/esbuild/blob/main/pkg/api/api_impl.go#L502
var BundleExtensions = []string{".tsx", ".ts", ".jsx", ".js"}

type BundleFn = uint8

const (
	EsbuildVersion     BundleFn = 0
	BundleDir          BundleFn = 1
	BundleFile         BundleFn = 2
	BuilderTailwindCSS BundleFn = 3
	BuilderSASS        BundleFn = 4
	PrepareTransform   BundleFn = 5
)

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	switch header.Fn {
	case EsbuildVersion:
		response.Type = types.CoreResponseData
		response.Data = EsbuildVersionFn()
		return nil
	case BundleDir:
		entryPoint := ctx.Directories.Root
		if len(data) >= 1 {
			var err error
			entryPoint, err = fspath.Follow(ctx, data[0].Data.(string))
			if err != nil {
				return err
			}
		}
		production := false
		if len(data) >= 2 {
			production, _ = data[1].Data.(bool)
		}

		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				result := BundleDirFn(ctx, entryPoint, production)
				store.StreamEvent(ctx, streamId, "result", []types.SerializableData{result}, true)
			},
		}
		return nil
	case BundleFile:
		entryPoint := ctx.Directories.Root
		if len(data) >= 1 {
			var err error
			entryPoint, err = fspath.Follow(ctx, data[0].Data.(string))
			if err != nil {
				return err
			}
		}

		// in memory: served once at a path next to the file, nothing written
		// (fullstacked --file, see memory-file.go)
		inMemory := len(data) >= 2 && data[1].Type == types.BOOLEAN && data[1].Data.(bool)

		var result EsbuildResult
		if inMemory && len(data) >= 3 {
			result = BundleTextInMemoryFn(ctx, entryPoint, data[2].Data.(string))
		} else if inMemory {
			result = BundleFileInMemoryFn(ctx, entryPoint)
		} else {
			result = BundleFileFn(ctx, entryPoint)
		}
		response.Type = types.CoreResponseData
		response.Data = result
		return nil
	case PrepareTransform:
		entryPoint := ctx.Directories.Root
		if len(data) >= 1 {
			var err error
			entryPoint, err = fspath.Follow(ctx, data[0].Data.(string))
			if err != nil {
				return err
			}
		}

		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				result := PrepareTransformFn(ctx, entryPoint)
				store.StreamEvent(ctx, streamId, "result", []types.SerializableData{result}, true)
			},
		}
		return nil
	}

	return errors.New("unknown bundle function")
}

func findEntryPointInDir(dir string) (string, error) {
	for _, f := range BundleExtensions {
		if fs.ExistsFn(path.Join(dir, "index"+f)) {
			return path.Join(dir, "index"+f), nil
		}
	}

	return "", errors.New("no entry point found in directory: " + dir)
}

func EsbuildVersionFn() string {
	bi, _ := debug.ReadBuildInfo()

	for _, dep := range bi.Deps {
		if strings.HasSuffix(dep.Path, "esbuild") {
			return dep.Version
		}
	}

	return ""
}

// FullStackedVersion is the version.json written in the lib at build time,
// read from the embedded lib so it reports the running core's version
var FullStackedVersion = sync.OnceValue(func() map[string]string {
	version := map[string]string{}
	contents, err := lib.ReadFile("lib/process/version.json")
	if err == nil {
		json.Unmarshal(contents, &version)
	}
	return version
})

type EsbuildResult struct {
	OutputFiles []string
	Errors      []esbuild.Message
	Warnings    []esbuild.Message
}

var bundleBase = []byte("import \"fullstacked\";\n")

func prepareBundleStdin(ctx *types.Context, entryPoint string) (esbuild.StdinOptions, error) {
	stdin := esbuild.StdinOptions{}

	// check if passed entry exists
	exists := fs.ExistsFn(entryPoint)
	if !exists {
		return stdin, errors.New("entry point not found")
	}

	// lets gets stats for "isDir"
	stats, err := fs.StatsFn(entryPoint)
	if err != nil {
		return stdin, errors.New("failed to stats: " + entryPoint)
	}

	// is a directory, lets find an entry point
	if stats.IsDir {
		foundEntrypoint, err := findEntryPointInDir(entryPoint)
		if err != nil {
			return stdin, err
		}
		entryPoint = foundEntrypoint
	}

	if err := fspath.CheckInside(ctx, entryPoint); err != nil {
		return stdin, err
	}

	// read the entry point
	contents, err := fs.ReadFileFn(entryPoint)
	if err != nil {
		return stdin, errors.New("failed to read file: " + entryPoint)
	}

	return bundleStdin(entryPoint, contents)
}

// bundleStdin is the entry point file, whose text is contents
func bundleStdin(file string, contents []byte) (esbuild.StdinOptions, error) {
	contents, err := serialization.MergeBuffers(bundleBase, contents)
	if err != nil {
		return esbuild.StdinOptions{}, errors.New("failed to merge buffers: " + file)
	}

	loader := esbuild.LoaderJS
	switch path.Ext(file) {
	case ".ts":
		loader = esbuild.LoaderTS
	case ".tsx":
		loader = esbuild.LoaderTSX
	case ".jsx":
		loader = esbuild.LoaderJSX
	}

	return esbuild.StdinOptions{
		Contents:   string(contents),
		Sourcefile: file,
		ResolveDir: filepath.Dir(file),
		Loader:     loader,
	}, nil
}

func prepareBundleOptions(ctx *types.Context, entryPoint string) (esbuild.BuildOptions, error) {
	stdin, err := prepareBundleStdin(ctx, entryPoint)
	return bundleOptions(stdin), err
}

// bundleOptions are the options every bundle has
func bundleOptions(stdin esbuild.StdinOptions) esbuild.BuildOptions {
	return esbuild.BuildOptions{
		Format:    esbuild.FormatESModule,
		Bundle:    true,
		Sourcemap: esbuild.SourceMapNone,
		Write:     false,
		Plugins:   esbuildPluginsLib,
		Stdin:     &stdin,
	}
}

// productionOptions is what `fullstacked --build` adds: libraries that branch on
// process.env.NODE_ENV (React, React DOM) take their production build, and the
// output is minified. Development bundles keep the defaults, and their warnings.
func productionOptions(buildOptions *esbuild.BuildOptions) {
	if buildOptions.Define == nil {
		buildOptions.Define = map[string]string{}
	}
	buildOptions.Define["process.env.NODE_ENV"] = `"production"`
	buildOptions.MinifyWhitespace = true
	buildOptions.MinifyIdentifiers = true
	buildOptions.MinifySyntax = true
}

type PluginBuildData struct {
	Filter string    `json:"filter"`
	Ext    *[]string `json:"ext"`
}

type PluginResolvedFile struct {
	Importer    string `json:"importer"`
	Path        string `json:"path"`
	ResolvedDir string `json:"resolvedDir"`
}

type PluginParams struct {
	Sources  []string             `json:"sources"`
	Resolved []PluginResolvedFile `json:"resolved"`
}

type BuildPluginOutputFile struct {
	OutputName string `json:"outputName"`
	Contents   []byte `json:"contents"`
}

// writeOutput writes a file of a build. A plugin of the project names its
// outputs, and links may change while it works on them.
func writeOutput(ctx *types.Context, file string, contents []byte) error {
	if err := fspath.CheckInside(ctx, file); err != nil {
		return err
	}
	fs.WriteFileFn(file, contents)
	return nil
}

// bundle a directory into a bundled html file
// you can still pass then main entrypoint as param
// ie.  [ . | index.ts ] 	-> /out/index.ts.js
//
//	-> /out/index.ts.css
//	-> /out/index.ts.tailwind.css
//	-> /out/index.html
//	-> /out/image-xyz.png
func BundleDirFn(ctx *types.Context, entryPoint string, production bool) EsbuildResult {
	buildOptions, err := prepareBundleOptions(ctx, entryPoint)
	if production {
		productionOptions(&buildOptions)
	}
	if err != nil {
		return EsbuildResult{
			Errors: []esbuild.Message{
				{
					Text: err.Error(),
				},
			},
		}
	}

	// extra loaders for images
	buildOptions.Loader = map[string]esbuild.Loader{
		".png":  esbuild.LoaderFile,
		".jpg":  esbuild.LoaderFile,
		".jpeg": esbuild.LoaderFile,
		".gif":  esbuild.LoaderFile,
		".svg":  esbuild.LoaderFile,
	}

	// setup outdir
	buildOptions.Outdir = filepath.Join(filepath.Dir(buildOptions.Stdin.Sourcefile), "out")

	// prepare plugins
	plugins, err := addContextBuildPluginsToBuildOptions(ctx, &buildOptions)
	if err != nil {
		return EsbuildResult{
			Errors: []esbuild.Message{
				{
					Text: err.Error(),
				},
			},
		}
	}

	// catch all source files
	sourceFiles := []string{buildOptions.Stdin.Sourcefile}
	addCatchAllSourceFilePlugin(&buildOptions, &sourceFiles)

	result := readerFor(ctx).build(buildOptions)

	esbuildResult := EsbuildResult{
		Errors:      result.Errors,
		Warnings:    result.Warnings,
		OutputFiles: []string{}, // relative to ctx root
	}

	// relative to outdir
	htmlAssets := []string{}

	if len(result.Errors) == 0 {
		if err := fspath.CheckParentInside(ctx, buildOptions.Outdir); err != nil {
			return errorResult(err)
		}
		if fs.ExistsFn(buildOptions.Outdir) {
			err := fs.RmFn(buildOptions.Outdir)
			if err != nil {
				return EsbuildResult{
					Errors: []esbuild.Message{
						{
							Text: err.Error(),
						},
					},
				}
			}
		}

		err = fs.MkdirFn(buildOptions.Outdir)
		if err != nil {
			return EsbuildResult{
				Errors: []esbuild.Message{
					{
						Text: err.Error(),
					},
				},
			}
		}

		entrypointBaseName := filepath.Base(buildOptions.Stdin.Sourcefile)

		// update source files to be relative to ctx root
		for i, source := range sourceFiles {
			sourceFiles[i] = fspath.RelativeToCwd(ctx, source)
		}

		// update esbuild output paths
		for _, file := range result.OutputFiles {
			if strings.HasPrefix(filepath.Base(file.Path), "stdin") {
				file.Path = filepath.Join(filepath.Dir(file.Path), entrypointBaseName+filepath.Ext(file.Path))
			}
			if err := writeOutput(ctx, file.Path, file.Contents); err != nil {
				return errorResult(err)
			}

			// relative to build dir
			pathRel, _ := filepath.Rel(buildOptions.Outdir, file.Path)
			htmlAssets = append(htmlAssets, pathRel)

			// relative to ctx root dir
			esbuildResult.OutputFiles = append(esbuildResult.OutputFiles, fspath.RelativeToRoot(ctx, file.Path))
		}

		// process plugins
		for p, params := range plugins {
			if len(params.Resolved) == 0 {
				continue
			}

			params.Sources = sourceFiles
			response, err := plugin.Call(ctx, p.Id, []types.SerializableData{params})

			if err != nil {
				return EsbuildResult{
					Errors: []esbuild.Message{
						{
							ID:         fmt.Sprintf("plugin:%d", p.Id),
							PluginName: p.Name,
							Text:       err.Error(),
						},
					},
				}
			}

			// the reponse is in the form of : ["outputName1", "contents1", "outputName2", "contents2", ... ]
			// we need to process them in pairs
			for i := 0; i < len(response); i += 2 {
				outputName := response[i].Data.(string)
				contents := response[i+1].Data.([]byte)

				outputFilePath := filepath.Join(buildOptions.Outdir, outputName)
				if err := writeOutput(ctx, outputFilePath, contents); err != nil {
					return errorResult(err)
				}

				htmlAssets = append(htmlAssets, outputName)
				esbuildResult.OutputFiles = append(esbuildResult.OutputFiles, fspath.RelativeToRoot(ctx, outputFilePath))
			}
		}

		// files must be relative to out directory
		html, _ := generateIndexHTML(htmlAssets)
		if err := writeOutput(ctx, filepath.Join(buildOptions.Outdir, "index.html"), html); err != nil {
			return errorResult(err)
		}
		indexHTMLPathRel := fspath.RelativeToRoot(ctx, path.Join(buildOptions.Outdir, "index.html"))
		esbuildResult.OutputFiles = append(esbuildResult.OutputFiles, indexHTMLPathRel)
	}

	return esbuildResult
}

// bundle a file into a single bundled file
// ie. index.ts -> index.ts.js
func BundleFileFn(ctx *types.Context, entryPoint string) EsbuildResult {
	buildOptions, err := prepareBundleOptions(ctx, entryPoint)
	if err != nil {
		return EsbuildResult{
			Errors: []esbuild.Message{
				{
					Text: err.Error(),
				},
			},
		}
	}

	buildOptions.Outfile = buildOptions.Stdin.Sourcefile + ".js"

	result := readerFor(ctx).build(buildOptions)

	esbuildResult := EsbuildResult{
		Errors:      result.Errors,
		Warnings:    result.Warnings,
		OutputFiles: []string{},
	}

	if len(result.Errors) == 0 {
		for i := range result.OutputFiles {
			if err := writeOutput(ctx, result.OutputFiles[i].Path, result.OutputFiles[i].Contents); err != nil {
				return errorResult(err)
			}
			pathRel := fspath.RelativeToCwd(ctx, result.OutputFiles[i].Path)
			esbuildResult.OutputFiles = append(esbuildResult.OutputFiles, pathRel)
		}
	}

	return esbuildResult
}

var esbuildPluginsLib = []esbuild.Plugin{
	{
		Name: "lib",
		Setup: func(build esbuild.PluginBuild) {
			// catch lib modules
			build.OnResolve(esbuild.OnResolveOptions{Filter: ".*"}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
				// ignore .node files
				if strings.HasSuffix(args.Path, ".node") {
					return esbuild.OnResolveResult{
						External: true,
					}, nil
				}

				// node:fs, process/, fullstacked/git => fs, process, git
				name, isLibModule := libModuleName(args.Path)
				if !isLibModule {
					return esbuild.OnResolveResult{}, nil
				}
				args.Path = name
				libModulePath := libModules[name]

				// require() gets what Node's require gets, see libRequireAdapter
				if args.Kind == esbuild.ResolveJSRequireCall && libRequireDefault[args.Path] {
					return esbuild.OnResolveResult{
						Namespace: "lib-require",
						Path:      libModulePath,
					}, nil
				}

				return esbuild.OnResolveResult{
					Namespace: "lib",
					Path:      libModulePath,
				}, nil
			})

			// the module an adapter requires
			build.OnResolve(esbuild.OnResolveOptions{Namespace: "lib-require", Filter: ".*"}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
				return esbuild.OnResolveResult{
					Path:      args.Path,
					Namespace: "lib",
				}, nil
			})

			build.OnLoad(esbuild.OnLoadOptions{Namespace: "lib-require", Filter: ".*"}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
				contents := libRequireAdapter(args.Path)
				return esbuild.OnLoadResult{
					Loader:   esbuild.LoaderJS,
					Contents: &contents,
				}, nil
			})

			pwd, _ := os.Getwd()

			// resolve relative import in lib modules
			build.OnResolve(esbuild.OnResolveOptions{Namespace: "lib", Filter: ".*"}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
				if !strings.HasPrefix(args.ResolveDir, "/") {
					dir, _ := filepath.Rel(pwd, args.ResolveDir)
					args.ResolveDir = "/" + filepath.ToSlash(dir)
				}

				Path := path.Join(args.ResolveDir, args.Path)
				return esbuild.OnResolveResult{
					Path:      Path,
					Namespace: "lib",
				}, nil
			})

			// load files from embed
			build.OnLoad(esbuild.OnLoadOptions{Namespace: "lib", Filter: ".*"}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
				contents, _ := lib.ReadFile(args.Path[1:])
				str := string(contents)
				ext := path.Ext(args.Path)
				loader := esbuild.LoaderJS
				switch ext {
				case ".ts":
					loader = esbuild.LoaderTS
				case ".tsx":
					loader = esbuild.LoaderTSX
				case ".jsx":
					loader = esbuild.LoaderJSX
				case ".json":
					loader = esbuild.LoaderJSON
				}
				return esbuild.OnLoadResult{
					Loader:     loader,
					Contents:   &str,
					ResolveDir: path.Dir(args.Path),
				}, nil
			})
		},
	},
}

// The lib modules that export "module.exports" (see libRequireAdapter).
// Only these go through the adapter: an adapter is evaluated once, and a
// module required while it is still initializing (a CommonJS shim bundle
// requiring its own module name) would be cached half-built.
var libRequireDefault = map[string]bool{
	"assert":              true,
	"buffer":              true,
	"constants":           true,
	"diagnostics_channel": true,
	"events":              true,
	"querystring":         true,
	"stream":              true,
	"string_decoder":      true,
	"util":                true,
	"util/types":          true,
}

// A lib module written in TypeScript is an ES module: required, esbuild
// hands out its namespace object, where Node's require of a built-in gives
// the module itself (events: the EventEmitter function, assert: the assert
// function). A module that exports "module.exports" (Node's own convention
// for require of an ES module) is required as that value, any other as its
// namespace, as before.
func libRequireAdapter(libModulePath string) string {
	path, _ := json.Marshal(libModulePath)
	return "var m = require(" + string(path) + ");\n" +
		"module.exports = m && m[\"module.exports\"] !== undefined ? m[\"module.exports\"] : m;\n"
}

func addCatchAllSourceFilePlugin(buildOptions *esbuild.BuildOptions, sourceFiles *[]string) {
	var mu sync.Mutex
	buildOptions.Plugins = append(buildOptions.Plugins, esbuild.Plugin{
		Name: "catch-all-source-files",
		Setup: func(build esbuild.PluginBuild) {
			build.OnLoad(esbuild.OnLoadOptions{Filter: ".*"}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
				if !strings.Contains(args.Path, "node_modules") {
					mu.Lock()
					*sourceFiles = append(*sourceFiles, args.Path)
					mu.Unlock()
				}
				return esbuild.OnLoadResult{}, nil
			})
		},
	})
}

func addContextBuildPluginsToBuildOptions(
	ctx *types.Context,
	buildOptions *esbuild.BuildOptions,
) (map[*types.ContextPlugin]*PluginParams, error) {

	// catch all imports for build plugins
	mu := &sync.Mutex{}
	buildPlugins := map[*types.ContextPlugin]*PluginParams{}

	for _, plugin := range plugin.GetPluginsOfTypes(ctx, types.PluginTypeBuild) {

		pluginData := PluginBuildData{}
		err := json.Unmarshal(plugin.Data.Data, &pluginData)
		if err != nil {
			return nil, errors.New("build plugin [" + plugin.Name + "] is misconfigured, needs onResolve filter")
		}

		// catch all imports for build plugins
		params := PluginParams{
			Resolved: []PluginResolvedFile{},
		}
		mu.Lock()
		buildPlugins[plugin] = &params
		mu.Unlock()

		namespace := "build-plugin-" + plugin.Name
		var pluginMu sync.Mutex

		buildOptions.Plugins = append(buildOptions.Plugins, esbuild.Plugin{
			Name: plugin.Name,
			Setup: func(build esbuild.PluginBuild) {
				build.OnResolve(esbuild.OnResolveOptions{
					Filter: pluginData.Filter,
				}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {

					if pluginData.Ext != nil {
						shouldInclude := false
						for _, ext := range *pluginData.Ext {
							if strings.HasSuffix(args.Importer, ext) {
								shouldInclude = true
								break
							}
						}

						if !shouldInclude {
							return esbuild.OnResolveResult{}, nil
						}
					}

					pluginMu.Lock()
					params.Resolved = append(params.Resolved, PluginResolvedFile{
						Importer:    fspath.RelativeToCwd(ctx, args.Importer),
						Path:        args.Path,
						ResolvedDir: fspath.RelativeToCwd(ctx, args.ResolveDir),
					})
					pluginMu.Unlock()

					return esbuild.OnResolveResult{
						Path:      args.Path,
						Namespace: namespace,
					}, nil
				})

				str := ""

				build.OnLoad(esbuild.OnLoadOptions{Namespace: namespace, Filter: ".*"}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
					return esbuild.OnLoadResult{
						Loader:   esbuild.LoaderEmpty,
						Contents: &str,
					}, nil
				})

			},
		})
	}

	return buildPlugins, nil
}
