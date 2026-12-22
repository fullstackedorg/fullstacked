package agents

import (
	"bytes"
	"encoding/json"

	"github.com/coder/acp-go-sdk"
)

// tap reads every message the harness sends, as the ACP connection reads it,
// and records what the typed client doesn't: session updates as sent, and
// every other method (known or not), so nothing a harness says is dropped.
// Requests that wait for the user are recorded by the client (Session.ask).
type tap struct {
	session *Session
	line    []byte
}

// waiting for the user, recorded by Session.ask with an id to answer
var asked = map[string]bool{
	acp.ClientMethodSessionRequestPermission: true,
	acp.ClientMethodElicitationCreate:        true,
}

func (t *tap) Write(data []byte) (int, error) {
	t.line = append(t.line, data...)
	for {
		end := bytes.IndexByte(t.line, '\n')
		if end < 0 {
			break
		}
		t.message(t.line[:end])
		t.line = t.line[end+1:]
	}
	// a line never ends: keep memory bounded, the connection fails on it
	if len(t.line) > maxLine {
		t.line = nil
	}
	return len(data), nil
}

const maxLine = 64 << 20

func (t *tap) message(line []byte) {
	var m struct {
		Id     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil || m.Method == "" {
		// a response to one of our requests, or not JSON-RPC
		return
	}
	switch {
	case m.Method == acp.ClientMethodSessionUpdate:
		if params := withoutBriefing(m.Params); params != nil {
			t.session.log.add(EventUpdate, params)
		}
	case asked[m.Method]:
	default:
		t.session.log.add(EventMessage, map[string]any{
			"method":  m.Method,
			"params":  m.Params,
			"request": len(m.Id) > 0,
		})
	}
}
