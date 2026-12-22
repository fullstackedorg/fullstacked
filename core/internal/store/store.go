package store

import (
	"errors"
	"fullstackedorg/fullstacked/internal/config"
	"fullstackedorg/fullstacked/internal/frames"
	"fullstackedorg/fullstacked/internal/path"
	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/internal/serialization"
	"fullstackedorg/fullstacked/types"
	"math"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Size of the reads of the read loops of streams (sockets, response
// bodies): a read returns what is there, up to this. StreamChunk copies the
// chunk, a read loop reuses its buffer.
const ReadSize = 64 << 10

// ctxId, storedStreamId, size
var OnStreamData = (func(uint8, uint32, int))(nil)

var nextCtxId uint8 = 0
var Contexts = map[uint8]*types.Context{}
var ctxMutex = sync.Mutex{}

// HostRoot is the root the host started its first context with: the app's
// projects directory (see package pins)
var HostRoot = ""

// every context gets the next serial (see types.Context.Serial)
var nextSerial uint64 = 0

// SafeEnv is set to "1" in the environment of a context opened in safe mode
// (startSafe, or run with safe): process.env.SAFE in its pages
const SafeEnv = "SAFE"

func NewContext(root string, build string, safe bool) uint8 {
	return newContext(root, build, safe, false)
}

func newContext(root string, build string, safe bool, host bool) uint8 {
	ctxMutex.Lock()

	id := nextCtxId

	_, ok := Contexts[id]
	for ok {
		id++
		_, ok = Contexts[id]
	}

	nextCtxId = id + 1

	ctxMutex.Unlock()

	startContext(id, root, build, safe, host)
	return id
}

// NewHostContext starts a context for a window of the host's own, a main
// context (start, startSafe): the shell, or the project of initialDirectory.
func NewHostContext(root string, build string, safe bool) uint8 {
	id := newContext(root, build, safe, true)
	ctxMutex.Lock()
	if ctx, ok := Contexts[id]; ok {
		ctx.Unclaimed = true
	}
	ctxMutex.Unlock()
	return id
}

// TakeOpenLink tells whether ctx takes an open link from the OS: each one
// opens a main context of its own, and only the one the host just started
// for it takes it, a host context whose page hasn't loaded yet (the app's
// first window at a cold start, or the one the host opened since). Once
// true for a context, never again.
func TakeOpenLink(ctx *types.Context) bool {
	return TakeLink(ctx, "")
}

// TakeLink is TakeOpenLink recording link as the context's provisional
// link (see package links): a second tap on the same pin while the window
// loads comes here too, not to another new window
func TakeLink(ctx *types.Context, link string) bool {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	if !ctx.Host || !ctx.Unclaimed || ctx.Exited {
		return false
	}
	ctx.Unclaimed = false
	if link != "" {
		ctx.ProvisionalLink = link
		ctx.ProvisionalLinkAt = time.Now()
	}
	return true
}

// HostContexts are the running main contexts, the ones that receive links
// from the OS (see package links)
func HostContexts() []*types.Context {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	var hosts []*types.Context
	for _, ctx := range Contexts {
		if ctx.Host && !ctx.Exited {
			hosts = append(hosts, ctx)
		}
	}
	return hosts
}

// the order windows got the focus in, see Focused
var focusCount int64 = 0

// Focused records that the window of ctx got the focus (its host says so)
func Focused(ctx *types.Context) {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	focusCount++
	ctx.FocusedAt = focusCount
}

// HostState is what links read of a host context, under the store's lock
type HostState struct {
	// its page hasn't loaded yet and it took no link
	Loading bool
	// the link it took while loading, until ProvisionalLinkAt + ttl
	ProvisionalLink string
	FocusedAt       int64
}

func HostStateOf(ctx *types.Context, provisionalTTL time.Duration) HostState {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	state := HostState{Loading: ctx.Unclaimed, FocusedAt: ctx.FocusedAt}
	if ctx.ProvisionalLink != "" && time.Since(ctx.ProvisionalLinkAt) < provisionalTTL {
		state.ProvisionalLink = ctx.ProvisionalLink
	}
	return state
}

func NewContextWithCtxId(
	ctxId uint8,
	root string,
	build string,
	safe bool,
) {
	startContext(ctxId, root, build, safe, false)
}

func startContext(ctxId uint8, root string, build string, safe bool, host bool) {
	if strings.Compare(root, build) == 0 {
		build = filepath.Join(root, "out")
	}

	directories := types.ContextDirectories{
		Root:  root,
		Build: build,
	}

	ctx := &types.Context{
		Id:          ctxId,
		Host:        host,
		Directories: directories,

		Cwd: "/",

		Responses:      map[uint8][]byte{},
		ResponsesMutex: &sync.Mutex{},

		Streams:      map[uint32]*types.StoredStream{},
		StreamsMutex: &sync.Mutex{},

		Frames: frames.NewQueue(),

		NextStreamId: 1,

		Crypto:       map[uint32]any{},
		CryptoMutex:  &sync.Mutex{},
		NextCryptoId: 1,

		Zlib:       map[uint32]any{},
		ZlibMutex:  &sync.Mutex{},
		NextZlibId: 1,

		PendingDeepLinksMutex: &sync.Mutex{},
		PluginsMutex:          &sync.Mutex{},

		FirstPaint: &types.FirstPaint{},

		Safe:     safe,
		Children: map[uint8]uint64{},
	}

	// a page knows it runs in safe mode from process.env.SAFE: the shell
	// then opens its terminal and skips its startup plugins
	if safe {
		ctx.Env = map[string]string{SafeEnv: "1"}
	}

	ctxMutex.Lock()
	nextSerial++
	ctx.Serial = nextSerial
	// a context started again under the same id (initialDirectory, a host
	// restarting its main context) keeps the contexts it ran: they still
	// point at this id, with the serial of the previous one
	if previous, ok := Contexts[ctxId]; ok {
		adoptChildren(ctx, previous)
	}
	Contexts[ctxId] = ctx
	ctxMutex.Unlock()

	if !safe {
		if directory := initialDirectory(ctx); directory != filepath.Clean(root) {
			startContext(ctxId, directory, directory, safe, host)
		}
	}
}

// initialDirectory is where a context starts: the directory of its root that
// its config names, else its root. A project sets its own config: one that
// leads outside of the root is ignored.
func initialDirectory(ctx *types.Context) string {
	root := filepath.Clean(ctx.Directories.Root)
	directory := filepath.Join(root, config.GetConfig(ctx, "initialDirectory"))
	if err := path.CheckInside(ctx, directory); err != nil {
		return root
	}
	return directory
}

// the time a host has to close the window of a context that exits
var exitDelay = 1 * time.Second

// ExitContext ends a context that exits (process.exit(), Core.Exit) a second
// later, the time for its host to close its window. Its children are closed
// with it when closeChildren (exit --all), else released.
func ExitContext(ctxId uint8, closeChildren bool) {
	ctxMutex.Lock()
	ctx, ok := Contexts[ctxId]
	var children []types.ContextRef
	if ok {
		ctx.Exited = true
		if closeChildren {
			children = childRefs(ctx)
		}
	}
	ctxMutex.Unlock()

	if !ok {
		return
	}

	for _, child := range children {
		CloseContext(child, true)
	}

	serial := ctx.Serial
	time.AfterFunc(exitDelay, func() {
		endContextRef(types.ContextRef{Id: ctxId, Serial: serial})
	})
}

// GetContext reads Contexts under ctxMutex, calls run concurrently with
// NewContext and EndContext
func GetContext(ctxId uint8) (*types.Context, bool) {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()
	ctx, ok := Contexts[ctxId]
	return ctx, ok
}

// EndContext ends a context at once: its window closed (the host's stop), or
// it exited. The contexts it ran are released, they keep running.
func EndContext(ctxId uint8) {
	ctxMutex.Lock()
	ctx, ok := Contexts[ctxId]
	ctxMutex.Unlock()
	if ok {
		endContext(ctx)
	}
}

// endContextRef ends the context of ref, unless its id went to another one
func endContextRef(ref types.ContextRef) {
	if ctx, ok := getContextRef(ref); ok {
		endContext(ctx)
	}
}

func endContext(ctx *types.Context) {
	ctxMutex.Lock()

	ctxId := ctx.Id
	ok := Contexts[ctxId] == ctx

	if ok {
		unlinkContext(ctx)

		ctx.ResponsesMutex.Lock()
		ctx.Responses = nil
		ctx.ResponsesMutex.Unlock()

		ctx.Env = nil
		ctx.Plugins = nil
		ctx.GitAuths = nil
	}

	if ok {
		delete(Contexts, ctxId)
	}

	ctxMutex.Unlock()

	if !ok {
		return
	}

	ctx.Frames.Close()

	// crypto handles hold no resources outside of memory
	ctx.CryptoMutex.Lock()
	ctx.Crypto = nil
	ctx.CryptoMutex.Unlock()

	// zlib decompression streams have a goroutine to stop
	ctx.ZlibMutex.Lock()
	zlibStreams := ctx.Zlib
	ctx.Zlib = nil
	ctx.ZlibMutex.Unlock()

	for _, s := range zlibStreams {
		if closer, ok := s.(interface{ Close() }); ok {
			closer.Close()
		}
	}

	// close streams outside of the locks, Close callbacks may stream
	ctx.StreamsMutex.Lock()
	streams := ctx.Streams
	ctx.Streams = nil
	ctx.StreamsMutex.Unlock()

	for i, stream := range streams {
		if stream.Close != nil {
			stream.Close(ctx, i)
		}
	}

	// the harnesses it started (process.Own), killed with their children
	process.EndContext(ctxId)
}

func SetEnvironmentData(ctxId uint8, data map[string]string) {
	ctxMutex.Lock()
	defer ctxMutex.Unlock()

	ctx, ok := Contexts[ctxId]
	if !ok {
		return
	}

	// a context opened in safe mode stays in safe mode
	if ctx.Env[SafeEnv] != "" {
		merged := map[string]string{}
		for k, v := range data {
			merged[k] = v
		}
		merged[SafeEnv] = ctx.Env[SafeEnv]
		data = merged
	}
	ctx.Env = data
}

// StoreResponse keeps the response payload until the host fetches it with
// GetCorePayload, keyed by the request id
func StoreResponse(
	ctx *types.Context,
	header types.CoreCallHeader,
	response types.CoreCallResponse,
) (int, error) {
	payload, err := BuildResponse(ctx, response)
	if err != nil {
		return 0, err
	}

	ctx.ResponsesMutex.Lock()
	defer ctx.ResponsesMutex.Unlock()

	if ctx.Responses == nil {
		return 0, errors.New("context ended")
	}

	ctx.Responses[header.Id] = payload

	return len(payload), nil
}

// BuildResponse serializes the response payload, registering the stream
// of a stream response
func BuildResponse(
	ctx *types.Context,
	response types.CoreCallResponse,
) ([]byte, error) {
	switch response.Type {
	case types.CoreResponseError:
		return buildResponseData(response)
	case types.CoreResponseData:
		return buildResponseData(response)
	case types.CoreResponseStream:
		payload, err := buildResponseStream(ctx, response)
		if errors.Is(err, errNoStreamId) {
			// the call fails instead, releasing what the stream holds
			// (a socket, a request)
			if response.Stream.Close != nil {
				response.Stream.Close(ctx, 0)
			}
			return buildResponseData(types.CoreCallResponse{
				Type: types.CoreResponseError,
				Data: err.Error(),
			})
		}
		return payload, err
	}

	return nil, errors.New("unknown core response type")
}

var errNoStreamId = errors.New("too many open streams, no stream id free")

// stream ids are 1 to MaxStreamId, 0 is the hello and keepalive frames of
// package frames. The hosts take them as a signed 32 bit int (Java). A var
// for tests.
var MaxStreamId uint64 = math.MaxInt32

func wrapStreamId(id uint32) uint32 {
	if id == 0 || uint64(id) > MaxStreamId {
		return 1
	}
	return id
}

func buildResponseData(
	response types.CoreCallResponse,
) ([]byte, error) {
	payload := []byte{response.Type}

	if response.Data != nil {
		data, err := serialization.Serialize(response.Data)
		if err != nil {
			return nil, err
		}
		payload, err = serialization.MergeBuffers(payload, data)
		if err != nil {
			return nil, err
		}
	}

	return payload, nil
}

func buildResponseStream(
	ctx *types.Context,
	response types.CoreCallResponse,
) ([]byte, error) {
	ctx.StreamsMutex.Lock()
	defer ctx.StreamsMutex.Unlock()

	if response.Stream == nil {
		debug.PrintStack()
		return nil, errors.New("cannot store response stream with stream nil")
	}

	if ctx.Streams == nil {
		return nil, errors.New("context ended")
	}

	// the next free id from NextStreamId, one of the next len(Streams)+1 is
	// free; with every id taken the call fails, searching on would never end
	streamId := wrapStreamId(ctx.NextStreamId)
	free := false
	for range min(uint64(len(ctx.Streams))+1, MaxStreamId) {
		if ctx.Streams[streamId] == nil {
			free = true
			break
		}
		streamId = wrapStreamId(streamId + 1)
	}

	if !free {
		return nil, errNoStreamId
	}

	storedStreamId := streamId
	stored := &types.StoredStream{
		Open:       response.Stream.Open,
		Close:      response.Stream.Close,
		Write:      response.Stream.Write,
		WriteEvent: response.Stream.WriteEvent,
		Opened:     false,
		Ended:      false,
		Buffer:     []byte{},
	}
	if response.Stream.QueueWrites {
		stored.Writes = &types.StreamWrites{}
		stored.TryWrite = response.Stream.TryWrite
		stored.CloseWrite = response.Stream.CloseWrite
	}
	ctx.Streams[storedStreamId] = stored

	ctx.NextStreamId = wrapStreamId(storedStreamId + 1)

	payload := []byte{response.Type}
	storedStreamIdSerialized, err := serialization.Serialize(float64(storedStreamId))
	if err != nil {
		return nil, err
	}
	return serialization.MergeBuffers(payload, storedStreamIdSerialized)
}

/*
*
* 1 byte type
* n bytes data
*
 */

func GetCorePayload(
	ctxId uint8,
	coreType types.CoreCallResponseType,
	id uint32,
	size int,
) ([]byte, error) {
	ctx, ok := GetContext(ctxId)
	if !ok {
		return nil, errors.New("unkown context")
	}

	switch coreType {
	case types.CoreResponseData:
		// call ids are one byte
		if id > math.MaxUint8 {
			return nil, errors.New("cannot find response for id")
		}
		return getCorePayloadData(ctx, uint8(id))
	case types.CoreResponseStream:
		return getCorePayloadStream(ctx, id, size)
	}

	return nil, errors.New("unknown core type")
}
func getCorePayloadData(ctx *types.Context, id uint8) ([]byte, error) {
	ctx.ResponsesMutex.Lock()
	defer ctx.ResponsesMutex.Unlock()

	response, ok := ctx.Responses[id]
	if !ok {
		return nil, errors.New("cannot find response for id")
	}

	delete(ctx.Responses, id)

	return response, nil
}
func getCorePayloadStream(ctx *types.Context, id uint32, size int) ([]byte, error) {
	ctx.StreamsMutex.Lock()

	stream, ok := ctx.Streams[id]
	if !ok {
		ctx.StreamsMutex.Unlock()
		return nil, errors.New("cannot find stream for id")
	}

	if size <= 0 || len(stream.Buffer) < size-1 {
		ctx.StreamsMutex.Unlock()
		return nil, errors.New("stream buffer too small")
	}

	// a chunk and the end come from different goroutines (a read loop, the
	// page's close) and their reads can swap: the stream ends with the read
	// that takes its last bytes, never before, so no read finds it gone
	drained := len(stream.Buffer) == size-1

	var headerByte byte = 0
	if drained && stream.Error != nil {
		headerByte = 2
	} else if drained && stream.Ended {
		headerByte = 1
	} else if size == 1 && len(stream.Signals) > 0 {
		// the read of a signal (StreamSignal) takes no data
		headerByte = stream.Signals[0]
		stream.Signals = stream.Signals[1:]
	}

	buffer, err := serialization.MergeBuffers([]byte{headerByte}, stream.Buffer[0:size-1])

	if err != nil {
		ctx.StreamsMutex.Unlock()
		return nil, err
	}

	stream.Buffer = stream.Buffer[size-1:]

	if headerByte == 1 || headerByte == 2 {
		delete(ctx.Streams, id)
	}
	ctx.StreamsMutex.Unlock()

	return buffer, nil
}

func StreamError(
	ctx *types.Context,
	storedStreamId uint32,
	err error,
) {
	ctxMutex.Lock()
	_, ok := Contexts[ctx.Id]
	ctxMutex.Unlock()

	if !ok {
		return
	}

	ctx.StreamsMutex.Lock()

	stream, ok := ctx.Streams[storedStreamId]

	// ended already (closed by the page), the error comes too late
	if !ok || stream.Ended {
		ctx.StreamsMutex.Unlock()
		return
	}

	if !stream.Opened {
		panic("streaming error for stream not opened")
	}

	stream.Ended = true
	var errMsg string
	if err != nil {
		stream.Error = err
		errMsg = err.Error()
	} else {
		errMsg = "unknown error"
	}

	if ctx.Frames.Attached() {
		delete(ctx.Streams, storedStreamId)
		ctx.StreamsMutex.Unlock()
		ctx.Frames.Push(storedStreamId, frames.FlagError, []byte(errMsg))
		return
	}

	stream.Buffer = []byte(errMsg)

	if OnStreamData == nil {
		panic("did not set OnStreamData")
	}

	ctx.StreamsMutex.Unlock()

	OnStreamData(ctx.Id, storedStreamId, len(errMsg)+1)
}

func StreamChunk(
	ctx *types.Context,
	storedStreamId uint32,
	buffer []byte,
	end bool,
) {
	ctxMutex.Lock()
	_, ok := Contexts[ctx.Id]
	ctxMutex.Unlock()

	if !ok {
		return
	}

	ctx.StreamsMutex.Lock()

	stream, ok := ctx.Streams[storedStreamId]
	framesAttached := ctx.Frames.Attached()

	// late chunks of an ended stream are dropped: the page closed it while
	// its read loop still had a chunk, or the context ended while streaming.
	// One end only, a second one would reach the page as a stray chunk.
	if !ok || stream.Ended {
		ctx.StreamsMutex.Unlock()
		return
	}

	if !stream.Opened {
		panic("streaming chunk for stream not opened")
	}

	// the host reads the frames, nothing is kept for GetCorePayload
	if framesAttached {
		flags := frames.FlagData
		if end {
			flags = frames.FlagEnd
			delete(ctx.Streams, storedStreamId)
		}
		ctx.StreamsMutex.Unlock()
		// waits while the reader catches up, outside of the streams lock
		ctx.Frames.Push(storedStreamId, flags, buffer)
		return
	}

	size := 0
	if buffer != nil {
		size = len(buffer)
		buf, err := serialization.MergeBuffers(stream.Buffer, buffer)
		if err != nil {
			panic(err)
		}
		stream.Buffer = buf
	}
	stream.Ended = end

	if OnStreamData == nil {
		panic("did not set OnStreamData")
	}

	ctx.StreamsMutex.Unlock()

	// add 1 to size for the done byte prepended in front
	OnStreamData(ctx.Id, storedStreamId, size+1)
}

func StreamEvent(
	ctx *types.Context,
	storedStreamId uint32,
	name string,
	data []types.SerializableData,
	end bool,
) {
	payload, err := serialization.Serialize(name)

	if err != nil {
		panic(err)
	}

	if len(data) > 0 {
		for _, d := range data {
			dataSerialized, err := serialization.Serialize(d)

			if err != nil {
				panic(err)
			}

			payload, err = serialization.MergeBuffers(payload, dataSerialized)

			if err != nil {
				panic(err)
			}
		}
	} else {
		nilSerialzied, err := serialization.Serialize(nil)

		if err != nil {
			panic(err)
		}

		payload, err = serialization.MergeBuffers(payload, nilSerialzied)

		if err != nil {
			panic(err)
		}
	}

	buffer, err := serialization.NumberToUint4Bytes(len(payload))

	if err != nil {
		panic(err)
	}

	buffer, err = serialization.MergeBuffers(buffer, payload)

	StreamChunk(ctx, storedStreamId, buffer, end)
}
