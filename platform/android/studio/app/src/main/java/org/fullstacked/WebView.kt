package org.fullstacked

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.os.CancellationSignal
import android.os.Handler
import android.os.Looper
import android.os.ParcelFileDescriptor
import android.graphics.pdf.PdfRenderer
import android.print.PageRange
import android.print.PrintDocumentAdapter
import android.print.PrintDocumentInfo
import android.print.PrintAttributes
import android.print.PrintManager
import android.util.Base64
import android.view.View
import android.view.ViewGroup
import android.webkit.GeolocationPermissions
import android.webkit.JavascriptInterface
import android.webkit.PermissionRequest
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import java.io.ByteArrayInputStream
import java.io.File
import java.io.FileOutputStream
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature

class FullStackedWebView(
    val ctx: MainActivity,
    val ctxId: Byte = 0,
    val isSafe: Boolean = false
) : WebViewClient() {
    init {
        val c = ctxId.toInt() and 0xFF
        if (Core.check(c) == 0) {
            Core.startMain(ctx.getRootPath(), ctx.getMainLocation(), c, isSafe)
        }
    }

    val bridge = Bridge(ctxId.toInt() and 0xFF) { webView }

    val webView: WebView = createWebView(this)

    // the page has painted its first frame (its /first-paint request, else
    // its load): the window can take its background
    var painted = false
        private set
    var onPainted: (() -> Unit)? = null

    private fun painted() {
        Handler(Looper.getMainLooper()).post {
            painted = true
            onPainted?.invoke()
        }
    }

    override fun onPageFinished(view: WebView?, url: String?) {
        super.onPageFinished(view, url)
        painted()
    }

    fun destroyView() {
        bridge.destroy()
        AuthManager.clearAuthSession(ctx, this)
        val c = ctxId.toInt() and 0xFF
        Core.stop(c)
        (webView.parent as? ViewGroup)?.removeView(webView)
        webView.destroy()
    }

    override fun shouldOverrideUrlLoading(view: WebView?, request: WebResourceRequest?): Boolean {
        val url = request?.url ?: return super.shouldOverrideUrlLoading(view, request)
        // a frame loads in place, as in a browser (a blob: URL of a PDF to print)
        if (url.host == "localhost" || !request.isForMainFrame) {
            return super.shouldOverrideUrlLoading(view, request)
        }
        // blob:, data:, about: and javascript: URLs have nowhere else to open
        if (!url.isHierarchical) return true
        ctx.openUrl(this, url.toString())
        return true
    }

    override fun shouldInterceptRequest(view: WebView?, request: WebResourceRequest?): WebResourceResponse? {
        val url = request?.url ?: return super.shouldInterceptRequest(view, request)
        if (url.host != "localhost") {
            return super.shouldInterceptRequest(view, request)
        }

        val path = url.path?.ifEmpty { "/" } ?: "/"
        // the UI endpoints of the page, the rest goes to the bridge
        when (path) {
            "/open" -> {
                url.getQueryParameter("ctx")?.toIntOrNull()?.let {
                    ctx.openContextWindow(it, url.getQueryParameter("pin"))
                }
                return emptyResponse()
            }
            "/focus" -> {
                val target = url.getQueryParameter("ctx")?.toIntOrNull()
                    ?: return textResponse(400, "focus needs ?ctx=<id>")
                if (target !in 0..255 || Core.check(target) == 0) {
                    return textResponse(409, "context $target is not running")
                }
                // a running context without a window gets one, as on /open,
                // unless its window is launching
                if (!MainActivity.focusContext(target) && !MainActivity.isLaunching(target)) {
                    ctx.openContextWindow(target)
                }
                return textResponse(200, "")
            }
            "/pin" -> {
                val result = Pins.pin(ctx, Pins.keyOf(url.getQueryParameter("data")))
                return textResponse(result.status, result.message)
            }
            "/unpin" -> {
                val result = Pins.unpin(ctx, Pins.keyOf(url.getQueryParameter("data")))
                return textResponse(result.status, result.message)
            }
            "/exit" -> {
                Handler(Looper.getMainLooper()).post { ctx.removeStackedProject(this) }
                return emptyResponse()
            }
            // forwarded too: the core releases the page's scripts on it
            "/first-paint" -> painted()
        }
        return bridge.request(path)
    }

    private fun textResponse(status: Int, text: String) = WebResourceResponse(
        "text/plain",
        "UTF-8",
        status,
        if (status in 200..299) "OK" else "Error",
        mapOf("Cache-Control" to "no-store"),
        ByteArrayInputStream(text.toByteArray())
    )

    private fun emptyResponse() =
        WebResourceResponse("text/plain", "UTF-8", ByteArrayInputStream(ByteArray(0)))
}

@SuppressLint("SetJavaScriptEnabled", "JavascriptInterface")
fun createWebView(delegate: FullStackedWebView): WebView {
    WebView.setWebContentsDebuggingEnabled(true)
    val webView = WebView(delegate.ctx)

    // transparent until the page paints: the activity's system background
    // shows instead of a white page (R.color.system_background)
    webView.setBackgroundColor(Color.TRANSPARENT)
    webView.webViewClient = delegate
    webView.webChromeClient = object : WebChromeClient() {
        // Camera, microphone and location: Android's own dialog (WebPermissions.kt)
        override fun onPermissionRequest(request: PermissionRequest?) {
            request?.let { delegate.ctx.webPermissions.onPermissionRequest(it) }
        }

        override fun onGeolocationPermissionsShowPrompt(
            origin: String?,
            callback: GeolocationPermissions.Callback?
        ) {
            delegate.ctx.webPermissions.onGeolocation(origin, callback)
        }

        // A page's fullscreen element (a <video>'s fullscreen button,
        // requestFullscreen()): WebView hands over a view for the app to show
        override fun onShowCustomView(view: View?, callback: CustomViewCallback?) {
            if (view == null || callback == null) return
            delegate.ctx.showFullscreenView(view, callback)
        }

        override fun onHideCustomView() {
            delegate.ctx.hideFullscreenView()
        }

        override fun onShowFileChooser(
            webView: WebView?,
            filePathCallback: ValueCallback<Array<Uri>>?,
            fileChooserParams: FileChooserParams?
        ): Boolean {
            try {
                delegate.ctx.fileChooserValueCallback = filePathCallback
                delegate.ctx.fileChooserResultLauncher.launch(fileChooserParams?.createIntent())
            } catch (_: Exception) { }
            return true
        }

        override fun onCreateWindow(
            view: WebView?,
            isDialog: Boolean,
            isUserGesture: Boolean,
            resultMsg: android.os.Message?
        ): Boolean {
            val transport = resultMsg?.obj as? WebView.WebViewTransport
            val tempWebView = WebView(delegate.ctx)
            tempWebView.webViewClient = object : WebViewClient() {
                override fun shouldOverrideUrlLoading(view: WebView?, request: WebResourceRequest?): Boolean {
                    val url = request?.url?.toString()
                    if (url != null) {
                        delegate.ctx.openUrl(delegate, url)
                    }
                    tempWebView.destroy()
                    return true
                }
            }
            transport?.webView = tempWebView
            resultMsg?.sendToTarget()
            return true
        }
    }
    webView.isFocusable = true
    webView.isFocusableInTouchMode = true
    webView.settings.javaScriptEnabled = true
    webView.settings.javaScriptCanOpenWindowsAutomatically = true
    webView.settings.setSupportMultipleWindows(true)
    webView.settings.domStorageEnabled = true
    delegate.bridge.attach(webView)
    WebPrint.attach(webView, delegate)
    webView.loadUrl("http://localhost")

    return webView
}

// The browser's ways to print, made to work (docs/printing.md): the shared
// print.js runs in every frame and hands the page, a PDF or a frame's
// document to this class. WebView prints none of them itself
class WebPrint(private val delegate: FullStackedWebView) {
    companion object {
        // the print dialog is up (one print at a time, for every window)
        private var printing = false

        fun attach(webView: WebView, delegate: FullStackedWebView) {
            if (!WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT)) return
            val script = webView.context.assets.open("print.js").bufferedReader().use { it.readText() }
            webView.addJavascriptInterface(WebPrint(delegate), "fullstackedPrint")
            // every frame: print.js leaves a frame of another origin alone
            WebViewCompat.addDocumentStartJavaScript(webView, """
                ($script)({
                    page: () => fullstackedPrint.print(),
                    pdf: (pdf, title) => fullstackedPrint.printPdf(pdf, title),
                    document: (html, title) => fullstackedPrint.printDocument(html, title),
                });
            """.trimIndent(), setOf("*"))
        }

        // the media sizes a PDF page can match, else a size of its own
        private val MEDIA_SIZES = listOf(
            PrintAttributes.MediaSize.NA_LETTER, PrintAttributes.MediaSize.NA_LEGAL,
            PrintAttributes.MediaSize.NA_INDEX_4X6, PrintAttributes.MediaSize.NA_INDEX_5X8,
            PrintAttributes.MediaSize.ISO_A4, PrintAttributes.MediaSize.ISO_A5, PrintAttributes.MediaSize.ISO_A6
        )

        // widths and heights in points (1/72 in), MediaSize in mils (1/1000 in)
        private fun mediaSizeOf(width: Int, height: Int): PrintAttributes.MediaSize {
            val w = width * 1000 / 72
            val h = height * 1000 / 72
            val portrait = MEDIA_SIZES.firstOrNull {
                Math.abs(it.widthMils - minOf(w, h)) <= 20 && Math.abs(it.heightMils - maxOf(w, h)) <= 20
            } ?: PrintAttributes.MediaSize("fullstacked-pdf", "${width} x ${height} pt", minOf(w, h), maxOf(w, h))
            return if (w > h) portrait.asLandscape() else portrait.asPortrait()
        }
    }

    private val printManager get() = delegate.ctx.getSystemService(Context.PRINT_SERVICE) as PrintManager
    private val pageTitle get() = delegate.webView.title?.ifEmpty { null } ?: "FullStacked"

    @JavascriptInterface
    fun print() {
        Handler(Looper.getMainLooper()).post {
            if (printing) return@post
            printing = true
            val jobName = pageTitle
            printManager.print(
                jobName,
                Finishing(delegate.webView.createPrintDocumentAdapter(jobName)) { printing = false },
                PrintAttributes.Builder().build()
            )
        }
    }

    @JavascriptInterface
    fun printPdf(base64: String, title: String) {
        val data = try { Base64.decode(base64, Base64.DEFAULT) } catch (e: IllegalArgumentException) { return }
        Handler(Looper.getMainLooper()).post {
            if (printing) return@post
            // the page count and the first page's size, read by Android's PDF renderer
            val file = File(delegate.ctx.cacheDir, "print.pdf")
            val (pages, mediaSize) = try {
                file.writeBytes(data)
                ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY).use { fd ->
                    PdfRenderer(fd).use { pdf ->
                        if (pdf.pageCount == 0) return@post
                        pdf.openPage(0).use { page -> pdf.pageCount to mediaSizeOf(page.width, page.height) }
                    }
                }
            } catch (e: Exception) {
                return@post
            } finally {
                file.delete()
            }
            printing = true
            val jobName = title.ifEmpty { null } ?: pageTitle
            printManager.print(
                jobName,
                PdfAdapter(jobName, data, pages) { printing = false },
                PrintAttributes.Builder().setMediaSize(mediaSize).build()
            )
        }
    }

    // a frame's document, loaded in a WebView of its own (requests go to the
    // page's, so its files and the bridge's resolve), printed once it loads
    @JavascriptInterface
    fun printDocument(html: String, title: String) {
        Handler(Looper.getMainLooper()).post {
            if (printing) return@post
            printing = true
            val jobName = title.ifEmpty { null } ?: pageTitle
            val view = WebView(delegate.ctx)
            view.settings.javaScriptEnabled = false
            view.webViewClient = object : WebViewClient() {
                private var started = false

                override fun shouldInterceptRequest(view: WebView?, request: WebResourceRequest?) =
                    delegate.shouldInterceptRequest(view, request)

                override fun shouldOverrideUrlLoading(view: WebView?, request: WebResourceRequest?) = true

                override fun onPageFinished(page: WebView, url: String?) {
                    if (started) return
                    started = true
                    printManager.print(
                        jobName,
                        // the view stays referenced by the adapter until the print is over
                        Finishing(page.createPrintDocumentAdapter(jobName)) {
                            printing = false
                            page.destroy()
                        },
                        PrintAttributes.Builder().build()
                    )
                }
            }
            view.loadDataWithBaseURL("http://localhost/", html, "text/html", "utf-8", null)
        }
    }

    // the PDF as it is: Android's print preview and the printer read its pages
    private class PdfAdapter(
        private val name: String,
        private val data: ByteArray,
        private val pages: Int,
        private val finished: () -> Unit
    ) : PrintDocumentAdapter() {
        override fun onLayout(
            oldAttributes: PrintAttributes?, newAttributes: PrintAttributes,
            cancellationSignal: CancellationSignal?, callback: LayoutResultCallback, extras: Bundle?
        ) {
            if (cancellationSignal?.isCanceled == true) {
                callback.onLayoutCancelled()
                return
            }
            val info = PrintDocumentInfo.Builder(name)
                .setContentType(PrintDocumentInfo.CONTENT_TYPE_DOCUMENT)
                .setPageCount(pages)
                .build()
            // the document is the same for every media
            callback.onLayoutFinished(info, oldAttributes == null)
        }

        override fun onWrite(
            pageRanges: Array<out PageRange>, destination: ParcelFileDescriptor,
            cancellationSignal: CancellationSignal?, callback: WriteResultCallback
        ) {
            try {
                FileOutputStream(destination.fileDescriptor).use { it.write(data) }
                callback.onWriteFinished(arrayOf(PageRange.ALL_PAGES))
            } catch (e: Exception) {
                callback.onWriteFailed(e.message)
            }
        }

        override fun onFinish() = finished()
    }

    // an adapter that says when its print is over
    private class Finishing(
        private val adapter: PrintDocumentAdapter,
        private val finished: () -> Unit
    ) : PrintDocumentAdapter() {
        override fun onStart() = adapter.onStart()
        override fun onLayout(
            oldAttributes: PrintAttributes?, newAttributes: PrintAttributes,
            cancellationSignal: CancellationSignal?, callback: LayoutResultCallback, extras: Bundle?
        ) = adapter.onLayout(oldAttributes, newAttributes, cancellationSignal, callback, extras)

        override fun onWrite(
            pageRanges: Array<out PageRange>, destination: ParcelFileDescriptor,
            cancellationSignal: CancellationSignal?, callback: WriteResultCallback
        ) = adapter.onWrite(pageRanges, destination, cancellationSignal, callback)

        override fun onFinish() {
            adapter.onFinish()
            finished()
        }
    }
}
