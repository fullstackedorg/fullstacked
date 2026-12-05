import SwiftUI
import WebKit

// Thread safe: the core synchronizes per context, responses are returned
// directly instead of being stored by request id. ctx is the caller: the core
// runs a call in its caller's context only (the payload must name it).
func coreCall(ctx: UInt8, payload: Data) -> Data {
    var size: Int32 = 0
    let responsePtr = callWithResponse(ctx, payload.ptr(), Int32(payload.count), &size)
    guard let responsePtr, size > 0 else {
        return Data()
    }
    // the core allocated the response, free it with the core once released
    return Data(bytesNoCopy: responsePtr, count: Int(size), deallocator: .custom({ ptr, _ in
        freePtr(ptr)
    }))
}

// A call received on a message channel of the page of ctx: the response, or
// nil when the core queued it on the frame stream (large responses).
func coreCallMessage(ctx: UInt8, payload: Data) -> Data? {
    var size: Int32 = 0
    let responsePtr = callMessage(ctx, payload.ptr(), Int32(payload.count), &size)
    if size < 0 {
        return nil
    }
    guard let responsePtr, size > 0 else {
        return Data()
    }
    return Data(bytesNoCopy: responsePtr, count: Int(size), deallocator: .custom({ ptr, _ in
        freePtr(ptr)
    }))
}

// Calls Core Fn DeepLink in ctx: the deeplink plugins of ctx receive url.
// Returns how many plugins were called.
func coreDeepLink(ctx: UInt8, url: String) -> Int {
    let urlData = url.data(using: .utf8)!
    var payload = Data([
        ctx,
        0, // req id, unused by callWithResponse
        0, // Core Module
        6, // Fn DeepLink
        0, // Async
        
        SerializableDataType.STRING.rawValue,
    ])
    payload.append(NumberToUint4Bytes(num: urlData.count))
    payload.append(urlData)
    
    let responseData = coreCall(ctx: ctx, payload: payload)
    guard responseData.count > 1 else { return 0 }
    let (count, _) = Deserialize(buffer: responseData, index: 1)
    if let count = count as? Double { return Int(count) }
    if let count = count as? Int { return count }
    return 0
}

func onStreamDataCallback(
    ctx: UInt8,
    streamId: UInt32,
    size: Int32
){
    if let webView = WebViewStore.getInstance().webViews.first(where: {$0.requestHandler.ctx == ctx}) {
        var buffer = Data(count: Int(size))
        buffer.withUnsafeMutableBytes { bytes in
            getCorePayload(ctx, 2, streamId, bytes.baseAddress, size)
        }
        webView.onStreamData(streamId: streamId, buffer: buffer)
    } else {
        print("[onStreamData] Unknown ctx")
    }
}

// A request of the page answered by the core (GET /platform, /ctx, /bridge,
// POST /call and /sync, static files, see router.HandleRequest).
func coreRequest(ctx: UInt8, path: String, body: Data) -> (status: Int, mimeType: String, data: Data) {
    var status: Int32 = 0
    var size: Int32 = 0
    let responsePtr = path.withCString { pathPtr in
        body.withUnsafeBytes { bodyPtr in
            handleRequest(ctx, UnsafeMutablePointer(mutating: pathPtr), UnsafeMutableRawPointer(mutating: bodyPtr.baseAddress), Int32(body.count), &status, &size)
        }
    }
    guard let responsePtr else {
        return (500, "text/plain", Data())
    }
    // "<mime type>\n<body>"
    let response = Data(bytesNoCopy: responsePtr, count: Int(size), deallocator: .custom({ ptr, _ in
        freePtr(ptr)
    }))
    let newline = response.firstIndex(of: 10) ?? response.endIndex
    let mimeType = String(decoding: response[..<newline], as: UTF8.self)
    let data = newline < response.endIndex ? response[(newline + 1)...] : Data()
    return (Int(status), mimeType, data)
}

// The fs:// scheme of a page: GET /stream is served here, every other request
// is answered by the core, the calls in order on the core queue of the page.
class RequestHandler: NSObject, WKURLSchemeHandler {
    var ctx: UInt8
    let coreQueue = DispatchQueue(label: "org.fullstacked.core", qos: .userInitiated)
    // the UI endpoints of the page (/open, /exit, /resize, /focus, /pin,
    // /unpin), answered by the window on the main thread: it calls respond
    // (now or later) and returns true, false leaves them to the core (404)
    var ui: ((_ path: String, _ query: [String: String], _ respond: @escaping (Int, String) -> Void) -> Bool)?
    static let uiPaths: Set<String> = ["/open", "/exit", "/resize", "/focus", "/pin", "/unpin"]
    // the page painted its first frame (its first-paint request, then
    // answered by the core, see core/internal/router/first-paint.go)
    var onFirstPaint: (() -> Void)?
    // main thread only. The tasks not answered nor stopped yet, retained so
    // their address (the key) cannot go to a new task while they are here: a
    // stopped task must not be answered (WebKit throws), a new one always.
    private var activeTasks: [ObjectIdentifier: any WKURLSchemeTask] = [:]
    private var frameStreams: [ObjectIdentifier: (ctx: UInt8, gen: Int32)] = [:]

    init(ctx: UInt8) {
        self.ctx = ctx
    }

    // Before loading a new page in the webview: the tasks of the previous one
    // are left unanswered, WebKit stops them later (late answers would throw).
    func reset(ctx: UInt8) {
        self.ctx = ctx
        activeTasks.removeAll()
        for stream in frameStreams.values {
            streamDetach(stream.ctx, stream.gen)
        }
        frameStreams.removeAll()
    }

    private func respond(_ task: any WKURLSchemeTask, _ url: URL, status: Int, mimeType: String, data: Data) {
        if activeTasks.removeValue(forKey: ObjectIdentifier(task as AnyObject)) == nil { return }
        task.didReceive(HTTPURLResponse(url: url, statusCode: status, httpVersion: "HTTP/1.1", headerFields: [
            "Content-Type": mimeType,
            "Content-Length": String(data.count),
            "Cache-Control": "no-cache"
        ])!)
        task.didReceive(data)
        task.didFinish()
    }
    
    func webView(_ webView: WKWebView, start task: any WKURLSchemeTask) {
        let url = task.request.url!
        let path = URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedPath ?? url.path
        activeTasks[ObjectIdentifier(task as AnyObject)] = task
        if path == "/first-paint" {
            onFirstPaint?()
        }
        if path == "/stream" {
            startFrameStream(task, url)
            return
        }
        if RequestHandler.uiPaths.contains(path) {
            let items = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? []
            let query = items.reduce(into: [String: String]()) { $0[$1.name] = $1.value ?? "" }
            let handled = ui?(path, query) { [weak self] status, text in
                DispatchQueue.main.async {
                    self?.respond(task, url, status: status, mimeType: "text/plain", data: Data(text.utf8))
                }
            } ?? false
            if handled {
                return
            }
        }
        let ctx = self.ctx
        let body = task.request.httpBody ?? Data()
        let queue = path == "/call" || path == "/sync" ? coreQueue : DispatchQueue.global(qos: .userInitiated)
        queue.async {
            let response = coreRequest(ctx: ctx, path: path.isEmpty ? "/" : path, body: body)
            DispatchQueue.main.async {
                self.respond(task, url, status: response.status, mimeType: response.mimeType, data: response.data)
            }
        }
    }
    
    func webView(_ webView: WKWebView, stop task: any WKURLSchemeTask) {
        let taskId = ObjectIdentifier(task as AnyObject)
        activeTasks.removeValue(forKey: taskId)
        // the page went away, stream data goes back to evaluated chunks
        if let stream = frameStreams.removeValue(forKey: taskId) {
            streamDetach(stream.ctx, stream.gen)
        }
    }
    
    // Stream data of the context as binary frames (see core/internal/frames),
    // read off the main thread and delivered on it until the context ends or
    // the page goes away.
    private func startFrameStream(_ task: any WKURLSchemeTask, _ url: URL) {
        let ctx = self.ctx
        let gen = streamAttach(ctx)
        if gen < 0 {
            respond(task, url, status: 404, mimeType: "text/plain", data: Data("Not Found".utf8))
            return
        }
        let taskId = ObjectIdentifier(task as AnyObject)
        frameStreams[taskId] = (ctx: ctx, gen: gen)
        task.didReceive(HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: [
            "Content-Type": "application/octet-stream",
            "Cache-Control": "no-cache"
        ])!)
        Thread.detachNewThread { [weak self] in
            while true {
                var size: Int32 = 0
                guard let ptr = streamRead(ctx, gen, &size), size > 0 else { break }
                let data = Data(bytesNoCopy: ptr, count: Int(size), deallocator: .custom({ ptr, _ in
                    freePtr(ptr)
                }))
                DispatchQueue.main.async {
                    guard self?.frameStreams[taskId]?.gen == gen else { return }
                    task.didReceive(data)
                }
            }
            DispatchQueue.main.async {
                guard self?.frameStreams.removeValue(forKey: taskId)?.gen == gen else { return }
                self?.activeTasks.removeValue(forKey: taskId)
                task.didFinish()
            }
        }
    }
}

// Small async calls of the page: the payload in base64, replied with the
// response in base64, or an empty string when the core put a large response
// on the frame stream. Run in order with the other calls of the page.
class CallHandler: NSObject, WKScriptMessageHandlerWithReply {
    weak var requestHandler: RequestHandler?
    
    init(_ requestHandler: RequestHandler) {
        self.requestHandler = requestHandler
    }
    
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void) {
        guard let body = message.body as? String,
              let payload = Data(base64Encoded: body),
              let requestHandler else {
            replyHandler(nil, "invalid call")
            return
        }
        // the page of this handler's context calls, in that context only
        let ctx = requestHandler.ctx
        requestHandler.coreQueue.async {
            let response = coreCallMessage(ctx: ctx, payload: payload)?.base64EncodedString() ?? ""
            DispatchQueue.main.async {
                replyHandler(response, nil)
            }
        }
    }
}

// A link from the OS, routed by the core to one main context (the claims of
// its deeplink plugins). -1: no main context may take it, open a main window.
func coreOpenURL(_ url: String) -> Int32 {
    return url.withCString { openURL(UnsafeMutablePointer(mutating: $0)) }
}

// The window of ctx got the focus: between windows that claim a link alike,
// the one focused last gets it
func coreFocused(ctx: UInt8) {
    let payload = Data([
        ctx,
        0, // req id, unused by callWithResponse
        0, // Core Module
        8, // Fn Focused
        0, // Async
    ])
    _ = coreCall(ctx: ctx, payload: payload)
}

// Every context declined a link: a main window for it, as for -1
func onOpenWindowCallback(link: UnsafeMutablePointer<CChar>?) {
    guard let link = link else { return }
    let url = String(cString: link)
    DispatchQueue.main.async {
        WebViewStore.getInstance().openMainWindow(for: url)
    }
}

func coreInit(){
    "apple".withCString { setPlatform(UnsafeMutablePointer(mutating: $0), 1) }
    let cb: @convention(c) (UInt8,
                            UInt32,
                            Int32) -> Void = onStreamDataCallback
    let cbPtr = unsafeBitCast(cb, to: UnsafeMutableRawPointer.self)
    setOnStreamData(cbPtr)
    let openWindow: @convention(c) (UnsafeMutablePointer<CChar>?) -> Void = onOpenWindowCallback
    setOnOpenWindow(unsafeBitCast(openWindow, to: UnsafeMutableRawPointer.self))
}
