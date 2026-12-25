// Package agents is the core's ACP client (docs/architecture.md#agents): it
// starts a harness, owns its session, and lets several readers follow and
// answer it.
package agents

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fullstackedorg/fullstacked/internal/process"

	"github.com/coder/acp-go-sdk"
)

type Options struct {
	// the catalog's id of the harness, for readers
	Harness string
	// the harness's program, resolved by the catalog
	Spec process.Spec
	// the project root the session works in, absolute
	Root string
	// the mode to switch to once the session exists: the harness's mode
	// that asks before editing, never its own default
	Mode string
	// an ACP session id to load (session/load) instead of a new session
	Load string
	// initialize only: no session (to sign in, or read its sign-in state)
	NoSession bool
	// text sent ahead of the first prompt of a new session (Briefing), not
	// in its events; a loaded session had it already
	Briefing string
	// the host's own servers of tools, for a new session and a loaded one
	McpServers []McpServer
}

type Session struct {
	Id      string
	Harness string
	Root    string

	// the initialize and session/new (or session/load) results
	Initialize json.RawMessage
	New        json.RawMessage

	acpId        acp.SessionId
	capabilities acp.AgentCapabilities
	proc         *process.Process
	conn         *acp.ClientSideConnection
	log          *eventLog

	ctx    context.Context
	cancel context.CancelFunc

	stderrDone chan struct{}

	mutex       sync.Mutex
	pending     map[int64]*pending
	nextRequest int64
	prompting   bool
	mode        string
	// sent with the next prompt, then never again (Options.Briefing)
	briefing string
	// the folder of the files attached to its thread, "" for none: see readable
	files string
	// closed once the running prompt reached the harness: a cancel must not
	// overtake the prompt it cancels
	promptSent chan struct{}
}

type pending struct {
	method string
	answer chan json.RawMessage
}

var ErrBusy = errors.New("a prompt is running: wait for its turn to end, or cancel it")

// StartSession runs the harness, initializes it and opens (or loads) a session in
// root. The harness ends with an error if any step fails.
func StartSession(options Options) (*Session, error) {
	root, err := filepath.Abs(options.Root)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", root)
	}
	options.Spec.Dir = root

	proc, err := process.Start(options.Spec)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		Id:      newId(),
		Harness: options.Harness,
		Root:    root,
		proc:    proc,
		log:     newEventLog(),
		ctx:     ctx,
		cancel:  cancel,
		pending: map[int64]*pending{},

		stderrDone: make(chan struct{}),
	}

	output := io.TeeReader(proc.Stdout, &tap{session: s})
	input := &sent{session: s, w: proc.Stdin}
	s.conn = acp.NewClientSideConnection(&client{session: s}, input, output)
	s.conn.SetLogger(slog.New(slog.DiscardHandler))

	go s.readStderr()
	go s.waitExit()

	if err := s.open(options); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Session) open(options Options) error {
	ctx, cancel := context.WithTimeout(s.ctx, startTimeout)
	defer cancel()

	initialized, err := s.conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientInfo:      &acp.Implementation{Name: "fullstacked", Version: "1"},
		ClientCapabilities: acp.ClientCapabilities{
			Fs: acp.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true},
			// sign-in methods that run in a terminal: the shell runs them
			Auth: acp.AuthCapabilities{Terminal: true},
			Elicitation: &acp.ElicitationCapabilities{
				Form: &acp.ElicitationFormCapabilities{},
				Url:  &acp.ElicitationUrlCapabilities{},
			},
		},
	})
	if err != nil {
		return s.failed("initialize", err)
	}
	s.Initialize, _ = json.Marshal(initialized)
	s.capabilities = initialized.AgentCapabilities

	if options.NoSession {
		return nil
	}
	if options.Load != "" {
		if !s.capabilities.LoadSession {
			return errors.New("this harness can't load an earlier session")
		}
		loaded, err := s.conn.LoadSession(ctx, acp.LoadSessionRequest{
			SessionId:  acp.SessionId(options.Load),
			Cwd:        s.Root,
			McpServers: s.mcpServers(options.McpServers),
		})
		if err != nil {
			return s.failed("session/load", err)
		}
		s.acpId = acp.SessionId(options.Load)
		s.New, _ = json.Marshal(loaded)
	} else {
		created, err := s.conn.NewSession(ctx, acp.NewSessionRequest{
			Cwd:        s.Root,
			McpServers: s.mcpServers(options.McpServers),
		})
		if err != nil {
			return s.failed("session/new", err)
		}
		s.acpId = created.SessionId
		s.briefing = options.Briefing
		s.New, _ = json.Marshal(created)
	}

	if options.Mode != "" {
		if err := s.SetMode(options.Mode); err != nil {
			return s.failed("session/set_mode", err)
		}
	}
	return nil
}

// how long a harness has to initialize and open a session (some install or
// index on their first start)
const startTimeout = 2 * time.Minute

func (s *Session) failed(step string, err error) error {
	// a harness that exits explains on stderr
	select {
	case <-s.proc.Done():
		if lines := s.stderrTail(); lines != "" {
			return fmt.Errorf("%s: %w\n%s", step, err, lines)
		}
	case <-time.After(100 * time.Millisecond):
	}
	return fmt.Errorf("%s: %w", step, err)
}

// AcpId is the harness's own id of the session, for session/load
func (s *Session) AcpId() string {
	return string(s.acpId)
}

// Prompt sends a prompt (ACP content blocks), with the files attached to it,
// and returns at once: the turn's updates, requests and end are events.
func (s *Session) Prompt(blocks []acp.ContentBlock, files ...Attached) error {
	return s.PromptWith("", blocks, files...)
}

// PromptWith sends a note ahead of the prompt, which the thread's readers
// don't see
func (s *Session) PromptWith(note string, blocks []acp.ContentBlock, files ...Attached) error {
	s.mutex.Lock()
	if s.prompting {
		s.mutex.Unlock()
		return ErrBusy
	}
	s.prompting = true
	s.promptSent = make(chan struct{})
	// what the harness gets, and what the thread's readers see of it
	sent, shown := []acp.ContentBlock{}, []acp.ContentBlock{}
	if s.briefing != "" {
		sent = append(sent, acp.TextBlock(s.briefing))
		s.briefing = ""
	}
	if note = strings.TrimSpace(note); note != "" {
		sent = append(sent, acp.TextBlock(briefingStart+"\n"+note+"\n"+briefingEnd))
	}
	if len(files) > 0 {
		sent = append(sent, acp.TextBlock(filesText(files)))
		for _, file := range files {
			shown = append(shown, file.link())
		}
	}
	sent, shown = append(sent, blocks...), append(shown, blocks...)
	s.mutex.Unlock()

	s.log.add(EventPrompt, map[string]any{"prompt": shown})

	go func() {
		result, err := s.conn.Prompt(s.ctx, acp.PromptRequest{SessionId: s.acpId, Prompt: sent})

		s.mutex.Lock()
		s.prompting = false
		s.mutex.Unlock()

		if err != nil {
			s.log.add(EventTurnEnd, map[string]any{"error": err.Error()})
			return
		}
		s.log.add(EventTurnEnd, map[string]any{"stopReason": result.StopReason})
	}()
	return nil
}

// Cancel ends the running turn: the harness is told (session/cancel), and
// every request waiting is answered "cancelled", as ACP asks of a client.
func (s *Session) Cancel() error {
	s.mutex.Lock()
	prompting, promptSent := s.prompting, s.promptSent
	s.mutex.Unlock()
	if prompting {
		select {
		case <-promptSent:
		case <-time.After(5 * time.Second):
		}
	}

	s.mutex.Lock()
	waiting := s.pending
	s.pending = map[int64]*pending{}
	s.mutex.Unlock()

	for id, p := range waiting {
		p.answer <- cancelledAnswer(p.method)
		s.log.add(EventAnswered, map[string]any{"id": id, "cancelled": true})
	}
	return s.conn.Cancel(s.ctx, acp.CancelNotification{SessionId: s.acpId})
}

func (s *Session) SetMode(mode string) error {
	_, err := s.conn.SetSessionMode(s.ctx, acp.SetSessionModeRequest{
		SessionId: s.acpId,
		ModeId:    acp.SessionModeId(mode),
	})
	if err == nil {
		s.mutex.Lock()
		s.mode = mode
		s.mutex.Unlock()
	}
	return err
}

// Mode is the mode last set, "" for the harness's own default
func (s *Session) Mode() string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.mode
}

// State tells what the session does now, ThreadIdle once its harness exited
func (s *Session) State() ThreadState {
	select {
	case <-s.proc.Done():
		return ThreadIdle
	default:
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	switch {
	case len(s.pending) > 0:
		return ThreadWaiting
	case s.prompting:
		return ThreadWorking
	}
	return ThreadReady
}

// Answer answers a request event. The first valid answer wins; an answer to
// a request already answered (or withdrawn) is refused.
func (s *Session) Answer(id int64, answer json.RawMessage) error {
	s.mutex.Lock()
	p, ok := s.pending[id]
	if ok {
		if err := validAnswer(p.method, answer); err != nil {
			s.mutex.Unlock()
			return err
		}
		delete(s.pending, id)
	}
	s.mutex.Unlock()

	if !ok {
		return fmt.Errorf("request %d is not waiting for an answer", id)
	}
	p.answer <- answer
	s.log.add(EventAnswered, map[string]any{"id": id})
	return nil
}

// Events returns the events after id, a channel closed once there are more,
// and whether the session ended (no event comes after these).
func (s *Session) Events(after int64) ([]Event, <-chan struct{}, bool) {
	return s.log.since(after)
}

// Close ends the session and its harness, with its whole process tree.
func (s *Session) Close() {
	s.cancel()
	s.proc.Kill(process.KillGrace)
	<-s.proc.Done()
}

func (s *Session) Done() <-chan struct{} {
	return s.proc.Done()
}

// ask turns a request of the harness into a request event and waits for its
// answer, or for the harness to withdraw it
func (s *Session) ask(ctx context.Context, method string, params any, answer any) error {
	p := &pending{method: method, answer: make(chan json.RawMessage, 1)}

	s.mutex.Lock()
	s.nextRequest++
	id := s.nextRequest
	s.pending[id] = p
	s.mutex.Unlock()

	raw, _ := json.Marshal(params)
	s.log.add(EventRequest, map[string]any{"id": id, "method": method, "params": json.RawMessage(raw)})

	select {
	case data := <-p.answer:
		return json.Unmarshal(data, answer)
	case <-ctx.Done():
	case <-s.ctx.Done():
	}

	s.mutex.Lock()
	_, stillWaiting := s.pending[id]
	delete(s.pending, id)
	s.mutex.Unlock()
	if stillWaiting {
		s.log.add(EventAnswered, map[string]any{"id": id, "cancelled": true})
	}
	return errors.New("withdrawn")
}

func validAnswer(method string, answer json.RawMessage) error {
	var err error
	switch method {
	case acp.ClientMethodSessionRequestPermission:
		var a acp.RequestPermissionResponse
		if err = json.Unmarshal(answer, &a); err == nil &&
			a.Outcome.Selected == nil && a.Outcome.Cancelled == nil {
			err = errors.New("no outcome")
		}
	case acp.ClientMethodElicitationCreate:
		var a acp.CreateElicitationResponse
		if err = json.Unmarshal(answer, &a); err == nil &&
			a.Accept == nil && a.Decline == nil && a.Cancel == nil {
			err = errors.New("no action")
		}
	}
	if err != nil {
		return fmt.Errorf("not an answer to %s: %w", method, err)
	}
	return nil
}

func cancelledAnswer(method string) json.RawMessage {
	if method == acp.ClientMethodElicitationCreate {
		return json.RawMessage(`{"action":"cancel"}`)
	}
	return json.RawMessage(`{"outcome":{"outcome":"cancelled"}}`)
}

// inside maps an absolute path of the harness to a path in the session's
// root, refusing any other
func (s *Session) inside(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s is not an absolute path", path)
	}
	clean := filepath.Clean(path)
	roots := []string{s.Root}
	if real, err := filepath.EvalSymlinks(s.Root); err == nil && real != s.Root {
		roots = append(roots, real)
	}
	for _, root := range roots {
		rel, err := filepath.Rel(root, clean)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return clean, nil
		}
	}
	return "", fmt.Errorf("%s is outside of the project", path)
}

// stderr lines become events; the last ones also explain a failed start
func (s *Session) readStderr() {
	defer close(s.stderrDone)
	scanner := bufio.NewScanner(s.proc.Stderr)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		s.log.add(EventStderr, map[string]string{"line": scanner.Text()})
	}
}

func (s *Session) stderrTail() string {
	events, _, _ := s.log.since(0)
	lines := []string{}
	for _, e := range events {
		if e.Kind == EventStderr {
			var line struct{ Line string }
			json.Unmarshal(e.Data, &line)
			lines = append(lines, line.Line)
		}
	}
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	return strings.Join(lines, "\n")
}

func (s *Session) waitExit() {
	code := s.proc.ExitCode()
	// its last words first
	select {
	case <-s.stderrDone:
	case <-time.After(time.Second):
	}
	s.cancel()
	s.log.add(EventExit, map[string]int{"code": code})
	s.log.close()
}

// sent writes to the harness and tells when the running prompt went out
type sent struct {
	session *Session
	w       io.Writer
}

func (s *sent) Write(data []byte) (int, error) {
	n, err := s.w.Write(data)
	if bytes.Contains(data, []byte(`"method":"session/prompt"`)) {
		s.session.mutex.Lock()
		if s.session.promptSent != nil {
			select {
			case <-s.session.promptSent:
			default:
				close(s.session.promptSent)
			}
		}
		s.session.mutex.Unlock()
	}
	return n, err
}

// Authenticate signs the harness in with one of its methods (initialize's
// authMethods) that it runs itself: it opens its sign-in page and returns
// once signed in, or fails
func (s *Session) Authenticate(method string) error {
	_, err := s.conn.Authenticate(s.ctx, acp.AuthenticateRequest{MethodId: acp.AuthMethodId(method)})
	return err
}
