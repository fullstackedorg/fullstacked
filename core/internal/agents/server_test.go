package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fullstackedorg/fullstacked/internal/process"

	"github.com/coder/websocket"
)

func startFakeHarness(harness, root, load, mode, source string) (*Session, error) {
	return StartSession(Options{
		Harness:  harness,
		Root:     root,
		Load:     load,
		Mode:     mode,
		Briefing: Briefing,
		Spec:     process.Spec{Path: os.Args[0], Env: []string{"AGENTS_HELPER=fake"}},
	})
}

type authorizer = func(context.Context, ConnectionRequest) (Authorization, error)

// serveFake runs an agent server of folder whose harnesses are the fake one
func serveFake(t *testing.T, folder string, authorize authorizer) *Server {
	t.Helper()
	needsProcesses(t)
	s, err := StartServer(ServeOptions{Folder: folder, Name: "test", Port: 19000}, authorize, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.threads.start = startFakeHarness
	t.Cleanup(s.Close)
	return s
}

func useConfigDir(t *testing.T) {
	t.Setenv("FULLSTACKED_AGENT_DIR", t.TempDir())
}

// A plugin's note goes ahead of the prompt it was asked for: the harness gets
// it, the thread's readers don't
func TestNoteAheadOfEachPrompt(t *testing.T) {
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "demo"), 0755); err != nil {
		t.Fatal(err)
	}
	s := serveFake(t, folder, nil)
	asked := []NoteRequest{}
	s.note = func(_ context.Context, r NoteRequest) (string, error) {
		asked = append(asked, r)
		if len(asked) == 3 {
			return "", errors.New("broken")
		}
		return fmt.Sprintf("note %d", len(asked)), nil
	}
	c := connect(t, s, "/")
	var thread ThreadInfo
	c.call("start", map[string]any{"harness": "claude", "project": "demo"}, &thread)
	c.call("follow", map[string]any{"thread": thread.Id}, nil)
	// the first prompt has the briefing too
	for turn, blocks := range []string{"3 ", "2 ", "1 "} {
		c.call("prompt", map[string]any{"thread": thread.Id, "text": "blocks"}, nil)
		c.until(func(m serverMessage) bool {
			raw, _ := json.Marshal(m)
			if strings.Contains(string(raw), "note ") && turn != 1 {
				t.Fatalf("a reader sees the note: %s", raw)
			}
			return strings.Contains(string(raw), `"text":"`+blocks)
		})
		c.until(func(m serverMessage) bool {
			raw, _ := json.Marshal(m)
			return strings.Contains(string(raw), string(EventTurnEnd))
		})
	}
	if len(asked) != 3 || asked[0].Thread != thread.Id || asked[0].Project != "demo" || asked[0].Id == asked[1].Id {
		t.Fatalf("asked: %+v", asked)
	}
}

type testClient struct {
	t      *testing.T
	ws     *websocket.Conn
	nextId int64
	// events read while waiting for an answer
	events []serverMessage
}

func connect(t *testing.T, s *Server, path string) *testClient {
	t.Helper()
	ws, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(s.Url, "http")+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(maxClientMessage)
	t.Cleanup(func() { ws.CloseNow() })
	return &testClient{t: t, ws: ws}
}

func (c *testClient) read() serverMessage {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, data, err := c.ws.Read(ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	var m serverMessage
	if err := json.Unmarshal(data, &m); err != nil {
		c.t.Fatal(err)
	}
	return m
}

func (c *testClient) try(method string, params any, result any) error {
	c.t.Helper()
	c.nextId++
	raw, _ := json.Marshal(params)
	message, _ := json.Marshal(clientMessage{Id: c.nextId, Method: method, Params: raw})
	if err := c.ws.Write(context.Background(), websocket.MessageText, message); err != nil {
		c.t.Fatal(err)
	}
	for {
		m := c.read()
		if m.Id == 0 {
			c.events = append(c.events, m)
			continue
		}
		if m.Error != "" {
			return errors.New(m.Error)
		}
		if result != nil {
			raw, _ := json.Marshal(m.Result)
			json.Unmarshal(raw, result)
		}
		return nil
	}
}

func (c *testClient) call(method string, params any, result any) {
	c.t.Helper()
	if err := c.try(method, params, result); err != nil {
		c.t.Fatalf("%s: %v", method, err)
	}
}

// until reads events up to one that satisfies done, and returns it
func (c *testClient) until(done func(serverMessage) bool) serverMessage {
	c.t.Helper()
	for {
		var m serverMessage
		if len(c.events) > 0 {
			m, c.events = c.events[0], c.events[1:]
		} else {
			m = c.read()
		}
		if done(m) {
			return m
		}
	}
}

func ofKind(kind EventKind) func(serverMessage) bool {
	return func(m serverMessage) bool { return m.Event != nil && m.Event.Kind == kind }
}

func saying(text string) func(serverMessage) bool {
	return func(m serverMessage) bool {
		return m.Event != nil && m.Event.Kind == EventUpdate && strings.Contains(string(m.Event.Data), text)
	}
}

func TestServerTellsWhatItIs(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	info, err := readInfo(s.Url)
	if err != nil || info.Name != "test" || info.Protocol != Protocol {
		t.Fatalf("%+v %v", info, err)
	}
	if found := FindServers(19000); len(found) == 0 || found[0].Id != s.Info.Id {
		t.Fatalf("found %+v", found)
	}
	if _, err := StartServer(ServeOptions{Folder: s.Folder, Port: 19000}, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "already runs") {
		t.Fatalf("a second server of the folder: %v", err)
	}
}

// A page open in a browser can reach localhost: it must not drive the agents
func TestServerRefusesWebPages(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	for _, origin := range []string{"https://example.com", "null", s.Url} {
		_, response, err := websocket.Dial(t.Context(), s.Url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
			t.Fatalf("origin %s: %v %v", origin, response, err)
		}
	}
}

func TestServerListensOnThisComputerOnly(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	addresses, _ := net.InterfaceAddrs()
	for _, a := range addresses {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.To4() == nil {
			continue
		}
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(n.IP.String(), portOf(s)), time.Second); err == nil {
			c.Close()
			t.Fatalf("reached through %s", n.IP)
		}
	}
}

func portOf(s *Server) string {
	return s.Url[strings.LastIndex(s.Url, ":")+1:]
}

func TestServerTakesTheNextFreePort(t *testing.T) {
	useConfigDir(t)
	first := serveFake(t, t.TempDir(), nil)
	second := serveFake(t, t.TempDir(), nil)
	if second.Port <= first.Port {
		t.Fatalf("ports %d then %d", first.Port, second.Port)
	}
	// a server on every address (the dev server) holds its port too
	other, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	taken := other.Addr().(*net.TCPAddr).Port
	listeners, port, err := listen("", taken)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range listeners {
		l.Close()
	}
	if port == taken {
		t.Fatal("took a port another server answers on")
	}
}

func TestThreadOverTheServer(t *testing.T) {
	useConfigDir(t)
	folder := t.TempDir()
	os.Mkdir(filepath.Join(folder, "demo"), 0o755)
	os.Mkdir(filepath.Join(folder, ".git"), 0o755)
	s := serveFake(t, folder, nil)
	c := connect(t, s, "")

	var projects []string
	c.call("projects", nil, &projects)
	if len(projects) != 1 || projects[0] != "demo" {
		t.Fatalf("projects %v", projects)
	}

	var thread ThreadInfo
	c.call("start", params{Harness: "fake", Project: "demo"}, &thread)
	var followed Followed
	c.call("follow", params{Thread: thread.Id}, &followed)
	if followed.Session == "" || followed.Thread.State != ThreadReady {
		t.Fatalf("%+v", followed)
	}
	c.call("prompt", params{Thread: thread.Id, Text: "write " + filepath.Join(s.Folder, "demo", "a.txt")}, nil)
	c.until(saying("ok"))
	c.until(ofKind(EventTurnEnd))
	if data, _ := os.ReadFile(filepath.Join(folder, "demo", "a.txt")); string(data) != "written" {
		t.Fatalf("wrote %q", data)
	}

	var threads []ThreadInfo
	c.call("threads", nil, &threads)
	if len(threads) != 1 || !strings.HasPrefix(threads[0].Title, "write ") || threads[0].Project != "demo" {
		t.Fatalf("threads %+v", threads)
	}
}

// A request goes to every client following the thread; one of them answers
func TestAnotherClientAnswers(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	first, second := connect(t, s, ""), connect(t, s, "")
	var thread ThreadInfo
	first.call("start", params{Harness: "fake"}, &thread)
	first.call("follow", params{Thread: thread.Id}, nil)
	second.call("follow", params{Thread: thread.Id}, nil)
	first.call("prompt", params{Thread: thread.Id, Text: "permission"}, nil)

	var request struct{ Id int64 }
	json.Unmarshal(second.until(ofKind(EventRequest)).Event.Data, &request)
	var threads []ThreadInfo
	second.call("threads", nil, &threads)
	if threads[0].State != ThreadWaiting {
		t.Fatalf("state %s", threads[0].State)
	}
	second.call("answer", params{
		Thread: thread.Id, Request: request.Id,
		Answer: json.RawMessage(`{"outcome":{"outcome":"selected","optionId":"yes"}}`),
	}, nil)
	first.until(ofKind(EventAnswered))
	first.until(saying("chose yes"))
}

// A thread goes on without its client, which reads what it missed
func TestClientComesBack(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	c := connect(t, s, "")
	var thread ThreadInfo
	c.call("start", params{Harness: "fake"}, &thread)
	var followed Followed
	c.call("follow", params{Thread: thread.Id}, &followed)
	c.call("prompt", params{Thread: thread.Id, Text: "permission"}, nil)
	request := c.until(ofKind(EventRequest))
	c.ws.CloseNow()

	back := connect(t, s, "")
	back.call("answer", params{Thread: thread.Id, Request: 1, Answer: json.RawMessage(`{"outcome":{"outcome":"selected","optionId":"no"}}`)}, nil)
	back.call("follow", params{Thread: thread.Id, Session: followed.Session, After: request.Event.Id}, nil)
	next := back.until(func(m serverMessage) bool { return m.Event != nil })
	if next.Event.Id != request.Event.Id+1 {
		t.Fatalf("resumed at %d after %d", next.Event.Id, request.Event.Id)
	}
	back.until(saying("chose no"))
}

func TestThreadsOutliveTheServer(t *testing.T) {
	useConfigDir(t)
	folder := t.TempDir()
	first := serveFake(t, folder, nil)
	c := connect(t, first, "")
	var thread ThreadInfo
	c.call("start", params{Harness: "fake"}, &thread)
	c.call("prompt", params{Thread: thread.Id, Text: "hello"}, nil)
	first.Close()

	c = connect(t, serveFake(t, folder, nil), "")
	var threads []ThreadInfo
	c.call("threads", nil, &threads)
	if len(threads) != 1 || threads[0].Id != thread.Id || threads[0].State != ThreadIdle || threads[0].Title != "hello" {
		t.Fatalf("threads %+v", threads)
	}
	// following starts its harness again, with the conversation loaded
	c.call("follow", map[string]any{"thread": thread.Id}, nil)
	c.until(saying("replayed fake-1"))
	c.call("prompt", params{Thread: thread.Id, Text: "hello"}, nil)
	c.until(saying("hi"))
}

func TestCloseEndsTheHarnessNotTheThread(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	c := connect(t, s, "")
	var thread ThreadInfo
	c.call("start", params{Harness: "fake"}, &thread)
	c.call("follow", map[string]any{"thread": thread.Id}, nil)
	c.call("close", params{Thread: thread.Id}, nil)
	c.until(func(m serverMessage) bool { return m.End })
	c.call("prompt", params{Thread: thread.Id, Text: "hello"}, nil)
	c.call("follow", map[string]any{"thread": thread.Id}, nil)
	c.until(saying("hi"))
}

func TestThreadsStayInTheFolder(t *testing.T) {
	useConfigDir(t)
	s := serveFake(t, t.TempDir(), nil)
	c := connect(t, s, "")
	for _, project := range []string{"..", "../other", "a/../..", "/", "/etc", "missing"} {
		if err := c.try("start", params{Harness: "fake", Project: project}, nil); err == nil {
			t.Errorf("started in %q", project)
		}
	}
	if err := c.try("read", params{}, nil); err == nil {
		t.Error("an unknown method was answered")
	}
}

func TestPluginRefusesAndScopes(t *testing.T) {
	useConfigDir(t)
	folder := t.TempDir()
	os.Mkdir(filepath.Join(folder, "mine"), 0o755)
	os.Mkdir(filepath.Join(folder, "other"), 0o755)
	s := serveFake(t, folder, func(_ context.Context, r ConnectionRequest) (Authorization, error) {
		switch r.Url {
		case "/?token=all":
			return Authorization{Allowed: true}, nil
		case "/?token=mine":
			return Authorization{Allowed: true, Scope: Scope{Projects: []string{"mine"}}}, nil
		}
		return Authorization{}, nil
	})

	_, response, err := websocket.Dial(t.Context(), s.Url, nil)
	if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("no token: %v %v", response, err)
	}
	if body, _ := io.ReadAll(response.Body); strings.Contains(string(body), folder) {
		t.Fatal("a refusal tells the folder")
	}

	all, mine := connect(t, s, "/?token=all"), connect(t, s, "/?token=mine")
	var other, own ThreadInfo
	all.call("start", params{Harness: "fake", Project: "other"}, &other)
	mine.call("start", params{Harness: "fake", Project: "mine"}, &own)

	for _, project := range []string{"other", "mine/../other"} {
		if err := mine.try("start", params{Harness: "fake", Project: project}, nil); err == nil {
			t.Errorf("started in %q outside of its scope", project)
		}
	}
	for _, method := range []string{"follow", "prompt", "answer", "cancel", "mode", "close"} {
		if err := mine.try(method, params{Thread: other.Id, Text: "hello"}, nil); err == nil || !strings.Contains(err.Error(), "no thread") {
			t.Errorf("%s on a thread outside of its scope: %v", method, err)
		}
	}
	var threads []ThreadInfo
	mine.call("threads", nil, &threads)
	if len(threads) != 1 || threads[0].Id != own.Id {
		t.Fatalf("threads %+v", threads)
	}
	var projects []string
	mine.call("projects", nil, &projects)
	if len(projects) != 1 || projects[0] != "mine" {
		t.Fatalf("projects %v", projects)
	}
}

// A program sees the threads it started, not the user's; the user sees both
func TestSourceSeesItsOwnThreads(t *testing.T) {
	useConfigDir(t)
	folder := t.TempDir()
	os.MkdirAll(filepath.Join(folder, "sam", "todo"), 0o755)
	s := serveFake(t, folder, func(_ context.Context, r ConnectionRequest) (Authorization, error) {
		scope := Scope{}
		if r.Url == "/?app" {
			scope = Scope{Projects: []string{"sam/todo"}, Source: "app"}
		}
		return Authorization{Allowed: true, Scope: scope}, nil
	})
	user, app := connect(t, s, "/"), connect(t, s, "/?app")

	var own, its ThreadInfo
	user.call("start", params{Harness: "fake", Project: "sam/todo"}, &own)
	// the only project it has, without naming it
	app.call("start", params{Harness: "fake"}, &its)
	if its.Project != "sam/todo" || its.Source != "app" || own.Source != "" {
		t.Fatalf("started %+v and %+v", own, its)
	}
	if err := app.try("follow", params{Thread: own.Id}, nil); err == nil {
		t.Error("the app reads the user's thread")
	}
	var seen, all []ThreadInfo
	app.call("threads", nil, &seen)
	user.call("threads", nil, &all)
	if len(seen) != 1 || seen[0].Id != its.Id || len(all) != 2 {
		t.Fatalf("the app sees %+v, the user %+v", seen, all)
	}

	// saved with it: still its own after a restart
	again, err := openThreads(s.Folder, ServeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if kept, ok := again.get(its.Id); !ok || kept.info.Source != "app" {
		t.Fatal("its source wasn't saved")
	}
}

func TestBriefingIsNotReplayed(t *testing.T) {
	message := func(text string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"sessionId": "1", "update": map[string]any{
			"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text},
		}})
		return raw
	}
	if left := shownUpdate(message(Briefing)); len(left) > 0 {
		t.Fatalf("left %s", left)
	}
	if left := shownUpdate(message(Briefing + "\nhello")); len(left) != 1 || strings.Contains(string(left[0]), "Context") || !strings.Contains(string(left[0]), `"hello"`) {
		t.Fatalf("left %s", left)
	}
	withHost := briefingWith("Push what works.")
	if !strings.Contains(withHost, "Push what works.\n[End of context]") {
		t.Fatalf("the host's lines aren't in %s", withHost)
	}
	if left := shownUpdate(message(withHost)); len(left) > 0 {
		t.Fatalf("left %s", left)
	}
	if own := message("hello"); string(shownUpdate(own)[0]) != string(own) {
		t.Fatal("changed the user's own message")
	}
}

func TestSettings(t *testing.T) {
	useConfigDir(t)
	settings, err := ReadSettings()
	if err != nil || settings.Name == "" || settings.Folder != "" {
		t.Fatalf("%+v %v", settings, err)
	}
	settings = Settings{Name: "studio", Folder: filepath.Join(t.TempDir(), "projects"), Harness: "claude"}
	if err := SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settings.Folder); err != nil {
		t.Fatal("the folder wasn't created")
	}
	if read, _ := ReadSettings(); read != settings {
		t.Fatalf("read %+v", read)
	}
}
