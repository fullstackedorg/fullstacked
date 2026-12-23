package types

import (
	"fullstackedorg/fullstacked/internal/frames"
	"os"
	"sync"
	"time"
)

type CoreModule = uint8

const (
	Core       CoreModule = 0
	Stream     CoreModule = 1
	Test       CoreModule = 2
	Fs         CoreModule = 3
	Path       CoreModule = 4
	Os         CoreModule = 5
	Net        CoreModule = 6
	Tunnel     CoreModule = 7
	Fetch      CoreModule = 8
	Bundle     CoreModule = 9
	Dns        CoreModule = 10
	Git        CoreModule = 11
	Packages   CoreModule = 12
	Dgram      CoreModule = 13
	Plugin     CoreModule = 14
	WebSocket  CoreModule = 15
	Config     CoreModule = 16
	Crypto     CoreModule = 17
	Zlib       CoreModule = 18
	Contexts   CoreModule = 19
	Pins       CoreModule = 20
	Agents     CoreModule = 21
	Typescript CoreModule = 22
)

type ModuleSwitch = func(*Context, CoreCallHeader, []DeserializedData, *CoreCallResponse) error

type CoreCallResponseType = uint8

const (
	CoreResponseError  CoreCallResponseType = 0
	CoreResponseData   CoreCallResponseType = 1
	CoreResponseStream CoreCallResponseType = 2
)

type ResponseStream struct {
	Open  func(ctx *Context, streamId uint32)
	Write func(ctx *Context, streamId uint32, data []byte)
	// Write runs on a goroutine of the stream, in order, and the write call
	// returns before it: a peer slow to take the data blocks no other call
	// (see store.QueueWrite). A close waits for the queued writes.
	QueueWrites bool
	// with QueueWrites, writes what the producer takes now without waiting
	// (the bytes written, all of them once failed), when no write is queued:
	// no goroutine hop for a socket that keeps up
	TryWrite func(ctx *Context, streamId uint32, data []byte) int
	// with QueueWrites, ends the page's side once its queued writes are done:
	// the producer still sends, until its own end (see store.CloseWrite)
	CloseWrite func(ctx *Context, streamId uint32)
	WriteEvent func(ctx *Context, streamId uint32, event string, data []DeserializedData)
	Close      func(ctx *Context, streamId uint32)
}

type CoreCallResponse struct {
	Type   CoreCallResponseType
	Data   SerializableData
	Stream *ResponseStream
}

type CoreCallHeader struct {
	Sync   uint8
	Id     uint8
	Module CoreModule
	Fn     uint8
}

type StoredStream struct {
	Buffer     []byte
	Open       func(ctx *Context, streamId uint32)
	Opened     bool
	Write      func(ctx *Context, streamId uint32, data []byte)
	WriteEvent func(ctx *Context, streamId uint32, event string, data []DeserializedData)
	Close      func(ctx *Context, streamId uint32)
	Ended      bool
	Error      error
	// queued writes, nil unless ResponseStream.QueueWrites
	Writes     *StreamWrites
	TryWrite   func(ctx *Context, streamId uint32, data []byte) int
	CloseWrite func(ctx *Context, streamId uint32)
	// signals (drain, connected) queued for the per chunk callback, see
	// store.StreamSignal
	Signals []uint8
}

// The writes of a stream queued for its goroutine, see store.QueueWrite
type StreamWrites struct {
	Mutex  sync.Mutex
	Chunks [][]byte
	// bytes in Chunks and in the write running
	Queued int
	// a goroutine writes the chunks
	Writing bool
	// the page waits for a drain chunk
	DrainRequested bool
	// the page ended its side, CloseWrite runs once the queued writes are done
	Ended bool
	// closed, or closing once the queued writes are done
	Closed bool
}

type StoredResponse struct {
	Type    CoreCallResponseType
	Payload []byte
}

type ContextDirectories struct {
	Root  string
	Build string
	// where they really were when the context started, links followed: see
	// path.CheckInside
	Places []string
}

type PluginType = string

const (
	PluginTypeGitAuth  PluginType = "git-auth"
	PluginTypeBuild    PluginType = "build"
	PluginTypeDeepLink PluginType = "deeplink"
)

type PluginRequest struct {
	Response      []DeserializedData
	ResponseError *string
	Wg            *sync.WaitGroup
	// answered, or failed because its plugin went away: the request is done
	// once (under the plugin's RequestsMutex)
	Done bool
}

type ContextPlugin struct {
	Id   uint8
	Name string
	Type PluginType
	Data DeserializedRawObject
	// the plugin stream of the runtime that registered it (the page, or one
	// of its workers): its calls go there, and it goes away with it
	StreamId uint32

	Requests      map[uint8]*PluginRequest
	RequestsMutex *sync.Mutex
}

type GitAuth struct {
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
	Email    string `json:"email"`
}

type Context struct {
	Id          uint8
	Directories ContextDirectories

	Env map[string]string
	Cwd string

	Responses      map[uint8][]byte
	ResponsesMutex *sync.Mutex

	Streams      map[uint32]*StoredStream
	StreamsMutex *sync.Mutex

	// stream data for the host reader of GET /stream, see package frames
	Frames *frames.Queue

	NextStreamId uint32

	// crypto handles (hashes, ciphers), see package crypto
	Crypto       map[uint32]any
	CryptoMutex  *sync.Mutex
	NextCryptoId uint32

	// zlib streams, see package zlib
	Zlib       map[uint32]any
	ZlibMutex  *sync.Mutex
	NextZlibId uint32

	// the plugin streams open in this context, one per runtime (the page and
	// each worker that registers plugins), and the last one opened, for the
	// bundles that register without saying their stream
	PluginStreams  map[uint32]bool
	PluginStreamId uint32
	Plugins        map[uint8]*ContextPlugin
	PluginsMutex   *sync.Mutex

	GitAuths      map[string]*GitAuth
	GitAuthsMutex *sync.Mutex

	// Deeplinks received before a deeplink plugin registered in this context
	// (e.g. the deeplink that launched the app), see plugin.TriggerDeepLink
	PendingDeepLinks      []PendingDeepLink
	PendingDeepLinksMutex *sync.Mutex

	// the page's scripts wait for its first paint, see router/first-paint.go
	FirstPaint *FirstPaint

	// Transform mode: the page is served from the project's sources, each
	// module transformed when the page asks for it, instead of from out/
	// (see bundle/transform.go). Chosen at run(), bundle mode otherwise.
	Transform bool

	// what the page logs, nil unless kept (see package logs)
	Logs *Logs

	// opened with startSafe or run({ safe: true }): a lookup by directory
	// never finds it (see store.FindContexts)
	Safe bool

	// started by the host for a window of its own, a main context (start,
	// startSafe), not by run
	Host bool
	// a host context whose page hasn't loaded yet and that took no open link
	// yet: the window the host just opened for an open link from the OS
	// takes it (see store.TakeOpenLink)
	Unclaimed bool
	// the open link a host context took while its page was loading: until
	// its page registers deeplink claims, links like it come here rather
	// than to a new window (see package links)
	ProvisionalLink   string
	ProvisionalLinkAt time.Time
	// when the context's window last got the focus, from its host (0:
	// never); breaks ties between windows that claim a link
	FocusedAt int64

	// The context registry (see store/registry.go), under the store's lock.
	// Ids are one byte and reused, so a reference to another context carries
	// its Serial too: a stale one never reaches the context that took the id.
	Serial uint64
	// the context that ran this one, nil once released (an orphan)
	Parent *ContextRef
	// the contexts this one ran, still running and not released
	Children map[uint8]uint64
	// the control stream of the context's page (Contexts.Watch), 0 without
	// a page: the core asks the page to close or reload itself there
	ControlStreamId uint32

	Exited bool
}

type ContextRef struct {
	Id     uint8
	Serial uint64
}

// The first paint of a context's page: Open is made when the page's HTML is
// answered with the first-paint script, and closed (Released) once the page
// painted its first frame or after router.FirstPaintTimeout.
type FirstPaint struct {
	Mutex    sync.Mutex
	Served   bool // the context answered its first page
	Open     chan struct{}
	Released bool
}

// LogEntry is one line of a context's logs (see package logs)
type LogEntry struct {
	// 1, 2, 3... in the context
	Id uint64 `json:"id"`
	// milliseconds since 1970
	Time int64 `json:"time"`
	// debug, log, info, warn or error
	Level string `json:"level"`
	// console, error (uncaught), request (failed), resource (one that didn't
	// load), load (the page loaded, again after a reload)
	Kind string `json:"kind"`
	Text string `json:"text"`
	// where, in the project: src/app.ts:12, or src/app.ts alone
	Source string `json:"source,omitempty"`
	// that line's code, as it ran
	Code string `json:"code,omitempty"`
}

// Logs is what a context keeps of its page's logs
type Logs struct {
	Mutex   sync.Mutex
	Entries []LogEntry
	// bytes of Entries
	Size   int
	LastId uint64
	// called with each new batch, by reader's number
	Readers    map[uint64]LogReader
	NextReader uint64
	// also written to this file, one entry in JSON on each line
	File  *os.File
	Ended bool
}

type LogReader struct {
	Entries func([]LogEntry)
	// the context ended
	End func()
}

type PendingDeepLink struct {
	Url        string
	ReceivedAt time.Time
}

type SerializableData = any

type SerializableDataType = uint8

const (
	UNDEFINED SerializableDataType = 0
	BOOLEAN   SerializableDataType = 1
	STRING    SerializableDataType = 2
	NUMBER    SerializableDataType = 3
	BUFFER    SerializableDataType = 4
	OBJECT    SerializableDataType = 5
)

const MAX_UINT_4_BYTES uint64 = 4294967295

type DeserializedData struct {
	Data           SerializableData
	Type           SerializableDataType
	SizeSerialized int
}

type DeserializedRawObject struct {
	Data []byte
}
