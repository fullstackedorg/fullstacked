package fs

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"

	ts "github.com/microsoft/TypeScript/tsc/cmd/fullstacked"
)

// FileEvent is an event of Node's fs.watch: "rename" for a name that appears or
// disappears, "change" for new contents.
type FileEvent struct {
	Type string `json:"eventType"`
	// Name is relative to the watched folder.
	Name string `json:"filename"`
}

// scanEvery is how often a folder is read again where the system can't tell what
// changes in it (iOS, network drives).
const scanEvery = time.Second

type stamp struct {
	dir      bool
	size     int64
	modified time.Time
}

// Watcher tells what changes in a folder, whoever writes there. It knows the
// files of the folder, so what a system doesn't tell (a file created or
// changed, the files of a folder moved in, changes it missed) is found again.
type Watcher struct {
	folder    string
	recursive bool
	ignored   []string
	// the only name looked at, when a file is watched
	only    string
	changed func([]FileEvent)

	mu     sync.Mutex
	known  map[string]stamp
	system interface{ Close() error }
	closed bool
	done   chan struct{}
}

// Watch calls changed with what changes in a folder, or to a file, never twice
// at once, and not after Close. The names of ignored, files or folders, are
// left out with what is in them.
func Watch(watched string, recursive bool, ignored []string, changed func([]FileEvent)) (*Watcher, error) {
	info, err := os.Stat(watched)
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		folder: watched, recursive: recursive, ignored: ignored, changed: changed,
		done: make(chan struct{}),
	}
	if !info.IsDir() {
		// in its folder: many programs save by putting a new file in its place
		w.folder, w.only = filepath.Split(watched)
		w.folder = filepath.Clean(w.folder)
		w.recursive = false
	}
	// held until the files are known: what changes meanwhile waits
	w.mu.Lock()
	defer w.mu.Unlock()
	w.system, err = ts.WatchFolder(w.folder, w.onChanges)
	w.known = w.scan("")
	if err != nil {
		w.system = nil
		go w.scanAgain()
	}
	return w, nil
}

func (w *Watcher) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	close(w.done)
	system := w.system
	w.mu.Unlock()
	// without the lock: it can wait for a call to onChanges, which takes it
	if system != nil {
		system.Close()
	}
}

func (w *Watcher) onChanges(changes []ts.PathChange, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if err != nil {
		w.compare()
		if errors.Is(err, ts.ErrWatchEnded) {
			go w.scanAgain()
		}
		return
	}
	events := []FileEvent{}
	for _, change := range changes {
		name, err := filepath.Rel(w.folder, change.Path)
		if err != nil || name == "." || w.ignores(name) {
			continue
		}
		events = append(events, w.update(name)...)
	}
	w.tell(events)
}

func (w *Watcher) tell(events []FileEvent) {
	if len(events) > 0 {
		w.changed(events)
	}
}

func (w *Watcher) ignores(name string) bool {
	parts := strings.Split(name, string(filepath.Separator))
	if !w.recursive && len(parts) > 1 || w.only != "" && name != w.only {
		return true
	}
	return slices.ContainsFunc(parts, func(part string) bool {
		return slices.Contains(w.ignored, part)
	})
}

// update looks at one name: the disk says what became of it, as an event can
// come after the next change.
func (w *Watcher) update(name string) []FileEvent {
	before, wasKnown := w.known[name]
	info, err := os.Lstat(filepath.Join(w.folder, name))
	if err != nil {
		if !wasKnown {
			return nil
		}
		return w.forget(name)
	}
	now := stampOf(info)
	events := []FileEvent{}
	if wasKnown && before.dir != now.dir {
		events = w.forget(name)
		wasKnown = false
	}
	w.known[name] = now
	if wasKnown {
		// a folder changes with the names in it, which have their own events
		if !now.dir {
			events = append(events, FileEvent{"change", name})
		}
		return events
	}
	events = append(events, FileEvent{"rename", name})
	if now.dir && w.recursive {
		// some systems tell only of the folder that came
		inside := w.scan(name)
		for _, child := range sortedNames(inside) {
			if _, ok := w.known[child]; !ok {
				w.known[child] = inside[child]
				events = append(events, FileEvent{"rename", child})
			}
		}
	}
	return events
}

// forget removes a name and what was in it.
func (w *Watcher) forget(name string) []FileEvent {
	events := []FileEvent{{"rename", name}}
	inside := name + string(filepath.Separator)
	if w.known[name].dir {
		for _, child := range sortedNames(w.known) {
			if strings.HasPrefix(child, inside) {
				delete(w.known, child)
				events = append(events, FileEvent{"rename", child})
			}
		}
	}
	delete(w.known, name)
	return events
}

// compare reads the whole folder, and tells what differs from what is known.
func (w *Watcher) compare() {
	now := w.scan("")
	events := []FileEvent{}
	for _, name := range sortedNames(w.known) {
		if _, ok := now[name]; !ok {
			events = append(events, FileEvent{"rename", name})
		}
	}
	for _, name := range sortedNames(now) {
		before, ok := w.known[name]
		if !ok || before.dir != now[name].dir {
			events = append(events, FileEvent{"rename", name})
		} else if !before.dir && before != now[name] {
			events = append(events, FileEvent{"change", name})
		}
	}
	w.known = now
	w.tell(events)
}

func (w *Watcher) scanAgain() {
	ticker := time.NewTicker(scanEvery)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			w.mu.Lock()
			if !w.closed {
				w.compare()
			}
			w.mu.Unlock()
		}
	}
}

// scan is what is in a folder of the watched one. Links are not followed.
func (w *Watcher) scan(from string) map[string]stamp {
	found := map[string]stamp{}
	filepath.WalkDir(filepath.Join(w.folder, from), func(file string, entry iofs.DirEntry, err error) error {
		// what can't be read, or went meanwhile, is not there
		if err != nil {
			return nil
		}
		name, err := filepath.Rel(w.folder, file)
		if err != nil || name == "." || name == from {
			return nil
		}
		if w.ignores(name) {
			if entry.IsDir() {
				return iofs.SkipDir
			}
			return nil
		}
		if info, err := entry.Info(); err == nil {
			found[name] = stampOf(info)
		}
		if entry.IsDir() && !w.recursive {
			return iofs.SkipDir
		}
		return nil
	})
	return found
}

func stampOf(info os.FileInfo) stamp {
	if info.IsDir() {
		return stamp{dir: true}
	}
	return stamp{size: info.Size(), modified: info.ModTime()}
}

func sortedNames(files map[string]stamp) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// watchStream sends the events of a watch of the page, until it closes it.
func watchStream(watched string, recursive bool, ignored []string) *types.ResponseStream {
	var watcher *Watcher
	opened := make(chan struct{})
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			defer close(opened)
			var err error
			watcher, err = Watch(watched, recursive, ignored, func(events []FileEvent) {
				store.StreamEvent(ctx, streamId, "changes", []types.SerializableData{events}, false)
			})
			if err != nil {
				store.StreamEvent(ctx, streamId, "error", []types.SerializableData{err.Error()}, true)
				return
			}
			store.StreamEvent(ctx, streamId, "ready", nil, false)
		},
		Close: func(ctx *types.Context, streamId uint32) {
			<-opened
			if watcher != nil {
				watcher.Close()
			}
		},
	}
}
