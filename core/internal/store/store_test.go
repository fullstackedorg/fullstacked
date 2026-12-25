package store

import (
	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/types"
	"path/filepath"
	"testing"
	"time"
)

func streamResponse(closed *int) types.CoreCallResponse {
	return types.CoreCallResponse{
		Type: types.CoreResponseStream,
		Stream: &types.ResponseStream{
			Close: func(ctx *types.Context, streamId uint32) {
				*closed++
			},
		},
	}
}

func startChild(t *testing.T, parent *types.Context, root string, safe bool) uint8 {
	t.Helper()
	id, err := NewChildContext(parent, root, safe)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func streamIdOf(t *testing.T, payload []byte) uint32 {
	if payload[0] != types.CoreResponseStream {
		t.Fatalf("expected a stream response, got %v", payload)
	}
	id, _ := serialization.Deserialize(payload, 1)
	return uint32(id.Data.(float64))
}

// a context holds more streams than one byte of ids (a pooled app: database
// and cache sockets, fetches), ids stay unique and skip 0 when they wrap
func TestStreamIdsPast255(t *testing.T) {
	dir := t.TempDir()
	ctxId := NewContext(dir, dir, true)
	t.Cleanup(func() { EndContext(ctxId) })
	ctx, _ := GetContext(ctxId)

	closed := 0
	ids := map[uint32]bool{}
	for i := 0; i < 1000; i++ {
		payload, err := BuildResponse(ctx, streamResponse(&closed))
		if err != nil {
			t.Fatal(err)
		}
		id := streamIdOf(t, payload)
		if id == 0 || ids[id] {
			t.Fatalf("stream %d got id %d", i, id)
		}
		ids[id] = true
	}

	// the last id, then the search wraps to the ids freed at the start
	ctx.StreamsMutex.Lock()
	delete(ctx.Streams, 1)
	ctx.NextStreamId = uint32(MaxStreamId)
	ctx.StreamsMutex.Unlock()

	payload, _ := BuildResponse(ctx, streamResponse(&closed))
	if id := streamIdOf(t, payload); id != uint32(MaxStreamId) {
		t.Fatalf("expected the last id, got %d", id)
	}
	payload, _ = BuildResponse(ctx, streamResponse(&closed))
	if id := streamIdOf(t, payload); id != 1 {
		t.Fatalf("expected id 1 after the wrap, got %d", id)
	}
}

// with all stream ids taken, a stream response is an error response (the
// producer closed) instead of a search that never ends
func TestStreamIdsExhausted(t *testing.T) {
	maxStreamId := MaxStreamId
	MaxStreamId = 255
	t.Cleanup(func() { MaxStreamId = maxStreamId })

	dir := t.TempDir()
	ctxId := NewContext(dir, dir, true)
	t.Cleanup(func() { EndContext(ctxId) })
	ctx, _ := GetContext(ctxId)

	closed := 0
	for i := 0; i < 255; i++ {
		payload, err := BuildResponse(ctx, streamResponse(&closed))
		if err != nil || payload[0] != types.CoreResponseStream {
			t.Fatalf("stream %d: %v %v", i, payload, err)
		}
	}

	done := make(chan []byte)
	go func() {
		payload, _ := BuildResponse(ctx, streamResponse(&closed))
		done <- payload
	}()

	select {
	case payload := <-done:
		if payload[0] != types.CoreResponseError {
			t.Fatalf("expected an error response, got %v", payload)
		}
	case <-time.After(time.Second):
		t.Fatal("stream id search did not return")
	}

	if closed != 1 {
		t.Fatalf("the refused stream was closed %d times", closed)
	}

	// an id frees up, the next stream takes it
	ctx.StreamsMutex.Lock()
	delete(ctx.Streams, 42)
	ctx.StreamsMutex.Unlock()

	payload, err := BuildResponse(ctx, streamResponse(&closed))
	if err != nil || payload[0] != types.CoreResponseStream {
		t.Fatalf("freed id: %v %v", payload, err)
	}
}

// a context opened in safe mode has SAFE=1 in its environment, also after a
// run sets its own; a normal context has no SAFE
func TestSafeModeEnv(t *testing.T) {
	root := t.TempDir()

	safe := NewContext(root, root, true)
	defer EndContext(safe)
	ctx, _ := GetContext(safe)
	if ctx.Env[SafeEnv] != "1" {
		t.Fatalf("safe context: SAFE = %q, want 1", ctx.Env[SafeEnv])
	}

	SetEnvironmentData(safe, map[string]string{"FOO": "bar"})
	ctx, _ = GetContext(safe)
	if ctx.Env[SafeEnv] != "1" || ctx.Env["FOO"] != "bar" {
		t.Fatalf("safe context after SetEnvironmentData: %v", ctx.Env)
	}

	normal := NewContext(root, root, false)
	defer EndContext(normal)
	ctx, _ = GetContext(normal)
	if _, ok := ctx.Env[SafeEnv]; ok {
		t.Fatalf("normal context has SAFE: %v", ctx.Env)
	}
	SetEnvironmentData(normal, map[string]string{"FOO": "bar"})
	ctx, _ = GetContext(normal)
	if _, ok := ctx.Env[SafeEnv]; ok {
		t.Fatalf("normal context after SetEnvironmentData has SAFE: %v", ctx.Env)
	}
}

// the shell, which gets the OS's open links, is the oldest context a host
// started for a window of its own: a shell window opened while the previous
// one closes, or a second one that outlives the first, takes over once the
// older one ends or exits; contexts started by run never do
func TestHostContextTakesOneOpenLink(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "demo")

	host := NewHostContext(root, root, false)
	t.Cleanup(func() { EndContext(host) })
	if !TakeOpenLink(ctxOf(t, host)) {
		t.Fatal("a host context just started didn't take the open link")
	}
	if TakeOpenLink(ctxOf(t, host)) {
		t.Fatal("a host context took a second open link")
	}

	child := startChild(t, ctxOf(t, host), filepath.Join(root, "demo"), false)
	t.Cleanup(func() { EndContext(child) })
	plain := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(plain) })
	if TakeOpenLink(ctxOf(t, child)) || TakeOpenLink(ctxOf(t, plain)) {
		t.Fatal("a context started by run took an open link")
	}

	// a window open for a while (its page loaded) opens a new one instead
	loaded := NewHostContext(root, root, true)
	t.Cleanup(func() { EndContext(loaded) })
	OpenControlStream(ctxOf(t, loaded), 7)
	if TakeOpenLink(ctxOf(t, loaded)) {
		t.Fatal("a host context with its page loaded took an open link")
	}

	exited := NewHostContext(root, root, false)
	t.Cleanup(func() { EndContext(exited) })
	ctx := ctxOf(t, exited)
	ctxMutex.Lock()
	ctx.Exited = true
	ctxMutex.Unlock()
	if TakeOpenLink(ctx) {
		t.Fatal("an exited host context took an open link")
	}
}
