import WebKit
import SwiftUI
import AuthenticationServices

let downloadDirectory = NSSearchPathForDirectoriesInDomains(.documentDirectory, .userDomainMask, true).first! + "/downloads";

func startMain(_ providedCtx: UInt8?, _ safe: Bool?) -> UInt8 {
    let rootPtr = root.ptr()
    let buildPtr = build.ptr()
    
    var ctx: UInt8
    if(safe == true) {
        ctx = startSafe(rootPtr, buildPtr)
    } else if(providedCtx == nil) {
        ctx = start(rootPtr, buildPtr)
    } else {
        startWithCtx(rootPtr, buildPtr, providedCtx!)
        ctx = providedCtx!
    }
    
    rootPtr?.deallocate()
    buildPtr?.deallocate()
    
    return ctx
}

class WeakMessageHandler: NSObject, WKScriptMessageHandler {
    weak var target: (AnyObject & WKScriptMessageHandler)?
    init(_ target: AnyObject & WKScriptMessageHandler) {
        self.target = target
    }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(userContentController, didReceive: message)
    }
}

class WebView: WebViewExtended, WKNavigationDelegate, WKDownloadDelegate, Codable, Identifiable, ASWebAuthenticationPresentationContextProviding {
    
    var id = UUID()
    public let requestHandler: RequestHandler
    
    public var isSafe = false

    // transparent until the page's first frame (or its load): it then
    // reports no page colour in underPageBackgroundColor
    private var transparent = false
    #if os(iOS)
    // the webview's own backgrounds, back once it is opaque
    private var opaqueBackgrounds: (UIColor?, UIColor?)?
    #endif
    private var backgroundObservation: NSKeyValueObservation?
    
    // responses and stream chunks received between two main thread ticks are
    // evaluated in one script
    private let scriptLock = NSLock()
    private var pendingScript = ""
    private var scriptFlushScheduled = false
    // the sign-in window open for this page, if any
    private var authSession: ASWebAuthenticationSession?
    // a frame's document being printed (printDocument), one at a time
    private var printingDocument: PrintDocument?
    
    required init(from decoder: any Decoder) throws {
        fatalError("init(coder:) has not been implemented")
    }
    func encode(to encoder: any Encoder) throws {
        
    }
    
    init(dummy: Bool) {
        self.isSafe = false
        self.requestHandler = RequestHandler(ctx: 0)
        let wkWebViewConfig = WKWebViewConfiguration()
        super.init(frame: CGRect(), configuration: wkWebViewConfig)
    }

    init(_ providedCtx: UInt8?, safe: Bool = false) {
        self.isSafe = safe
        
        let ctx = providedCtx ?? startMain(nil, safe)
        
        if check(ctx) == 0 {
            _ = startMain(ctx, safe)
        }
        
        self.requestHandler = RequestHandler(ctx: ctx)
        
        // inspector / debug console
        let wkWebViewConfig = WKWebViewConfiguration()
        wkWebViewConfig.preferences.setValue(true, forKey: "developerExtrasEnabled")
        wkWebViewConfig.preferences.javaScriptCanOpenWindowsAutomatically = true
        #if os(iOS)
        // honor <video playsinline>: iPhone defaults to false, which forces every video into the native fullscreen player
        wkWebViewConfig.allowsInlineMediaPlayback = true
        #else
        // the Fullscreen API (and a <video>'s fullscreen button) is off by default on macOS
        wkWebViewConfig.preferences.isElementFullscreenEnabled = true
        #endif
        
        let userContentController = WKUserContentController()
        wkWebViewConfig.userContentController = userContentController
        wkWebViewConfig.setURLSchemeHandler(self.requestHandler, forURLScheme: "fs")
        
        super.init(frame: CGRect(), configuration: wkWebViewConfig)
        
        self.isInspectable = true
        self.navigationDelegate = self
        // transparent until the page paints: the window's system background
        // shows instead of a white webview (systemBackground)
        self.transparent = true
        #if os(iOS)
        self.opaqueBackgrounds = (self.backgroundColor, self.scrollView.backgroundColor)
        self.isOpaque = false
        self.backgroundColor = .clear
        self.scrollView.backgroundColor = .clear
        #else
        self.setValue(false, forKey: "drawsBackground")
        #endif
        // the window (status bar, title bar) takes the page's colour as soon as
        // the page shows it: its first frame, then each change
        self.requestHandler.onFirstPaint = { [weak self] in self?.becomeOpaque() }
        self.backgroundObservation = self.observe(\.underPageBackgroundColor) { [weak self] _, _ in
            DispatchQueue.main.async { self?.publishMeta() }
        }
        userContentController.addScriptMessageHandler(CallHandler(self.requestHandler), contentWorld: .page, name: "call")
        // The browser's ways to print (window.print(), a frame's print(), a
        // PDF that prints once it opens) go to the app, which WebKit leaves
        // them to: the page (printPage, WebViewAppKit/UIKit), a PDF at its own
        // page size (printPdf), a frame's document on its own (printDocument).
        // platform/shared/print.js, in every frame, see docs/printing.md
        if let printScript = Bundle.main.url(forResource: "print", withExtension: "js").flatMap({ try? String(contentsOf: $0, encoding: .utf8) }) {
            userContentController.addUserScript(WKUserScript(
                source: """
                (\(printScript))({
                    page: () => window.webkit.messageHandlers.print.postMessage(null),
                    pdf: (pdf, title) => window.webkit.messageHandlers.print.postMessage({ pdf, title }),
                    document: (html, title) => window.webkit.messageHandlers.print.postMessage({ html, title }),
                });
                """,
                injectionTime: .atDocumentStart,
                forMainFrameOnly: false
            ))
        }
        userContentController.add(WeakMessageHandler(self), name: "print")
        // the UI endpoints of the page, see bridge/platform.ts
        self.requestHandler.ui = { [weak self] path, query, respond in
            guard let self = self else { return false }
            switch path {
            case "/open":
                if let ctx = query["ctx"].flatMap({ UInt8($0) }) {
                    WebViewStore.getInstance().addWebView(WebView(ctx))
                }
                respond(200, "")
            case "/exit":
                // answered first, closing stops the pending tasks
                respond(200, "")
                DispatchQueue.main.async {
                    WebViewStore.getInstance().removeWebView(self.id)
                    self.close()
                }
            case "/focus":
                guard let ctx = query["ctx"].flatMap({ UInt8($0) }) else {
                    respond(400, "focus: a context id is required")
                    return true
                }
                let (status, text) = WebViewStore.getInstance().focus(ctx: ctx)
                respond(status, text)
            case "/pin":
                Pins.pin(query["data"] ?? "", respond: respond)
            case "/unpin":
                Pins.unpin(query["data"] ?? "", respond: respond)
            default:
                guard let text = self.resizeRequest(query["size"]) else { return false }
                respond(200, text)
            }
            return true
        }
        
        self.load(URLRequest(url: URL(string: "fs://localhost")!))
    }
    
    func switchToSafeMode() {
        self.isSafe = true
        self.stopLoading()
        stop(self.requestHandler.ctx)
        let safeCtx = startMain(nil, true)
        self.requestHandler.reset(ctx: safeCtx)
        self.load(URLRequest(url: URL(string: "fs://localhost")!, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 30))
    }
    
    override func close(){
        self.isInspectable = false
        self.stopLoading()
        self.loadHTMLString("", baseURL: nil)
        self.removeFromSuperview()
        self.navigationDelegate = nil
        self.configuration.userContentController.removeAllUserScripts()
        self.configuration.userContentController.removeAllScriptMessageHandlers()
        stop(self.requestHandler.ctx)
        super.close()
    }
    
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func onStreamData(streamId: UInt32, buffer: Data){
        queueScript("window.fullstacked.onStreamData(\(streamId),`\(buffer.base64EncodedString())`)")
    }
    
    // a statement that throws does not stop the others of the batch
    private func queueScript(_ statement: String) {
        scriptLock.lock()
        pendingScript.append("try{\(statement)}catch(e){console.error(e)};")
        let schedule = !scriptFlushScheduled
        scriptFlushScheduled = true
        scriptLock.unlock()
        
        if schedule {
            DispatchQueue.main.async { [weak self] in
                self?.flushScripts()
            }
        }
    }
    
    private func flushScripts() {
        scriptLock.lock()
        let script = pendingScript
        pendingScript = ""
        scriptFlushScheduled = false
        scriptLock.unlock()
        
        if !script.isEmpty {
            self.evaluateJavaScript(script)
        }
    }
    
    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        return self.window ?? ASPresentationAnchor()
    }
    
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
                
        if let url = navigationAction.request.url {
            var urlComponents = URLComponents(url: url, resolvingAgainstBaseURL: false)
            if (urlComponents?.queryItems?.first(where: { $0.name == "auth" })?.value) != nil {
                urlComponents?.queryItems?.append(URLQueryItem(name: "native", value: "1"))
                // answer on fullstacked-auth://, fullstacked:// carries deeplinks (onOpenURL)
                urlComponents?.queryItems?.append(URLQueryItem(name: "callback_scheme", value: "fullstacked-auth"))

                let authUrl = urlComponents?.url!
                // one sign-in at a time: the next one closes the window of the one before
                let previous = self.authSession
                self.authSession = nil
                previous?.cancel()

                var session: ASWebAuthenticationSession!
                session = ASWebAuthenticationSession(url: authUrl!, callbackURLScheme: "fullstacked-auth")
                { [weak self] callbackURL, error in
                    DispatchQueue.main.async {
                        guard let self = self, self.authSession === session else { return }
                        self.authSession = nil
                        if(error != nil) {
                            self.evaluateJavaScript("window.postMessage(new Error(`Authentication Canceled`), \"*\")")
                        } else {
                            // a JSON string: the query comes from the sign-in page, never as code
                            let query = try! JSONEncoder().encode(callbackURL?.query() ?? "")
                            self.evaluateJavaScript("window.postMessage(Object.fromEntries(new URLSearchParams(\(String(decoding: query, as: UTF8.self)))), \"*\")")
                        }
                    }
                }
                self.authSession = session
                session.presentationContextProvider = self
                session.start()
            }
        }
        
        return nil
    }
    
    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if(navigationAction.shouldPerformDownload) {
            decisionHandler(.download)
        } else if navigationAction.navigationType == .linkActivated  {
            if let url = navigationAction.request.url, "localhost" != url.host {
                self.openBrowserURL(url)
                decisionHandler(.cancel)
            } else {
                decisionHandler(.allow)
            }
        } else {
            decisionHandler(.allow)
        }
    }
    
    func webView(_ webView: WKWebView, didFinish didFinishNavigation: WKNavigation) {
        // a page that never asked for its first paint (it runs as built)
        self.becomeOpaque()
        self.publishMeta()
    }

    // The page painted: opaque again (a transparent webview reports no page
    // colour), the window takes the page's colour from now on
    private func becomeOpaque() {
        guard self.transparent else { return }
        self.transparent = false
        #if os(iOS)
        if let (background, scrollBackground) = self.opaqueBackgrounds {
            self.opaqueBackgrounds = nil
            self.isOpaque = true
            self.backgroundColor = background
            self.scrollView.backgroundColor = scrollBackground
        }
        #else
        self.setValue(true, forKey: "drawsBackground")
        #endif
        self.publishMeta()
    }

    // The page's title and colour for its window, nil while the webview is
    // transparent (the window keeps the system's background)
    func pageMeta() -> (String, Color)? {
        if self.transparent { return nil }
        let title = self.title.flatMap { $0.isEmpty ? nil : $0 } ?? "FullStacked"
        return (title, self.getBackgroundColor())
    }

    func publishMeta() {
        if let meta = self.pageMeta() {
            WebViewStore.getInstance().webViewsMeta[self.id] = meta
        }
    }
    
    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        download.delegate = self
    }
        
    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        download.delegate = self
    }
    
    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String, completionHandler: @escaping @MainActor @Sendable (URL?) -> Void) {
        try! FileManager.default.createDirectory(at: URL(fileURLWithPath: downloadDirectory), withIntermediateDirectories: true)
        let downloadPath = downloadDirectory + "/" + suggestedFilename
        
        if(FileManager.default.fileExists(atPath: downloadPath)) {
            try! FileManager.default.removeItem(atPath: downloadPath)
        }
        
        let url = URL(fileURLWithPath: downloadPath)
        completionHandler(url)
    }
    
    func downloadDidFinish(_ download: WKDownload) {
        self.openDownloadDirectory()
    }
    
    func getBackgroundColor() -> Color {
        return Color(self.underPageBackgroundColor.cgColor)
    }
}


// The prints of the page (platform/shared/print.js)
extension WebView: WKScriptMessageHandler {
    // a frame's document, on its own: loaded in a webview of its own with the
    // page's files, then printed as the page is (printLoaded)
    func printDocument(_ html: String, title: String) {
        guard self.printingDocument == nil else { return }
        self.printingDocument = PrintDocument(html: html, baseURL: self.url, schemeHandler: self.requestHandler, size: self.printDocumentSize) { [weak self] view in
            self?.printLoaded(view, title: title) { self?.printingDocument = nil }
        }
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        // from the main frame only (print.js hands the frames' prints to it):
        // { pdf: base64, title }, { html, title }, null for the page
        guard message.name == "print", message.frameInfo.isMainFrame else { return }
        let body = message.body as? [String: Any]
        let title = (body?["title"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? self.printJobName
        if let base64 = body?["pdf"] as? String {
            guard let data = Data(base64Encoded: base64) else { return }
            self.printPdf(data, title: title)
        } else if let html = body?["html"] as? String {
            self.printDocument(html, title: title)
        } else {
            self.printPage()
        }
    }
}

// A document printed on its own (a frame's, see print.js): loaded in a
// webview of its own with the page's files (its scheme handler), ready once
// its fonts and images are
final class PrintDocument: NSObject, WKNavigationDelegate {
    let webView: WKWebView
    private var onReady: ((WKWebView) -> Void)?

    init(html: String, baseURL: URL?, schemeHandler: WKURLSchemeHandler, size: CGSize, onReady: @escaping (WKWebView) -> Void) {
        let configuration = WKWebViewConfiguration()
        configuration.setURLSchemeHandler(schemeHandler, forURLScheme: "fs")
        self.webView = WKWebView(frame: CGRect(origin: .zero, size: size), configuration: configuration)
        self.onReady = onReady
        super.init()
        self.webView.navigationDelegate = self
        self.webView.loadHTMLString(html, baseURL: baseURL)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        webView.callAsyncJavaScript(
            "await document.fonts.ready; await Promise.all(Array.from(document.images, (image) => image.decode().catch(() => {})))",
            arguments: [:], in: nil, in: .page
        ) { [weak self] _ in
            guard let onReady = self?.onReady else { return }
            self?.onReady = nil
            onReady(webView)
        }
    }
}

extension String {
    func ptr() -> UnsafeMutablePointer<CChar>? {
        return strdup(self)
    }
}

extension Data {
    func ptr() -> UnsafeMutableRawPointer? {
        return UnsafeMutableRawPointer(mutating: (self as NSData).bytes)
    }
    
    func print(){
        var str = "["
        for i in 0...(self.count - 1) {
            str += String(self[self.startIndex + i])
            if(i < self.count - 1){
                str += ", "
            } else {
                str += "]"
            }
        }
        Swift.print(str)
    }
}
