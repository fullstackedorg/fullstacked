package bundle

import (
	"errors"
	"fullstackedorg/fullstacked/internal/fs"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	esbuild "github.com/evanw/esbuild/pkg/api"
)

// A reader is what a build may read, for the context that asked for it: the
// files of its root, as for fs. The packages of the folders above are the
// project's too, as for Node: a workspace hoists them there. So are the ones
// npm links in a node_modules folder; no other link is followed outside.
//
// esbuild resolves an import to its real path. The path of a linked package
// alone doesn't tell the project has it: the reader keeps what was imported,
// and looks for the link when a file is outside of everything it knows.
type reader struct {
	// the CLI itself, with the rights of the user who runs it: a monorepo
	// shares its sources and its tsconfig.json above the folder it runs in
	everywhere bool

	mu sync.Mutex
	// the root, as the project names it
	root string
	// folders read whole: the root, where it really is, then the ones links
	// led to
	folders []string
	// files outside of them, one by one (see transformState.page)
	files map[string]bool
	// the paths imported, as the project names them
	imports map[string]bool
}

func readerFor(ctx *types.Context) *reader {
	if path.ReadsAbove(ctx) {
		return &reader{everywhere: true}
	}
	return readerOf(ctx.Directories.Root, ctx.Directories.Places...)
}

// readerOf is the reader of root and where it really is: where it was when
// its context started, not where a link put in its place leads
func readerOf(root string, places ...string) *reader {
	if len(places) == 0 {
		places = []string{canonicalRoot(root)}
	}
	return &reader{
		root:    filepath.Clean(root),
		folders: append([]string{filepath.Clean(root)}, places...),
		files:   map[string]bool{},
		imports: map[string]bool{},
	}
}

func (r *reader) reads(file string) bool {
	if r.everywhere {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.knows(file) || r.linked(file)
}

// readsAt is reads for a file as the project names it, through its links
func (r *reader) readsAt(name string) bool {
	r.imported(name, "")
	return r.reads(canonicalRoot(name))
}

// r.mu held
func (r *reader) knows(file string) bool {
	if r.files[file] {
		return true
	}
	for _, folder := range r.folders {
		if _, ok := relInside(folder, file); ok {
			return true
		}
		for dir := filepath.Dir(folder); ; dir = filepath.Dir(dir) {
			if _, ok := relInside(filepath.Join(dir, "node_modules"), file); ok {
				return true
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	return false
}

// whether file is in a package npm linked: its folder is read from then on.
// r.mu held.
func (r *reader) linked(file string) bool {
	if !slices.Contains(r.folders[1:], canonicalRoot(r.root)) {
		return false // the root is a link now, to no package of the project
	}
	for imported := range r.imports {
		target := ""
		for name := imported; r.knows(name); name = filepath.Dir(name) {
			real, err := filepath.EvalSymlinks(name)
			if err != nil {
				continue // the import has no extension
			}
			if r.knows(real) {
				break
			}
			if isLinkedPackage(name, real) {
				target = real
			}
		}
		if target == "" {
			continue
		}
		if _, ok := relInside(target, file); ok {
			r.folders = append(r.folders, target)
			return true
		}
	}
	return false
}

// npm link and workspaces link folders of packages in node_modules, which may
// be a link itself (shared by the worktrees of a repository)
func isLinkedPackage(name string, real string) bool {
	if !slices.Contains(strings.Split(filepath.ToSlash(name), "/"), "node_modules") {
		return false
	}
	return filepath.Base(real) == "node_modules" || fs.ExistsFn(filepath.Join(real, "package.json"))
}

func (r *reader) imported(specifier string, dir string) {
	names := []string{}
	if filepath.IsAbs(specifier) {
		names = append(names, filepath.Clean(specifier))
	} else if !isBareSpecifier(specifier) {
		names = append(names, filepath.Join(dir, specifier))
	} else {
		parts := strings.Split(specifier, "/")
		name := parts[0]
		if strings.HasPrefix(name, "@") && len(parts) > 1 {
			name += "/" + parts[1]
		}
		for ; ; dir = filepath.Dir(dir) {
			names = append(names, filepath.Join(dir, "node_modules", name))
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, name := range names {
		r.imports[name] = true
	}
}

var errOutside = errors.New("it is outside of the project")

func outsideMessage(specifier string) []esbuild.Message {
	return []esbuild.Message{{Text: "Could not resolve \"" + specifier + "\": " + errOutside.Error()}}
}

// build is esbuild.Build, refusing the files r doesn't read
func (r *reader) build(options esbuild.BuildOptions) esbuild.BuildResult {
	if r.everywhere {
		return esbuild.Build(options)
	}

	options.Plugins = append([]esbuild.Plugin{{
		Name: "fullstacked-reader",
		Setup: func(build esbuild.PluginBuild) {
			build.OnResolve(esbuild.OnResolveOptions{Filter: ".*"}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
				if args.ResolveDir != "" && (args.Namespace == "file" || args.Namespace == "") {
					r.imported(args.Path, args.ResolveDir)
				}
				return esbuild.OnResolveResult{}, nil
			})
			build.OnLoad(esbuild.OnLoadOptions{Filter: ".*", Namespace: "file"}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
				if !r.reads(args.Path) {
					return esbuild.OnLoadResult{Errors: []esbuild.Message{{
						Text: "Could not read \"" + args.Path + "\": " + errOutside.Error(),
					}}}, nil
				}
				if options.Sourcemap != esbuild.SourceMapNone && transformModuleExtensions[filepath.Ext(args.Path)] {
					return withoutSourceMapOutside(args.Path)
				}
				return esbuild.OnLoadResult{}, nil
			})
		},
	}}, options.Plugins...)

	result := esbuild.Build(options)
	r.withoutContents(result.Errors, options.AbsWorkingDir)
	r.withoutContents(result.Warnings, options.AbsWorkingDir)
	return result
}

var (
	sourceMapComment = regexp.MustCompile(`[#@]\s*sourceMappingURL=(\S*)`)
	// in the file, or next to it
	sourceMapInside = regexp.MustCompile(`^(data:|(\./)?[\w.-]+$)`)
)

// esbuild reads the source map a module points to by itself, wherever it is.
// The last comment counts: an empty map after one that leads elsewhere.
func withoutSourceMapOutside(file string) (esbuild.OnLoadResult, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return esbuild.OnLoadResult{}, nil // esbuild tells why
	}
	contents := string(data)
	comments := sourceMapComment.FindAllStringSubmatch(contents, -1)
	if len(comments) == 0 || sourceMapInside.MatchString(comments[len(comments)-1][1]) {
		return esbuild.OnLoadResult{}, nil
	}
	contents += "\n//# sourceMappingURL=data:application/json,{}\n"
	return esbuild.OnLoadResult{Contents: &contents, Loader: esbuild.LoaderDefault}, nil
}

// esbuild reads tsconfig.json and package.json files by itself, above the
// project too, and quotes the ones it can't parse
func (r *reader) withoutContents(messages []esbuild.Message, workingDir string) {
	if workingDir == "" {
		workingDir, _ = os.Getwd()
	}
	outside := func(location *esbuild.Location) bool {
		if location == nil || (location.Namespace != "" && location.Namespace != "file") {
			return false
		}
		file := location.File
		if !filepath.IsAbs(file) {
			file = filepath.Join(workingDir, file)
		}
		return !r.reads(file)
	}
	for i := range messages {
		msg := &messages[i]
		if outside(msg.Location) {
			msg.Text = "Could not read this file, " + errOutside.Error()
			msg.Location.LineText = ""
			msg.Location.Suggestion = ""
			msg.Notes = nil
		}
		for j := range msg.Notes {
			if outside(msg.Notes[j].Location) {
				msg.Notes[j].Location.LineText = ""
				msg.Notes[j].Location.Suggestion = ""
			}
		}
	}
}

// The files outside of the project that the modules at these paths load, the
// packages they import aside.
func (r *reader) filesOf(root string, modules []string) map[string]bool {
	files := map[string]bool{}
	if len(modules) == 0 {
		return files
	}
	mu := sync.Mutex{}
	r.build(esbuild.BuildOptions{
		EntryPoints:   modules,
		Bundle:        true,
		Packages:      esbuild.PackagesExternal,
		Write:         false,
		AbsWorkingDir: root,
		Outdir:        filepath.Join(root, "out"),
		Loader:        transformLoaders(),
		Plugins: []esbuild.Plugin{{
			Name: "fullstacked-files",
			Setup: func(build esbuild.PluginBuild) {
				build.OnLoad(esbuild.OnLoadOptions{Filter: ".*", Namespace: "file"}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
					mu.Lock()
					files[args.Path] = true
					mu.Unlock()
					return esbuild.OnLoadResult{}, nil
				})
			},
		}},
	})
	return files
}
