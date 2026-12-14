import SwiftUI

#if os(macOS)
let isMacOS = true
let isIPadOS = false
#else
let isMacOS = false
let isIPadOS = WebViewRepresentable.isIPadOS
#endif

#if targetEnvironment(simulator)
let isSimulator = true
#else
let isSimulator = false
#endif

let EditorColor = 0x1E293B

// Until a page has painted, its window shows the system's background (light
// or dark, as the system is set) and never a white webview: the webview is
// transparent (WebView.init) and the page's first frame is in its own colours
// (the core holds its scripts until then, core/internal/router/first-paint.go)
#if os(iOS)
let systemBackground = Color(UIColor.systemBackground)
#else
let systemBackground = Color(NSColor.windowBackgroundColor)
#endif

// source: https://github.com/scottcorgan/contrast/blob/master/index.js
func getBestSuitedColorScheme(color: Color?) -> ColorScheme? {
    if color == nil {
        return nil
    }
    
    let c = color!.hex()
    
    let r = ((c >> 16) & 0xff)
    let g = ((c >>  8) & 0xff)
    let b = ((c      ) & 0xff)
    let o = ((r * 299) + (g * 587) + (b * 114)) / 1000
    return o >= 180 ? .light : .dark
}

let root = NSSearchPathForDirectoriesInDomains(.documentDirectory, .userDomainMask, true).first!;
let build = Bundle.main.path(forResource: "out", ofType: nil)!

@main
struct FullStackedApp: App {
    
    @ObservedObject var webViewStore = WebViewStore.getInstance()
    
    @State private var windowSize: CGSize = .zero
    
    @Environment(\.openWindow) private var openWindow
    @Environment(\.dismissWindow) private var dismissWindow
    @Environment(\.supportsMultipleWindows) private var supportsMultipleWindows
    
    init() {
        coreInit()
        #if os(macOS)
        // Safe Mode before the page gets the keys: a webview offers key
        // equivalents to its page first, which can take them
        NSEvent.addLocalMonitorForEvents(matching: .keyDown) { event in
            let modifiers = event.modifierFlags.intersection(.deviceIndependentFlagsMask)
            guard modifiers == [.command, .shift],
                  event.charactersIgnoringModifiers?.lowercased() == "t" else {
                return event
            }
            let store = WebViewStore.getInstance()
            store.safe(from: store.webViews.first(where: { $0.window === event.window }))
            return nil
        }
        // the window that becomes key: links claimed alike go to it
        NotificationCenter.default.addObserver(forName: NSWindow.didBecomeKeyNotification, object: nil, queue: .main) { notification in
            let store = WebViewStore.getInstance()
            let window = notification.object as? NSWindow
            store.focused(store.webViews.first(where: { $0.window != nil && $0.window === window }))
        }
        #else
        // the scene that becomes active: its webview (the one on top when
        // the scene stacks them)
        NotificationCenter.default.addObserver(forName: UIScene.didActivateNotification, object: nil, queue: .main) { notification in
            let store = WebViewStore.getInstance()
            let scene = notification.object as? UIWindowScene
            let inScene = store.webViewsPublished.last(where: { scene != nil && store.getScene(for: $0.id) === scene })
            store.focused(inScene ?? store.webViewsPublished.last)
        }
        #endif
    }

    var body: some Scene {
        WindowGroup(id: "FullStacked", for: WebView.ID.self) { $id in
            let webView = self.webViewStore.getOrCreate(id)
            
            #if os(iOS)
            let isFull = isFullScreen(size: self.windowSize, windowScene: self.webViewStore.getScene(for: webView.id))
            #else
            let isFull = true
            #endif
            
            (self.webViewStore.webViewsMeta[webView.id]?.1 ?? systemBackground)
                .ignoresSafeArea()
                .navigationTitle(self.webViewStore.webViewsMeta[webView.id]?.0 ?? "FullStacked")
            
                // fullstacked:// deeplinks and pin files: delivered to an existing
                // window (not a blank one per link), then to every running
                // context; an open link opens a main window of its own (deepLink).
                .handlesExternalEvents(preferring: ["*"], allowing: ["*"])
                .onOpenURL { url in
                    if url.scheme == "fullstacked" {
                        self.webViewStore.deepLink(url.absoluteString)
                    } else if let link = Pins.link(inPinFile: url) {
                        // a pinned project's file (macOS): its open link
                        self.webViewStore.deepLink(link)
                    }
                }
            
                .onGeometryChange(for: CGSize.self) { proxy in
                    proxy.size
                } action: { newSize in
                    self.windowSize = newSize
                }
            
                .overlay {
                    NavigationStack {
                        ZStack {
                            (self.webViewStore.webViewsMeta[webView.id]?.1 ?? systemBackground)
                                .ignoresSafeArea()
                            
                            if self.supportsMultipleWindows {
                                WebViewRepresentable(webView)
                                    .id(webView.id)
                                    #if os(iOS)
                                    .ignoresSafeArea(edges: .bottom)
                                    #endif
                                    .background(self.webViewStore.webViewsMeta[webView.id]?.1)
                                    .navigationTitle(self.webViewStore.webViewsMeta[webView.id]?.0 ?? "FullStacked")

                                #if os(macOS)
                                    // a compact title bar in the color of the page, below
                                    // it the webview (no toolbar, it makes the bar tall)
                                    .preferredColorScheme(getBestSuitedColorScheme(color: self.webViewStore.webViewsMeta[webView.id]?.1))
                                    .background(WindowTitleBar(color: self.webViewStore.webViewsMeta[webView.id]?.1))
                                #else
                                    .preferredColorScheme(isIPadOS
                                                          ? getBestSuitedColorScheme(color: self.webViewStore.webViewsMeta[webView.id]?.1)
                                                          : nil)
                                    .toolbar(
                                        isIPadOS && !isFull ? .visible : .hidden,
                                        for: .navigationBar)
                                    .toolbarBackground(self.webViewStore.webViewsMeta[webView.id]?.1 ?? systemBackground, for: .navigationBar)
                                    .navigationBarTitleDisplayMode(.inline)
                                #endif
                            } else {
                                ForEach(self.webViewStore.webViewsPublished, id: \.id) { wv in
                                    VStack {
                                        if self.webViewStore.webViewsPublished.count > 1 {
                                            HStack(alignment: .center) {
                                                Button {
                                                    self.webViewStore.removeWebView(wv.id)
                                                } label: {
                                                    Image(systemName: "xmark")
                                                        .tint(getBestSuitedColorScheme(color: self.webViewStore.webViewsMeta[wv.id]?.1) == .dark
                                                              ? .white
                                                              : .black)
                                                }
                                                .frame(maxWidth: .infinity, alignment: .trailing)
                                                .padding(windowSize.width > windowSize.height
                                                         ? EdgeInsets(top: 10, leading: 0, bottom: 2, trailing: 10)
                                                         : EdgeInsets(top: 2, leading: 0, bottom: 2, trailing: 10))
                                            }
                                        }
                                        
                                        WebViewRepresentable(wv)
                                            .id(wv.id)
                                            #if os(iOS)
                                            .ignoresSafeArea(edges: .bottom)
                                            #else
                                            .ignoresSafeArea()
                                            #endif
                                    }
                                    .background(self.webViewStore.webViewsMeta[wv.id]?.1 ?? systemBackground)
                                    .preferredColorScheme(getBestSuitedColorScheme(color: self.webViewStore.webViewsMeta[wv.id]?.1))
                                }
                            }
                        }
                        .onAppear{
                            if(self.supportsMultipleWindows) {
                                self.webViewStore.openWindow = self.openWindow
                                self.webViewStore.dismissWindow = self.dismissWindow
                                #if os(iOS)
                                // Cache the scene while the view is in the hierarchy.
                                // removeWebView may race ahead of webView.window being set.
                                if let scene = webView.window?.windowScene {
                                    self.webViewStore.cacheScene(scene, for: webView.id)
                                }
                                #endif
                            } else {
                                self.webViewStore.addWebView(webView)
                            }
                        }
                        .onDisappear{
                            DispatchQueue.main.asyncAfter(deadline: .now() + 2.0) {
                                #if os(iOS)
                                // shown again meanwhile (a link focused the
                                // context after its window closed): the new
                                // window keeps it
                                if self.supportsMultipleWindows && self.webViewStore.isShown(id) {
                                    return
                                }
                                #endif
                                self.webViewStore.removeWebView(id)
                                self.webViewStore.cleanupClosed(id)
                            }
                        }
                    }
                }
        } defaultValue: {
            UUID()
        }
        #if os(macOS)
            // sized from the screen it opens on: most of a laptop's, a
            // comfortable part of a large display, never past the screen
            .defaultWindowPlacement { _, context in
                let visible = context.defaultDisplay.visibleRect
                let width = min(max(visible.width * 0.8, 900), 1440, visible.width)
                let height = min(max(visible.height * 0.85, 640), 960, visible.height)
                return WindowPlacement(size: CGSize(width: width, height: height))
            }
            .restorationBehavior(.disabled)
        #endif
        .commands {
            CommandMenu("Developer") {
                Button("Safe Mode") {
                    WebViewStore.getInstance().safe()
                }
                .keyboardShortcut("t", modifiers: [.command, .shift])
            }
        }
    }
}

class WebViewStore: ObservableObject {
    static private var singleton: WebViewStore?;
    static func getInstance() -> WebViewStore {
        if(self.singleton == nil) {
            self.singleton = WebViewStore()
        }
        
        return self.singleton!
    }
    
    init() {
        Timer.scheduledTimer(withTimeInterval: 1, repeats: true, block: { [weak self] _ in
            guard let self = self else { return }
            self.webViews.forEach { webView in
                if let meta = webView.pageMeta() {
                    self.webViewsMeta[webView.id] = meta
                }
            }
        })
    }
    
    var openWindow: OpenWindowAction?
    var dismissWindow: DismissWindowAction?
    
    var webViews: [WebView] = []
    @Published var webViewsPublished: [WebView] = []
    // title, bgColor
    @Published var webViewsMeta: [UUID:(String, Color)] = [:]
    // IDs that have been explicitly closed — getOrCreate must not resurrect them
    private var closedIDs: Set<UUID> = []
    private var closedWebViews: [UUID: WebView] = [:]
    
    func cleanupClosed(_ id: UUID) {
        self.closedWebViews.removeValue(forKey: id)
    }
    #if os(iOS)
    // Scene cache: populated in didMoveToWindow and onAppear so
    // removeWebView can close the scene even if called before webView.window is set.
    private var cachedScenes: [UUID: UIWindowScene] = [:]
    func cacheScene(_ scene: UIWindowScene, for id: UUID) { cachedScenes[id] = scene }
    func getScene(for id: UUID) -> UIWindowScene? {
        let wv = self.webViews.first(where: { $0.id == id }) ?? self.webViewsPublished.first(where: { $0.id == id })
        return wv?.window?.windowScene ?? self.cachedScenes[id] ?? self.findScene(for: wv, id: id)
    }
    
    // A scene that can still show its window: closing a window (its close
    // button, a swipe in the app switcher) leaves its scene object behind,
    // unattached, and destroys its session; activating it shows nothing
    static func isLive(_ scene: UIWindowScene) -> Bool {
        return scene.activationState != .unattached
            && UIApplication.shared.openSessions.contains(scene.session)
    }

    // The webview of id is in a window that is still open
    func isShown(_ id: UUID) -> Bool {
        guard let scene = self.webViews.first(where: { $0.id == id })?.window?.windowScene else {
            return false
        }
        return Self.isLive(scene)
    }

    // The context of webView gets a new window: its own closed (the context
    // ends a moment later, onDisappear) before a link focused it
    func reopen(_ webView: WebView) {
        guard !self.closedIDs.contains(webView.id) else { return }
        self.cachedScenes.removeValue(forKey: webView.id)
        self.openWindow?(id: "FullStacked", value: webView.id)
    }

    func findScene(for webView: WebView?, id: UUID) -> UIWindowScene? {
        if let scene = webView?.window?.windowScene {
            return scene
        }
        if let scene = self.cachedScenes[id] {
            return scene
        }
        for scene in UIApplication.shared.connectedScenes {
            guard let windowScene = scene as? UIWindowScene else { continue }
            if let wv = webView {
                for window in windowScene.windows {
                    if window === wv.window || isViewDescendant(view: window, target: wv) {
                        return windowScene
                    }
                }
            }
        }
        return nil
    }
    
    private func isViewDescendant(view: UIView, target: UIView) -> Bool {
        if view === target { return true }
        for subview in view.subviews {
            if isViewDescendant(view: subview, target: target) {
                return true
            }
        }
        return false
    }
    #endif
    
    // Links that came before any window (a cold start from an App Intent),
    // delivered with the first window's context
    private var pendingDeepLinks: [String] = []

    func deepLinkWhenReady(_ url: String) {
        if self.webViews.contains(where: { !self.closedIDs.contains($0.id) && check($0.requestHandler.ctx) == 1 }) {
            self.deepLink(url)
        } else {
            self.pendingDeepLinks.append(url)
        }
    }

    private func flushPendingDeepLinks() {
        guard !self.pendingDeepLinks.isEmpty else { return }
        let links = self.pendingDeepLinks
        self.pendingDeepLinks = []
        // the context exists once the webview does: the core keeps the link
        // until the page registers its deeplink plugin
        DispatchQueue.main.async {
            links.forEach { self.deepLink($0) }
        }
    }

    // GET /focus?ctx=N: the window of context N to the front. A context
    // running without a window gets one; an unknown or ended one is an
    // error, and no other window moves.
    func focus(ctx: UInt8) -> (Int, String) {
        if check(ctx) == 0 {
            return (409, "no running context \(ctx)")
        }
        guard let webView = self.webViews.first(where: { $0.requestHandler.ctx == ctx && !self.closedIDs.contains($0.id) }) else {
            self.addWebView(WebView(ctx))
            return (200, "")
        }
        #if os(macOS)
        if let window = webView.window {
            Self.bringToFront(window)
        } else {
            // its window is on its way (opened a moment ago, a pin opened
            // twice in a row): wait for it rather than open a second one
            self.focusWhenShown(webView, attempts: 20)
        }
        #else
        if self.openWindow != nil {
            // iPad: activate the context's scene (its own window), or open
            // it a new one when its window was closed
            if let scene = self.getScene(for: webView.id), Self.isLive(scene) {
                UIApplication.shared.requestSceneSessionActivation(scene.session, userActivity: nil, options: nil) { [weak self, weak webView] _ in
                    DispatchQueue.main.async {
                        guard let self, let webView else { return }
                        self.reopen(webView)
                    }
                }
            } else {
                self.reopen(webView)
            }
        } else if let index = self.webViewsPublished.firstIndex(where: { $0.id == webView.id }) {
            // iPhone: the webviews are a stack, the last one on top
            let top = self.webViewsPublished.remove(at: index)
            self.webViewsPublished.append(top)
        }
        #endif
        return (200, "")
    }

    #if os(macOS)
    private static func bringToFront(_ window: NSWindow) {
        if window.isMiniaturized {
            window.deminiaturize(nil)
        }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    // every 100 ms until the webview is in a window, then to the front; a
    // window that never comes (2 s) is opened
    private func focusWhenShown(_ webView: WebView, attempts: Int) {
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) { [weak self, weak webView] in
            guard let self, let webView, !self.closedIDs.contains(webView.id) else { return }
            if let window = webView.window {
                Self.bringToFront(window)
            } else if attempts > 0 {
                self.focusWhenShown(webView, attempts: attempts - 1)
            } else {
                self.openWindow?(id: "FullStacked", value: webView.id)
            }
        }
    }
    #endif

    // A deeplink comes from the outside: the core gives it to one main
    // context, the one whose deeplink plugin claims it (the page focuses what
    // it shows). When no main context may take it (-1), or every one declined
    // it (onOpenWindowCallback), a main window starts, as at launch (the
    // shell, or the project of initialDirectory), and gets the link. A window
    // still opening (a cold start) takes it itself.
    func deepLink(_ url: String) {
        if coreOpenURL(url) == -1 {
            self.openMainWindow(for: url)
        }
    }

    func openMainWindow(for url: String) {
        let main = WebView(nil)
        self.addWebView(main)
        _ = coreDeepLink(ctx: main.requestHandler.ctx, url: url)
    }

    // The window of a webview got the focus: the core gives links claimed
    // alike to the window focused last
    func focused(_ webView: WebView?) {
        guard let webView = webView, !self.closedIDs.contains(webView.id) else { return }
        let ctx = webView.requestHandler.ctx
        if check(ctx) == 1 {
            coreFocused(ctx: ctx)
        }
    }
    
    func addWebView(_ webView: WebView) {
        if !self.webViews.contains(where: { $0.id == webView.id }) {
            self.webViews.append(webView)
        }
        self.flushPendingDeepLinks()
        if !self.webViewsPublished.contains(where: { $0.id == webView.id }) {
            #if os(iOS)
            // a page opening over another (a link from the OS over the
            // shell): the keyboard of the one behind goes
            UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
            #endif
            self.webViewsPublished.append(webView)
            #if os(iOS)
            // on top of the stack (iPhone), or a new scene that activates
            self.focused(webView)
            #endif
        }
        if let openWindow = self.openWindow {
            openWindow(id: "FullStacked", value: webView.id)
        }
    }
    
    func getOrCreate(_ id: UUID) -> WebView {
        if let webView = self.webViews.first(where: { $0.id == id }) {
            return webView
        }
        
        // Don't resurrect a WebView that was intentionally closed.
        // Return existing closed instance or a dummy without starting a Go context.
        if self.closedIDs.contains(id) {
            if let closed = self.closedWebViews[id] {
                return closed
            }
            let deadWV = WebView(dummy: true)
            deadWV.id = id
            self.closedWebViews[id] = deadWV
            return deadWV
        }
        
        let webView = WebView(nil)
        webView.id = id
        self.webViews.append(webView)
        self.flushPendingDeepLinks()
        return webView
    }
    
    func removeWebView(_ id: UUID){
        if self.closedIDs.contains(id) {
            return
        }
        self.closedIDs.insert(id)
        
        let webViewToRemove = self.webViews.first(where: { $0.id == id }) ?? self.webViewsPublished.first(where: { $0.id == id })
        if let wv = webViewToRemove {
            self.closedWebViews[id] = wv
        }
        
        #if os(iOS)
        let scene = webViewToRemove?.window?.windowScene ?? self.cachedScenes[id] ?? self.findScene(for: webViewToRemove, id: id)
        #endif
        
        self.webViewsPublished.removeAll(where: { $0.id == id })
        #if os(iOS)
        // the webview it covered is on top again (iPhone)
        self.focused(self.webViewsPublished.last)
        #endif
        self.webViews.removeAll(where: { $0.id == id })
        self.webViewsMeta.removeValue(forKey: id)
        
        #if os(iOS)
        if let scene = scene {
            let options = UIWindowSceneDestructionRequestOptions()
            options.windowDismissalAnimation = .standard
            UIApplication.shared.requestSceneSessionDestruction(scene.session, options: options, errorHandler: { error in
                print("[removeWebView] Error destroying scene session: \(error)")
            })
        } else if let dismissWindow = self.dismissWindow {
            dismissWindow(value: id)
        }
        self.cachedScenes.removeValue(forKey: id)
        #else
        if let dismissWindow = self.dismissWindow {
            dismissWindow(value: id)
        }
        #endif
        
        webViewToRemove?.close()
        
        if self.webViewsPublished.isEmpty && self.openWindow == nil && self.webViews.isEmpty {
            self.addWebView(WebView(nil))
        }
    }
    
    func safe(from originatingWebView: WebView? = nil){
        // 1. Identify target WebView to keep and switch to safe mode
        let targetWebView: WebView? = {
            if let originating = originatingWebView, self.webViews.contains(where: { $0 === originating }) {
                return originating
            }
            #if os(iOS)
            let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
            // First prefer scene containing keyWindow
            if let keyScene = scenes.first(where: { scene in scene.windows.contains(where: { $0.isKeyWindow }) }) {
                if let wv = self.webViews.first(where: { $0.window?.windowScene === keyScene }) {
                    return wv
                }
            }
            // Next prefer foregroundActive scene
            if let activeScene = scenes.first(where: { $0.activationState == .foregroundActive }) {
                if let wv = self.webViews.first(where: { $0.window?.windowScene === activeScene }) {
                    return wv
                }
            }
            #else
            if let wv = self.webViews.first(where: { $0.window?.isKeyWindow == true }) {
                return wv
            }
            #endif
            return self.webViews.first
        }()
        
        guard let target = targetWebView else {
            let safeWV = WebView(nil, safe: true)
            self.addWebView(safeWV)
            return
        }
        
        #if os(iOS)
        let targetScene = target.window?.windowScene ?? self.cachedScenes[target.id]
        #endif
        
        // 2. Identify all other webviews to dismiss and close
        var otherWebViews: [WebView] = []
        for wv in self.webViews where wv !== target {
            if !otherWebViews.contains(where: { $0.id == wv.id }) {
                otherWebViews.append(wv)
            }
        }
        for wv in self.webViewsPublished where wv !== target {
            if !otherWebViews.contains(where: { $0.id == wv.id }) {
                otherWebViews.append(wv)
            }
        }
        
        // 3. Dismiss secondary scenes and close other webviews
        for wv in otherWebViews {
            self.closedIDs.insert(wv.id)
            self.closedWebViews[wv.id] = wv
            
            #if os(iOS)
            let scene = wv.window?.windowScene ?? self.cachedScenes[wv.id] ?? self.findScene(for: wv, id: wv.id)
            if let scene = scene, scene !== targetScene {
                let options = UIWindowSceneDestructionRequestOptions()
                options.windowDismissalAnimation = .standard
                UIApplication.shared.requestSceneSessionDestruction(scene.session, options: options, errorHandler: { error in
                    print("[safe] Error destroying secondary scene: \(error)")
                })
            } else if let dismissWindow = self.dismissWindow {
                dismissWindow(value: wv.id)
            }
            #else
            self.dismissWindow?(value: wv.id)
            #endif
            
            wv.close()
            self.webViewsMeta.removeValue(forKey: wv.id)
        }
        
        #if os(iOS)
        if let targetScene = targetScene {
            self.cachedScenes = [target.id: targetScene]
        } else {
            self.cachedScenes.removeAll()
        }
        #endif
        
        // 4. Retain only target in store
        self.webViews = [target]
        self.webViewsPublished = [target]
        self.webViewsMeta[target.id] = ("FullStacked", target.pageMeta()?.1 ?? systemBackground)
        
        // 5. Smoothly switch target to safe mode
        target.switchToSafeMode()
    }
}

extension Color {
    init(hex: Int, opacity: Double = 1.0) {
        let red = Double((hex & 0xff0000) >> 16) / 255.0
        let green = Double((hex & 0xff00) >> 8) / 255.0
        let blue = Double((hex & 0xff) >> 0) / 255.0
        self.init(.sRGB, red: red, green: green, blue: blue, opacity: opacity)
    }
}
