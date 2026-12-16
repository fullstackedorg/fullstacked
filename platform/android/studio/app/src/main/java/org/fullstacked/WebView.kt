package org.fullstacked

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Color
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.print.PrintAttributes
import android.print.PrintManager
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
        if (url.host == "localhost") {
            return super.shouldOverrideUrlLoading(view, request)
        }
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

// window.print() opens Android's print dialog, as in a browser: WebView does
// nothing on it, the page's print goes to the app
class WebPrint(private val delegate: FullStackedWebView) {
    companion object {
        fun attach(webView: WebView, delegate: FullStackedWebView) {
            if (!WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT)) return
            webView.addJavascriptInterface(WebPrint(delegate), "fullstackedPrint")
            WebViewCompat.addDocumentStartJavaScript(
                webView,
                "if (window === window.top) window.print = function print() { fullstackedPrint.print() }",
                setOf("http://localhost")
            )
        }
    }

    @JavascriptInterface
    fun print() {
        Handler(Looper.getMainLooper()).post {
            val webView = delegate.webView
            val printManager = delegate.ctx.getSystemService(Context.PRINT_SERVICE) as PrintManager
            val jobName = webView.title?.ifEmpty { null } ?: "FullStacked"
            printManager.print(
                jobName,
                webView.createPrintDocumentAdapter(jobName),
                PrintAttributes.Builder().build()
            )
        }
    }
}
