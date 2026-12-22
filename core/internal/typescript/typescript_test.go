package typescript

import (
	"bytes"
	"context"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func run(root string, directory string, readAbove bool, out *bytes.Buffer, args ...string) int {
	if directory == "" {
		directory = root
	}
	return Run(context.Background(), args, Options{Directory: directory, Root: root, ReadAbove: readAbove, Out: out})
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, contents := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVersion(t *testing.T) {
	v := CompilerVersion()
	if v == "" || strings.Contains(v, "-") {
		t.Fatalf("version %q: want a stable release", v)
	}
}

func TestTscReportsAndClearsATypeError(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tsconfig.json", `{"compilerOptions":{"strict":true,"noEmit":true,"lib":["ES2022"]}}`)
	write("index.ts", "const n: number = \"one\";\nexport { n };\n")

	out := &bytes.Buffer{}
	if status := run(dir, dir, false, out); status == 0 {
		t.Fatalf("status 0 with a type error, output:\n%s", out)
	}
	if !strings.Contains(out.String(), "TS2322") || !strings.Contains(out.String(), "index.ts") {
		t.Fatalf("want error TS2322 in index.ts, got:\n%s", out)
	}

	write("index.ts", "const n: number = 1;\nexport { n };\n")
	out.Reset()
	if status := run(dir, dir, false, out); status != 0 {
		t.Fatalf("status %d once fixed, output:\n%s", status, out)
	}
}

func TestTscVersionFlag(t *testing.T) {
	out := &bytes.Buffer{}
	if status := run(t.TempDir(), "", false, out, "--version"); status != 0 {
		t.Fatalf("status %d", status)
	}
	if !strings.Contains(out.String(), CompilerVersion()) {
		t.Fatalf("--version printed %q, want %s", out, CompilerVersion())
	}
}

func TestTscStaysInItsRoot(t *testing.T) {
	above := t.TempDir()
	root := filepath.Join(above, "root")
	writeFiles(t, above, map[string]string{
		"secret.ts":              "export const secret: number = 1;",
		"root/tsconfig.json":     `{"compilerOptions":{"lib":["ES2022"],"types":[]},"files":["index.ts"]}`,
		"root/index.ts":          `import { secret } from "../secret"; export const s: string = secret;`,
		"root/app/tsconfig.json": `{"compilerOptions":{"lib":["ES2022"],"types":[]},"files":["index.ts"]}`,
		"root/app/index.ts":      `export const app = 1;`,
	})

	// TS2307: cannot find module, TS2322: the file above was read
	out := &bytes.Buffer{}
	run(root, "", false, out, "--noEmit")
	if !strings.Contains(out.String(), "TS2307") || strings.Contains(out.String(), "TS2322") {
		t.Fatalf("read above its root:\n%s", out)
	}
	out.Reset()
	run(root, "", true, out, "--noEmit")
	if !strings.Contains(out.String(), "TS2322") {
		t.Fatalf("the CLI reads above its root, got:\n%s", out)
	}

	// nothing is written above it, even when it may read there
	for _, args := range [][]string{
		{"-p", "app", "--outDir", "../stolen"},
		{"-p", "app", "--outDir", filepath.ToSlash(filepath.Join(above, "stolen"))},
		{"-p", "app", "--pprofDir", "../stolen"},
		{"-b", "app", "--pprofDir", "../stolen"},
	} {
		out.Reset()
		run(root, "", true, out, args...)
		if _, err := os.Stat(filepath.Join(above, "stolen")); err == nil {
			t.Fatalf("tsc %v wrote above its root:\n%s", args, out)
		}
	}
}

func TestTscTakesPathsOfItsRoot(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"app/tsconfig.json": `{"compilerOptions":{"lib":["ES2022"],"types":[]}}`,
		"app/index.ts":      "export const app = 1;",
	})
	for _, project := range []string{"/app", "app", filepath.Join(root, "app")} {
		out := &bytes.Buffer{}
		if status := run(root, "", false, out, "-p", project, "--outDir", "/out"); status != 0 {
			t.Fatalf("-p %s: status %d\n%s", project, status, out)
		}
		if _, err := os.Stat(filepath.Join(root, "out", "index.js")); err != nil {
			t.Fatal(err)
		}
		os.RemoveAll(filepath.Join(root, "out"))
	}
}

func TestTscWatchStops(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"lib":["ES2022"],"types":[],"noEmit":true}}`,
		"index.ts":      "export const n: number = 1;",
	})
	printed := make(chan string, 100)
	out := &output{send: func(text string) { printed <- text }}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan int)
	go func() {
		done <- Run(ctx, []string{"--watch"}, Options{Directory: root, Root: root, Out: out})
	}()

	waitFor := func(want string) {
		t.Helper()
		all := ""
		deadline := time.After(20 * time.Second)
		for !strings.Contains(all, want) {
			select {
			case text := <-printed:
				all += text
			case <-deadline:
				t.Fatalf("no %q in:\n%s", want, all)
			}
		}
	}
	waitFor("Found 0 errors")
	writeFiles(t, root, map[string]string{"index.ts": `export const n: number = "one";`})
	waitFor("Found 1 error")

	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still watching once stopped")
	}
}

// tsc neither reads nor writes through a link that leads outside, packages
// linked in node_modules aside
func TestTscFollowsNoLinkOutside(t *testing.T) {
	above := t.TempDir()
	root := filepath.Join(above, "root")
	writeFiles(t, above, map[string]string{
		"outside/secret.ts":        "export const secret: number = 1;",
		"linked/package.json":      `{"name":"linked","types":"index.d.ts"}`,
		"linked/index.d.ts":        "export const linked: number;",
		"root/tsconfig.json":       `{"compilerOptions":{"lib":["ES2022"],"types":[],"module":"esnext","moduleResolution":"bundler"},"files":["index.ts"]}`,
		"root/index.ts":            `import { secret } from "./there/secret"; import { linked } from "linked"; export const s: string = secret; export const l: string = linked;`,
		"root/app/tsconfig.json":   `{"compilerOptions":{"lib":["ES2022"],"types":[]},"files":["index.ts"]}`,
		"root/app/index.ts":        `export const app = 1;`,
		"root/node_modules/.empty": "",
	})
	for target, name := range map[string]string{"outside": "there", "linked": "node_modules/linked"} {
		if err := os.Symlink(filepath.Join(above, target), filepath.Join(root, name)); err != nil {
			t.Skip("no right to create links: " + err.Error())
		}
	}
	ctx := &types.Context{Directories: types.ContextDirectories{Root: root}}
	out := &bytes.Buffer{}
	options := Options{Directory: root, Root: root, Out: out, CheckLinks: func(p string) error { return path.CheckInside(ctx, p) }}

	Run(context.Background(), []string{"--noEmit"}, options)
	if !strings.Contains(out.String(), "TS2307") || strings.Count(out.String(), "TS2322") != 1 {
		t.Errorf("only the linked package is read, got:\n%s", out)
	}
	Run(context.Background(), []string{"-p", "app", "--outDir", "there/stolen"}, options)
	if _, err := os.Stat(filepath.Join(above, "outside", "stolen")); err == nil {
		t.Errorf("wrote through a link:\n%s", out)
	}
}

// A project that is in a node_modules folder itself, whose folder becomes a
// link: what a package linked there may read is not what the project may.
func TestTscInASwappedFolder(t *testing.T) {
	above := t.TempDir()
	root := filepath.Join(above, "node_modules", "app")
	files := map[string]string{
		"tsconfig.json": `{"compilerOptions":{"noLib":true,"types":[],"listFiles":true},"files":["index.ts"]}`,
		"index.ts":      `export const s: string = 1;`,
	}
	writeFiles(t, root, files)
	writeFiles(t, filepath.Join(above, "outside"), files)
	ctx := &types.Context{Directories: path.NewDirectories(root, root)}
	run := func() string {
		out := &bytes.Buffer{}
		Run(context.Background(), []string{"--noEmit"}, Options{Directory: root, Root: root, Out: out,
			CheckLinks: func(p string) error { return path.CheckInside(ctx, p) }})
		return out.String()
	}
	if printed := run(); !strings.Contains(printed, "index.ts") {
		t.Errorf("its own files:\n%s", printed)
	}
	if err := os.Rename(root, root+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(above, "outside"), root); err != nil {
		t.Skip("no right to create links: " + err.Error())
	}
	if printed := run(); strings.Contains(printed, "index.ts") {
		t.Errorf("reads through the link:\n%s", printed)
	}
}
