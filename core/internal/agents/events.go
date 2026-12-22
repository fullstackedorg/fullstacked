package agents

import (
	"encoding/json"
	"sync"
)

// The kind of an event: one of the Event constants below.
type EventKind = string

// What a session reports, in order. Data is the harness's own JSON where
// there is some (ACP's session/update params as sent), so a reader sees what
// the harness said, whatever the harness.
const (
	// session/update params
	EventUpdate EventKind = "update"
	// a request waiting for an answer: {id, method, params}
	EventRequest EventKind = "request"
	// a request answered, or withdrawn by the harness: {id, cancelled}
	EventAnswered EventKind = "answered"
	// any other message from the harness: {method, params, request}. A
	// request among them was answered by the client already (the files it
	// reads and writes, or "method not found").
	EventMessage EventKind = "message"
	// a prompt sent: {prompt}
	EventPrompt EventKind = "prompt"
	// the turn ended: {stopReason} or {error}
	EventTurnEnd EventKind = "turn-end"
	// a line the harness wrote on stderr
	EventStderr EventKind = "stderr"
	// the harness exited: {code}. The last event.
	EventExit EventKind = "exit"
)

type Event struct {
	// from 1, in order, never reused in a session
	Id   int64           `json:"id"`
	Kind EventKind       `json:"kind"`
	Data json.RawMessage `json:"data,omitempty"`
}

// eventLog keeps every event of a session, so a reader that attaches late,
// or drops and comes back, reads from the last id it saw.
type eventLog struct {
	mutex   sync.Mutex
	events  []Event
	changed chan struct{}
	closed  bool
}

func newEventLog() *eventLog {
	return &eventLog{changed: make(chan struct{})}
}

func (l *eventLog) add(kind string, data any) Event {
	raw, ok := data.(json.RawMessage)
	if !ok && data != nil {
		raw, _ = json.Marshal(data)
	}

	l.mutex.Lock()
	defer l.mutex.Unlock()
	event := Event{Id: int64(len(l.events)) + 1, Kind: kind, Data: raw}
	if l.closed {
		return event
	}
	l.events = append(l.events, event)
	close(l.changed)
	l.changed = make(chan struct{})
	return event
}

// last is the id of the last event, 0 for none
func (l *eventLog) last() int64 {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return int64(len(l.events))
}

// close ends the log: readers get what is left, then nothing more
func (l *eventLog) close() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if !l.closed {
		l.closed = true
		close(l.changed)
	}
}

// since returns the events after id, a channel closed when there are more,
// and whether the log is closed (nothing will come after these)
func (l *eventLog) since(id int64) ([]Event, <-chan struct{}, bool) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if id < 0 {
		id = 0
	}
	if id > int64(len(l.events)) {
		id = int64(len(l.events))
	}
	return append([]Event(nil), l.events[id:]...), l.changed, l.closed
}
