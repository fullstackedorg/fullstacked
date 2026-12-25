package org.fullstacked

import android.annotation.SuppressLint
import android.app.ActivityManager
import android.app.UiModeManager
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.res.Configuration
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.Gravity
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import androidx.activity.ComponentActivity
import androidx.activity.addCallback
import androidx.activity.result.ActivityResultLauncher
import androidx.activity.result.contract.ActivityResultContracts
import androidx.browser.customtabs.CustomTabsIntent
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import java.io.ByteArrayInputStream
import java.io.File
import java.util.concurrent.CopyOnWriteArrayList
import java.util.zip.ZipInputStream
import kotlin.math.abs
import androidx.core.net.toUri
import androidx.core.content.edit

const val EXTRA_CTX_ID = "ctxId"
const val EXTRA_DEEPLINK = "deeplink"
// the key of the pin a context's window was started from (Pins.kt)
const val EXTRA_PIN = "pin"

private const val PAGE_BACKGROUND_SCRIPT = "(() => {" +
    "const bg = (el) => { if (!el) return ''; const c = getComputedStyle(el).backgroundColor;" +
    " return c && c !== 'transparent' && !/^rgba\\(.*,\\s*0\\)$/.test(c) ? c : ''; };" +
    "return bg(document.documentElement) || bg(document.body); })()"

class MainActivity : ComponentActivity() {
    companion object {
        val activeActivities = CopyOnWriteArrayList<MainActivity>()

        // contexts whose window, an activity of its own, is launching: a
        // focus right after the open (a pin opened twice in a row) lets it
        // come rather than launch a second one
        private val launching = java.util.concurrent.ConcurrentHashMap<Int, Long>()

        fun isLaunching(ctxId: Int): Boolean =
            launching[ctxId]?.let { SystemClock.uptimeMillis() - it < 3000 } ?: false

        // GET /focus: the window of context ctxId to the front, its page on
        // top of its stack and its task in front of the others. False when
        // no window shows the context.
        fun focusContext(ctxId: Int): Boolean {
            val owner = activeActivities.firstOrNull { activity ->
                !activity.isFinishing && !activity.isDestroyed &&
                    activity.stackedWebViews.any { (it.ctxId.toInt() and 0xFF) == ctxId }
            } ?: return false
            owner.runOnUiThread {
                owner.stackedWebViews.firstOrNull { (it.ctxId.toInt() and 0xFF) == ctxId }
                    ?.let { owner.bringStackedProjectToFront(it) }
                try {
                    val am = owner.getSystemService(ActivityManager::class.java)
                    val task = am.appTasks.firstOrNull { it.taskInfo?.taskId == owner.taskId }
                    if (task != null) task.moveToFront()
                    else am.moveTaskToFront(owner.taskId, 0)
                } catch (_: Exception) { }
            }
            return true
        }

        init {
            try {
                System.loadLibrary("core")
            } catch (_: Exception) { }
            System.loadLibrary("fullstacked-android")
        }
    }

    val stackedWebViews = CopyOnWriteArrayList<FullStackedWebView>()

    // the window follows the front page's background (syncPageBackground)
    private val pageBackgroundHandler = Handler(Looper.getMainLooper())
    private var pageBackgroundSync: Runnable? = null

    lateinit var root: String
        private set

    fun getRootPath(): String = root

    private external fun addCallback(id: Int)
    private external fun removeCallback(id: Int)

    private val callbackId = (0..9999).random()

    fun onStreamData(ctx: Int, id: Int, size: Int) {
        val targetWebView = stackedWebViews.firstOrNull { (it.ctxId.toInt() and 0xFF) == ctx } ?: return
        val buffer = Core.getCorePayload(ctx, 2, id, size)
        targetWebView.bridge.onStreamData(id, buffer)
    }

    private fun setDirectories() {
        // Context initialization is now managed per Instance via start / startWithCtx
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        activeActivities.add(this)

        root = this.filesDir.absolutePath + "/projects"

        val mainBuildDir = getMainLocation()

        try {
            this.addCallback(callbackId)
        } catch (e: Exception) {
            e.printStackTrace()
        }

        this.setDirectories()

        val providedCtxId = if (intent.hasExtra(EXTRA_CTX_ID)) {
            val id = intent.getIntExtra(EXTRA_CTX_ID, -1)
            if (id >= 0) id else null
        } else {
            val data: Uri? = intent?.data
            if (data != null && data.toString().isNotEmpty()) {
                val urlStr = data.toString()
                if (urlStr.startsWith("fullstacked-ctx://") || urlStr.startsWith("fullstacked-ctx:")) {
                    val path = urlStr.removePrefix("fullstacked-ctx://").removePrefix("fullstacked-ctx:")
                    val candidate = path.substringBefore('?').substringBefore('#').trimStart('/')
                    candidate.toIntOrNull()
                } else {
                    null
                }
            } else {
                null
            }
        }

        // Recents restored the task of a project started from its pin, after
        // the app stopped: its context is gone, the pin's link runs it again
        val pinKey = intent.getStringExtra(EXTRA_PIN)
        if (providedCtxId != null && pinKey != null && Core.check(providedCtxId) == 0) {
            Pins.read(this, pinKey)?.let { pin ->
                startActivity(
                    Intent(Intent.ACTION_VIEW, pin.link.toUri())
                        .setClass(this, DeepLinkActivity::class.java)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                )
            }
            finishAndRemoveTask()
            return
        }

        this.fileChooserResultLauncher = this.createFileChooserResultLauncher()
        this.webPermissions = WebPermissions(this)

        if (providedCtxId != null && providedCtxId >= 0) {
            // Bind to provided ctxId (multi-window intent response)
            val webView = FullStackedWebView(this, ctxId = providedCtxId.toByte())
            this.stackedWebViews.add(webView)
            // started from a pin: its own card in Recents, the pin's name and icon
            Pins.read(this, intent.getStringExtra(EXTRA_PIN))?.let {
                setTaskDescription(Pins.taskDescription(it))
            }
        } else {
            // the app icon's shortcuts follow the pins (added or removed
            // while the app was closed, from the shell or the cloud client)
            Thread { Pins.updateDynamicShortcuts(applicationContext) }.start()
            // Create default app context using out directory from mainBuildDir
            val defaultCtxId = Core.startMain(root, mainBuildDir, null)
            val webView = FullStackedWebView(this, ctxId = defaultCtxId.toByte())
            this.stackedWebViews.add(webView)
        }

        AuthManager.registerActivity(this)

        this.updateActiveContentView()
        this.handleIntent(intent)

        this.onBackPressedDispatcher.addCallback {
            // back leaves a fullscreen element first, as in a browser
            if (fullscreenView != null) {
                fullscreenCallback?.onCustomViewHidden()
                hideFullscreenView()
                return@addCallback
            }
            stackedWebViews.lastOrNull()?.webView?.evaluateJavascript("globalThis.back?.()", null)
        }.isEnabled = true
    }

    // A page's fullscreen element (a <video>'s fullscreen button,
    // requestFullscreen()), from WebView's onShowCustomView: over the whole
    // window, system bars hidden (a swipe shows them for a moment)
    private var fullscreenView: View? = null
    private var fullscreenCallback: WebChromeClient.CustomViewCallback? = null

    fun showFullscreenView(view: View, callback: WebChromeClient.CustomViewCallback) {
        if (fullscreenView != null) {
            callback.onCustomViewHidden()
            return
        }
        fullscreenView = view
        fullscreenCallback = callback
        view.setBackgroundColor(Color.BLACK)
        (window.decorView as ViewGroup).addView(
            view,
            FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
        )
        WindowInsetsControllerCompat(window, window.decorView).apply {
            systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            hide(WindowInsetsCompat.Type.systemBars())
        }
    }

    fun hideFullscreenView() {
        val view = fullscreenView ?: return
        fullscreenView = null
        fullscreenCallback = null
        (window.decorView as ViewGroup).removeView(view)
        WindowInsetsControllerCompat(window, window.decorView).show(WindowInsetsCompat.Type.systemBars())
    }

    private val mainHandler = Handler(Looper.getMainLooper())
    private var pendingCancelRunnable: Runnable? = null

    override fun onResume() {
        super.onResume()
        pendingCancelRunnable?.let { mainHandler.removeCallbacks(it) }
        val r = Runnable {
            AuthManager.cancelAuthSessionIfPending(this)
        }
        pendingCancelRunnable = r
        mainHandler.postDelayed(r, 600)
    }

    // A sign-in opened within the delay above covers the activity: it is not the one to cancel
    override fun onPause() {
        super.onPause()
        pendingCancelRunnable?.let { mainHandler.removeCallbacks(it) }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        pendingCancelRunnable?.let { mainHandler.removeCallbacks(it) }
        setIntent(intent)
        handleIntent(intent)
    }

    private fun handleIntent(intent: Intent?) {
        // Launched or resumed by a deeplink (DeepLinkActivity forwards fullstacked:// links).
        // Removed once triggered so recreating the activity does not trigger it again.
        intent?.getStringExtra(EXTRA_DEEPLINK)?.let { url ->
            intent.removeExtra(EXTRA_DEEPLINK)
            if (!Core.routeLink(url)) openMainContext(url)
        }

        val data: Uri = intent?.data ?: return
        if (AuthManager.isAuthRedirect(data)) {
            AuthManager.handleAuthRedirect(data)
            return
        }

        val urlStr = data.toString()
        if (!urlStr.startsWith("fullstacked-ctx://") && !urlStr.startsWith("fullstacked-ctx:")) return

        val pathWithoutScheme = urlStr.removePrefix("fullstacked-ctx://").removePrefix("fullstacked-ctx:")
        val candidate = pathWithoutScheme.substringBefore('?').substringBefore('#').trimStart('/')
        val ctxId = candidate.toIntOrNull() ?: if (intent.hasExtra(EXTRA_CTX_ID)) intent.getIntExtra(EXTRA_CTX_ID, -1) else null
        if (ctxId != null && ctxId >= 0) {
            val exists = stackedWebViews.any { (it.ctxId.toInt() and 0xFF) == ctxId }
            if (!exists) {
                val webView = FullStackedWebView(this, ctxId = ctxId.toByte())
                addStackedProject(webView)
            }
        }
    }

    private var lastOpenUrlTime: Long = 0L
    private var lastOpenUrl: String? = null
    private var lastAuthOpenTime: Long = 0L

    fun openAuthSession(originatingWebView: FullStackedWebView, uri: Uri) {
        val now = System.currentTimeMillis()
        if (now - lastAuthOpenTime < 1000L) {
            return
        }
        lastAuthOpenTime = now

        AuthManager.registerAuthSession(this, originatingWebView)

        var builder = uri.buildUpon()
        if (uri.getQueryParameter("auth") == null) {
            builder = builder.appendQueryParameter("auth", "1")
        }
        if (uri.getQueryParameter("native") == null) {
            builder = builder.appendQueryParameter("native", "1")
        }
        // answer on fullstacked-auth://, fullstacked:// carries deeplinks (DeepLinkActivity)
        if (uri.getQueryParameter("callback_scheme") == null) {
            builder = builder.appendQueryParameter("callback_scheme", "fullstacked-auth")
        }
        val authUri = builder.build()

        val customTabsIntent = CustomTabsIntent.Builder()
            .setShowTitle(true)
            .build()

        try {
            customTabsIntent.launchUrl(this, authUri)
        } catch (_: Exception) {
            val intent = Intent(Intent.ACTION_VIEW, authUri)
            startActivity(intent)
        }
    }

    fun openUrl(originatingWebView: FullStackedWebView? = null, url: String) {
        runOnUiThread {
            val now = System.currentTimeMillis()
            if (url == lastOpenUrl && now - lastOpenUrlTime < 1000L) {
                return@runOnUiThread
            }
            lastOpenUrl = url
            lastOpenUrlTime = now

            val uri = url.toUri()
            val scheme = uri.scheme?.lowercase()
            if (scheme == "fullstacked-ctx") {
                val pathWithoutScheme = url.removePrefix("fullstacked-ctx://").removePrefix("fullstacked-ctx:")
                val candidate = pathWithoutScheme.substringBefore('?').substringBefore('#').trimStart('/')
                val targetCtx = candidate.toIntOrNull()
                if (targetCtx != null && targetCtx >= 0) {
                    openContextWindow(targetCtx)
                    return@runOnUiThread
                }
            }

            val isAuthRequest = uri.isHierarchical && uri.getQueryParameter("auth") != null
            val targetWebView = originatingWebView ?: stackedWebViews.lastOrNull()

            if (isAuthRequest && targetWebView != null) {
                openAuthSession(targetWebView, uri)
            } else {
                val intent = Intent(Intent.ACTION_VIEW, uri)
                startActivity(intent)
            }
        }
    }

    override fun onDestroy() {
        super.onDestroy()
        pageBackgroundSync?.let { pageBackgroundHandler.removeCallbacks(it) }
        activeActivities.remove(this)
        AuthManager.unregisterActivity(this)
        try {
            removeCallback(callbackId)
        } catch (e: Exception) {
            e.printStackTrace()
        }

        this.removeAllStackedProjects()
    }

    fun getMainLocation(): String {
        val outDir = File(this.filesDir, "out")
        if (!outDir.exists()) {
            outDir.mkdirs()
        }

        val currentVersion = try {
            val pInfo = packageManager.getPackageInfo(packageName, 0)
            val vName = pInfo.versionName ?: "1.0.0"
            val vCode = pInfo.longVersionCode
            "$vName-$vCode"
        } catch (_: Exception) {
            "1.0.0-1"
        }

        val prefs = getSharedPreferences("app_version_prefs", MODE_PRIVATE)
        val stashedVersion = prefs.getString("last_decompressed_version", null)

        val buildFile = File(outDir, "build.txt")
        val buildFileContent = if (buildFile.exists()) buildFile.readText().trim() else null

        val isDebug = (applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE) != 0
        val needsDecompression = isDebug ||
                stashedVersion != currentVersion ||
                buildFileContent != currentVersion

        if (needsDecompression) {
            val zipData = try {
                resources.openRawResource(R.raw.out).use { it.readBytes() }
            } catch (_: Exception) {
                null
            }

            if (zipData != null) {
                val unzipped = try {
                    val zis = ZipInputStream(ByteArrayInputStream(zipData))
                    var entry = zis.nextEntry
                    while (entry != null) {
                        val file = File(outDir, entry.name)
                        if (entry.isDirectory) {
                            file.mkdirs()
                        } else {
                            file.parentFile?.mkdirs()
                            file.outputStream().use { zis.copyTo(it) }
                        }
                        zis.closeEntry()
                        entry = zis.nextEntry
                    }
                    zis.close()
                    true
                } catch (e: Exception) {
                    e.printStackTrace()
                    false
                }

                if (unzipped) {
                    prefs.edit { putString("last_decompressed_version", currentVersion) }
                    try {
                        buildFile.writeText(currentVersion)
                    } catch (_: Exception) { }
                }
            }
        }

        return outDir.absolutePath
    }

    // The page's background: its html's, else its body's (Windows reads it the
    // same way for its title bar), null when it has none
    private fun readPageBackground(webView: FullStackedWebView, done: (Int?) -> Unit) {
        webView.webView.evaluateJavascript(PAGE_BACKGROUND_SCRIPT) { result ->
            val match = Regex("""rgba?\((\d+),\s*(\d+),\s*(\d+)""").find(result ?: "")
            done(match?.destructured?.let { (r, g, b) -> Color.rgb(r.toInt(), g.toInt(), b.toInt()) })
        }
    }

    // The window in the front page's background, as on iOS: the status and
    // navigation bars, the space behind them and the stacked top bar, with the
    // close button and the bars' icons readable on it (the same contrast rule
    // as iOS). The system's background until the page has painted its first
    // frame; then read at once, and again as the page changes it.
    private fun syncPageBackground(webView: FullStackedWebView, behind: List<View>, topBar: FrameLayout?) {
        pageBackgroundSync?.let { pageBackgroundHandler.removeCallbacks(it) }
        val insetsController = WindowInsetsControllerCompat(window, window.decorView)
        val closeButton = topBar?.getChildAt(0) as? TextView
        var applied: Int? = null
        val apply = { color: Int ->
            if (color != applied) {
                applied = color
                behind.forEach { it.setBackgroundColor(color) }
                topBar?.setBackgroundColor(color)
                // where the app is not drawn behind the bars (before Android 15)
                @Suppress("DEPRECATION")
                window.statusBarColor = color
                @Suppress("DEPRECATION")
                window.navigationBarColor = color
                val light = (Color.red(color) * 299 + Color.green(color) * 587 + Color.blue(color) * 114) / 1000 >= 180
                closeButton?.setTextColor(if (light) Color.BLACK else Color.WHITE)
                insetsController.isAppearanceLightStatusBars = light
                insetsController.isAppearanceLightNavigationBars = light
            }
        }
        apply(getColor(R.color.system_background))
        val sync = object : Runnable {
            // reads soon after a first paint or a load (the page's script
            // sets its colours then), every second otherwise
            var quickReads = 0
            override fun run() {
                pageBackgroundHandler.removeCallbacks(this)
                if (webView.painted) {
                    readPageBackground(webView) { color ->
                        if (pageBackgroundSync !== this) return@readPageBackground
                        apply(color ?: getColor(R.color.system_background))
                    }
                }
                val delay = if (quickReads > 0) { quickReads--; 150L } else 1000L
                pageBackgroundHandler.postDelayed(this, delay)
            }
        }
        webView.onPainted = {
            if (pageBackgroundSync === sync) {
                sync.quickReads = 10
                sync.run()
            }
        }
        pageBackgroundSync = sync
        sync.run()
    }

    fun updateActiveContentView() {
        val currentWebView = stackedWebViews.lastOrNull()
        if (currentWebView == null) {
            finishAndRemoveTask()
            return
        }

        val rootLayout = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            // behind the page until it paints: the system's background
            setBackgroundColor(getColor(R.color.system_background))
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT
            )
        }

        var topBar: FrameLayout? = null
        if (stackedWebViews.size > 1) {
            val density = resources.displayMetrics.density

            topBar = FrameLayout(this).apply {
                setBackgroundColor(getColor(R.color.system_background))
                layoutParams = LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT
                )
            }

            val closeButton = TextView(this).apply {
                text = "✕"
                textSize = 16f
                setTextColor(Color.WHITE)
                gravity = Gravity.CENTER
                val padH = (12 * density).toInt()
                val padV = (4 * density).toInt()
                setPadding(padH, padV, padH, padV)
                setOnClickListener {
                    removeStackedProject(currentWebView)
                }
            }

            val btnParams = FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT,
                FrameLayout.LayoutParams.WRAP_CONTENT
            ).apply {
                gravity = Gravity.END or Gravity.CENTER_VERTICAL
            }

            topBar.addView(closeButton, btnParams)
            rootLayout.addView(topBar)
        }

        // Every page stays in the window, the front one over the others:
        // Android freezes a page out of it after a minute, its timers and its
        // streams with it. Between them, the front page's background.
        val pages = FrameLayout(this)
        val backdrop = View(this)
        for (stacked in stackedWebViews) {
            val page = stacked.webView
            val isFront = stacked === currentWebView
            (page.parent as? ViewGroup)?.removeView(page)
            // the front one only gets the keyboard, and is read aloud
            page.isFocusable = isFront
            page.isFocusableInTouchMode = isFront
            page.importantForAccessibility =
                if (isFront) View.IMPORTANT_FOR_ACCESSIBILITY_AUTO
                else View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS
            if (isFront) pages.addView(backdrop)
            pages.addView(page)
        }
        syncPageBackground(currentWebView, listOf(rootLayout, backdrop), topBar)

        val pagesParams = LinearLayout.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            0,
            1.0f
        )
        rootLayout.addView(pages, pagesParams)

        ViewCompat.setOnApplyWindowInsetsListener(rootLayout) { _, insets ->
            val systemBars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            val density = resources.displayMetrics.density
            if (topBar != null) {
                topBar.setPadding(
                    systemBars.left + (4 * density).toInt(),
                    systemBars.top + (2 * density).toInt(),
                    systemBars.right + (4 * density).toInt(),
                    (2 * density).toInt()
                )
                rootLayout.setPadding(0, 0, 0, systemBars.bottom)
            } else {
                rootLayout.setPadding(
                    systemBars.left,
                    systemBars.top,
                    systemBars.right,
                    systemBars.bottom
                )
            }
            insets
        }

        setContentView(rootLayout)
    }

    // A window for context targetCtxId: its own task on desktops (DeX,
    // ChromeOS), stacked over the page in this one on phones and tablets. A
    // project started from its pin (pinKey) always gets its own task, with
    // the pin's name and icon in Recents.
    fun openContextWindow(targetCtxId: Int, pinKey: String? = null) {
        runOnUiThread {
            val pin = Pins.read(this, pinKey)
            val multiWindow = useMultiWindow()
            if (multiWindow || pin != null) {
                val intent = Intent(this, MainActivity::class.java).apply {
                    action = Intent.ACTION_VIEW
                    data = "fullstacked-ctx://$targetCtxId".toUri()
                    putExtra(EXTRA_CTX_ID, targetCtxId)
                    pin?.let { putExtra(EXTRA_PIN, it.key) }
                    addFlags(Intent.FLAG_ACTIVITY_NEW_DOCUMENT)
                    addFlags(Intent.FLAG_ACTIVITY_MULTIPLE_TASK)
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    if (multiWindow) addFlags(Intent.FLAG_ACTIVITY_LAUNCH_ADJACENT)
                }


                val currentDisplayId = if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
                    this.display?.displayId ?: android.view.Display.DEFAULT_DISPLAY
                } else {
                    @Suppress("DEPRECATION")
                    windowManager.defaultDisplay.displayId
                }
                val options =  android.app.ActivityOptions.makeBasic().apply {
                    launchDisplayId = currentDisplayId
                }.toBundle()

                launching[targetCtxId] = SystemClock.uptimeMillis()
                startActivity(intent, options)
            } else {
                val stacked = FullStackedWebView(this, ctxId = targetCtxId.toByte())
                addStackedProject(stacked)
            }
        }
    }

    // The window on top of this activity got the focus: links claimed alike
    // go to the window focused last
    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) stackedWebViews.lastOrNull()?.let { Core.focused(it.ctxId.toInt() and 0xFF) }
    }

    // An open link no running context took (a pin opened): a main context
    // of its own, as at launch (the shell, or the project of
    // initialDirectory), in a window of its own, gets it
    fun openMainContext(url: String) {
        val ctx = Core.startMain(root, getMainLocation(), null)
        openContextWindow(ctx)
        Core.deepLink(ctx, url)
    }

    fun addStackedProject(stackedWebView: FullStackedWebView) {
        this.stackedWebViews.add(stackedWebView)
        this.updateActiveContentView()
    }

    fun bringStackedProjectToFront(target: FullStackedWebView) {
        runOnUiThread {
            if (stackedWebViews.contains(target)) {
                if (stackedWebViews.lastOrNull() != target) {
                    stackedWebViews.remove(target)
                    stackedWebViews.add(target)
                    updateActiveContentView()
                }
            }
        }
    }

    fun removeStackedProject(target: FullStackedWebView? = null) {
        val viewToRemove = target ?: this.stackedWebViews.lastOrNull()
        if (viewToRemove != null) {
            this.stackedWebViews.remove(viewToRemove)
            viewToRemove.destroyView()
        }

        this.updateActiveContentView()
    }

    fun removeAllStackedProjects() {
        for (stacked in this.stackedWebViews) {
            stacked.destroyView()
        }
        this.stackedWebViews.clear()
    }

    fun safe() {
        runOnUiThread {
            this.removeAllStackedProjects()

            for (activity in activeActivities) {
                if (activity != this && !activity.isFinishing) {
                    activity.finishAndRemoveTask()
                }
            }

            val safeCtxId = Core.startMain(root, getMainLocation(), null, safe = true)
            val webView = FullStackedWebView(this, ctxId = safeCtxId.toByte(), isSafe = true)
            this.addStackedProject(webView)
        }
    }

    private var isTracking3Fingers = false
    private val safeTouchHandler = Handler(Looper.getMainLooper())
    private val initialTouchX = FloatArray(3)
    private val initialTouchY = FloatArray(3)
    private val initialPointerIds = IntArray(3)
    private val safeTouchRunnable = Runnable {
        isTracking3Fingers = false
        safe()
    }

    private fun cancel3FingerTracking() {
        if (isTracking3Fingers) {
            isTracking3Fingers = false
            safeTouchHandler.removeCallbacks(safeTouchRunnable)
        }
    }

    override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
        when (ev.actionMasked) {
            MotionEvent.ACTION_POINTER_DOWN -> {
                if (ev.pointerCount == 3 && !isTracking3Fingers) {
                    isTracking3Fingers = true
                    for (i in 0 until 3) {
                        initialPointerIds[i] = ev.getPointerId(i)
                        initialTouchX[i] = ev.getX(i)
                        initialTouchY[i] = ev.getY(i)
                    }
                    safeTouchHandler.postDelayed(safeTouchRunnable, 1500)
                } else if (ev.pointerCount > 3) {
                    cancel3FingerTracking()
                }
            }
            MotionEvent.ACTION_MOVE -> {
                if (isTracking3Fingers) {
                    if (ev.pointerCount != 3) {
                        cancel3FingerTracking()
                    } else {
                        val slop = 100f
                        for (i in 0 until 3) {
                            val id = ev.getPointerId(i)
                            var matched = false
                            for (j in 0 until 3) {
                                if (initialPointerIds[j] == id) {
                                    val dx = abs(ev.getX(i) - initialTouchX[j])
                                    val dy = abs(ev.getY(i) - initialTouchY[j])
                                    if (dx > slop || dy > slop) {
                                        cancel3FingerTracking()
                                        break
                                    }
                                    matched = true
                                    break
                                }
                            }
                            if (!matched || !isTracking3Fingers) {
                                cancel3FingerTracking()
                                break
                            }
                        }
                    }
                } else if (ev.pointerCount == 3) {
                    isTracking3Fingers = true
                    for (i in 0 until 3) {
                        initialPointerIds[i] = ev.getPointerId(i)
                        initialTouchX[i] = ev.getX(i)
                        initialTouchY[i] = ev.getY(i)
                    }
                    safeTouchHandler.postDelayed(safeTouchRunnable, 1500)
                }
            }
            MotionEvent.ACTION_POINTER_UP,
            MotionEvent.ACTION_UP,
            MotionEvent.ACTION_CANCEL -> {
                cancel3FingerTracking()
            }
        }
        return super.dispatchTouchEvent(ev)
    }

    @SuppressLint("RestrictedApi")
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (event.action == KeyEvent.ACTION_DOWN) {
            val isT = event.keyCode == KeyEvent.KEYCODE_T
            val isShift = event.isShiftPressed
            val isCmdOrCtrl = event.isCtrlPressed || event.isMetaPressed
            if (isT && isShift && isCmdOrCtrl) {
                safe()
                return true
            }
        }
        return super.dispatchKeyEvent(event)
    }

    lateinit var webPermissions: WebPermissions
    lateinit var fileChooserResultLauncher: ActivityResultLauncher<Intent>
    var fileChooserValueCallback: ValueCallback<Array<Uri>>? = null
    private fun createFileChooserResultLauncher(): ActivityResultLauncher<Intent> {
        return this.registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
            if (it.resultCode == RESULT_OK) {
                fileChooserValueCallback?.onReceiveValue(arrayOf(Uri.parse(it?.data?.dataString)))
            } else {
                fileChooserValueCallback?.onReceiveValue(null)
            }
        }
    }

    fun useMultiWindow(): Boolean {
        return isChromebook() || isSamsungDexActive()
    }

    private fun isChromebook(): Boolean {
        if (this.packageManager.hasSystemFeature("org.chromium.arc") ||
            this.packageManager.hasSystemFeature("org.chromium.arc.device_management") ||
            this.packageManager.hasSystemFeature("org.chromium.arc.intent_helper")
        ) {
            return true
        }
        val brand = android.os.Build.BRAND ?: ""
        val manufacturer = android.os.Build.MANUFACTURER ?: ""
        val device = android.os.Build.DEVICE ?: ""
        return device.contains("cheets", ignoreCase = true) ||
                brand.equals("chromium", ignoreCase = true) ||
                manufacturer.equals("Chromium", ignoreCase = true) ||
                (brand.equals("google", ignoreCase = true) && device.contains("chrome", ignoreCase = true))
    }

    private fun isSamsungDexActive(): Boolean {
        val config = this.resources.configuration

        // 1. Desk UI Mode on Configuration or UiModeManager (Samsung DeX sets UI_MODE_TYPE_DESK)
        if ((config.uiMode and Configuration.UI_MODE_TYPE_MASK) == Configuration.UI_MODE_TYPE_DESK) {
            return true
        }
        val uim = this.getSystemService(UI_MODE_SERVICE) as? UiModeManager
        if (uim?.currentModeType == Configuration.UI_MODE_TYPE_DESK) {
            return true
        }

        // 2. Samsung DeX Mode check via semDesktopModeEnabled (1 = standalone, 2 = dual/external)
        try {
            val configClass: Class<*> = config.javaClass
            val field = configClass.getDeclaredField("semDesktopModeEnabled")
            field.isAccessible = true
            val value = field.getInt(config)
            if (value == 1 || value == 2) {
                return true
            }
        } catch (_: Exception) { }

        // 3. Samsung DeX via semIsDesktopMode() method
        try {
            val method = config.javaClass.getDeclaredMethod("semIsDesktopMode")
            method.isAccessible = true
            val result = method.invoke(config) as? Boolean
            if (result == true) {
                return true
            }
        } catch (_: Exception) { }

        // 4. Samsung DesktopModeManager service state
        try {
            val desktopModeManager = getSystemService("desktopmode")
            if (desktopModeManager != null) {
                val method = desktopModeManager.javaClass.getMethod("getDesktopModeState")
                val state = method.invoke(desktopModeManager)
                if (state != null) {
                    val stateStr = state.toString().uppercase()
                    val getEnabledMethod = state.javaClass.getMethod("getEnabled")
                    val enabled = getEnabledMethod.invoke(state) as? Int
                    val isEnabledVal = enabled != null && enabled != 0 && enabled != -1
                    if (isEnabledVal && (stateStr.contains("ENABLE") || stateStr.contains("DUAL") || stateStr.contains("STANDALONE") || stateStr.contains("DEX"))) {
                        return true
                    }
                }
            }
        } catch (_: Exception) { }

        // 5. Configuration string containing active desktop flags
        try {
            val configLower = config.toString().lowercase()
            if (configLower.contains("desktop/e") ||
                configLower.contains("semdesktopmodeenabled=1") ||
                configLower.contains("semdesktopmodeenabled=2") ||
                configLower.contains("dexmode=1") ||
                configLower.contains("dexmode=2") ||
                configLower.contains("dexmode=3")
            ) {
                return true
            }
        } catch (_: Exception) { }

        // 6. Active Samsung DeX System / Global / Secure settings
        try {
            if (android.provider.Settings.System.getInt(contentResolver, "sem_desktop_mode_enabled", 0) in 1..2) return true
            if (android.provider.Settings.Global.getInt(contentResolver, "sem_desktop_mode_enabled", 0) in 1..2) return true
            if (android.provider.Settings.Secure.getInt(contentResolver, "sem_desktop_mode_enabled", 0) in 1..2) return true
            if (android.provider.Settings.System.getInt(contentResolver, "desktop_mode", 0) in 1..2) return true
            if (android.provider.Settings.Global.getInt(contentResolver, "desktop_mode", 0) in 1..2) return true
            if (android.provider.Settings.Secure.getInt(contentResolver, "desktop_mode", 0) in 1..2) return true
        } catch (_: Exception) { }

        // 7. Samsung System Properties via reflection
        try {
            val systemProperties = Class.forName("android.os.SystemProperties")
            val getProp = systemProperties.getMethod("get", String::class.java)
            val dexProp = (getProp.invoke(null, "sys.desktop.mode") as? String)?.lowercase()
            if (dexProp == "1" || dexProp == "true" || dexProp == "dual" || dexProp == "standalone" || dexProp == "dex") {
                return true
            }
        } catch (_: Exception) { }

        // 8. Secondary display check on Samsung devices (external monitor / wireless DeX)
        try {
            val isSamsung = android.os.Build.MANUFACTURER?.contains("samsung", ignoreCase = true) == true ||
                android.os.Build.BRAND?.contains("samsung", ignoreCase = true) == true
            if (isSamsung) {
                val display = if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
                    this.display
                } else {
                    @Suppress("DEPRECATION")
                    windowManager.defaultDisplay
                }
                if (display != null && display.displayId != android.view.Display.DEFAULT_DISPLAY) {
                    return true
                }
            }
        } catch (_: Exception) { }

        return false
    }
}