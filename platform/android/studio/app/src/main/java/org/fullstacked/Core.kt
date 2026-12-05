package org.fullstacked

object Core {
    init {
        try {
            System.loadLibrary("core")
        } catch (_: Exception) { }
        System.loadLibrary("fullstacked-android")
        // the WebView does not expose request bodies: calls go on messages
        setPlatform("android", false)
        try {
            setOnStreamData()
            setOnOpenWindow()
        } catch (e: Exception) {
            e.printStackTrace()
        }
    }

    // a link from the OS, routed by the core to one main context (the claims
    // of its deeplink plugins): -1 when no main context may take it
    @JvmStatic
    external fun openURL(link: String): Int

    @JvmStatic
    external fun setOnOpenWindow()

    // every context declined a link (on a core thread): a main window for
    // it, as when openURL answers -1
    @JvmStatic
    fun onOpenWindow(link: String) {
        android.os.Handler(android.os.Looper.getMainLooper()).post {
            val running = MainActivity.activeActivities.filter { !it.isFinishing && !it.isDestroyed }
            val main = running.firstOrNull { !it.intent.hasExtra(EXTRA_CTX_ID) } ?: running.firstOrNull()
            main?.openMainContext(link)
        }
    }

    // The window of ctx got the focus: between windows that claim a link
    // alike, the one focused last gets it
    fun focused(ctx: Int) {
        if (check(ctx) != 1) return
        val payload = byteArrayOf(
            ctx.toByte(),
            0, // req id, unused by callWithResponse
            0, // Core Module
            8, // Fn Focused
            0  // Async
        )
        coreCall(ctx, payload)
    }

    @JvmStatic
    external fun setOnStreamData()

    @JvmStatic
    external fun start(root: String, build: String): Int

    @JvmStatic
    external fun startSafe(root: String, build: String): Int

    @JvmStatic
    external fun startWithCtx(root: String, build: String, ctxId: Int)

    @JvmStatic
    external fun check(ctxId: Int): Int

    @JvmStatic
    external fun stop(ctxId: Int)

    // ctxId: the caller, its page's context (or the context a call of the
    // host goes to); the core runs a call in its caller's context only
    @JvmStatic
    external fun call(ctxId: Int, payload: ByteArray): Int

    @JvmStatic
    external fun getCorePayload(ctx: Int, coreType: Int, id: Int, size: Int): ByteArray

    @JvmStatic
    external fun callWithResponse(ctxId: Int, payload: ByteArray): ByteArray

    // a call received on a message channel: null when the core put a large
    // response on the frame stream
    @JvmStatic
    external fun callMessage(ctxId: Int, payload: ByteArray): ByteArray?

    @JvmStatic
    external fun setPlatform(name: String, binaryCalls: Boolean)

    // [status u16][mime type]\n[body]
    @JvmStatic
    external fun handleRequest(ctxId: Int, path: String): ByteArray

    class Response(val status: Int, val mimeType: String, val data: ByteArray)

    // a request of the page answered by the core (static files, /platform, /ctx...)
    fun request(ctxId: Int, path: String): Response {
        val response = handleRequest(ctxId, path)
        val status = ((response[0].toInt() and 0xFF) shl 8) or (response[1].toInt() and 0xFF)
        var newline = 2
        while (newline < response.size && response[newline] != 10.toByte()) newline++
        val mimeType = String(response, 2, newline - 2, Charsets.UTF_8)
        val data = if (newline < response.size) response.copyOfRange(newline + 1, response.size) else ByteArray(0)
        return Response(status, mimeType, data)
    }

    // stream data of a context as binary frames for GET /stream, see core/internal/frames
    @JvmStatic
    external fun streamAttach(ctxId: Int): Int

    // blocks until frames are queued, null once the reader ended
    @JvmStatic
    external fun streamRead(ctxId: Int, gen: Int): ByteArray?

    @JvmStatic
    external fun streamDetach(ctxId: Int, gen: Int)

    fun startMain(root: String, build: String, providedCtx: Int? = null, safe: Boolean = false): Int {
        return if (safe) {
            startSafe(root, build)
        } else if (providedCtx == null) {
            start(root, build)
        } else {
            startWithCtx(root, build, providedCtx)
            providedCtx
        }
    }

    // Calls Core Fn DeepLink in ctx: the deeplink plugins of ctx receive url.
    // Returns how many plugins were called, -1 for an open link when no shell
    // runs.
    fun deepLink(ctx: Int, url: String): Int {
        val urlBytes = url.toByteArray(Charsets.UTF_8)
        var payload = byteArrayOf(
            ctx.toByte(),
            0, // req id, unused by callWithResponse
            0, // Core Module
            6, // Fn DeepLink
            0, // Async
            DataType.STRING.type
        )
        payload += numberToBytes(urlBytes.size)
        payload += urlBytes

        val response = coreCall(ctx, payload)
        // the core's number: its type, then a float64, 8 bytes big-endian
        if (response.size < 10 || response[1] != DataType.NUMBER.type) return 0
        return java.nio.ByteBuffer.wrap(response, 2, 8).double.toInt()
    }

    // A deeplink comes from the outside: the core gives it to one main
    // context, the one whose deeplink plugin claims it (its page focuses what
    // it shows). False when no main context may take it: the caller starts a
    // main context for the link (MainActivity.openMainContext). One still
    // starting (a cold start) takes it itself.
    fun routeLink(url: String): Boolean = openURL(url) != -1

    // Thread safe: the core synchronizes per context, responses are returned
    // directly instead of being stored by request id, so concurrent calls
    // (static files, bridge) never collide.
    fun coreCall(ctxId: Int, payload: ByteArray): ByteArray = callWithResponse(ctxId, payload)
}

fun coreCall(ctxId: Int, payload: ByteArray): ByteArray = Core.coreCall(ctxId, payload)
