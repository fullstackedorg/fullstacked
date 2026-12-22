package agents

import (
	_ "embed"
	"encoding/json"
)

// The harnesses this release runs, tested. The user installs them: another
// ACP agent is one more entry.
//
//go:embed catalog.json
var catalogJSON []byte

type Entry struct {
	Id   string `json:"id"`
	Name string `json:"name"`
	// the subscription that signs it in, in the user's terms
	Subscription string `json:"subscription"`
	// its provider's page, where the user installs it
	Install string `json:"install"`
	// its program, as its installer names it
	Command string `json:"command"`
	// what makes the program speak ACP
	Args []string `json:"args,omitempty"`
	// or the adapter that speaks ACP for it
	Adapter *Adapter `json:"adapter,omitempty"`
	// its full-permission mode; none when its default is
	Mode string            `json:"mode,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

var catalog = func() []Entry {
	var entries []Entry
	if err := json.Unmarshal(catalogJSON, &entries); err != nil {
		panic("agents: catalog.json: " + err.Error())
	}
	return entries
}()

func Harnesses() []Entry {
	return append([]Entry(nil), catalog...)
}

func Harness(id string) (Entry, bool) {
	for _, e := range catalog {
		if e.Id == id {
			return e, true
		}
	}
	return Entry{}, false
}
