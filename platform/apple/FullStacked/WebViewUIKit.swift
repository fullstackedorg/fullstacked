import SwiftUI
import WebKit

// iOS

class SafeTriggerHelper: UILongPressGestureRecognizer {
    override init(target: Any?, action: Selector?) {
        super.init(target: target, action: action)
        // Configure for 3 fingers and 1500ms (1.5 seconds)
        self.numberOfTouchesRequired = 3
        self.minimumPressDuration = 1.5
    }
    
    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesBegan(touches, with: event)
        
        // Fail early if the initial touch count doesn't match
        if let numberOfTouches = event.allTouches?.count, numberOfTouches > 3 {
            self.state = .failed
        }
    }
}

class ClipboardHelper: NSObject, WKScriptMessageHandler {
    var cb: ((_ requestClipboardID: String, _ clipboardContent: String) -> Void)?
    
    func setCallback(_ callback: @escaping (_ requestClipboardID: String, _ clipboardContent: String) -> Void) {
        self.cb = callback
    }
    
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        if let callback = self.cb {
            if let bodyDict = message.body as? [String: Any] {
                if let action = bodyDict["action"] as? String {
                    if action == "copy", let text = bodyDict["text"] as? String {
                        UIPasteboard.general.string = text
                    } else if action == "paste", let requestClipboardID = bodyDict["id"] as? String {
                        let clipboardContent = UIPasteboard.general.string ?? ""
                        callback(requestClipboardID, clipboardContent)
                    }
                }
            } else if let requestClipboardID = message.body as? String {
                let clipboardContent = UIPasteboard.general.string ?? ""
                callback(requestClipboardID, clipboardContent)
            }
        }
    }
}

class WebViewExtended: WKWebView, WKUIDelegate  {
    let clipboardHelper: ClipboardHelper;
    private var safeTrigger: SafeTriggerHelper?
    
    override var safeAreaInsets: UIEdgeInsets {
        return .zero
    }

    // no window to resize, GET /resize goes to the core (404)
    func resizeRequest(_ size: String?) -> String? {
        return nil
    }
    
    override init(frame: CGRect, configuration: WKWebViewConfiguration) {
        self.clipboardHelper = ClipboardHelper()
        
        super.init(frame: frame, configuration: configuration)
        
        self.scrollView.contentInsetAdjustmentBehavior = .never
        self.scrollView.automaticallyAdjustsScrollIndicatorInsets = false
        self.scrollView.contentInset = .zero
        self.scrollView.scrollIndicatorInsets = .zero
        self.scrollView.alwaysBounceVertical = false
        self.scrollView.alwaysBounceHorizontal = false
        
        // WeakMessageHandler proxy prevents WKUserContentController from strongly retaining clipboardHelper.
        configuration.userContentController.add(WeakMessageHandler(self.clipboardHelper), name: "clipboard")
        
        self.clipboardHelper.setCallback { [weak self] (requestClipboardID, clipboardContent) in
            guard let self = self else { return }
            let b64 = Data(clipboardContent.utf8).base64EncodedString()
            self.evaluateJavaScript("window.fullstacked.clipboard.respondPaste(\(requestClipboardID), \"\(b64)\")")
        }
        
        self.uiDelegate = self
        
        let safeTrigger = SafeTriggerHelper(target: self, action: #selector(safeTrigger(_:)))
        self.safeTrigger = safeTrigger
        self.addGestureRecognizer(safeTrigger)
    }
    
    @objc private func safeTrigger(_ gesture: UILongPressGestureRecognizer) {
        guard gesture.state == .began else { return }
        WebViewStore.getInstance().safe(from: self as? WebView)
    }
    
    override var keyCommands: [UIKeyCommand]? {
        let cmdT = UIKeyCommand(
            title: "Safe Mode",
            action: #selector(handleSafeKeyCommand),
            input: "t",
            modifierFlags: [.command, .shift]
        )
        let cmdUpperT = UIKeyCommand(
            title: "Safe Mode",
            action: #selector(handleSafeKeyCommand),
            input: "T",
            modifierFlags: [.command, .shift]
        )
        if #available(iOS 15.0, *) {
            cmdT.wantsPriorityOverSystemBehavior = true
            cmdUpperT.wantsPriorityOverSystemBehavior = true
        }
        return [cmdT, cmdUpperT]
    }
    
    @objc private func handleSafeKeyCommand() {
        WebViewStore.getInstance().safe(from: self as? WebView)
    }
    
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }
    
    override func didMoveToWindow() {
        super.didMoveToWindow()
        if let scene = self.window?.windowScene, let webView = self as? WebView {
            WebViewStore.getInstance().cacheScene(scene, for: webView.id)
        }
    }
    
    func close(){
        if let safeTrigger = self.safeTrigger {
            self.removeGestureRecognizer(safeTrigger)
            self.safeTrigger = nil
        }
        self.clipboardHelper.cb = nil
        self.configuration.userContentController.removeScriptMessageHandler(forName: "clipboard")
        self.uiDelegate = nil
    }
    
    func openBrowserURL(_ url: URL){
        if( UIApplication.shared.canOpenURL(url)) {
            UIApplication.shared.open(url)
        }
    }
    
    func openDownloadDirectory(){
        UIApplication.shared.open(URL(string: "shareddocuments://" + downloadDirectory)!)
    }

    // the job name of a print: the page's title
    var printJobName: String {
        self.title.flatMap { $0.isEmpty ? nil : $0 } ?? "FullStacked"
    }

    // the print sheet is up (one print at a time, for every window)
    private static var printing = false

    // window.print(): the system's print sheet
    func printPage() {
        presentPrint(jobName: self.printJobName) { controller in
            controller.printFormatter = self.viewPrintFormatter()
        }
    }

    // the print formatter lays a frame's document out on the paper itself
    var printDocumentSize: CGSize { self.bounds.size }

    // a frame's document, loaded on its own (printDocument): printed as the page is
    func printLoaded(_ view: WKWebView, title: String, done: @escaping () -> Void) {
        presentPrint(jobName: title, done: done) { controller in
            controller.printFormatter = view.viewPrintFormatter()
        }
    }

    // printPdf(): the system's print sheet for a PDF, every page at its
    // own size (no scaling), on the printer's paper nearest the first page's
    func printPdf(_ data: Data, title: String) {
        guard UIPrintInteractionController.canPrint(data),
              let provider = CGDataProvider(data: data as CFData),
              let document = CGPDFDocument(provider),
              let page = document.page(at: 1) else { return }
        var size = page.getBoxRect(.mediaBox).size
        if page.rotationAngle % 180 != 0 { size = CGSize(width: size.height, height: size.width) }
        presentPrint(jobName: title) { controller in
            controller.printPageRenderer = PdfPageRenderer(document: document)
            controller.delegate = PdfPaper(size: size)
        }
    }

    // done: once the sheet closed, or at once when it did not show
    private func presentPrint(jobName: String, done onDone: @escaping () -> Void = {}, content: (UIPrintInteractionController) -> Void) {
        guard !Self.printing else { return onDone() }
        let controller = UIPrintInteractionController.shared
        let printInfo = UIPrintInfo.printInfo()
        printInfo.outputType = .general
        printInfo.jobName = jobName
        controller.printInfo = printInfo
        // the shared controller keeps what the last print set
        controller.printFormatter = nil
        controller.printPageRenderer = nil
        controller.printingItem = nil
        controller.printingItems = nil
        controller.delegate = nil
        content(controller)
        Self.printing = true
        // the controller holds its delegate weakly: kept until the sheet closes
        let delegate = controller.delegate
        let done: UIPrintInteractionController.CompletionHandler = { _, _, _ in
            Self.printing = false
            _ = delegate
            onDone()
        }
        let shown: Bool
        if UIDevice.current.userInterfaceIdiom == .pad {
            // a popover on iPad, from the top of the page
            let anchor = CGRect(x: self.bounds.midX, y: self.bounds.minY, width: 1, height: 1)
            shown = controller.present(from: anchor, in: self, animated: true, completionHandler: done)
        } else {
            shown = controller.present(animated: true, completionHandler: done)
        }
        if !shown {
            Self.printing = false
            onDone()
        }
    }
}

class WebViewContainerView: UIView {
    private weak var currentWebView: WebView?
    
    func setWebView(_ webView: WebView) {
        if self.currentWebView === webView { return }
        self.currentWebView?.removeFromSuperview()
        self.currentWebView = webView
        webView.frame = self.bounds
        webView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        self.addSubview(webView)
    }
    
    override func layoutSubviews() {
        super.layoutSubviews()
        self.currentWebView?.frame = self.bounds
    }
}

struct WebViewRepresentable: UIViewRepresentable {
    static let isIPadOS = UIDevice.current.userInterfaceIdiom == .pad
    
    private let webView: WebView
    init(_ webView: WebView) {
        self.webView = webView
    }
    
    func makeUIView(context: Context) -> WebViewContainerView  {
        let container = WebViewContainerView()
        container.setWebView(self.webView)
        return container
    }
    
    func updateUIView(_ container: WebViewContainerView, context: Context) {
        container.setWebView(self.webView)
        self.webView.scrollView.contentInsetAdjustmentBehavior = .never
        self.webView.scrollView.contentInset = .zero
        self.webView.scrollView.scrollIndicatorInsets = .zero
    }
    
    static func dismantleUIView(_ container: WebViewContainerView, coordinator: ()) {
        for subview in container.subviews {
            subview.removeFromSuperview()
        }
        container.removeFromSuperview()
    }
}

/// Tracks the software keyboard visibility and height.
final class KeyboardObserver {
    static let shared = KeyboardObserver()
    
    private(set) var isKeyboardVisible: Bool = false
    private(set) var keyboardHeight: CGFloat = 0
    
    private init() {
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(keyboardWillShow(_:)),
            name: UIResponder.keyboardWillShowNotification,
            object: nil
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(keyboardDidShow(_:)),
            name: UIResponder.keyboardDidShowNotification,
            object: nil
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(keyboardWillHide(_:)),
            name: UIResponder.keyboardWillHideNotification,
            object: nil
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(keyboardDidHide(_:)),
            name: UIResponder.keyboardDidHideNotification,
            object: nil
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(keyboardDidChangeFrame(_:)),
            name: UIResponder.keyboardDidChangeFrameNotification,
            object: nil
        )
    }
    
    @objc private func keyboardWillShow(_ notification: Notification) {
        if let frame = notification.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect {
            self.keyboardHeight = frame.height
            self.isKeyboardVisible = frame.height > 0
        }
    }
    
    @objc private func keyboardDidShow(_ notification: Notification) {
        if let frame = notification.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect {
            self.keyboardHeight = frame.height
            self.isKeyboardVisible = frame.height > 0
        }
    }
    
    @objc private func keyboardWillHide(_ notification: Notification) {
        self.keyboardHeight = 0
        self.isKeyboardVisible = false
    }
    
    @objc private func keyboardDidHide(_ notification: Notification) {
        self.keyboardHeight = 0
        self.isKeyboardVisible = false
    }
    
    @objc private func keyboardDidChangeFrame(_ notification: Notification) {
        if let frame = notification.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect {
            let screenHeight = UIScreen.main.bounds.height
            if frame.origin.y >= screenHeight || frame.height <= 0 {
                self.keyboardHeight = 0
                self.isKeyboardVisible = false
            } else {
                self.keyboardHeight = frame.height
                self.isKeyboardVisible = true
            }
        }
    }
}

/// Retrieves the status bar height programmatically from the active or given window scene.
func getStatusBarHeight(windowScene: UIWindowScene? = nil) -> CGFloat {
    let scene = windowScene ?? (UIApplication.shared.connectedScenes
        .compactMap { $0 as? UIWindowScene }
        .first(where: { $0.activationState == .foregroundActive })
        ?? UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
    
    if let height = scene?.statusBarManager?.statusBarFrame.height, height > 0 {
        return height
    }
    
    if let window = scene?.windows.first(where: { $0.isKeyWindow }) ?? scene?.windows.first {
        if window.safeAreaInsets.top > 0 {
            return window.safeAreaInsets.top
        }
    }
    
    return 0
}

/// Retrieves the navigation bar height programmatically by inspecting the view hierarchy or falling back to UINavigationController.
func getNavigationBarHeight(window: UIWindow? = nil, windowScene: UIWindowScene? = nil) -> CGFloat {
    let targetWindow: UIWindow? = window ?? {
        let scene = windowScene ?? (UIApplication.shared.connectedScenes
            .compactMap { $0 as? UIWindowScene }
            .first(where: { $0.activationState == .foregroundActive })
            ?? UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        return scene?.windows.first(where: { $0.isKeyWindow }) ?? scene?.windows.first
    }()
    
    if let targetWindow = targetWindow,
       let navBar = findNavigationBar(in: targetWindow) {
        let height = navBar.frame.height
        if height > 0 {
            return height
        }
    }
    
    let defaultNavBar = UINavigationController().navigationBar
    let frameHeight = defaultNavBar.frame.height
    if frameHeight > 0 {
        return frameHeight
    }
    
    let fitHeight = defaultNavBar.sizeThatFits(CGSize(width: CGFloat.greatestFiniteMagnitude, height: .greatestFiniteMagnitude)).height
    if fitHeight > 0 {
        return fitHeight
    }
    
    return 44.0
}

private func findNavigationBar(in view: UIView) -> UINavigationBar? {
    if let navBar = view as? UINavigationBar {
        return navBar
    }
    for subview in view.subviews {
        if let navBar = findNavigationBar(in: subview) {
            return navBar
        }
    }
    return nil
}

/// Retrieves the screen size programmatically from the active or given window scene.
func getScreenSize(windowScene: UIWindowScene? = nil) -> CGSize {
    let scene = windowScene ?? (UIApplication.shared.connectedScenes
        .compactMap { $0 as? UIWindowScene }
        .first(where: { $0.activationState == .foregroundActive })
        ?? UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
    
    if let screen = scene?.screen {
        return screen.bounds.size
    }
    
    return UIScreen.main.bounds.size
}

/// Calculates the exact available space on the display for the webview.
func getAvailableDisplaySize(
    windowScene: UIWindowScene? = nil,
    isFullScreen fullScreenOverride: Bool? = nil
) -> CGSize {
    let scene = windowScene ?? (UIApplication.shared.connectedScenes
        .compactMap { $0 as? UIWindowScene }
        .first(where: { $0.activationState == .foregroundActive })
        ?? UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
    
    let screen = getScreenSize(windowScene: scene)
    let targetWindow = scene?.windows.first(where: { $0.isKeyWindow }) ?? scene?.windows.first
    let windowSize = targetWindow?.bounds.size ?? screen
    
    let fullScreen = fullScreenOverride ?? isFullScreen(size: windowSize, windowScene: scene)
    
    if fullScreen {
        return screen
    } else {
        let navHeight = getNavigationBarHeight(window: targetWindow, windowScene: scene)
        return CGSize(width: windowSize.width, height: max(0, windowSize.height - navHeight))
    }
}

/// Determines whether the window is currently in full-screen mode on iPadOS, even when the software keyboard is open.
func isFullScreen(
    size: CGSize,
    windowScene: UIWindowScene? = nil,
    navigationBarHeight: CGFloat? = nil,
    statusBarHeight: CGFloat? = nil,
    screenSize: CGSize? = nil
) -> Bool {
    guard size.width > 0 && size.height > 0 else {
        return false
    }
    
    let scene = windowScene ?? (UIApplication.shared.connectedScenes
        .compactMap { $0 as? UIWindowScene }
        .first(where: { $0.activationState == .foregroundActive })
        ?? UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
    
    let screen = screenSize ?? getScreenSize(windowScene: scene)
    let targetWindow = scene?.windows.first(where: { $0.isKeyWindow }) ?? scene?.windows.first
    
    // 1. Check window / scene bounds directly (these do not shrink when keyboard opens)
    if let window = targetWindow {
        let windowSize = window.bounds.size
        if abs(windowSize.width - screen.width) < 1.0 && abs(windowSize.height - screen.height) < 1.0 {
            return true
        }
    }
    if let scene = scene {
        let sceneSize = scene.coordinateSpace.bounds.size
        if abs(sceneSize.width - screen.width) < 1.0 && abs(sceneSize.height - screen.height) < 1.0 {
            return true
        }
    }
    
    // 2. On iPad, a window is full-screen horizontally if and only if it spans the full screen width.
    let isFullWidth = abs(screen.width - size.width) < 1.0
    guard isFullWidth else {
        return false
    }
    
    // 3. If keyboard is visible and the view spans full width, it is in full screen mode with keyboard open
    if KeyboardObserver.shared.isKeyboardVisible {
        return true
    }
    
    let navHeight = navigationBarHeight ?? getNavigationBarHeight(window: targetWindow, windowScene: scene)
    let statusHeight = statusBarHeight ?? getStatusBarHeight(windowScene: scene)
    let bottomInset = targetWindow?.safeAreaInsets.bottom ?? 0
    
    var expectedHeights: [CGFloat] = [
        screen.height - navHeight - statusHeight,
        screen.height - statusHeight,
        screen.height - navHeight - statusHeight - bottomInset,
        screen.height - statusHeight - bottomInset,
        screen.height - bottomInset,
        screen.height
    ]
    
    let keyboardHeight = KeyboardObserver.shared.keyboardHeight
    if keyboardHeight > 0 {
        expectedHeights += expectedHeights.map { $0 - keyboardHeight }
    }
    
    if expectedHeights.contains(where: { abs($0 - size.height) < 2.0 }) {
        return true
    }
    
    // If the window spans the full screen width and height is reasonable (reduced by keyboard or safe areas)
    if size.height <= screen.height && size.height >= (screen.height * 0.25) {
        return true
    }
    
    return false
}

extension Color {
    /// The hexadecimal integer representation of the Color (RGB).
    func hex() -> Int {
        // Convert SwiftUI Color to UIColor to get components.
        // The color must be resolved with the current environment for accurate values.
        let uiColor = UIColor(self)
        
        var red: CGFloat = 0
        var green: CGFloat = 0
        var blue: CGFloat = 0
        var alpha: CGFloat = 0
        
        // Get the color components. Returns false if the color space is not compatible.
        uiColor.getRed(&red, green: &green, blue: &blue, alpha: &alpha)
        
        // Convert normalized (0.0 to 1.0) components to 0-255 range integers
        let r = Int(red * 255.0)
        let g = Int(green * 255.0)
        let b = Int(blue * 255.0)
        
        // Combine components into a single UInt32 using bitwise shifts
        let hexInt = (r << 16) | (g << 8) | b
        
        return hexInt
    }
}

// the paper of a PDF's print: the printer's paper nearest the PDF's first page
private class PdfPaper: NSObject, UIPrintInteractionControllerDelegate {
    let size: CGSize
    init(size: CGSize) { self.size = size }
    func printInteractionController(_ controller: UIPrintInteractionController, choosePaper paperList: [UIPrintPaper]) -> UIPrintPaper {
        UIPrintPaper.bestPaper(forPageSize: size, withPapersFrom: paperList)
    }
}

// the pages of a PDF at their own size, centred on the paper: a page larger
// than the paper is cut, as with the Mac's pageScaleNone
private class PdfPageRenderer: UIPrintPageRenderer {
    let document: CGPDFDocument
    init(document: CGPDFDocument) {
        self.document = document
        super.init()
    }
    override var numberOfPages: Int { document.numberOfPages }
    override func drawPage(at pageIndex: Int, in printableRect: CGRect) {
        guard let page = document.page(at: pageIndex + 1),
              let context = UIGraphicsGetCurrentContext() else { return }
        let paper = self.paperRect
        var size = page.getBoxRect(.mediaBox).size
        if page.rotationAngle % 180 != 0 { size = CGSize(width: size.height, height: size.width) }
        context.saveGState()
        // PDF space has its y axis up, UIKit's down
        context.translateBy(x: 0, y: paper.height)
        context.scaleBy(x: 1, y: -1)
        let target = CGRect(x: (paper.width - size.width) / 2, y: (paper.height - size.height) / 2,
                            width: size.width, height: size.height)
        // at this size the transform only moves and rotates the page
        context.concatenate(page.getDrawingTransform(.mediaBox, rect: target, rotate: 0, preserveAspectRatio: true))
        context.drawPDFPage(page)
        context.restoreGState()
    }
}
