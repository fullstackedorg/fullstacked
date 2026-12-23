package typescript

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const modulesConfig = `{"compilerOptions":{"strict":true,"target":"esnext","module":"esnext",
	"moduleResolution":"bundler","lib":["esnext"],"types":[]},"files":["app/index.ts"]}`

func needsLibTypes(t *testing.T) {
	t.Helper()
	if len(providedModules()) == 0 {
		t.Skip("npm run build writes the types of fullstacked/*")
	}
}

func TestTscHasTheTypesOfFullStacked(t *testing.T) {
	needsLibTypes(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"tsconfig.json": modulesConfig,
		"app/index.ts": `import * as git from "fullstacked/git";
import fullstacked from "fullstacked";
export const hashes: string[] = (await git.log(".", 10)).map((commit) => commit.hash);
export const code: number = await fullstacked.execute("fullstacked --help");`,
	})
	out := &bytes.Buffer{}
	if status := run(root, "", false, out, "--noEmit"); status != 0 {
		t.Fatalf("status %d:\n%s", status, out)
	}

	writeFiles(t, root, map[string]string{
		"app/index.ts": `import * as git from "fullstacked/git";
export const commits: number = await git.log(".", "ten");
import "fullstacked/nope";`,
		// an old one installed: the bundler doesn't use it either
		"node_modules/fullstacked/package.json": `{"name":"fullstacked","version":"1.0.0","types":"index.d.ts"}`,
		"node_modules/fullstacked/index.d.ts":   `export const old: number;`,
	})
	out.Reset()
	run(root, "", false, out, "--noEmit")
	for _, want := range []string{"TS2322", "TS2345", "TS2882"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("want %s, got:\n%s", want, out)
		}
	}
}

func TestTscBuildsOnceWithTheTypesOfFullStacked(t *testing.T) {
	needsLibTypes(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"tsconfig.json": strings.Replace(modulesConfig, `"strict"`, `"composite":true,"outDir":"out","strict"`, 1),
		"app/index.ts":  `import * as git from "fullstacked/git"; export const commits = await git.log(".");`,
	})
	out := &bytes.Buffer{}
	if status := run(root, "", false, out, "-b"); status != 0 {
		t.Fatalf("status %d:\n%s", status, out)
	}
	out.Reset()
	run(root, "", false, out, "-b", "--verbose")
	if !strings.Contains(out.String(), "is up to date") {
		t.Fatalf("built again:\n%s", out)
	}
}

func TestTscWatchesWithTheTypesOfFullStacked(t *testing.T) {
	needsLibTypes(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"tsconfig.json":             modulesConfig,
		"app/index.ts":              `import * as git from "fullstacked/git"; export const commits = await git.log(".");`,
		"node_modules/.placeholder": "",
	})
	running, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	out := &watched{}
	done := make(chan int)
	go func() {
		done <- Run(running, []string{"--noEmit", "--watch"}, Options{Directory: root, Root: root, Out: out})
	}()

	out.waitFor(t, "Found 0 errors")
	time.Sleep(200 * time.Millisecond)
	file := filepath.Join(root, "app", "index.ts")
	if err := os.WriteFile(file, []byte(`import * as git from "fullstacked/git"; export const n: number = await git.log(".");`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "TS2322")
	stop()
	<-done
}

type watched struct {
	mutex sync.Mutex
	text  strings.Builder
}

func (w *watched) Write(p []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.text.Write(p)
}

func (w *watched) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		w.mutex.Lock()
		found := strings.Contains(w.text.String(), text)
		w.mutex.Unlock()
		if found {
			return
		}
	}
	w.mutex.Lock()
	defer w.mutex.Unlock()
	t.Fatalf("want %q, got:\n%s", text, w.text.String())
}
