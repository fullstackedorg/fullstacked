package store

import (
	"errors"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/types"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The context registry: which context ran which, and which contexts run a
// directory. A context records the context that ran it as its parent, and
// the parent lists it in its children, until either ends. A context that
// ends releases its children: they keep running, without a parent (orphans).
// Only exit --all (ExitContext with closeChildren) and close with recursive
// close the descendants too.
//
// Ids are one byte and reused, so every link carries the serial of the
// context it points at: a link whose serial is not the one of the context
// now holding the id is stale, and never reaches it.

// NewChildContext runs a context for parent, recorded as its child: an error
// when root isn't in the directories of parent
func NewChildContext(parent *types.Context, root string, safe bool) (uint8, error) {
	directories, err := path.DirectoriesInside(parent, root)
	if err != nil {
		return 0, err
	}
	id := newContext(directories, safe, false)

	ctxMutex.Lock()
	defer ctxMutex.Unlock()

	child, ok := Contexts[id]
	if !ok || parent == nil || Contexts[parent.Id] != parent {
		return id, nil
	}
	child.Parent = &types.ContextRef{Id: parent.Id, Serial: parent.Serial}
	parent.Children[id] = child.Serial
	return id, nil
}

// getContextRef reads the context of ref, unless its id went to another one
func getContextRef(ref types.ContextRef) (*types.Context, bool) {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	ctx, ok := Contexts[ref.Id]
	if !ok || ctx.Serial != ref.Serial {
		return nil, false
	}
	return ctx, true
}

// childRefs lists the live children of ctx, under ctxMutex
func childRefs(ctx *types.Context) []types.ContextRef {
	refs := []types.ContextRef{}
	for id, serial := range ctx.Children {
		if child, ok := Contexts[id]; ok && child.Serial == serial {
			refs = append(refs, types.ContextRef{Id: id, Serial: serial})
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Id < refs[j].Id })
	return refs
}

// unlinkContext removes ctx from its parent's children and releases its own
// children, under ctxMutex
func unlinkContext(ctx *types.Context) {
	if ctx.Parent != nil {
		if parent, ok := Contexts[ctx.Parent.Id]; ok && parent.Serial == ctx.Parent.Serial {
			if parent.Children[ctx.Id] == ctx.Serial {
				delete(parent.Children, ctx.Id)
			}
		}
		ctx.Parent = nil
	}
	releaseChildren(ctx)
}

// releaseChildren makes the children of ctx orphans, under ctxMutex
func releaseChildren(ctx *types.Context) {
	for id, serial := range ctx.Children {
		if child, ok := Contexts[id]; ok && child.Serial == serial && child.Parent != nil &&
			child.Parent.Id == ctx.Id && child.Parent.Serial == ctx.Serial {
			child.Parent = nil
		}
	}
	ctx.Children = map[uint8]uint64{}
}

// adoptChildren moves the children of previous (the context that had the id
// before ctx was started again under it) to ctx, under ctxMutex
func adoptChildren(ctx *types.Context, previous *types.Context) {
	for id, serial := range previous.Children {
		child, ok := Contexts[id]
		if !ok || child.Serial != serial || child.Parent == nil || child.Parent.Serial != previous.Serial {
			continue
		}
		child.Parent = &types.ContextRef{Id: ctx.Id, Serial: ctx.Serial}
		ctx.Children[id] = serial
	}
	previous.Children = map[uint8]uint64{}
	ctx.Parent = previous.Parent
	if ctx.Parent != nil {
		if parent, ok := Contexts[ctx.Parent.Id]; ok && parent.Serial == ctx.Parent.Serial {
			parent.Children[ctx.Id] = ctx.Serial
		}
	}
}

// ContextInfo is a context as another context sees it (Contexts.List)
type ContextInfo struct {
	Id     uint8  `json:"id"`
	Serial uint64 `json:"serial"`
	// the context's root, relative to the root of the context that asks:
	// "/" for the same root, "/demo" for <root>/demo
	Directory string `json:"directory"`
	// the context that ran it, when the one that asks sees it, else null
	Parent *uint8 `json:"parent"`
	// ints: encoding/json writes a []uint8 as base64
	Children []int `json:"children"`
	// a page is open in a window (its control stream)
	Window    bool `json:"window"`
	Safe      bool `json:"safe"`
	Transform bool `json:"transform"`
	// its logs are kept (Contexts.ReadLogs)
	Logs bool `json:"logs"`
	// the context that asks
	Self bool `json:"self"`
}

// relativeDirectory is root relative to callerRoot as a page path ("/",
// "/demo"), false when root is not callerRoot or a directory under it
func relativeDirectory(callerRoot string, root string) (string, bool) {
	rel, err := filepath.Rel(filepath.Clean(callerRoot), filepath.Clean(root))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if rel == "." {
		return "/", true
	}
	return "/" + filepath.ToSlash(rel), true
}

// ListContexts lists the running contexts in the root of caller or under it,
// caller included, by id
func ListContexts(caller *types.Context) []ContextInfo {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()

	infos := []ContextInfo{}
	for _, ctx := range Contexts {
		if ctx.Exited {
			continue
		}
		directory, ok := relativeDirectory(caller.Directories.Root, ctx.Directories.Root)
		if !ok {
			continue
		}
		info := ContextInfo{
			Id:        ctx.Id,
			Serial:    ctx.Serial,
			Directory: directory,
			Children:  []int{},
			Window:    ctx.ControlStreamId != 0,
			Safe:      ctx.Safe,
			Transform: ctx.Transform,
			Logs:      ctx.Logs != nil,
			Self:      ctx == caller,
		}
		if ctx.Parent != nil {
			if parent, ok := Contexts[ctx.Parent.Id]; ok && parent.Serial == ctx.Parent.Serial {
				if _, visible := relativeDirectory(caller.Directories.Root, parent.Directories.Root); visible {
					parentId := parent.Id
					info.Parent = &parentId
				}
			}
		}
		for _, ref := range childRefs(ctx) {
			info.Children = append(info.Children, int(ref.Id))
		}
		infos = append(infos, info)
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Id < infos[j].Id })
	return infos
}

// FindContexts lists the running contexts of the project in directory
// (relative to the root of caller, like run's), orphans included: how a
// context finds a project before running it again. Contexts in safe mode
// never match, nor caller itself. A transform run and a bundle run of the
// same directory are the same project.
func FindContexts(caller *types.Context, directory string) ([]ContextInfo, error) {
	root, ok := path.JoinUnderRoot(caller.Directories.Root, directory)
	if !ok {
		return nil, errors.New(directory + " is outside the context's root")
	}
	found := []ContextInfo{}
	for _, info := range ListContexts(caller) {
		if info.Safe || info.Self {
			continue
		}
		ctx, ok := getContextRef(types.ContextRef{Id: info.Id, Serial: info.Serial})
		if ok && filepath.Clean(ctx.Directories.Root) == root {
			found = append(found, info)
		}
	}
	return found, nil
}

// ContextFor is the context id of caller's root or under it, the context
// caller may act on (close, reload, focus); serial 0 matches any
func ContextFor(caller *types.Context, id uint8, serial uint64) (*types.Context, error) {
	ctxMutex.Lock()
	ctx, ok := Contexts[id]
	ctxMutex.Unlock()
	if !ok || ctx.Exited || (serial != 0 && ctx.Serial != serial) {
		return nil, errors.New("no running context " + itoa(id))
	}
	if _, ok := relativeDirectory(caller.Directories.Root, ctx.Directories.Root); !ok {
		return nil, errors.New("context " + itoa(id) + " is outside the context's root")
	}
	return ctx, nil
}

func itoa(id uint8) string {
	if id == 0 {
		return "0"
	}
	digits := []byte{}
	for n := int(id); n > 0; n /= 10 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
	}
	return string(digits)
}

// how long a page asked to close itself has before its context ends anyway
var closeTimeout = 3 * time.Second

// CloseContext closes the context of ref, and its descendants first when
// recursive, else they are released. A context with a page asks it to exit
// (the page's host closes its window, and stops it), and ends after
// closeTimeout if the page didn't; one without a page ends at once.
func CloseContext(ref types.ContextRef, recursive bool) {
	ctx, ok := getContextRef(ref)
	if !ok {
		return
	}

	if recursive {
		ctxMutex.Lock()
		children := childRefs(ctx)
		ctxMutex.Unlock()
		for _, child := range children {
			CloseContext(child, true)
		}
	}

	if sendControl(ctx, "exit") {
		ctxMutex.Lock()
		ctx.Exited = true
		ctxMutex.Unlock()
		time.AfterFunc(closeTimeout, func() { endContextRef(ref) })
		return
	}
	endContext(ctx)
}

// ReloadContext asks the page of ctx to load again, in place: same context
// id and window. Its plugins and streams reset as on any page reload, its
// children are released.
func ReloadContext(ctx *types.Context) error {
	ctxMutex.Lock()
	releaseChildren(ctx)
	ctxMutex.Unlock()

	if !sendControl(ctx, "reload") {
		return errors.New("context " + itoa(ctx.Id) + " has no page to reload")
	}
	return nil
}

// ReloadStyles asks the page of ctx to load its stylesheets again: the page
// stays as it is
func ReloadStyles(ctx *types.Context) error {
	if !sendControl(ctx, "styles") {
		return errors.New("context " + itoa(ctx.Id) + " has no page to reload")
	}
	return nil
}

// OpenControlStream records the control stream of the page of ctx; a page
// that loads again replaces the stream of the previous one, which ends
func OpenControlStream(ctx *types.Context, streamId uint32) {
	ctxMutex.Lock()
	previous := ctx.ControlStreamId
	ctx.ControlStreamId = streamId
	// its page loaded: no longer the window just opened for an open link
	ctx.Unclaimed = false
	ctxMutex.Unlock()

	if previous != 0 && previous != streamId {
		StreamChunk(ctx, previous, nil, true)
	}
}

// CloseControlStream forgets the control stream of ctx when it closes
func CloseControlStream(ctx *types.Context, streamId uint32) {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	if ctx.ControlStreamId == streamId {
		ctx.ControlStreamId = 0
	}
}

// sendControl sends event (exit, reload, styles) to the page of ctx, false without
// a page
func sendControl(ctx *types.Context, event string) bool {
	ctxMutex.Lock()
	streamId := ctx.ControlStreamId
	ctxMutex.Unlock()
	if streamId == 0 {
		return false
	}
	StreamEvent(ctx, streamId, event, nil, false)
	return true
}

// KeepLogs has ctx keep its page's logs from now on, also in file when there
// is one. Its page, if it is open already, starts to send them.
func KeepLogs(ctx *types.Context, file *os.File) *types.Logs {
	ctxMutex.Lock()
	logs := ctx.Logs
	if logs == nil {
		logs = &types.Logs{Readers: map[uint64]types.LogReader{}, File: file}
		ctx.Logs = logs
		defer sendControl(ctx, "logs")
	}
	ctxMutex.Unlock()
	return logs
}

// LogsOf is what ctx keeps of its page's logs, nil when it keeps none
func LogsOf(ctx *types.Context) *types.Logs {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	return ctx.Logs
}

// Environment is a copy of the environment of ctx
func Environment(ctx *types.Context) map[string]string {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	return maps.Clone(ctx.Env)
}

// endLogs tells the readers of the logs of ctx that it ended
func endLogs(ctx *types.Context) {
	logs := LogsOf(ctx)
	if logs == nil {
		return
	}
	logs.Mutex.Lock()
	readers := logs.Readers
	logs.Readers = map[uint64]types.LogReader{}
	logs.Ended = true
	if logs.File != nil {
		logs.File.Close()
	}
	logs.Mutex.Unlock()
	for _, reader := range readers {
		reader.End()
	}
}
