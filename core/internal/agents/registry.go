package agents

import (
	"crypto/rand"
	"encoding/hex"
	"sync"

	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
)

// The core's sessions, by id. Each belongs to the context that started it:
// no other context lists it or reaches it, even knowing its id. A session
// that outlives its context (not ended with it) goes to the next context of
// the same project folder that asks for it, the project reopened.
type entry struct {
	session *Session
	owner   types.ContextRef
	root    string
}

var (
	sessionsMutex sync.Mutex
	sessions      = map[string]*entry{}
)

// Register keeps s, started by ctx, until its harness exits. endsWithIt ends
// it when ctx ends (the shell's agent: a direct conversation).
func Register(s *Session, ctx *types.Context, endsWithIt bool) {
	sessionsMutex.Lock()
	sessions[s.Id] = &entry{
		session: s,
		owner:   types.ContextRef{Id: ctx.Id, Serial: ctx.Serial},
		root:    ctx.Directories.Root,
	}
	sessionsMutex.Unlock()

	if endsWithIt {
		process.Own(ctx.Id, s.proc)
	}

	go func() {
		<-s.Done()
		sessionsMutex.Lock()
		delete(sessions, s.Id)
		sessionsMutex.Unlock()
	}()
}

// Reach gives ctx the session id names if it is ctx's: one it started, or
// one whose context ended, started in ctx's project folder. Any other is
// "no session", as if it didn't exist.
func Reach(ctx *types.Context, id string) (*Session, bool) {
	sessionsMutex.Lock()
	defer sessionsMutex.Unlock()
	e, ok := sessions[id]
	if !ok || !e.reachableBy(ctx) {
		return nil, false
	}
	e.owner = types.ContextRef{Id: ctx.Id, Serial: ctx.Serial}
	return e.session, true
}

// Of lists the sessions ctx reaches
func Of(ctx *types.Context) []*Session {
	sessionsMutex.Lock()
	defer sessionsMutex.Unlock()
	list := []*Session{}
	for _, e := range sessions {
		if e.reachableBy(ctx) {
			list = append(list, e.session)
		}
	}
	return list
}

func (e *entry) reachableBy(ctx *types.Context) bool {
	if ctx == nil {
		return false
	}
	if e.owner.Id == ctx.Id && e.owner.Serial == ctx.Serial {
		return true
	}
	if e.root == "" || e.root != ctx.Directories.Root {
		return false
	}
	// the same project: only once the context that holds it has ended
	owner, alive := store.GetContext(e.owner.Id)
	return !alive || owner.Serial != e.owner.Serial
}

// Get and All see every session: for the core's own code and tests, never a
// page (the bridge goes through Reach and Of)
func Get(id string) (*Session, bool) {
	sessionsMutex.Lock()
	defer sessionsMutex.Unlock()
	e, ok := sessions[id]
	if !ok {
		return nil, false
	}
	return e.session, true
}

func All() []*Session {
	sessionsMutex.Lock()
	defer sessionsMutex.Unlock()
	list := make([]*Session, 0, len(sessions))
	for _, e := range sessions {
		list = append(list, e.session)
	}
	return list
}

func newId() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}
