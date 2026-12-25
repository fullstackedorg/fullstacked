package process

import (
	"sync"
	"time"
)

// KillGrace is how long a process has to exit after SIGTERM before its tree
// is killed.
var KillGrace = 3 * time.Second

// The processes a context owns end with it (store.endContext calls
// EndContext). A context id is reused only after its context ended, so an id
// names one owner at a time.
var (
	ownedMutex sync.Mutex
	owned      = map[uint8]map[*Process]struct{}{}
)

// Own makes p end when the context ctxId ends. It stops owning p once p
// exited on its own.
func Own(ctxId uint8, p *Process) {
	ownedMutex.Lock()
	if owned[ctxId] == nil {
		owned[ctxId] = map[*Process]struct{}{}
	}
	owned[ctxId][p] = struct{}{}
	ownedMutex.Unlock()

	go func() {
		<-p.Done()
		ownedMutex.Lock()
		delete(owned[ctxId], p)
		if len(owned[ctxId]) == 0 {
			delete(owned, ctxId)
		}
		ownedMutex.Unlock()
	}()
}

// EndContext kills every process the context owns, in parallel, and returns
// once they all exited.
func EndContext(ctxId uint8) {
	ownedMutex.Lock()
	processes := owned[ctxId]
	delete(owned, ctxId)
	ownedMutex.Unlock()

	var wg sync.WaitGroup
	for p := range processes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.Kill(KillGrace)
		}()
	}
	wg.Wait()
}
