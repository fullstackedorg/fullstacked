package bundle

// Transform mode (docs/architecture.md#transform-mode): a context's page is
// served from the project's sources instead of from out/.
//
//	GET /                       generated index.html
//	GET /@fullstacked/entry.js  imports the lib's prelude, then the project's entry
//	GET /@lib/<module>.js       the runtime lib, built once per core (transform-lib.go)
//	GET /@deps/<package>.js     the npm dependencies, built once per lockfile (transform-deps.go)
//	GET /@plugin/<name>/<file>  the outputs of the build plugins
//	GET /@import/<path>         a CSS, JSON or asset file imported by a module
//	GET /<path>.ts(x)           a project module, transformed on request (transform-module.go)
//
// Prepare runs before the page opens: it scans the project from its entry
// (the scan's errors are the check a bundle did), builds the dependencies,
// runs the build plugins and transforms every module it found, so the page's
// requests are answered from memory.

import (
	"errors"
	"fmt"
	"fullstackedorg/fullstacked/internal/fs"
	fspath "fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/plugin"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	esbuild "github.com/evanw/esbuild/pkg/api"
)

// the module the generated page loads: the lib's prelude, then the entry
const TransformEntryPath = "/@fullstacked/entry.js"

// the project's stylesheets, bundled in import order: a bundle's index.css
const TransformStylePath = "/@fullstacked/style.css"

// a worker of a page in transform mode (worker_threads): the lib's
// prelude, then the worker's module, /@fullstacked/worker/<path>
const TransformWorkerPrefix = "/@fullstacked/worker/"

const (
	transformLibPrefix    = "/@lib/"
	transformDepsPrefix   = "/@deps/"
	transformPluginPrefix = "/@plugin/"
	transformImportPrefix = "/@import/"
	transformCSSPrefix    = "/@css/"
)

// the extensions of the files served as modules
var transformModuleExtensions = map[string]bool{
	".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
}

// the state of one project in transform mode, shared by every context that
// runs it (keyed by its directory)
type transformState struct {
	// one prepare at a time, and the dependencies they build
	mu sync.Mutex

	root  string
	place string // where root really is
	entry string // absolute path of the entry point

	// what the page's own builds read (a reload, a module edited since): the
	// project, and the files outside of it that the last prepare read. The one
	// who runs the project decides what it includes, not the project.
	page *reader
	// the one who runs a project nobody prepared
	runner *reader

	prepared bool
	result   EsbuildResult // the last prepare's errors and warnings

	// the project files the scan loaded, to tell when to scan again
	sources map[string]fileStamp

	deps *depsBuild

	// the build plugins' filters, their imports are empty modules, and the
	// context that registered them
	pluginFilters []pluginFilter
	pluginCtx     uint8
	pluginOutputs map[string][]byte // /@plugin/<name>/<file>
	pluginAssets  []string          // in the order a bundle's index.html links them

	// the modules the page will load, preloaded by its HTML
	preloads []string

	// the project's stylesheets (scanResult.style), linked by the page
	style      []byte
	cssSources map[string]bool

	modulesMu sync.Mutex
	modules   map[string]*transformedModule
	// the modules being transformed: a request for one waits for it
	inflight map[string]chan struct{}

	// the lib modules the scan saw imported, preloaded
	libImports []string
}

// Whether prepare transforms the project's modules before it returns (the
// page opens after). The Node host answers the page's requests on its event
// loop, where a request should only read memory; the apps answer them on
// threads: the modules are transformed while the window opens, a request
// for one waits for it. Unknown hosts: before.
var PretransformBeforePage = true

// Whether the page preloads the project's modules and its dependencies, or
// the lib alone. WebKit (the Apple apps, Linux with GTK, Safari on a page of
// the CLI) keeps answering a module it preloaded from its memory, on the next
// pages of the window too and whatever its Cache-Control: a reload would run
// the code from before an edit. Only for the hosts that are always Chromium.
var PreloadModules = false

type fileStamp struct {
	modTime time.Time
	size    int64
}

type pluginFilter struct {
	name string
	data PluginBuildData
}

var (
	transformStatesMu sync.Mutex
	transformStates   = map[string]*transformState{}
)

// The real path of a project directory: esbuild resolves imports to real
// paths (/tmp is /private/tmp on macOS), the containment checks compare
// them with it.
func canonicalRoot(root string) string {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return filepath.Clean(root)
	}
	return real
}

// One state per project: keyed by its real path, so a context that names
// it through a symlink (/data/data is /data/user/0 on Android) finds it. Its
// root stays the path it was first given, as a bundle uses it: the paths
// build plugins get are the ones they would get from a bundle.
func transformStateFor(root string) *transformState {
	root = filepath.Clean(root)
	key := canonicalRoot(root)
	transformStatesMu.Lock()
	defer transformStatesMu.Unlock()
	state, ok := transformStates[key]
	if !ok {
		state = &transformState{
			root:     root,
			place:    key,
			page:     readerOf(root, key),
			modules:  map[string]*transformedModule{},
			inflight: map[string]chan struct{}{},
		}
		transformStates[key] = state
	}
	return state
}

func stampOf(file string) (fileStamp, bool) {
	info, err := os.Stat(file)
	if err != nil {
		return fileStamp{}, false
	}
	return fileStamp{modTime: info.ModTime(), size: info.Size()}, true
}

func errorResult(err error) EsbuildResult {
	return EsbuildResult{Errors: []esbuild.Message{{Text: err.Error()}}}
}

// TransformRoot is the project directory of an entry point (a directory or a
// file in it) and its entry file, the project runs in transform mode from.
func TransformRoot(entryPoint string) (root string, entry string, err error) {
	stats, err := fs.StatsFn(entryPoint)
	if err != nil {
		return "", "", errors.New("entry point not found")
	}
	if stats.IsDir {
		entry, err = findEntryPointInDir(entryPoint)
		if err != nil {
			return "", "", err
		}
		return filepath.Clean(entryPoint), entry, nil
	}
	return filepath.Dir(entryPoint), entryPoint, nil
}

// PrepareTransformFn scans the project of entryPoint, builds its
// dependencies, runs the build plugins registered in ctx and transforms its
// modules. Its errors are the ones a bundle would report.
func PrepareTransformFn(ctx *types.Context, entryPoint string) EsbuildResult {
	if err := fspath.CheckInside(ctx, entryPoint); err != nil {
		return errorResult(err)
	}
	root, entry, err := TransformRoot(entryPoint)
	if err != nil {
		return errorResult(err)
	}

	state := transformStateFor(root)
	state.mu.Lock()
	defer state.mu.Unlock()

	return state.prepare(ctx, readerFor(ctx), entry)
}

// RunTransform tells who runs the project of root in transform mode: it may
// open without a prepare, its page's first request then prepares it.
func RunTransform(ctx *types.Context, root string) {
	state := transformStateFor(root)
	state.mu.Lock()
	defer state.mu.Unlock()
	state.runner = readerFor(ctx)
}

// FULLSTACKED_TRANSFORM_TRACE=1 prints how long each step of a prepare took
var transformTrace = os.Getenv("FULLSTACKED_TRANSFORM_TRACE") != ""

func traceStep(name string, start time.Time) time.Time {
	now := time.Now()
	if transformTrace {
		fmt.Fprintf(os.Stderr, "[transform] %s %.1fms\n", name, float64(now.Sub(start).Microseconds())/1000)
	}
	return now
}

// state.mu is held
func (state *transformState) prepare(pluginCtx *types.Context, reader *reader, entry string) EsbuildResult {
	state.entry = entry
	state.prepared = true

	step := time.Now()
	lib := transformLib()
	step = traceStep("lib", step)
	if len(lib.errors) > 0 {
		state.result = EsbuildResult{Errors: lib.errors}
		return state.result
	}

	scan := state.scan(pluginCtx, reader)
	step = traceStep("scan", step)
	state.result = EsbuildResult{Errors: scan.errors, Warnings: scan.warnings, OutputFiles: []string{}}
	if len(scan.errors) > 0 {
		return state.result
	}
	state.sources = scan.sources
	state.libImports = scan.libs
	state.style = scan.style
	state.cssSources = scan.cssSources

	deps, depsErrors := ensureDeps(state.root, reader, scan.specs, scan.usage, state.deps)
	if len(depsErrors) > 0 {
		state.result.Errors = depsErrors
		return state.result
	}
	state.deps = deps
	outside := []string{}
	for _, spec := range scan.specs {
		if filepath.IsAbs(spec) {
			outside = append(outside, spec)
		}
	}
	page := readerOf(state.root, state.place)
	page.files = reader.filesOf(state.root, outside)
	state.page = page
	step = traceStep("deps", step)

	if pluginCtx != nil {
		state.pluginCtx = pluginCtx.Id
		state.pluginFilters = scan.pluginFilters
		outputs, assets, err := runTransformPlugins(pluginCtx, scan)
		if err != nil {
			state.result.Errors = []esbuild.Message{*err}
			return state.result
		}
		state.pluginOutputs = outputs
		state.pluginAssets = assets
	}

	step = traceStep("plugins", step)
	state.preloads = state.modulePreloads()
	if PretransformBeforePage {
		state.transformAll(state.deps, state.pluginFilters, reader)
	} else {
		go state.transformAll(state.deps, state.pluginFilters, reader)
	}
	traceStep("modules", step)
	return state.result
}

// The page asks again (a reload): the project scans again when one of its
// files changed since, with the build plugins of the context that prepared
// it, if it still runs.
func (state *transformState) refresh() {
	state.mu.Lock()
	defer state.mu.Unlock()

	if !state.prepared {
		reader := state.runner
		if reader == nil {
			reader = state.page
		}
		state.prepare(nil, reader, state.entry)
		return
	}

	if !state.changed() {
		return
	}

	var pluginCtx *types.Context
	if len(state.pluginFilters) > 0 {
		if ctx, ok := store.GetContext(state.pluginCtx); ok && !ctx.Exited {
			pluginCtx = ctx
		}
	}
	filters, outputs, assets := state.pluginFilters, state.pluginOutputs, state.pluginAssets
	state.prepare(pluginCtx, state.page, state.entry)
	if pluginCtx == nil {
		// the plugins are gone: their last outputs stay
		state.pluginFilters, state.pluginOutputs, state.pluginAssets = filters, outputs, assets
	}
}

func (state *transformState) changed() bool {
	for file, stamp := range state.sources {
		current, ok := stampOf(file)
		if !ok || current != stamp {
			return true
		}
	}
	return false
}

// transforms every module the scan found, in parallel, so the page's
// requests are memory reads
func (state *transformState) transformAll(deps *depsBuild, filters []pluginFilter, reader *reader) {
	files := []string{}
	for file := range state.sources {
		if transformModuleExtensions[path.Ext(file)] {
			files = append(files, file)
		}
	}

	work := make(chan string)
	wg := sync.WaitGroup{}
	for i := 0; i < runtime.NumCPU(); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for file := range work {
				state.pretransform(file, deps, filters, reader)
			}
		}()
	}
	for _, file := range files {
		work <- file
	}
	close(work)
	wg.Wait()
}

// ServeTransform answers a request of a page in transform mode. False when
// the path is not one of transform mode's: the router serves it as a static
// file of the project.
func ServeTransform(ctx *types.Context, pathname string) (mimeType string, contents []byte, handled bool) {
	if fspath.CheckInside(ctx, ctx.Directories.Root) != nil {
		return "", nil, false
	}
	state := transformStateFor(ctx.Directories.Root)
	root := state.root

	switch pathname {
	case "/", "/index.html":
		if state.entry == "" {
			_, entry, err := TransformRoot(root)
			if err != nil {
				return "", nil, false
			}
			state.mu.Lock()
			state.entry = entry
			state.mu.Unlock()
		}
		state.refresh()
		return "text/html", state.html(), true
	case TransformEntryPath:
		return "text/javascript", state.entryModule(), true
	case TransformStylePath:
		state.mu.Lock()
		style := state.style
		state.mu.Unlock()
		return "text/css", append([]byte{}, style...), true
	}

	if strings.HasPrefix(pathname, TransformWorkerPrefix) {
		modulePath := "/" + strings.TrimPrefix(pathname, TransformWorkerPrefix)
		file, ok := projectFile(root, modulePath)
		if !ok || !fs.ExistsFn(file) {
			return "", nil, false
		}
		moduleURL, _ := urlOf(root, file)
		return "text/javascript", preludeModule(moduleURL), true
	}

	if strings.HasPrefix(pathname, transformLibPrefix) {
		contents, ok := transformLib().files[pathname]
		return mimeOf(pathname), contents, ok
	}

	if strings.HasPrefix(pathname, transformDepsPrefix) {
		state.mu.Lock()
		deps := state.deps
		state.mu.Unlock()
		if deps == nil {
			return "", nil, false
		}
		contents, ok := deps.files[pathname]
		return mimeOf(pathname), contents, ok
	}

	if strings.HasPrefix(pathname, transformPluginPrefix) {
		state.mu.Lock()
		contents, ok := state.pluginOutputs[pathname]
		state.mu.Unlock()
		return mimeOf(pathname), contents, ok
	}

	if strings.HasPrefix(pathname, transformCSSPrefix) {
		file, ok := projectFile(root, strings.TrimPrefix(pathname, transformCSSPrefix))
		if !ok || !fs.ExistsFn(file) {
			return "", nil, false
		}
		state.mu.Lock()
		filters := state.pluginFilters
		reader := state.page
		state.mu.Unlock()
		return "text/css", cssBundle(root, reader, file, filters), true
	}

	if strings.HasPrefix(pathname, transformImportPrefix) {
		file, ok := projectFile(root, strings.TrimPrefix(pathname, transformImportPrefix))
		if !ok || !fs.ExistsFn(file) {
			return "", nil, false
		}
		// a stylesheet the scan bundled is already in the page's style.css
		state.mu.Lock()
		pageURL, _ := urlOf(root, file)
		inStyle := state.cssSources[pageURL]
		reader := state.page
		state.mu.Unlock()
		if !reader.readsAt(file) {
			return "", nil, false
		}
		if inStyle {
			return "text/javascript", []byte("export default " + jsString(pageURL) + ";\n"), true
		}
		return "text/javascript", importedFileModule(root, file), true
	}

	if transformModuleExtensions[path.Ext(pathname)] {
		file, ok := projectFile(root, pathname)
		if !ok {
			return "", nil, false
		}
		stats, err := fs.StatsFn(file)
		if err != nil || stats.IsDir {
			return "", nil, false
		}
		return "text/javascript", state.module(file).contents, true
	}

	// a file of a hoisted package (a font or an image its CSS points to):
	// the router serves the project's own files only
	if strings.HasPrefix(pathname, "/node_modules/") {
		file, ok := projectFile(root, pathname)
		if _, inside := relInside(root, file); !ok || inside {
			return "", nil, false
		}
		contents, err := fs.ReadFileFn(file)
		if err != nil {
			return "", nil, false
		}
		return mimeOf(pathname), contents, true
	}

	return "", nil, false
}

func mimeOf(pathname string) string {
	ext := path.Ext(pathname)
	switch ext {
	case ".js", ".mjs":
		return "text/javascript"
	case ".css":
		return "text/css"
	}
	mimeType := mime.TypeByExtension(ext)
	if mimeType == "" {
		return "application/octet-stream"
	}
	return mimeType
}

// the file of a page path, false when it is outside of root (../ in any form)
func insideRoot(root string, pathname string) (string, bool) {
	pathname, err := url.PathUnescape(pathname)
	if err != nil {
		return "", false
	}
	pathname = strings.Trim(strings.ReplaceAll(pathname, "\\", "/"), "/")
	if filepath.VolumeName(pathname) != "" {
		return "", false
	}
	joined := filepath.Clean(filepath.Join(root, filepath.FromSlash(pathname)))
	rel, err := filepath.Rel(root, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return joined, true
}

// the file of a page path of the project: a file of root, or, for
// /node_modules/<path> the project doesn't have, the same path in the
// node_modules of the closest folder above root that has it: a package an
// npm workspace hoisted, found where Node's resolution finds it
func projectFile(root string, pathname string) (string, bool) {
	file, ok := insideRoot(root, pathname)
	if !ok {
		return "", false
	}
	rel, _ := filepath.Rel(root, file)
	if !strings.HasPrefix(rel, "node_modules"+string(filepath.Separator)) || fs.ExistsFn(file) {
		return file, true
	}
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		if hoisted := filepath.Join(dir, rel); fs.ExistsFn(hoisted) {
			return hoisted, true
		}
		if filepath.Dir(dir) == dir {
			return file, true
		}
	}
}

// the page path of a file of the project, escaped for an import specifier.
// esbuild resolves files to their real path: a root reached through a
// symlink (/tmp on macOS) is also compared by its real path. A file of a
// hoisted package (projectFile) is under /node_modules/ too.
func urlOf(root string, file string) (string, bool) {
	rel, ok := relInside(root, file)
	if !ok {
		rel, ok = relInside(cachedCanonicalRoot(root), file)
	}
	if !ok {
		if pageURL, ok := hoistedURLOf(root, file); ok {
			return pageURL, true
		}
		return hoistedURLOf(cachedCanonicalRoot(root), file)
	}
	return (&url.URL{Path: "/" + filepath.ToSlash(rel)}).EscapedPath(), true
}

// /node_modules/<path> for a file in the node_modules of a folder above
// root, when that page path leads back to it
func hoistedURLOf(root string, file string) (string, bool) {
	sep := string(filepath.Separator)
	i := strings.LastIndex(file, sep+"node_modules"+sep)
	for i != -1 {
		rel := file[i+1:]
		if dir := file[:i]; dir != "" && !strings.HasPrefix(root+sep, dir+sep) {
			i = strings.LastIndex(file[:i], sep+"node_modules"+sep)
			continue
		}
		pageURL := (&url.URL{Path: "/" + filepath.ToSlash(rel)}).EscapedPath()
		if found, ok := projectFile(root, pageURL); ok && found == file {
			return pageURL, true
		}
		i = strings.LastIndex(file[:i], sep+"node_modules"+sep)
	}
	return "", false
}

func relInside(root string, file string) (string, bool) {
	rel, err := filepath.Rel(root, file)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

var canonicalRoots sync.Map

// canonicalRoot, cached: urlOf asks for every import outside the root
func cachedCanonicalRoot(root string) string {
	if real, ok := canonicalRoots.Load(root); ok {
		return real.(string)
	}
	real := canonicalRoot(root)
	canonicalRoots.Store(root, real)
	return real
}

// The lib's prelude initializes the bridge with a top-level await: a sibling
// import would run before it finished. A module runs once its imports did,
// so the project's entry is imported from the body.
func (state *transformState) entryModule() []byte {
	entryURL, _ := urlOf(state.root, state.entry)
	return preludeModule(entryURL)
}

// globalThis.fullstacked.transform tells the lib the page runs in transform
// mode (worker_threads then wraps its workers' modules the same way)
func preludeModule(moduleURL string) []byte {
	lib := transformLib()
	return []byte("import " + jsString(lib.urls["fullstacked"]) + ";\n" +
		"globalThis.fullstacked.transform = true;\n" +
		"await import(" + jsString(moduleURL) + ");\n")
}

func (state *transformState) html() []byte {
	state.mu.Lock()
	result := state.result
	deps := state.deps
	pluginAssets := state.pluginAssets
	preloads := state.preloads
	style := state.style
	state.mu.Unlock()

	if len(result.Errors) > 0 {
		return errorPage(result.Errors)
	}

	assets := []string{}
	if deps != nil {
		assets = append(assets, deps.css...)
	}
	if len(style) > 0 {
		assets = append(assets, TransformStylePath)
	}
	assets = append(assets, TransformEntryPath)

	doc, err := htmlWithAssets(assets)
	if err != nil {
		return nil
	}
	// every module the page will import, asked for at once instead of
	// one level of imports after the other
	for _, preload := range preloads {
		// the lib never changes while the core runs
		if !PreloadModules && !strings.HasPrefix(preload, transformLibPrefix) {
			continue
		}
		doc.addInHead(`<link rel="modulepreload" href="` + preload + `" />`)
	}
	// the plugins' outputs come after the project's stylesheets, as in a
	// bundle's index.html: a stylesheet a module imports goes before them
	for _, asset := range pluginAssets {
		switch path.Ext(asset) {
		case ".css":
			doc.addInHead(`<link rel="stylesheet" href="` + asset + `" data-fullstacked-plugin="" />`)
		case ".js":
			doc.addInBody(`<script src="` + asset + `" type="module"></script>`)
		}
	}
	return renderDoc(doc)
}

// what a page shows when the project could not be prepared
func errorPage(messages []esbuild.Message) []byte {
	doc, err := newDoc()
	if err != nil {
		return nil
	}
	text := ""
	for _, msg := range messages {
		text += formatMessage(msg) + "\n"
	}
	doc.addInBody(`<pre style="white-space:pre-wrap;color:#b00020;font-family:monospace;padding:16px"></pre>`)
	pre := doc.body.LastChild
	pre.AppendChild(textNode(text))
	return renderDoc(doc)
}

func formatMessage(msg esbuild.Message) string {
	out := "[ERROR] " + msg.Text
	if msg.Location != nil {
		out += "\n  at " + msg.Location.File + ":" + itoa(msg.Location.Line) + ":" + itoa(msg.Location.Column)
		if msg.Location.LineText != "" {
			out += "\n    " + msg.Location.LineText
		}
	}
	return out
}

// the plugins' outputs, by page path, and the ones index.html links
func runTransformPlugins(ctx *types.Context, scan scanResult) (map[string][]byte, []string, *esbuild.Message) {
	outputs := map[string][]byte{}
	assets := []string{}
	plugins := []*types.ContextPlugin{}
	for p := range scan.plugins {
		plugins = append(plugins, p)
	}
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].Id < plugins[j].Id })
	for _, p := range plugins {
		params := scan.plugins[p]
		if len(params.Resolved) == 0 {
			continue
		}
		params.Sources = scan.sourcesRelative
		response, err := plugin.Call(ctx, p.Id, []types.SerializableData{params})
		if err != nil {
			return nil, nil, &esbuild.Message{PluginName: p.Name, Text: err.Error()}
		}
		for i := 0; i+1 < len(response); i += 2 {
			outputName, _ := response[i].Data.(string)
			contents, _ := response[i+1].Data.([]byte)
			pagePath := transformPluginPrefix + url.PathEscape(p.Name) + "/" + strings.TrimLeft(filepath.ToSlash(outputName), "/")
			outputs[pagePath] = contents
			assets = append(assets, pagePath)
		}
	}
	return outputs, assets, nil
}
