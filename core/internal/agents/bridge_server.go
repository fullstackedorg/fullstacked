package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
)

// Listening is the server's first event
type Listening struct {
	Url    string `json:"url"`
	Port   int    `json:"port"`
	Name   string `json:"name"`
	Folder string `json:"folder"`
	// for other computers, when it listens on every address
	Addresses []string `json:"addresses"`
}

func switchServer(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	switch header.Fn {
	case GetSettings:
		settings, err := ReadSettings()
		if settings.Folder == "" {
			settings.Folder = suggestedFolder(ctx.Directories.Root)
		}
		response.Data = settings
		return err

	case SetSettings:
		raw, err := argString(data, 0, "the settings")
		if err != nil {
			return err
		}
		var settings Settings
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			return err
		}
		if settings.Harness != "" {
			if _, ok := Harness(settings.Harness); !ok {
				return errors.New("no harness " + settings.Harness)
			}
		}
		settings.Folder = fromRoot(ctx, settings.Folder)
		return SaveSettings(settings)
	}

	// Serve
	raw, err := argString(data, 0, "options")
	if err != nil {
		return err
	}
	var options ServeOptions
	if err := json.Unmarshal([]byte(raw), &options); err != nil {
		return err
	}
	settings, err := ReadSettings()
	if err != nil {
		return err
	}
	if options.Name == "" {
		options.Name = settings.Name
	}
	if options.Folder == "" {
		options.Folder = settings.Folder
	}
	if options.Folder == "" {
		options.Folder = ctx.Directories.Root
	}
	options.Folder = fromRoot(ctx, options.Folder)

	bridge := &serverBridge{asked: map[int]chan string{}}
	response.Type = types.CoreResponseStream
	response.Stream = &types.ResponseStream{
		Open:       func(ctx *types.Context, streamId uint32) { go bridge.open(ctx, streamId, options) },
		WriteEvent: bridge.event,
		Close:      func(ctx *types.Context, streamId uint32) { bridge.close(ctx, streamId) },
	}
	return nil
}

// suggestedFolder is where the CLI runs, but not the home folder: it holds
// much more than projects
func suggestedFolder(root string) string {
	home, err := os.UserHomeDir()
	if err != nil || filepath.Clean(root) != filepath.Clean(home) {
		return root
	}
	return filepath.Join(home, "fullstacked")
}

// fromRoot resolves a folder the user typed: from where the CLI runs, or
// from ~ (a shell expands it, a question doesn't)
func fromRoot(ctx *types.Context, folder string) string {
	if folder == "~" || strings.HasPrefix(folder, "~/") || strings.HasPrefix(folder, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, folder[1:])
		}
	}
	if folder == "" || filepath.IsAbs(folder) {
		return folder
	}
	return filepath.Join(ctx.Directories.Root, folder)
}

// serverBridge is a server run from a script: its events, and the plugin's
// answers
type serverBridge struct {
	mutex  sync.Mutex
	server *Server
	closed bool
	// the plugin's answers awaited, in JSON
	asked map[int]chan string
}

// ask sends the plugin an event, and reads its answer into answer
func (b *serverBridge) ask(
	ctx *types.Context, streamId uint32, waiting context.Context,
	event string, id int, request types.SerializableData, answer any,
) error {
	answered := make(chan string, 1)
	b.mutex.Lock()
	b.asked[id] = answered
	b.mutex.Unlock()
	defer func() {
		b.mutex.Lock()
		delete(b.asked, id)
		b.mutex.Unlock()
	}()
	store.StreamEvent(ctx, streamId, event, []types.SerializableData{request}, false)
	select {
	case raw := <-answered:
		return json.Unmarshal([]byte(raw), answer)
	case <-waiting.Done():
		return waiting.Err()
	}
}

func (b *serverBridge) open(ctx *types.Context, streamId uint32, options ServeOptions) {
	var authorize func(context.Context, ConnectionRequest) (Authorization, error)
	if options.Plugin {
		authorize = func(waiting context.Context, request ConnectionRequest) (Authorization, error) {
			answer := Authorization{}
			err := b.ask(ctx, streamId, waiting, "authorize", request.Id, request, &answer)
			return answer, err
		}
	}
	var note func(context.Context, NoteRequest) (string, error)
	if options.Notes {
		note = func(waiting context.Context, request NoteRequest) (string, error) {
			answer := ""
			err := b.ask(ctx, streamId, waiting, "note", request.Id, request, &answer)
			return answer, err
		}
	}
	server, err := StartServer(options, authorize, note, func(line string) {
		store.StreamEvent(ctx, streamId, "log", []types.SerializableData{line}, false)
	})
	if err != nil {
		store.StreamError(ctx, streamId, err)
		return
	}
	b.mutex.Lock()
	b.server = server
	closed := b.closed
	b.mutex.Unlock()
	if closed {
		server.Close()
		return
	}
	store.StreamEvent(ctx, streamId, "listening", []types.SerializableData{Listening{
		Url:       server.Url,
		Port:      server.Port,
		Name:      server.Info.Name,
		Folder:    server.Folder,
		Addresses: server.Addresses(options.Host),
	}}, false)
}

func (b *serverBridge) event(ctx *types.Context, streamId uint32, event string, data []types.DeserializedData) {
	if event != "answer" {
		return
	}
	id, ok := argNumber(data, 0)
	raw, err := argString(data, 1, "an answer")
	if !ok || err != nil {
		return
	}
	b.mutex.Lock()
	asked := b.asked[int(id)]
	delete(b.asked, int(id))
	b.mutex.Unlock()
	if asked != nil {
		asked <- raw
	}
}

// close returns once every harness ended: the CLI exits after it
func (b *serverBridge) close(ctx *types.Context, streamId uint32) {
	b.mutex.Lock()
	b.closed = true
	server := b.server
	b.mutex.Unlock()
	if server != nil {
		server.Close()
	}
	store.StreamEvent(ctx, streamId, "closed", nil, true)
}
