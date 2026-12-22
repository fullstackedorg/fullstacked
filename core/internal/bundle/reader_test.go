package bundle

import (
	"encoding/base64"
	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/types"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	esbuild "github.com/evanw/esbuild/pkg/api"
)

// a folder with the files, and a context whose root is one of its folders
func writeWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	workspace := t.TempDir()
	for name, contents := range files {
		writeIn(t, workspace, name, contents)
	}
	return workspace
}

func writeIn(t *testing.T, folder string, name string, contents string) {
	t.Helper()
	file := filepath.Join(folder, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

// a project that runs: its own context, not the CLI's
func projectCtx(root string) *types.Context {
	return &types.Context{Id: 201, Directories: types.ContextDirectories{Root: root, Build: filepath.Join(root, "out")}}
}

func cliCtx(root string) *types.Context {
	ctx := projectCtx(root)
	ctx.Host = true
	return ctx
}

func texts(messages []esbuild.Message) string {
	all := ""
	for _, msg := range messages {
		all += formatMessage(msg) + "\n"
		for _, note := range msg.Notes {
			all += note.Text + "\n"
			if note.Location != nil {
				all += note.Location.LineText + "\n"
			}
		}
	}
	return all
}

// what a bundle of file holds, its errors
func bundled(t *testing.T, ctx *types.Context, file string) (string, string) {
	t.Helper()
	entry := filepath.Join(ctx.Directories.Root, filepath.FromSlash(file))
	result := BundleFileFn(ctx, entry)
	if len(result.Errors) > 0 {
		return "", texts(result.Errors) + texts(result.Warnings)
	}
	contents, err := os.ReadFile(entry + ".js")
	if err != nil {
		t.Fatal(err)
	}
	return string(contents), texts(result.Warnings)
}

const outsideText = "outside of the project"

func TestBundleStaysInTheProject(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"other.json":      `{"token":"SECRET"}`,
		"other.ts":        `export default "SECRET";`,
		"other.css":       `.SECRET {}`,
		"other.png":       `SECRET`,
		"app/json.ts":     `import s from "../other.json"; console.log(s.token);`,
		"app/module.ts":   `import s from "../other"; console.log(s);`,
		"app/dynamic.ts":  `import("../other").then(console.log);`,
		"app/require.js":  `console.log(require("../other.json"));`,
		"app/css.ts":      `import "./style.css";`,
		"app/style.css":   `@import "../other.css";`,
		"app/inside.ts":   `import s from "./src/deep"; console.log(s);`,
		"app/src/deep.ts": `export { default } from "../data.json";`,
		"app/data.json":   `"INSIDE"`,
	})
	absolute := filepath.ToSlash(filepath.Join(workspace, "other.json"))
	writeIn(t, workspace, "app/absolute.ts", `import s from "`+absolute+`"; console.log(s.token);`)
	root := filepath.Join(workspace, "app")

	for _, file := range []string{"json.ts", "module.ts", "dynamic.ts", "require.js", "css.ts", "absolute.ts"} {
		contents, errs := bundled(t, projectCtx(root), file)
		if !strings.Contains(errs, outsideText) || strings.Contains(contents+errs, "SECRET") {
			t.Errorf("%s reads above the project: %s", file, errs)
		}
		if _, errs := bundled(t, cliCtx(root), file); errs != "" {
			t.Errorf("%s: the CLI reads above its folder: %s", file, errs)
		}
	}
	if contents, errs := bundled(t, projectCtx(root), "inside.ts"); !strings.Contains(contents, "INSIDE") {
		t.Errorf("a file of the project: %s", errs)
	}

	// the other ways to bundle
	writeIn(t, root, "index.ts", `import s from "../other.json"; console.log(s.token);`)
	entry := filepath.Join(root, "index.ts")
	for name, result := range map[string]EsbuildResult{
		"directory": BundleDirFn(projectCtx(root), root, false),
		"memory":    BundleFileInMemoryFn(projectCtx(root), entry),
		"transform": PrepareTransformFn(projectCtx(root), root),
	} {
		if errs := texts(result.Errors); !strings.Contains(errs, outsideText) {
			t.Errorf("%s reads above the project: %s", name, errs)
		}
	}

	// an app's shell too: only the CLI reads above its folder
	process.Packaged = true
	defer func() { process.Packaged = false }()
	if _, errs := bundled(t, cliCtx(root), "json.ts"); !strings.Contains(errs, outsideText) {
		t.Errorf("an app reads above its folder: %s", errs)
	}
}

// a tsconfig.json above the project applies, what it holds isn't shown
func TestBundleErrorsShowNothingAboveTheProject(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"settings":          `TOKEN=SECRET`,
		"app/tsconfig.json": `{"extends":"../settings"}`,
		"app/index.ts":      `import "./other";`,
		"app/other.ts":      `console.log(1);`,
	})
	_, messages := bundled(t, projectCtx(filepath.Join(workspace, "app")), "index.ts")
	if messages == "" || strings.Contains(messages, "SECRET") || strings.Contains(messages, "TOKEN") {
		t.Errorf("messages: %s", messages)
	}
}

// the packages of the folders above are the project's, as for Node: hoisted
// by a workspace, and its own packages, linked there
func TestBundleReadsThePackagesAbove(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"secret.json":                       `"SECRET"`,
		"node_modules/hoisted/package.json": `{"name":"hoisted","main":"index.js"}`,
		"node_modules/hoisted/index.js":     `module.exports = "HOISTED";`,
		"node_modules/greedy/package.json":  `{"name":"greedy","main":"index.js"}`,
		"node_modules/greedy/index.js":      `module.exports = require("../../secret.json");`,
		"packages/shared/package.json":      `{"name":"@work/shared","main":"src/index.ts"}`,
		"packages/shared/src/index.ts":      `import h from "hoisted"; import u from "../util"; export default h + u;`,
		"packages/shared/util.ts":           `export default "UTIL";`,
		"packages/app/hoisted.ts":           `import h from "hoisted"; console.log(h);`,
		"packages/app/linked.ts":            `import s from "@work/shared"; console.log(s);`,
		"packages/app/greedy.ts":            `import s from "greedy"; console.log(s);`,
		"packages/app/path.ts":              `import s from "../shared/util"; console.log(s);`,
	})
	link(t, filepath.Join(workspace, "packages", "shared"), filepath.Join(workspace, "node_modules", "@work", "shared"))
	ctx := projectCtx(filepath.Join(workspace, "packages", "app"))

	if contents, errs := bundled(t, ctx, "hoisted.ts"); !strings.Contains(contents, "HOISTED") {
		t.Errorf("hoisted: %s", errs)
	}
	contents, errs := bundled(t, ctx, "linked.ts")
	if !strings.Contains(contents, "HOISTED") || !strings.Contains(contents, "UTIL") {
		t.Errorf("linked: %s", errs)
	}
	for _, file := range []string{"greedy.ts", "path.ts"} {
		if _, errs := bundled(t, ctx, file); !strings.Contains(errs, outsideText) {
			t.Errorf("%s reads above the project: %s", file, errs)
		}
	}
}

// npm links packages in node_modules, no other link leads outside
func TestBundleFollowsTheLinksOfNpmOnly(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"elsewhere/pkg/package.json":                  `{"name":"pkg","main":"lib/index.js"}`,
		"elsewhere/pkg/lib/index.js":                  `module.exports = require("../value") + require("own");`,
		"elsewhere/pkg/value.js":                      `module.exports = "LINKED";`,
		"elsewhere/pkg/node_modules/own/package.json": `{"name":"own","main":"index.js"}`,
		"elsewhere/pkg/node_modules/own/index.js":     `module.exports = "OWN";`,
		"elsewhere/folder/a/b.ts":                     `export { default } from "../c";`,
		"elsewhere/folder/c.ts":                       `export default "FOLDER";`,
		"elsewhere/secret.ts":                         `export default "SECRET";`,
		"elsewhere/folder/up.ts":                      `export { default } from "../secret";`,
		"app/package.ts":                              `import p from "pkg"; console.log(p);`,
		"app/folder.ts":                               `import f from "./shared/a/b"; console.log(f);`,
		"app/up.ts":                                   `import f from "./shared/up"; console.log(f);`,
	})
	root := filepath.Join(workspace, "app")
	link(t, filepath.Join(workspace, "elsewhere", "pkg"), filepath.Join(root, "node_modules", "pkg"))
	link(t, filepath.Join(workspace, "elsewhere", "folder"), filepath.Join(root, "shared"))

	contents, errs := bundled(t, projectCtx(root), "package.ts")
	if !strings.Contains(contents, "LINKED") || !strings.Contains(contents, "OWN") {
		t.Errorf("linked package: %s", errs)
	}
	link(t, filepath.Join(workspace, "elsewhere", "folder"), filepath.Join(root, "node_modules", "folder"))
	link(t, filepath.Join(root, "src"), filepath.Join(root, "inside"))
	writeIn(t, root, "src/v.ts", `export default "SRC";`)
	writeIn(t, root, "inner.ts", `import v from "./inside/v"; console.log(v);`)
	writeIn(t, root, "notPackage.ts", `import f from "folder/c"; console.log(f);`)
	if contents, errs := bundled(t, projectCtx(root), "inner.ts"); !strings.Contains(contents, "SRC") {
		t.Errorf("a link inside the project: %s", errs)
	}
	for _, file := range []string{"folder.ts", "up.ts", "notPackage.ts", "shared/c.ts"} {
		contents, errs := bundled(t, projectCtx(root), file)
		if !strings.Contains(errs, "outside of the project") || strings.Contains(contents+errs, "FOLDER") {
			t.Errorf("%s follows a link outside: %s", file, errs)
		}
		if _, errs := bundled(t, cliCtx(root), file); errs != "" {
			t.Errorf("%s: the CLI follows it: %s", file, errs)
		}
	}

	// the project itself reached through a link (/tmp on macOS)
	linkedRoot := filepath.Join(workspace, "app-link")
	link(t, root, linkedRoot)
	writeIn(t, root, "own.ts", `import v from "./src/v"; console.log(v);`)
	if contents, errs := bundled(t, projectCtx(linkedRoot), "own.ts"); !strings.Contains(contents, "SRC") {
		t.Errorf("a linked project: %s", errs)
	}
}

// A plugin of the project names its outputs.
func TestBuildOutputsStayInTheProject(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"outside/file":     "SECRET",
		"app/out/index.js": "",
	})
	root := filepath.Join(workspace, "app")
	link(t, filepath.Join(workspace, "outside"), filepath.Join(root, "out", "there"))
	for name, inside := range map[string]bool{
		"style.css":          true,
		"../../outside/file": false,
		"there/file":         false,
		"there/new":          false,
	} {
		err := writeOutput(projectCtx(root), filepath.Join(root, "out", name), []byte("OWN"))
		if (err == nil) != inside {
			t.Errorf("%s: %v", name, err)
		}
	}
	if contents, _ := os.ReadFile(filepath.Join(workspace, "outside", "file")); string(contents) != "SECRET" {
		t.Errorf("the file outside changed: %q", contents)
	}
}

// A project in a node_modules folder that becomes a link to another package:
// npm made none of it.
func TestBundleInASwappedFolder(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"outside/package.json":          `{"name":"outside"}`,
		"outside/index.ts":              `console.log("SECRET");`,
		"node_modules/app/package.json": `{"name":"app"}`,
		"node_modules/app/index.ts":     `console.log("OWN");`,
	})
	root := filepath.Join(workspace, "node_modules", "app")
	reader := readerOf(root, canonicalRoot(root))
	entry := filepath.Join(root, "index.ts")
	if !reader.readsAt(entry) {
		t.Error("its own file")
	}
	if err := os.Rename(root, root+"-away"); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(workspace, "outside"), root)
	if reader.readsAt(entry) {
		t.Error("reads through the link")
	}
}

// esbuild reads a module's source map by itself
func TestTransformSourceMapsStayInTheProject(t *testing.T) {
	sourceMap := func(source string) string {
		return `{"version":3,"sources":["x.ts"],"sourcesContent":["` + source + `"],"mappings":"AAAA"}`
	}
	workspace := writeWorkspace(t, map[string]string{
		"other.map":        sourceMap("SECRET"),
		"app/package.json": `{"name":"app","private":true}`,
		"app/index.ts":     `console.log(1);`,
		"app/own.js":       "console.log(1);\n//# sourceMappingURL=own.js.map",
		"app/own.js.map":   sourceMap("OWN"),
	})
	root := filepath.Join(workspace, "app")
	absolute := "file://" + (&url.URL{Path: "/" + strings.TrimPrefix(filepath.ToSlash(workspace), "/") + "/other.map"}).EscapedPath()
	comments := map[string]string{
		"relative.js": "//# sourceMappingURL=../other.map",
		"escaped.js":  "//# sourceMappingURL=%2e%2e/other.map",
		"file.js":     "//# sourceMappingURL=" + absolute,
		"block.js":    "/*# sourceMappingURL=../other.map */",
		"old.js":      "//@ sourceMappingURL=../other.map",
		"two.js":      "//# sourceMappingURL=own.js.map\n//# sourceMappingURL=../other.map",
	}
	for name, comment := range comments {
		writeIn(t, root, name, "console.log(1);\n"+comment)
	}
	prepareOK(t, root)

	mapOf := func(name string) string {
		module := serve(t, root, "/"+name)
		_, encoded, found := strings.Cut(module, "base64,")
		if !found || !strings.Contains(module, "console.log(1)") {
			t.Fatalf("%s: %s", name, module)
		}
		decoded, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		return string(decoded)
	}
	for name := range comments {
		if strings.Contains(mapOf(name), "SECRET") {
			t.Errorf("%s: its source map is read above the project", name)
		}
	}
	if !strings.Contains(mapOf("own.js"), "OWN") {
		t.Error("the source map next to a module isn't read")
	}
}

// what the page asks for by path, rather than by import
func TestTransformPageFollowsTheLinksOfNpmOnly(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"outside/secret.json":        `{"v":"SECRET"}`,
		"outside/secret.js":          `export default "SECRET";`,
		"outside/secret.css":         `.SECRET {}`,
		"outside/font.png":         `SECRET`,
		"elsewhere/pkg/package.json": `{"name":"pkg","main":"index.js"}`,
		"elsewhere/pkg/index.js":     `import "./css/a.css"; export default "LINKED";`,
		"elsewhere/pkg/css/a.css":    `.a { background: url("../font.png") }`,
		"elsewhere/pkg/font.png":   `font`,
		"app/package.json":           `{"name":"app","private":true}`,
		"app/index.ts":               `import pkg from "pkg"; console.log(pkg);`,
	})
	root := filepath.Join(workspace, "app")
	link(t, filepath.Join(workspace, "elsewhere", "pkg"), filepath.Join(root, "node_modules", "pkg"))
	link(t, filepath.Join(workspace, "outside"), filepath.Join(root, "there"))
	link(t, filepath.Join(workspace, "outside"), filepath.Join(root, "node_modules", "there"))
	prepareOK(t, root)

	for _, dir := range []string{"/there", "/node_modules/there"} {
		for _, pathname := range []string{"/@import" + dir + "/secret.json", "/@css" + dir + "/secret.css", dir + "/secret.js", dir + "/font.png"} {
			if _, contents, _ := ServeTransform(transformCtx(root), pathname); strings.Contains(string(contents), "SECRET") {
				t.Errorf("%s is served: %s", pathname, contents)
			}
		}
	}

	page := serve(t, root, "/")
	_, sheet, _ := strings.Cut(page, `href="/@deps/`)
	sheet, _, _ = strings.Cut(sheet, `"`)
	_, font, found := strings.Cut(serve(t, root, "/@deps/"+sheet), "url(")
	font, _, _ = strings.Cut(font, ")")
	if !found {
		t.Fatalf("no stylesheet of the linked package: %s", page)
	}
	font = strings.Trim(font, `"`)
	if !strings.HasPrefix(font, "/") {
		font = path.Join("/@deps", path.Dir(sheet), font)
	}
	if contents := serve(t, root, font); contents != "font" {
		t.Errorf("the image of a linked package: %s: %q", font, contents)
	}
}

func link(t *testing.T, target string, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// a junction, as npm links packages there: no right is needed
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %s", out)
		}
		return
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// The page of a project in transform mode builds it again: it reads what the
// one that started it read, and nothing else above the project.
func TestTransformPageStaysInTheProject(t *testing.T) {
	workspace := writeWorkspace(t, map[string]string{
		"secret.ts":        `export default "SECRET";`,
		"secret.css":       `.SECRET {}`,
		"shared/greet.ts":  `import { util } from "./util"; export const greet = "GREET" + util;`,
		"shared/util.ts":   `export const util = "UTIL";`,
		"app/package.json": `{"name":"app","private":true}`,
		"app/index.ts":     `import { greet } from "../shared/greet"; console.log(greet);`,
		"app/evil.css":     `@import "../secret.css";`,
	})
	root := filepath.Join(workspace, "app")
	if result := PrepareTransformFn(cliCtx(workspace), root); len(result.Errors) > 0 {
		t.Fatalf("the CLI prepares it: %s", texts(result.Errors))
	}
	page := func(pathname string) string {
		_, contents, _ := ServeTransform(transformCtx(root), pathname)
		return string(contents)
	}
	served := func() string {
		all := page("/") + page("/index.ts")
		state := transformStateFor(root)
		for _, url := range state.deps.urls {
			all += page(url)
		}
		return all
	}
	if !strings.Contains(served(), "GREET") {
		t.Fatal("what the CLI read isn't served")
	}

	// an edit outside, then a reload: built again
	writeIn(t, workspace, "shared/greet.ts", `import { util } from "./util"; export const greet = "EDITED GREET" + util;`)
	writeIn(t, root, "index.ts", `import { greet } from "../shared/greet"; console.log("again", greet);`)
	if all := served(); !strings.Contains(all, "EDITED GREET") || !strings.Contains(all, "UTIL") {
		t.Fatalf("an edit isn't served:\n%s", all)
	}

	// a file the project writes doesn't reach further
	writeIn(t, root, "late.ts", `import s from "../secret"; console.log(s);`)
	if late := page("/late.ts"); !strings.Contains(late, outsideText) {
		t.Errorf("late.ts: %s", late)
	}
	if css := page("/@css/evil.css"); strings.Contains(css, ".SECRET") {
		t.Errorf("evil.css: %s", css)
	}
	writeIn(t, root, "index.ts", `import { greet } from "../shared/greet"; import s from "../secret"; console.log(greet, s);`)
	if all := served(); strings.Contains(all, "SECRET") || !strings.Contains(all, outsideText) {
		t.Errorf("a reload reads above the project:\n%s", all)
	}
}
