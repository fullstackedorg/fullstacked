package store

import (
	"fullstackedorg/fullstacked/types"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func mkdirs(t *testing.T, root string, dirs ...string) {
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

func ctxOf(t *testing.T, id uint8) *types.Context {
	ctx, ok := GetContext(id)
	if !ok {
		t.Fatalf("context %d is not running", id)
	}
	return ctx
}

func infoOf(infos []ContextInfo, id uint8) *ContextInfo {
	for i := range infos {
		if infos[i].Id == id {
			return &infos[i]
		}
	}
	return nil
}

func fastTimers(t *testing.T) {
	exit, close := exitDelay, closeTimeout
	exitDelay, closeTimeout = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { exitDelay, closeTimeout = exit, close })
}

func waitEnded(t *testing.T, ref types.ContextRef) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := getContextRef(ref); !ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("context %d still running", ref.Id)
}

func refOf(ctx *types.Context) types.ContextRef {
	return types.ContextRef{Id: ctx.Id, Serial: ctx.Serial}
}

// run records the caller as the parent, the parent lists the child; when the
// child ends, the parent forgets it
func TestRegistryParentAndChildren(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "a", "b")

	parentId := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(parentId) })
	parent := ctxOf(t, parentId)

	a := startChild(t, parent, filepath.Join(root, "a"), false)
	b := startChild(t, parent, filepath.Join(root, "b"), false)
	t.Cleanup(func() { EndContext(a); EndContext(b) })

	infos := ListContexts(parent)
	if info := infoOf(infos, parentId); info == nil || !info.Self || info.Directory != "/" || len(info.Children) != 2 {
		t.Fatalf("parent: %+v", info)
	}
	for _, id := range []uint8{a, b} {
		info := infoOf(infos, id)
		if info == nil || info.Parent == nil || *info.Parent != parentId || info.Self {
			t.Fatalf("child %d: %+v", id, info)
		}
	}
	if info := infoOf(infos, a); info.Directory != "/a" {
		t.Fatalf("child directory: %q", info.Directory)
	}

	EndContext(a)
	if info := infoOf(ListContexts(parent), parentId); len(info.Children) != 1 || info.Children[0] != int(b) {
		t.Fatalf("after the child ended: %+v", info)
	}
}

// a context that ends releases its children: they keep running, orphans
func TestRegistryEndReleasesChildren(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "a/b")

	top := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(top) })
	a := startChild(t, ctxOf(t, top), filepath.Join(root, "a"), false)
	t.Cleanup(func() { EndContext(a) })
	b := startChild(t, ctxOf(t, a), filepath.Join(root, "a/b"), false)
	t.Cleanup(func() { EndContext(b) })

	EndContext(a)
	info := infoOf(ListContexts(ctxOf(t, top)), b)
	if info == nil {
		t.Fatal("the child ended with its parent")
	}
	if info.Parent != nil {
		t.Fatalf("the child kept a parent: %d", *info.Parent)
	}
}

// ids are reused: a context that takes the id of an ended one has no parent
// and no children, and a stale link never reaches it
func TestRegistryReusedIdIsClean(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "a")

	top := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(top) })
	topCtx := ctxOf(t, top)
	child := startChild(t, topCtx, filepath.Join(root, "a"), false)
	childCtx := ctxOf(t, child)
	staleChildRef := refOf(childCtx)

	// the parent ends, then a context takes its id again
	topRef := refOf(topCtx)
	EndContext(top)
	NewContextWithCtxId(top, root, root, false)
	reused := ctxOf(t, top)
	if reused.Serial == topRef.Serial {
		t.Fatal("a new context kept the serial")
	}
	if reused.Parent != nil || len(reused.Children) != 0 {
		t.Fatalf("reused id: parent %v, children %v", reused.Parent, reused.Children)
	}
	if childCtx.Parent != nil {
		t.Fatal("the child points at the reused id")
	}

	// the child ends, its id is taken by a context of another parent: the old
	// link reaches nothing
	EndContext(child)
	NewContextWithCtxId(child, filepath.Join(root, "a"), filepath.Join(root, "a"), false)
	t.Cleanup(func() { EndContext(child) })
	if _, ok := getContextRef(staleChildRef); ok {
		t.Fatal("a stale reference reached the new context")
	}
	if _, err := ContextFor(reused, child, staleChildRef.Serial); err == nil {
		t.Fatal("ContextFor accepted a stale serial")
	}
	CloseContext(staleChildRef, false)
	if _, ok := GetContext(child); !ok {
		t.Fatal("closing a stale reference closed the new context")
	}
}

// exit --all closes the descendants, a plain exit releases them
func TestRegistryExitClosesOrReleases(t *testing.T) {
	fastTimers(t)
	root := t.TempDir()
	mkdirs(t, root, "a/b", "c")

	// exit --all
	top := NewContext(root, root, false)
	topCtx := ctxOf(t, top)
	a := startChild(t, topCtx, filepath.Join(root, "a"), false)
	aCtx := ctxOf(t, a)
	b := startChild(t, aCtx, filepath.Join(root, "a/b"), false)
	bCtx := ctxOf(t, b)
	ExitContext(top, true)
	for _, ref := range []types.ContextRef{refOf(topCtx), refOf(aCtx), refOf(bCtx)} {
		waitEnded(t, ref)
	}

	// exit
	top = NewContext(root, root, false)
	topCtx = ctxOf(t, top)
	c := startChild(t, topCtx, filepath.Join(root, "c"), false)
	t.Cleanup(func() { EndContext(c) })
	cCtx := ctxOf(t, c)
	ExitContext(top, false)
	waitEnded(t, refOf(topCtx))
	if _, ok := getContextRef(refOf(cCtx)); !ok {
		t.Fatal("a plain exit closed the child")
	}
	if cCtx.Parent != nil {
		t.Fatal("the child kept its parent")
	}
}

// a lookup finds the contexts of a directory in the caller's root, orphans
// included, never above or beside it, never in safe mode
func TestRegistryFindByDirectory(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "projects")
	mkdirs(t, base, "projects/demo/sub", "sibling")

	caller := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(caller) })
	callerCtx := ctxOf(t, caller)

	demo := startChild(t, callerCtx, filepath.Join(root, "demo"), false)
	t.Cleanup(func() { EndContext(demo) })
	// an orphan (run by a context 0 that ended), and one in safe mode
	orphan := NewContext(filepath.Join(root, "demo"), filepath.Join(root, "demo"), false)
	t.Cleanup(func() { EndContext(orphan) })
	safe := NewContext(filepath.Join(root, "demo"), filepath.Join(root, "demo"), true)
	t.Cleanup(func() { EndContext(safe) })
	sibling := NewContext(filepath.Join(base, "sibling"), filepath.Join(base, "sibling"), false)
	t.Cleanup(func() { EndContext(sibling) })

	for _, dir := range []string{"demo", "/demo", "./demo/", "demo/sub/.."} {
		found, err := FindContexts(callerCtx, dir)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if len(found) != 2 || infoOf(found, demo) == nil || infoOf(found, orphan) == nil {
			t.Fatalf("%s: found %+v", dir, found)
		}
	}

	for _, dir := range []string{"..", "../sibling", "/../sibling", "demo/../../sibling"} {
		if _, err := FindContexts(callerCtx, dir); err == nil {
			t.Fatalf("%s: a lookup outside the root was accepted", dir)
		}
	}

	if infoOf(ListContexts(callerCtx), sibling) != nil {
		t.Fatal("a context beside the root is listed")
	}
	if _, err := ContextFor(callerCtx, sibling, 0); err == nil {
		t.Fatal("a context beside the root can be acted on")
	}
	// from the project, the caller's root is above: not listed
	if infoOf(ListContexts(ctxOf(t, demo)), caller) != nil {
		t.Fatal("a context above the root is listed")
	}
}

type captured struct {
	mutex  sync.Mutex
	events map[uint32]int
}

func captureStreams(t *testing.T) *captured {
	c := &captured{events: map[uint32]int{}}
	previous := OnStreamData
	OnStreamData = func(ctx uint8, streamId uint32, size int) {
		c.mutex.Lock()
		c.events[streamId]++
		c.mutex.Unlock()
	}
	t.Cleanup(func() { OnStreamData = previous })
	return c
}

func (c *captured) count(streamId uint32) int {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.events[streamId]
}

// a page's control stream, as Contexts.Watch opens it
func openControl(t *testing.T, ctx *types.Context) uint32 {
	payload, err := BuildResponse(ctx, types.CoreCallResponse{
		Type: types.CoreResponseStream,
		Stream: &types.ResponseStream{
			Open:  func(ctx *types.Context, id uint32) { OpenControlStream(ctx, id) },
			Close: func(ctx *types.Context, id uint32) { CloseControlStream(ctx, id) },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := streamIdOf(t, payload)
	ctx.StreamsMutex.Lock()
	stream := ctx.Streams[id]
	stream.Opened = true
	ctx.StreamsMutex.Unlock()
	stream.Open(ctx, id)
	return id
}

// reload keeps the context (same id, same serial) and releases its children;
// without a page there is nothing to reload
func TestRegistryReloadKeepsTheId(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "a")
	streams := captureStreams(t)

	id := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(id) })
	ctx := ctxOf(t, id)
	child := startChild(t, ctx, filepath.Join(root, "a"), false)
	t.Cleanup(func() { EndContext(child) })

	if err := ReloadContext(ctx); err == nil {
		t.Fatal("reload without a page")
	}
	if err := ReloadStyles(ctx); err == nil {
		t.Fatal("styles reloaded without a page")
	}

	control := openControl(t, ctx)
	serial := ctx.Serial
	if err := ReloadStyles(ctx); err != nil {
		t.Fatal(err)
	}
	if streams.count(control) != 1 {
		t.Fatal("the page wasn't told to load its styles")
	}
	if err := ReloadContext(ctx); err != nil {
		t.Fatal(err)
	}
	if streams.count(control) != 2 {
		t.Fatalf("the page got %d events", streams.count(control))
	}
	after := ctxOf(t, id)
	if after != ctx || after.Serial != serial {
		t.Fatal("reload changed the context")
	}
	if len(after.Children) != 0 || ctxOf(t, child).Parent != nil {
		t.Fatal("reload kept the children")
	}
	if info := infoOf(ListContexts(ctx), id); !info.Window {
		t.Fatal("a context with a page has no window")
	}

	// a page loaded again: the previous control stream ends
	second := openControl(t, ctx)
	if ctx.ControlStreamId != second {
		t.Fatal("the new page's stream is not the control stream")
	}
	CloseControlStream(ctx, control)
	if ctx.ControlStreamId != second {
		t.Fatal("the end of the previous stream removed the new one")
	}
}

// close asks the page to exit, and ends the context anyway if it doesn't;
// recursive closes the descendants first, else they are released
func TestRegistryClose(t *testing.T) {
	fastTimers(t)
	root := t.TempDir()
	mkdirs(t, root, "a/b")
	streams := captureStreams(t)

	top := NewContext(root, root, false)
	t.Cleanup(func() { EndContext(top) })
	a := startChild(t, ctxOf(t, top), filepath.Join(root, "a"), false)
	aCtx := ctxOf(t, a)
	b := startChild(t, aCtx, filepath.Join(root, "a/b"), false)
	t.Cleanup(func() { EndContext(b) })
	bCtx := ctxOf(t, b)
	control := openControl(t, aCtx)

	CloseContext(refOf(aCtx), false)
	if streams.count(control) != 1 {
		t.Fatal("the page was not asked to exit")
	}
	if infoOf(ListContexts(ctxOf(t, top)), a) != nil {
		t.Fatal("a closing context is still listed")
	}
	waitEnded(t, refOf(aCtx))
	if _, ok := getContextRef(refOf(bCtx)); !ok || bCtx.Parent != nil {
		t.Fatal("close without recursive did not release the child")
	}

	a = startChild(t, ctxOf(t, top), filepath.Join(root, "a"), false)
	aCtx = ctxOf(t, a)
	b = startChild(t, aCtx, filepath.Join(root, "a/b"), false)
	bCtx = ctxOf(t, b)
	CloseContext(refOf(aCtx), true)
	waitEnded(t, refOf(aCtx))
	waitEnded(t, refOf(bCtx))
}
