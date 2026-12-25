package agents

import (
	"encoding/json"
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fullstackedorg/fullstacked/internal/process"

	"github.com/coder/acp-go-sdk"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGENTS_HELPER") == "fake" {
		runFakeAgent()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// agents start their harness as a process: where none can start (phones,
// tablets, sandboxed apps), TestRefusedWhereNoProcessStarts checks the refusal
func needsProcesses(t *testing.T) {
	t.Helper()
	if process.Available() != nil {
		t.Skip("this device starts no process")
	}
}

// Where no process starts, agents are refused, from the bridge and at the start
func TestRefusedWhereNoProcessStarts(t *testing.T) {
	if process.Available() == nil {
		t.Skip("this device starts processes")
	}
	err := Switch(&types.Context{Id: 1, Host: true}, types.CoreCallHeader{Fn: List}, nil, &types.CoreCallResponse{})
	if err == nil || err.Error() != "agents can't run on this device" {
		t.Fatalf("bridge: %v", err)
	}
	_, err = StartSession(Options{
		Root:    t.TempDir(),
		Harness: "fake",
		Spec:    process.Spec{Path: os.Args[0], Env: []string{"AGENTS_HELPER=fake"}},
	})
	if err == nil {
		t.Fatal("a session started")
	}
}

func startFake(t *testing.T, options Options) *Session {
	t.Helper()
	needsProcesses(t)
	if options.Root == "" {
		options.Root = t.TempDir()
	}
	options.Harness = "fake"
	options.Spec = process.Spec{Path: os.Args[0], Env: []string{"AGENTS_HELPER=fake"}}
	s, err := StartSession(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// reader follows a session's events, as a reader of the bridge does
type reader struct {
	t       *testing.T
	session *Session
	last    int64
}

// next returns the next event of kind (skipping others), or fails
func (r *reader) next(kind string) Event {
	r.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		events, more, done := r.session.Events(r.last)
		for _, e := range events {
			r.last = e.Id
			if e.Kind == kind {
				return e
			}
		}
		if done {
			r.t.Fatalf("the session ended before a %q event", kind)
		}
		select {
		case <-more:
		case <-deadline:
			r.t.Fatalf("no %q event", kind)
		}
	}
}

// said returns the agent's next message text
func (r *reader) said() string {
	r.t.Helper()
	for {
		e := r.next(EventUpdate)
		var n acp.SessionNotification
		if err := json.Unmarshal(e.Data, &n); err != nil {
			r.t.Fatal(err)
		}
		if c := n.Update.AgentMessageChunk; c != nil && c.Content.Text != nil {
			return c.Content.Text.Text
		}
	}
}

func prompt(t *testing.T, s *Session, text string) {
	t.Helper()
	if err := s.Prompt([]acp.ContentBlock{acp.TextBlock(text)}); err != nil {
		t.Fatal(err)
	}
}

func requestId(t *testing.T, e Event) int64 {
	t.Helper()
	var r struct {
		Id     int64
		Method string
	}
	json.Unmarshal(e.Data, &r)
	return r.Id
}

func TestStartsInTheAskingMode(t *testing.T) {
	s := startFake(t, Options{Mode: "ask"})
	var created struct{ SessionId string }
	json.Unmarshal(s.New, &created)
	if created.SessionId != "fake-1" || s.AcpId() != "fake-1" {
		t.Fatalf("session/new: %s", s.New)
	}
	var initialized acp.InitializeResponse
	json.Unmarshal(s.Initialize, &initialized)
	if initialized.AgentInfo == nil || initialized.AgentInfo.Name != "fake" {
		t.Fatalf("initialize: %s", s.Initialize)
	}
	if err := s.SetMode("everything"); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
}

func TestAStartThatFailsSaysWhy(t *testing.T) {
	needsProcesses(t)
	_, err := StartSession(Options{
		Root: t.TempDir(),
		Spec: process.Spec{Path: os.Args[0], Env: []string{"AGENTS_HELPER=fake"}},
		Mode: "everything",
	})
	if err == nil || !strings.Contains(err.Error(), "session/set_mode") {
		t.Fatalf("got %v", err)
	}
}

func TestStartNeedsAFolder(t *testing.T) {
	_, err := StartSession(Options{
		Root: filepath.Join(t.TempDir(), "missing"),
		Spec: process.Spec{Path: os.Args[0], Env: []string{"AGENTS_HELPER=fake"}},
	})
	if err == nil || !strings.Contains(err.Error(), "is not a folder") {
		t.Fatalf("got %v", err)
	}
}

func TestPromptAndTurnEnd(t *testing.T) {
	s := startFake(t, Options{})
	r := &reader{t: t, session: s}
	prompt(t, s, "hello")
	r.next(EventPrompt)
	if said := r.said(); said != "hi" {
		t.Fatalf("said %q", said)
	}
	end := r.next(EventTurnEnd)
	if !strings.Contains(string(end.Data), "end_turn") {
		t.Fatalf("turn end %s", end.Data)
	}
}

func TestOnePromptAtATime(t *testing.T) {
	s := startFake(t, Options{})
	prompt(t, s, "wait")
	if err := s.Prompt([]acp.ContentBlock{acp.TextBlock("hello")}); err != ErrBusy {
		t.Fatalf("second prompt: %v", err)
	}
	s.Cancel()
	r := &reader{t: t, session: s}
	if end := r.next(EventTurnEnd); !strings.Contains(string(end.Data), "cancelled") {
		t.Fatalf("turn end %s", end.Data)
	}
}

func TestPermissionFirstValidAnswerWins(t *testing.T) {
	s := startFake(t, Options{})
	r := &reader{t: t, session: s}
	prompt(t, s, "permission")

	request := r.next(EventRequest)
	id := requestId(t, request)
	if !strings.Contains(string(request.Data), `"session/request_permission"`) {
		t.Fatalf("request %s", request.Data)
	}

	if err := s.Answer(id, json.RawMessage(`{"nothing":true}`)); err == nil {
		t.Fatal("an answer without an outcome was taken")
	}
	if err := s.Answer(id, json.RawMessage(`{"outcome":{"outcome":"selected","optionId":"yes"}}`)); err != nil {
		t.Fatal(err)
	}
	// a second reader answering late
	if err := s.Answer(id, json.RawMessage(`{"outcome":{"outcome":"selected","optionId":"no"}}`)); err == nil {
		t.Fatal("a second answer was taken")
	}

	r.next(EventAnswered)
	if said := r.said(); said != "chose yes" {
		t.Fatalf("said %q", said)
	}
}

func TestElicitation(t *testing.T) {
	s := startFake(t, Options{})
	r := &reader{t: t, session: s}
	prompt(t, s, "elicit")
	id := requestId(t, r.next(EventRequest))
	if err := s.Answer(id, json.RawMessage(`{"action":"accept","content":{"name":"Ada"}}`)); err != nil {
		t.Fatal(err)
	}
	if said := r.said(); said != `accepted {"name":"Ada"}` {
		t.Fatalf("said %q", said)
	}
}

func TestCancelAnswersWhatWaits(t *testing.T) {
	s := startFake(t, Options{})
	r := &reader{t: t, session: s}
	prompt(t, s, "permission")
	id := requestId(t, r.next(EventRequest))

	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	answered := r.next(EventAnswered)
	if !strings.Contains(string(answered.Data), `"cancelled":true`) {
		t.Fatalf("answered %s", answered.Data)
	}
	if err := s.Answer(id, json.RawMessage(`{"outcome":{"outcome":"selected","optionId":"yes"}}`)); err == nil {
		t.Fatal("answered after the cancel")
	}
	// our "cancelled" answer, or the SDK withdrawing the request first: both
	// are a cancelled permission to the harness
	if said := r.said(); !strings.Contains(strings.ToLower(said), "cancelled") {
		t.Fatalf("said %q", said)
	}
}

func TestFilesStayInTheRoot(t *testing.T) {
	root := t.TempDir()
	s := startFake(t, Options{Root: root})
	r := &reader{t: t, session: s}

	inside := filepath.Join(root, "src", "a.txt")
	prompt(t, s, "write "+inside)
	if said := r.said(); said != "ok" {
		t.Fatalf("write inside: %q", said)
	}
	if data, _ := os.ReadFile(inside); string(data) != "written" {
		t.Fatalf("file holds %q", data)
	}
	r.next(EventTurnEnd)

	prompt(t, s, "read "+inside)
	if said := r.said(); said != "content written" {
		t.Fatalf("read inside: %q", said)
	}
	r.next(EventTurnEnd)

	outside := filepath.Join(t.TempDir(), "b.txt")
	prompt(t, s, "write "+outside)
	if said := r.said(); !strings.HasPrefix(said, "error") {
		t.Fatalf("write outside: %q", said)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("a file was written outside of the root")
	}
	r.next(EventTurnEnd)

	prompt(t, s, "read "+filepath.Join(root, "..", "escape"))
	if said := r.said(); !strings.HasPrefix(said, "error") {
		t.Fatalf("read above the root: %q", said)
	}
}

func TestUnknownMessagesAreNeverDropped(t *testing.T) {
	s := startFake(t, Options{})
	r := &reader{t: t, session: s}
	prompt(t, s, "unknown")

	notice := r.next(EventMessage)
	if !strings.Contains(string(notice.Data), `"x/notice"`) || !strings.Contains(string(notice.Data), `"request":false`) {
		t.Fatalf("notice %s", notice.Data)
	}
	ask := r.next(EventMessage)
	if !strings.Contains(string(ask.Data), `"x/ask"`) || !strings.Contains(string(ask.Data), `"request":true`) {
		t.Fatalf("request %s", ask.Data)
	}
	if said := r.said(); said != "sent" {
		t.Fatalf("said %q", said)
	}
}

func TestLoadReplaysTheSession(t *testing.T) {
	s := startFake(t, Options{Load: "earlier-7"})
	if s.AcpId() != "earlier-7" {
		t.Fatalf("acp id %q", s.AcpId())
	}
	r := &reader{t: t, session: s}
	if said := r.said(); said != "replayed earlier-7" {
		t.Fatalf("said %q", said)
	}
}

func TestReadersAttachLateAndResume(t *testing.T) {
	s := startFake(t, Options{})
	first := &reader{t: t, session: s}
	prompt(t, s, "hello")
	first.next(EventTurnEnd)

	// a second reader, attached after the turn, reads it all
	second := &reader{t: t, session: s}
	if said := second.said(); said != "hi" {
		t.Fatalf("late reader: %q", said)
	}
	// and one resuming from the first's position misses nothing new
	resumed := &reader{t: t, session: s, last: first.last}
	prompt(t, s, "hello")
	if said := resumed.said(); said != "hi" {
		t.Fatalf("resumed reader: %q", said)
	}
}

func TestACrashEndsTheSession(t *testing.T) {
	s := startFake(t, Options{})
	r := &reader{t: t, session: s}
	prompt(t, s, "crash")
	exit := r.next(EventExit)
	if !strings.Contains(string(exit.Data), `"code":3`) {
		t.Fatalf("exit %s", exit.Data)
	}
	if _, _, done := s.Events(r.last); !done {
		t.Fatal("events go on after the exit")
	}
	stderr := false
	events, _, _ := s.Events(0)
	for _, e := range events {
		if e.Kind == EventStderr && strings.Contains(string(e.Data), "fake agent ready") {
			stderr = true
		}
	}
	if !stderr {
		t.Fatal("stderr wasn't recorded")
	}
}

func TestOwnedSessionEndsWithItsContext(t *testing.T) {
	owned := startFake(t, Options{})
	kept := startFake(t, Options{})
	owner := uint8(240)
	Register(owned, &types.Context{Id: owner, Serial: 1}, true)
	Register(kept, &types.Context{Id: owner, Serial: 1}, false)

	if _, ok := Get(owned.Id); !ok {
		t.Fatal("not registered")
	}

	process.EndContext(owner)

	select {
	case <-owned.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the owned session survived its context")
	}
	select {
	case <-kept.Done():
		t.Fatal("a session without an owner ended")
	case <-time.After(200 * time.Millisecond):
	}
	// kept keeps answering, to any reader
	r := &reader{t: t, session: kept}
	prompt(t, kept, "hello")
	if said := r.said(); said != "hi" {
		t.Fatalf("said %q", said)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := Get(owned.Id); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an ended session stays registered")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The briefing goes ahead of the first prompt only, and never in the events
func TestBriefingOnceAheadOfTheFirstPrompt(t *testing.T) {
	s := startFake(t, Options{Briefing: "about FullStacked"})
	r := &reader{t: t, session: s}
	prompt(t, s, "blocks")
	if said := r.said(); said != "2 about FullStacked" {
		t.Fatalf("first turn: %q", said)
	}
	r.next(EventTurnEnd)
	prompt(t, s, "blocks")
	if said := r.said(); said != "1 blocks" {
		t.Fatalf("second turn: %q", said)
	}
	events, _, _ := s.Events(0)
	for _, e := range events {
		if e.Kind == EventPrompt && strings.Contains(string(e.Data), "about FullStacked") {
			t.Fatalf("the briefing is in the events: %s", e.Data)
		}
	}
}
