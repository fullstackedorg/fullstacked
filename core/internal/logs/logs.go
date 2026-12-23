// Package logs keeps what a project's page logs: its console, uncaught
// errors, failed requests and files that didn't load. Off unless asked for
// (run's logs, Contexts.ReadLogs): the page's console is the webview's own
// then, for its devtools only. Kept logs still go there.
//
// The core adds script.js at the top of the pages of such a context. It sends
// the entries in batches; the core hides the values of the context's
// environment in them, finds where they come from in the project's sources,
// and keeps the last ones in memory until the context ends.
package logs

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fullstackedorg/fullstacked/internal/bundle"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// ScriptPath is the page path of Script
const ScriptPath = "/@fullstacked/logs.js"

// Script sends a page's logs
//
//go:embed script.js
var Script []byte

const (
	maxEntries = 1000
	maxSize    = 1 << 20
	maxText    = 16 << 10
	maxFile    = 10 << 20
)

var levels = []string{"debug", "log", "info", "warn", "error"}
var kinds = []string{"console", "error", "request", "resource", "load"}

// written is an entry as the page sends it
type written struct {
	Time  int64  `json:"time"`
	Level string `json:"level"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	// a stack, or a line of one
	At string `json:"at"`
}

// Write keeps a batch of entries of the page of ctx
func Write(ctx *types.Context, batch []byte) error {
	logs := store.LogsOf(ctx)
	if logs == nil {
		return errors.New("the logs of this context aren't kept")
	}
	sent := []written{}
	if err := json.Unmarshal(batch, &sent); err != nil {
		return err
	}
	if len(sent) > maxEntries {
		sent = sent[len(sent)-maxEntries:]
	}

	hide := hider(store.Environment(ctx))
	entries := []types.LogEntry{}
	for _, one := range sent {
		if !slices.Contains(kinds, one.Kind) || !slices.Contains(levels, one.Level) {
			continue
		}
		entry := types.LogEntry{Time: one.Time, Level: one.Level, Kind: one.Kind}
		if entry.Time <= 0 {
			entry.Time = time.Now().UnixMilli()
		}
		text, _ := bundle.InSources(ctx, one.Text)
		entry.Text = clip(hide(text), maxText)
		_, source := bundle.InSources(ctx, one.At)
		entry.Source = source.String()
		entry.Code = clip(hide(source.Code), 200)
		entries = append(entries, entry)
	}
	keep(logs, entries)
	return nil
}

func keep(logs *types.Logs, entries []types.LogEntry) {
	if len(entries) == 0 {
		return
	}
	logs.Mutex.Lock()
	defer logs.Mutex.Unlock()
	if logs.Ended {
		return
	}
	for i := range entries {
		logs.LastId++
		entries[i].Id = logs.LastId
		logs.Size += sizeOf(entries[i])
	}
	logs.Entries = append(logs.Entries, entries...)
	for len(logs.Entries) > maxEntries || logs.Size > maxSize {
		logs.Size -= sizeOf(logs.Entries[0])
		logs.Entries = logs.Entries[1:]
	}
	if logs.File != nil {
		writeFile(logs.File, entries)
	}
	for _, reader := range logs.Readers {
		reader.Entries(entries)
	}
}

func sizeOf(entry types.LogEntry) int {
	return len(entry.Text) + len(entry.Source) + len(entry.Code) + 64
}

// clip cuts text to max bytes, never in a character
func clip(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return strings.ToValidUTF8(text[:max], "") + "…"
}

// Filter is what a reader asks for
type Filter struct {
	after uint64
	level int
}

// NewFilter takes the entries after an id, of a level or a worse one
func NewFilter(after uint64, level string) (Filter, error) {
	if level == "" {
		return Filter{after: after}, nil
	}
	at := slices.Index(levels, level)
	if at < 0 {
		return Filter{}, errors.New("a level is " + strings.Join(levels, ", "))
	}
	if level == "info" {
		// console.log and console.info are the same level
		at = slices.Index(levels, "log")
	}
	return Filter{after: after, level: at}, nil
}

func (filter Filter) of(entries []types.LogEntry) []types.LogEntry {
	found := []types.LogEntry{}
	for _, entry := range entries {
		if entry.Id > filter.after && slices.Index(levels, entry.Level) >= filter.level {
			found = append(found, entry)
		}
	}
	return found
}

// Read is what is kept
func Read(logs *types.Logs, filter Filter) []types.LogEntry {
	logs.Mutex.Lock()
	defer logs.Mutex.Unlock()
	return filter.of(logs.Entries)
}

// Stream sends what is kept, then what comes, until the context ends
func Stream(logs *types.Logs, filter Filter) *types.ResponseStream {
	reader := uint64(0)
	return &types.ResponseStream{
		Open: func(ctx *types.Context, streamId uint32) {
			send := func(entries []types.LogEntry) {
				if found := filter.of(entries); len(found) > 0 {
					store.StreamEvent(ctx, streamId, "entries", []types.SerializableData{found}, false)
				}
			}
			logs.Mutex.Lock()
			send(logs.Entries)
			ended := logs.Ended
			if !ended {
				logs.NextReader++
				reader = logs.NextReader
				logs.Readers[reader] = types.LogReader{
					Entries: send,
					End:     func() { store.StreamChunk(ctx, streamId, nil, true) },
				}
			}
			logs.Mutex.Unlock()
			if ended {
				store.StreamChunk(ctx, streamId, nil, true)
			}
		},
		Close: func(ctx *types.Context, streamId uint32) {
			logs.Mutex.Lock()
			delete(logs.Readers, reader)
			logs.Mutex.Unlock()
		},
	}
}

// OpenFile opens the file logs are written to, in the root of ctx. It stays
// open: a project can put a link in its place, which must lead the core
// nowhere.
func OpenFile(ctx *types.Context, file string) (*os.File, error) {
	resolved, ok := path.JoinUnderRoot(ctx.Directories.Root, file)
	if !ok {
		return nil, errors.New(file + " is outside the context's root")
	}
	if err := path.CheckInside(ctx, resolved); err != nil {
		return nil, err
	}
	opened, err := os.OpenFile(resolved, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errors.New(file + " can't be written")
	}
	return opened, nil
}

// two contexts can write to the same file
var writing sync.Mutex

// writeFile adds entries to file. Once it is large, its older half goes. Its
// end is looked up each time: Windows cuts no file that is opened to append.
func writeFile(file *os.File, entries []types.LogEntry) {
	writing.Lock()
	defer writing.Unlock()
	end, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return
	}
	if end > maxFile {
		recent := make([]byte, maxFile/2)
		n, err := file.ReadAt(recent, end-maxFile/2)
		if err != nil || file.Truncate(0) != nil {
			return
		}
		_, whole, _ := bytes.Cut(recent[:n], []byte("\n"))
		file.WriteAt(whole, 0)
		file.Seek(0, io.SeekEnd)
	}
	lines := json.NewEncoder(file)
	lines.SetEscapeHTML(false)
	for _, entry := range entries {
		lines.Encode(entry)
	}
}
