package main

/*
// TypeScript's file watcher (core/typescript, internal/fswatch) calls macOS's
// FSEvents without cgo; linked through cgo, it needs the framework named.
#cgo darwin,!ios LDFLAGS: -framework CoreServices

// #include <android/log.h>
#include <stdlib.h>
#include <string.h>
#include <stdint.h>

typedef void (*Callback)(uint8_t ctx, uint32_t id, int size);
static inline void CallMyFunction(void *callback, uint8_t ctx, uint32_t id, int size) {
    ((Callback)callback)(ctx, id, size);
}

typedef void (*OpenWindowCallback)(char *link);
static inline void CallOpenWindow(void *callback, char *link) {
    ((OpenWindowCallback)callback)(link);
}

*/
import "C"

import (
	"fmt"
	"fullstackedorg/fullstacked/internal/bundle"
	"fullstackedorg/fullstacked/internal/links"
	"fullstackedorg/fullstacked/internal/process"
	"fullstackedorg/fullstacked/internal/router"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"unsafe"
)

func main() {}

//export start
func start(
	root *C.char,
	build *C.char,
) C.uint8_t {
	rootStr := C.GoString(root)
	buildStr := C.GoString(build)

	setHostRoot(rootStr)
	id := store.NewHostContext(rootStr, buildStr, false)
	return C.uint8_t(id)
}

// the first root a host starts a context with is its projects root
func setHostRoot(root string) {
	if store.HostRoot == "" {
		store.HostRoot = root
	}
}

//export startWithCtx
func startWithCtx(
	root *C.char,
	build *C.char,
	ctxId C.uint8_t,
) {
	rootStr := C.GoString(root)
	buildStr := C.GoString(build)

	setHostRoot(rootStr)
	store.NewContextWithCtxId(uint8(ctxId), rootStr, buildStr, false)
}

//export startSafe
func startSafe(
	root *C.char,
	build *C.char,
) C.uint8_t {
	rootStr := C.GoString(root)
	buildStr := C.GoString(build)

	setHostRoot(rootStr)
	id := store.NewHostContext(rootStr, buildStr, true)
	return C.uint8_t(id)
}

//export check
func check(
	ctxId C.uint8_t,
) C.int {
	ctx, ok := store.GetContext(uint8(ctxId))
	if !ok || ctx.Exited {
		return 0
	}
	return 1
}

//export stop
func stop(
	ctxId C.uint8_t,
) {
	store.EndContext(uint8(ctxId))
}

var cCallback = (unsafe.Pointer)(nil)

//export setOnStreamData
func setOnStreamData(
	cb unsafe.Pointer,
) {
	// androidPrintToLogCat()

	cCallback = cb

	store.OnStreamData = func(ctx uint8, streamId uint32, size int) {
		C.CallMyFunction(
			cCallback,
			C.uint8_t(ctx),
			C.uint32_t(streamId),
			C.int(size),
		)
	}
}

// openURL routes a fullstacked: link from the OS to one main context, chosen
// by the claims of its deeplink plugins (see package links). It answers -1
// when no main context may take it: the host opens a main window, as at
// launch, and sends it the link with DeepLink. Otherwise 0: the chosen
// context's handler gets it, and the host does nothing more (the handler
// focuses what it shows).
//
//export openURL
func openURL(link *C.char) C.int {
	return C.int(links.Open(C.GoString(link)))
}

// setOnOpenWindow: cb(link) asks the host for a main window for a link that
// every context declined, on a core thread. The host does what it does when
// openURL answers -1; the link is valid during the call only.
//
//export setOnOpenWindow
func setOnOpenWindow(cb unsafe.Pointer) {
	links.OnOpenWindow = func(link string) {
		cLink := C.CString(link)
		defer C.free(unsafe.Pointer(cLink))
		C.CallOpenWindow(cb, cLink)
	}
}

//export getCorePayload
func getCorePayload(
	ctx C.uint8_t,
	coreType C.uint8_t,
	id C.uint32_t,
	ptr unsafe.Pointer,
	size C.int,
) {
	response, err := store.GetCorePayload(uint8(ctx), uint8(coreType), uint32(id), int(size))

	if err != nil {
		fmt.Println(err.Error())
		return
	}

	// the host allocated size bytes at ptr
	copy(unsafe.Slice((*byte)(ptr), int(size)), response)
}

// call processes a call of context ctxId (the page or worker it came from,
// or the context a host call goes to): its payload must name that context.
//
//export call
func call(ctxId C.uint8_t, buffer unsafe.Pointer, length C.int) C.int {
	size, err := router.Call(uint8(ctxId), C.GoBytes(buffer, length))

	if err != nil {
		fmt.Println(err.Error())
		return 0
	}

	return C.int(size)
}

// callWithResponse processes the call and returns its response in one
// transition, without storing it by request id. The host owns the returned
// buffer of *size bytes and frees it with freePtr. Returns nil and size 0
// on error. ctxId is the caller, as for call.
//
//export callWithResponse
func callWithResponse(ctxId C.uint8_t, buffer unsafe.Pointer, length C.int, size *C.int) unsafe.Pointer {
	response, err := router.CallWithResponse(uint8(ctxId), C.GoBytes(buffer, length))

	if err != nil || len(response) == 0 {
		if err != nil {
			fmt.Println(err.Error())
		}
		*size = 0
		return nil
	}

	*size = C.int(len(response))
	return C.CBytes(response)
}

// setPlatform tells the core the name of the host for GET /platform and
// whether it reads request bodies (POST /call and /sync), once at start.
//
//export setPlatform
func setPlatform(name *C.char, binaryCalls C.int) {
	router.Platform = C.GoString(name)
	router.BinaryCalls = binaryCalls != 0
	// the Node host answers the page's requests on its event loop: transform
	// mode transforms a project's modules before its page opens there
	bundle.PretransformBeforePage = router.Platform == "node"
	bundle.PreloadModules = router.Platform == "android" || router.Platform == "windows"
	// the CLI is the only host of coding agents, the apps connect to one
	process.Packaged = router.Platform != "node"
}

// handleRequest answers a request of the page of the context (see
// router.HandleRequest): *status is the HTTP status, the returned buffer of
// *size bytes is "<mime type>\n<body>", freed with freePtr.
//
//export handleRequest
func handleRequest(ctxId C.uint8_t, path *C.char, body unsafe.Pointer, length C.int, status *C.int, size *C.int) unsafe.Pointer {
	var payload []byte
	if body != nil && length > 0 {
		payload = C.GoBytes(body, length)
	}
	code, mimeType, data := router.HandleRequest(uint8(ctxId), C.GoString(path), payload)
	// written in place, the body is copied once
	n := len(mimeType) + 1 + len(data)
	ptr := C.malloc(C.size_t(n))
	response := unsafe.Slice((*byte)(ptr), n)
	copy(response, mimeType)
	response[len(mimeType)] = '\n'
	copy(response[len(mimeType)+1:], data)
	*status = C.int(code)
	*size = C.int(n)
	return ptr
}

// callMessage processes a call received on a message channel (see
// router.CallForMessage). Returns the response in a buffer of *size bytes
// freed with freePtr, or nil with *size -1 when the response was queued on
// the frame stream: the reply carries nothing then. ctxId is the context of
// the page the message came from, as for call.
//
//export callMessage
func callMessage(ctxId C.uint8_t, buffer unsafe.Pointer, length C.int, size *C.int) unsafe.Pointer {
	response, framed := router.CallForMessage(uint8(ctxId), C.GoBytes(buffer, length))
	if framed {
		*size = -1
		return nil
	}
	*size = C.int(len(response))
	return C.CBytes(response)
}

// callChannel processes a call received on a channel whose reply carries
// bytes of any size (shared memory): the response is never framed, errors
// come back as error responses. The buffer of *size bytes is freed with
// freePtr. ctxId is the context of the page the channel belongs to, as for
// call.
//
//export callChannel
func callChannel(ctxId C.uint8_t, buffer unsafe.Pointer, length C.int, size *C.int) unsafe.Pointer {
	response, err := router.CallWithResponse(uint8(ctxId), C.GoBytes(buffer, length))
	if err != nil {
		response, _ = store.BuildResponse(nil, types.CoreCallResponse{
			Type: types.CoreResponseError,
			Data: err.Error(),
		})
	}
	*size = C.int(len(response))
	return C.CBytes(response)
}

// streamAttach makes the caller the reader of the stream frames of the
// context (GET /stream), see package frames. Returns the reader generation
// to pass to streamRead and streamDetach, or -1 for an unknown context.
//
//export streamAttach
func streamAttach(ctxId C.uint8_t) C.int {
	ctx, ok := store.GetContext(uint8(ctxId))
	if !ok {
		return -1
	}
	gen := ctx.Frames.Attach()
	if gen == 0 {
		return -1
	}
	return C.int(gen)
}

// streamRead blocks until frames are queued and returns them, whole frames
// only, in a buffer of *size bytes freed with freePtr. Returns nil once the
// reader is replaced, detached or the context ended: finish the response.
//
//export streamRead
func streamRead(ctxId C.uint8_t, gen C.int, size *C.int) unsafe.Pointer {
	*size = 0
	ctx, ok := store.GetContext(uint8(ctxId))
	if !ok {
		return nil
	}
	data := ctx.Frames.Read(int(gen))
	if len(data) == 0 {
		return nil
	}
	*size = C.int(len(data))
	return C.CBytes(data)
}

// streamDetach ends the reader of gen (response cancelled), or the current
// one for gen 0 (GET /stream/detach), the stream data of the context goes
// back to the setOnStreamData callback.
//
//export streamDetach
func streamDetach(ctxId C.uint8_t, gen C.int) {
	ctx, ok := store.GetContext(uint8(ctxId))
	if ok {
		ctx.Frames.Detach(int(gen))
	}
}

//export freePtr
func freePtr(ptr unsafe.Pointer) {
	C.free(ptr)
}

// func androidPrintToLogCat() {
// 	r, w, _ := os.Pipe()
// 	os.Stdout = w
// 	os.Stderr = w

// 	go func() {
// 		for {
// 			buffer := make([]byte, 2048)
// 			n, _ := r.Read(buffer)

// 			if n > 0 {
// 				ctag := C.CString("go")
// 				cstr := C.CString(string(buffer[0:n]))
// 				C.__android_log_write(C.ANDROID_LOG_INFO, ctag, cstr)
// 				C.free(unsafe.Pointer(ctag))
// 				C.free(unsafe.Pointer(cstr))
// 			}

// 		}
// 	}()
// }
