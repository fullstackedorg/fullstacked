package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// A client's connection to the agent server: JSON text messages.
//
//	client:  {id, method, params}
//	server:  {id, result} or {id, error}
//	         {thread, session, event}   an event of a thread followed
//	         {thread, session, end}     its harness ended
//
// Requests are answered as they complete, not in order. What a client may
// ask is the methods below and nothing else: no commands, and no files but
// those it attaches to a prompt.

type clientMessage struct {
	Id     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type serverMessage struct {
	Id     int64  `json:"id,omitempty"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`

	Thread  string `json:"thread,omitempty"`
	Session string `json:"session,omitempty"`
	Event   *Event `json:"event,omitempty"`
	End     bool   `json:"end,omitempty"`
}

type params struct {
	Harness string `json:"harness"`
	Project string `json:"project"`
	Thread  string `json:"thread"`
	Session string `json:"session"`
	After   int64  `json:"after"`
	Text    string `json:"text"`
	Request int64  `json:"request"`
	Mode    string `json:"mode"`

	Answer json.RawMessage `json:"answer"`

	// a file to attach, then its parts (base64), then the ids of a prompt's
	Name   string   `json:"name"`
	Size   int64    `json:"size"`
	File   string   `json:"file"`
	Offset int64    `json:"offset"`
	Data   []byte   `json:"data"`
	Files  []string `json:"files"`
}

// AgentHarness is a harness of the agent, one of those it can start
type AgentHarness struct {
	Id   string `json:"id"`
	Name string `json:"name"`
}

// Followed is the answer to follow: the thread's events come next
type Followed struct {
	Thread ThreadInfo `json:"thread"`
	// the run of its harness the events are of. Their ids start over with
	// each: a client that comes back sends the session it read with the id.
	Session string `json:"session"`
	// the last event that already happened
	Last int64 `json:"last"`
	// session/new's (or session/load's) result: the harness's modes
	New json.RawMessage `json:"new"`
	// the mode set since, "" for the one in new
	Mode string `json:"mode"`
}

const (
	// a prompt with a file pasted in it
	maxClientMessage = 16 << 20
	pingInterval     = 30 * time.Second
	pingTimeout      = 20 * time.Second
)

type connection struct {
	server *Server
	ws     *websocket.Conn
	scope  Scope
	ctx    context.Context
	cancel context.CancelFunc

	mutex sync.Mutex
	// the threads followed, by id: what stops each
	following map[string]context.CancelFunc
}

func newConnection(server *Server, ws *websocket.Conn, scope Scope) *connection {
	ws.SetReadLimit(maxClientMessage)
	ctx, cancel := context.WithCancel(server.ctx)
	return &connection{server: server, ws: ws, scope: scope, ctx: ctx, cancel: cancel, following: map[string]context.CancelFunc{}}
}

// run answers the client until it leaves or the server closes. The threads
// it started go on without it.
func (c *connection) run() {
	defer c.ws.CloseNow()
	defer c.cancel()
	go c.keepAlive()
	for {
		kind, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		var m clientMessage
		if kind != websocket.MessageText || json.Unmarshal(data, &m) != nil || m.Id == 0 {
			c.ws.Close(websocket.StatusPolicyViolation, "not a request")
			return
		}
		// starting a harness takes seconds: it doesn't hold the others
		go c.answer(m)
	}
}

// keepAlive finds a client gone without closing (asleep, off the network)
func (c *connection) keepAlive() {
	tick := time.NewTicker(pingInterval)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
		}
		ctx, cancel := context.WithTimeout(c.ctx, pingTimeout)
		err := c.ws.Ping(ctx)
		cancel()
		if err != nil {
			c.cancel()
			return
		}
	}
}

func (c *connection) send(m serverMessage) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.ws.Write(c.ctx, websocket.MessageText, data)
}

func (c *connection) answer(m clientMessage) {
	var p params
	var result any
	var err error
	// what starts once the answer is sent (a thread's events)
	var then func()
	if len(m.Params) > 0 {
		err = json.Unmarshal(m.Params, &p)
	}
	if err == nil {
		result, then, err = c.call(m.Method, p)
	}
	if err != nil {
		c.send(serverMessage{Id: m.Id, Error: err.Error()})
		return
	}
	if result == nil {
		result = struct{}{}
	}
	if c.send(serverMessage{Id: m.Id, Result: result}) == nil && then != nil {
		then()
	}
}

func (c *connection) call(method string, p params) (any, func(), error) {
	switch method {
	case "agent":
		return c.server.agent(), nil, nil
	case "harnesses":
		return c.harnesses(), nil, nil
	case "projects":
		projects, err := c.projects()
		return projects, nil, err
	case "threads":
		return c.threads(), nil, nil
	case "start":
		info, err := c.start(p)
		return info, nil, err
	}

	t, err := c.thread(p.Thread)
	if err != nil {
		return nil, nil, err
	}
	threads := c.server.threads
	switch method {
	case "follow":
		return c.follow(t, p)
	case "unfollow":
		c.unfollow(p.Thread)
		return nil, nil, nil
	case "prompt":
		if p.Text == "" && len(p.Files) == 0 {
			return nil, nil, errors.New("a prompt is required")
		}
		return nil, nil, threads.prompt(t, p.Text, p.Files, c.server.noteFor)
	case "attach":
		file, err := threads.attach(t, p.Name, p.Size)
		return file, nil, err
	case "write":
		file, err := threads.write(t, p.File, p.Offset, p.Data)
		return file, nil, err
	case "detach":
		return nil, nil, threads.detach(t, p.File)
	}

	// what follows is for a running harness only
	s, running := threads.running(t)
	switch method {
	case "answer":
		if !running {
			return nil, nil, errors.New("the thread waits for no answer")
		}
		return nil, nil, s.Answer(p.Request, p.Answer)
	case "cancel":
		if !running {
			return nil, nil, nil
		}
		return nil, nil, s.Cancel()
	case "mode":
		if !running {
			return nil, nil, errors.New("the thread isn't running")
		}
		return nil, nil, threads.setMode(t, s, p.Mode)
	case "close":
		// its harness ends, the thread can be resumed
		if running {
			s.Close()
		}
		return nil, nil, nil
	}
	return nil, nil, fmt.Errorf("unknown method %q", method)
}

func (c *connection) harnesses() []AgentHarness {
	list := []AgentHarness{}
	for _, e := range Harnesses() {
		if _, found := Find(e); found && c.scope.harness(e.Id) {
			list = append(list, AgentHarness{Id: e.Id, Name: e.Name})
		}
	}
	return list
}

func (c *connection) projects() ([]string, error) {
	all, err := c.server.threads.projects()
	if err != nil {
		return nil, err
	}
	allowed := []string{}
	for _, project := range all {
		if c.scope.project(project) {
			allowed = append(allowed, project)
		}
	}
	return allowed, nil
}

func (c *connection) threads() []ThreadInfo {
	list := []ThreadInfo{}
	for _, t := range c.server.threads.all() {
		if info := c.server.threads.info(t); c.scope.thread(info) {
			list = append(list, info)
		}
	}
	return list
}

// thread is the thread id names, if the connection may reach it
func (c *connection) thread(id string) (*thread, error) {
	t, ok := c.server.threads.get(id)
	if !ok || !c.scope.thread(c.server.threads.info(t)) {
		return nil, fmt.Errorf("no thread %q", id)
	}
	return t, nil
}

func (c *connection) start(p params) (*ThreadInfo, error) {
	project, err := cleanProject(p.Project)
	if err != nil {
		return nil, err
	}
	// limited to one project, it doesn't have to know its folder
	if project == "" && len(c.scope.Projects) == 1 {
		project = c.scope.Projects[0]
	}
	if !c.scope.project(project) {
		return nil, fmt.Errorf("no project %q", p.Project)
	}
	if !c.scope.harness(p.Harness) {
		return nil, fmt.Errorf("no harness %q", p.Harness)
	}
	// limited to some threads, it can't make another one
	if c.scope.Threads != nil {
		return nil, errors.New("this connection can't start a thread")
	}
	t, err := c.server.threads.create(p.Harness, project, c.scope.Source)
	if err != nil {
		return nil, err
	}
	info := c.server.threads.info(t)
	where := project
	if where == "" {
		where = "the agent's folder"
	}
	c.server.log(fmt.Sprintf("thread %s: %s in %s", info.Id, info.Harness, where))
	return &info, nil
}

func (c *connection) follow(t *thread, p params) (any, func(), error) {
	s, err := c.server.threads.resume(t)
	if err != nil {
		return nil, nil, err
	}
	after := p.After
	if p.Session != s.Id {
		after = 0
	}
	answer := Followed{
		Thread:  c.server.threads.info(t),
		Session: s.Id,
		Last:    s.log.last(),
		New:     s.New,
		Mode:    s.Mode(),
	}
	return answer, func() { c.stream(answer.Thread.Id, s, after) }, nil
}

// stream sends the events of s after an id, until its harness ends or the
// client unfollows (or follows again: the previous stream stops)
func (c *connection) stream(thread string, s *Session, after int64) {
	ctx, stop := context.WithCancel(c.ctx)
	defer stop()
	c.mutex.Lock()
	if previous, ok := c.following[thread]; ok {
		previous()
	}
	c.following[thread] = stop
	c.mutex.Unlock()

	for {
		events, more, ended := s.Events(after)
		for _, e := range events {
			if ctx.Err() != nil || c.send(serverMessage{Thread: thread, Session: s.Id, Event: &e}) != nil {
				return
			}
			after = e.Id
		}
		if ended {
			c.send(serverMessage{Thread: thread, Session: s.Id, End: true})
			return
		}
		select {
		case <-more:
		case <-ctx.Done():
			return
		}
	}
}

func (c *connection) unfollow(thread string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if stop, ok := c.following[thread]; ok {
		stop()
		delete(c.following, thread)
	}
}
