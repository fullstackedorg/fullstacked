package fs

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// watched keeps the events of a folder, by name.
type watched struct {
	t      *testing.T
	folder string
	mu     sync.Mutex
	events map[string][]string
}

func watchFolder(t *testing.T, recursive bool, ignored []string, before func(folder string)) (*watched, *Watcher) {
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &watched{t: t, folder: folder, events: map[string][]string{}}
	if before != nil {
		before(folder)
	}
	watcher, err := Watch(folder, recursive, ignored, w.add)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	return w, watcher
}

func (w *watched) add(events []FileEvent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, event := range events {
		name := filepath.ToSlash(event.Name)
		w.events[name] = append(w.events[name], event.Type)
	}
}

func (w *watched) has(name string, kind string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, event := range w.events[name] {
		if event == kind {
			return true
		}
	}
	return false
}

func (w *watched) clear() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = map[string][]string{}
}

func (w *watched) wait(name string, kind string) {
	w.t.Helper()
	w.until(fmt.Sprintf("%s of %s", kind, name), func() bool { return w.has(name, kind) })
}

func (w *watched) until(what string, done func() bool) {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if done() {
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.t.Fatalf("no %s, got %v", what, w.events)
}

func (w *watched) write(name string, contents string) {
	w.t.Helper()
	writeAt(w.t, filepath.Join(w.folder, name), contents)
}

func writeAt(t *testing.T, file string, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWatch(t *testing.T) {
	w, watcher := watchFolder(t, true, []string{"node_modules"}, func(folder string) {
		writeAt(t, filepath.Join(folder, "src", "app.ts"), "1")
	})

	w.write("src/app.ts", "12")
	w.wait("src/app.ts", "change")
	if w.has("src/app.ts", "rename") {
		t.Fatal("a file that was there is a change only")
	}

	w.write("new/deep/file.ts", "1")
	w.wait("new", "rename")
	w.wait("new/deep/file.ts", "rename")

	if err := os.Rename(filepath.Join(w.folder, "src"), filepath.Join(w.folder, "lib")); err != nil {
		t.Fatal(err)
	}
	w.wait("src/app.ts", "rename")
	w.wait("lib/app.ts", "rename")

	w.clear()
	if err := os.RemoveAll(filepath.Join(w.folder, "new")); err != nil {
		t.Fatal(err)
	}
	w.wait("new/deep/file.ts", "rename")

	w.write("node_modules/pkg/index.js", "1")
	w.write("after.ts", "1")
	w.wait("after.ts", "rename")
	if w.has("node_modules", "rename") || w.has("node_modules/pkg/index.js", "rename") {
		t.Fatal("an ignored name is left out")
	}

	watcher.Close()
	w.clear()
	w.write("closed.ts", "1")
	time.Sleep(300 * time.Millisecond)
	if w.has("closed.ts", "rename") {
		t.Fatal("nothing comes after Close")
	}
}

func TestWatchNotRecursive(t *testing.T) {
	w, _ := watchFolder(t, false, nil, func(folder string) {
		writeAt(t, filepath.Join(folder, "src", "app.ts"), "1")
	})
	w.write("src/app.ts", "12")
	w.write("top.ts", "1")
	w.wait("top.ts", "rename")
	if w.has("src/app.ts", "change") {
		t.Fatal("only the names of the folder itself")
	}
}

func TestWatchBurst(t *testing.T) {
	w, _ := watchFolder(t, true, nil, nil)
	for i := range 1000 {
		w.write(fmt.Sprintf("many/%d/%d.ts", i%20, i), "1")
	}
	w.until("1000 files", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		found := 0
		for i := range 1000 {
			if len(w.events[fmt.Sprintf("many/%d/%d.ts", i%20, i)]) > 0 {
				found++
			}
		}
		return found == 1000
	})
}

// Where the system can't tell, or stops telling, the folder is read again.
func TestWatchByReadingAgain(t *testing.T) {
	w, watcher := watchFolder(t, true, nil, func(folder string) {
		writeAt(t, filepath.Join(folder, "gone.ts"), "1")
		writeAt(t, filepath.Join(folder, "app.ts"), "1")
	})
	watcher.mu.Lock()
	watcher.system.Close()
	watcher.mu.Unlock()
	go watcher.scanAgain()

	w.write("app.ts", "12")
	w.write("in/new.ts", "1")
	os.Remove(filepath.Join(w.folder, "gone.ts"))
	w.wait("app.ts", "change")
	w.wait("in/new.ts", "rename")
	w.wait("gone.ts", "rename")
}

func TestWatchFile(t *testing.T) {
	w := &watched{t: t, folder: t.TempDir(), events: map[string][]string{}}
	if _, err := Watch(filepath.Join(w.folder, "app.ts"), false, nil, w.add); err == nil {
		t.Fatal("a missing file is an error")
	}
	w.write("app.ts", "1")
	watcher, err := Watch(filepath.Join(w.folder, "app.ts"), false, nil, w.add)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	w.write("other.ts", "1")
	w.write("new.ts", "123")
	if err := os.Rename(filepath.Join(w.folder, "new.ts"), filepath.Join(w.folder, "app.ts")); err != nil {
		t.Fatal(err)
	}
	w.until("event of app.ts", func() bool { return w.has("app.ts", "change") || w.has("app.ts", "rename") })
	if w.has("other.ts", "rename") || w.has("new.ts", "rename") {
		t.Fatal("only the file itself")
	}
}

func TestWatchDelay(t *testing.T) {
	w, _ := watchFolder(t, true, nil, func(folder string) {
		writeAt(t, filepath.Join(folder, "app.ts"), "")
	})
	total := time.Duration(0)
	for i := range 5 {
		time.Sleep(700 * time.Millisecond)
		w.clear()
		start := time.Now()
		w.write("app.ts", fmt.Sprint(i, "changed"))
		w.wait("app.ts", "change")
		total += time.Since(start)
	}
	t.Logf("a change is told after %v", total/5)
	if total/5 > time.Second/2 {
		t.Fatal("changes come late")
	}
}
