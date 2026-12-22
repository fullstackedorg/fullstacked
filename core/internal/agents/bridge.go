package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"

	"github.com/coder/acp-go-sdk"
)

// The agent module (fullstacked/agent): harnesses and their sessions, for
// every context (the shell, the CLI, any project), on a host that can start
// programs (process.Available): not the sandboxed Mac app, not mobile.
type AgentsFn = uint8

const (
	// the catalog's harnesses, installed or not, and those found on the computer
	List AgentsFn = 0
	// install a harness (id): progress events, then the end of the stream
	Install AgentsFn = 1
	// start a session (harness id, owned) in the caller's context root: its
	// info. Owned, the session ends with the caller's context (the shell's
	// `agent`).
	Start AgentsFn = 2
	// a session's events after an id (session id, after): one "event" per
	// event, until the harness exits
	Events AgentsFn = 3
	// send a prompt (session id, text)
	Prompt AgentsFn = 4
	// answer a request event (session id, request id, answer as JSON)
	Answer AgentsFn = 5
	// end the running turn (session id)
	Cancel AgentsFn = 6
	// switch modes (session id, mode id)
	SetMode AgentsFn = 7
	// end a session and its harness (session id)
	Close AgentsFn = 8
	// the running sessions
	Sessions AgentsFn = 9
	// sign in with one of the harness's methods (session id, method id):
	// the harness opens its own sign-in page
	Authenticate AgentsFn = 10
	// whether an installed harness is signed in, and its sign-in methods
	// (harness id)
	SignInStatus AgentsFn = 11
	// sign in (harness id, method id): "output" events with what a terminal
	// sign-in prints, what is written to the stream sent to it; then "done"
	// with the error, if any. Closing the stream stops the sign-in.
	Login AgentsFn = 12
	// run the agent server (ServeOptions as JSON): a "listening" event, then
	// "log" lines; with a plugin, "authorize" events answered with an
	// "authorized" one (request id, Authorization as JSON). Closing the
	// stream closes the server. Host contexts only, as the settings.
	Serve AgentsFn = 13
	// the settings of this computer's agent; before setup, its folder is the
	// one to suggest
	GetSettings AgentsFn = 14
	// save them (Settings as JSON)
	SetSettings AgentsFn = 15
	// the agent servers running on this computer (first port): from any
	// device, unlike the others
	Discover AgentsFn = 16
)

type HarnessInfo struct {
	Id           string `json:"id"`
	Name         string `json:"name"`
	Version      string `json:"version"`
	Subscription string `json:"subscription"`
	Mode         string `json:"mode,omitempty"`
	// it runs on this computer
	Available bool `json:"available"`
	// it can be started: on PATH, or in the tools folder
	Installed bool `json:"installed"`
	// how the user installs it: its provider's command or page
	Install string `json:"install"`
	// the harness's own CLI found on the computer: its path and version
	Detected *Detected `json:"detected,omitempty"`
}

type SessionInfo struct {
	Id         string          `json:"id"`
	Harness    string          `json:"harness"`
	Root       string          `json:"root"`
	AcpId      string          `json:"acpId"`
	Initialize json.RawMessage `json:"initialize"`
	New        json.RawMessage `json:"new"`
}

func info(s *Session) SessionInfo {
	return SessionInfo{
		Id:         s.Id,
		Harness:    s.Harness,
		Root:       s.Root,
		AcpId:      s.AcpId(),
		Initialize: s.Initialize,
		New:        s.New,
	}
}

func argString(data []types.DeserializedData, i int, name string) (string, error) {
	if len(data) > i {
		if s, ok := data[i].Data.(string); ok && s != "" {
			return s, nil
		}
	}
	return "", fmt.Errorf("%s is required", name)
}

func argNumber(data []types.DeserializedData, i int) (float64, bool) {
	if len(data) > i {
		n, ok := data[i].Data.(float64)
		return n, ok
	}
	return 0, false
}

func sessionArg(ctx *types.Context, data []types.DeserializedData) (*Session, error) {
	id, err := argString(data, 0, "a session id")
	if err != nil {
		return nil, err
	}
	s, ok := Reach(ctx, id)
	if !ok {
		return nil, fmt.Errorf("no session %s", id)
	}
	return s, nil
}

// the event streams open, to stop them when their reader closes
var (
	readersMutex sync.Mutex
	readers      = map[readerKey]chan struct{}{}
)

type readerKey struct {
	ctx    uint8
	stream uint32
}

func Switch(
	ctx *types.Context,
	header types.CoreCallHeader,
	data []types.DeserializedData,
	response *types.CoreCallResponse,
) error {
	if header.Fn == Discover {
		base, _ := argNumber(data, 0)
		response.Type = types.CoreResponseData
		response.Data = FindServers(int(base))
		return nil
	}
	if err := process.Available(); err != nil {
		return errors.New("agents can't run on this device")
	}
	// what returns nothing answers with no data
	response.Type = types.CoreResponseData

	switch header.Fn {
	case List:
		list := []HarnessInfo{}
		for _, e := range Harnesses() {
			h := HarnessInfo{
				Id:           e.Id,
				Name:         e.Name,
				Version:      e.Version,
				Subscription: e.Subscription,
				Mode:         e.Mode,
				Available:    e.Available(),
				Install:      e.Install,
			}
			_, err := Command(e)
			h.Installed = err == nil
			if d, ok := Detect(e); ok {
				h.Detected = &d
			}
			list = append(list, h)
		}
		response.Type = types.CoreResponseData
		response.Data = list
		return nil

	case Install:
		id, err := argString(data, 0, "a harness id")
		if err != nil {
			return err
		}
		e, ok := Harness(id)
		if !ok {
			return fmt.Errorf("no harness %s", id)
		}
		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				go func() {
					err := InstallEntry(e, func(p InstallProgress) {
						store.StreamEvent(ctx, streamId, "progress", []types.SerializableData{p}, false)
					})
					if err != nil {
						store.StreamError(ctx, streamId, err)
						return
					}
					store.StreamEvent(ctx, streamId, "done", nil, true)
				}()
			},
		}
		return nil

	case Start:
		id, err := argString(data, 0, "a harness id")
		if err != nil {
			return err
		}
		owned := len(data) > 1 && data[1].Data == true
		e, ok := Harness(id)
		if !ok {
			return fmt.Errorf("no harness %s", id)
		}
		spec, err := Command(e)
		if err != nil {
			return err
		}
		s, err := StartSession(Options{
			Harness:  e.Id,
			Spec:     spec,
			Root:     ctx.Directories.Root,
			Briefing: Briefing,
			Mode:     e.Mode,
		})
		if err != nil {
			return err
		}
		Register(s, ctx, owned)
		response.Type = types.CoreResponseData
		response.Data = info(s)
		return nil

	case Events:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		after, _ := argNumber(data, 1)
		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				stop := make(chan struct{})
				key := readerKey{ctx.Id, streamId}
				readersMutex.Lock()
				readers[key] = stop
				readersMutex.Unlock()
				go follow(ctx, streamId, s, int64(after), stop)
			},
			Close: func(ctx *types.Context, streamId uint32) {
				key := readerKey{ctx.Id, streamId}
				readersMutex.Lock()
				if stop, ok := readers[key]; ok {
					close(stop)
					delete(readers, key)
				}
				readersMutex.Unlock()
			},
		}
		return nil

	case Prompt:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		text, err := argString(data, 1, "a prompt")
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = nil
		return s.Prompt([]acp.ContentBlock{acp.TextBlock(text)})

	case Answer:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		request, ok := argNumber(data, 1)
		if !ok {
			return errors.New("a request id is required")
		}
		answer, err := argString(data, 2, "an answer")
		if err != nil {
			return err
		}
		return s.Answer(int64(request), json.RawMessage(answer))

	case Cancel:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		return s.Cancel()

	case SetMode:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		mode, err := argString(data, 1, "a mode")
		if err != nil {
			return err
		}
		return s.SetMode(mode)

	case Close:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		s.Close()
		return nil

	case Sessions:
		list := []SessionInfo{}
		for _, s := range Of(ctx) {
			list = append(list, info(s))
		}
		response.Type = types.CoreResponseData
		response.Data = list
		return nil

	case Authenticate:
		s, err := sessionArg(ctx, data)
		if err != nil {
			return err
		}
		method, err := argString(data, 1, "a sign-in method")
		if err != nil {
			return err
		}
		return s.Authenticate(method)

	case SignInStatus:
		id, err := argString(data, 0, "a harness id")
		if err != nil {
			return err
		}
		e, ok := Harness(id)
		if !ok {
			return fmt.Errorf("no harness %s", id)
		}
		status, err := Status(e)
		if err != nil {
			return err
		}
		response.Type = types.CoreResponseData
		response.Data = status
		return nil

	case Login:
		id, err := argString(data, 0, "a harness id")
		if err != nil {
			return err
		}
		method, err := argString(data, 1, "a sign-in method")
		if err != nil {
			return err
		}
		e, ok := Harness(id)
		if !ok {
			return fmt.Errorf("no harness %s", id)
		}
		var login *SignIn
		var mutex sync.Mutex
		response.Type = types.CoreResponseStream
		response.Stream = &types.ResponseStream{
			Open: func(ctx *types.Context, streamId uint32) {
				go func() {
					l, err := StartLogin(e, method)
					if err != nil {
						store.StreamError(ctx, streamId, err)
						return
					}
					mutex.Lock()
					login = l
					mutex.Unlock()
					if l.Process != nil {
						process.Own(ctx.Id, l.Process)
						go relay(ctx, streamId, l.Process.Stdout)
						go relay(ctx, streamId, l.Process.Stderr)
					}
					failure := ""
					if err := l.Err(); err != nil {
						failure = err.Error()
					}
					l.release()
					store.StreamEvent(ctx, streamId, "done", []types.SerializableData{failure}, true)
				}()
			},
			Write: func(ctx *types.Context, streamId uint32, data []byte) {
				mutex.Lock()
				l := login
				mutex.Unlock()
				if l != nil && l.Process != nil {
					l.Process.Stdin.Write(data)
				}
			},
			Close: func(ctx *types.Context, streamId uint32) {
				mutex.Lock()
				l := login
				mutex.Unlock()
				if l != nil {
					select {
					case <-l.Done():
					default:
						l.Stop()
					}
				}
			},
		}
		return nil
	}

	if header.Fn == Serve || header.Fn == GetSettings || header.Fn == SetSettings {
		// a project run by the CLI doesn't open this computer to others
		if !ctx.Host {
			return errors.New("only the CLI itself runs the agent server")
		}
		return switchServer(ctx, header, data, response)
	}

	return errors.New("unknown agents function")
}

// relay sends what a sign-in prints as "output" events
func relay(ctx *types.Context, streamId uint32, r io.Reader) {
	buffer := make([]byte, 4096)
	for {
		n, err := r.Read(buffer)
		if n > 0 {
			store.StreamEvent(ctx, streamId, "output", []types.SerializableData{string(buffer[:n])}, false)
		}
		if err != nil {
			return
		}
	}
}

// follow streams a session's events to a reader until the harness exits or
// the reader closes
func follow(ctx *types.Context, streamId uint32, s *Session, after int64, stop <-chan struct{}) {
	last := after
	for {
		events, more, done := s.Events(last)
		for _, e := range events {
			last = e.Id
			store.StreamEvent(ctx, streamId, "event", []types.SerializableData{e}, false)
		}
		if done {
			store.StreamEvent(ctx, streamId, "end", nil, true)
			return
		}
		select {
		case <-more:
		case <-stop:
			return
		}
	}
}
