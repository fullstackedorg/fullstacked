package org.fullstacked

import android.net.Uri
import android.os.Handler
import android.os.Looper
import org.json.JSONObject
import java.util.concurrent.CopyOnWriteArrayList

object AuthManager {
    private val activeActivities = CopyOnWriteArrayList<MainActivity>()
    private var activeMainActivity: MainActivity? = null
    private var activeWebView: FullStackedWebView? = null

    fun registerActivity(activity: MainActivity) {
        if (!activeActivities.contains(activity)) {
            activeActivities.add(activity)
        }
    }

    fun unregisterActivity(activity: MainActivity) {
        activeActivities.remove(activity)
        clearAuthSession(activity = activity)
    }

    @Synchronized
    fun getActiveMainActivity(): MainActivity? = activeMainActivity

    @Synchronized
    fun getActiveWebView(): FullStackedWebView? = activeWebView

    @Synchronized
    fun registerAuthSession(activity: MainActivity, webView: FullStackedWebView) {
        activeMainActivity = activity
        activeWebView = webView
    }

    @Synchronized
    fun clearAuthSession(activity: MainActivity? = null, webView: FullStackedWebView? = null) {
        if (activity == null && webView == null) {
            activeMainActivity = null
            activeWebView = null
            return
        }
        if (activity != null && activeMainActivity == activity) {
            activeMainActivity = null
            activeWebView = null
        }
        if (webView != null && activeWebView == webView) {
            activeMainActivity = null
            activeWebView = null
        }
    }

    // Auth results come on fullstacked-auth:// (fullstacked:// carries deeplinks)
    fun isAuthRedirect(uri: Uri): Boolean = uri.scheme == "fullstacked-auth"

    // The answer of the sign-in page, for the page that opened it. Any app or web page can open
    // this link: without a sign-in waiting it is dropped, and its text only reaches the page as
    // a JSON string, never as code.
    @Synchronized
    fun handleAuthRedirect(uri: Uri): Boolean {
        val targetWebView: FullStackedWebView = activeWebView ?: return false
        val targetActivity: MainActivity? = activeMainActivity ?: targetWebView.ctx

        activeMainActivity = null
        activeWebView = null

        // still encoded: the page's URLSearchParams decodes it
        val query: String = (if (!uri.encodedQuery.isNullOrEmpty()) {
            uri.encodedQuery
        } else if (!uri.encodedFragment.isNullOrEmpty()) {
            uri.encodedFragment
        } else {
            val raw = uri.toString()
            if (raw.contains("?")) raw.substringAfter("?")
            else if (raw.contains("#")) raw.substringAfter("#")
            else ""
        }) ?: ""

        val error = uri.getQueryParameter("error")
            ?: if (uri.fragment?.contains("error=") == true) {
                Uri.parse("fullstacked-auth://temp?" + uri.fragment).getQueryParameter("error")
            } else null

        val mainLooper = Looper.getMainLooper()
        val handler = Handler(mainLooper)
        handler.post {
            val hostActivity = targetActivity ?: targetWebView.ctx
            if (!hostActivity.isFinishing && !hostActivity.isDestroyed) {
                hostActivity.bringStackedProjectToFront(targetWebView)
            }

            if (error != null) {
                targetWebView.webView.evaluateJavascript(
                    "window.postMessage(new Error(${JSONObject.quote(error)}), \"*\")",
                    null
                )
            } else {
                targetWebView.webView.evaluateJavascript(
                    "window.postMessage(Object.fromEntries(new URLSearchParams(${JSONObject.quote(query)})), \"*\")",
                    null
                )
            }
        }

        return true
    }

    @Synchronized
    fun cancelAuthSessionIfPending(activity: MainActivity): Boolean {
        if (activeMainActivity == activity && activeWebView != null) {
            val targetWebView = activeWebView
            activeMainActivity = null
            activeWebView = null

            val mainLooper = Looper.getMainLooper()
            val handler = Handler(mainLooper)
            handler.post {
                targetWebView?.webView?.evaluateJavascript(
                    "window.postMessage(new Error(`Authentication Canceled`), \"*\")",
                    null
                )
            }
            return true
        }
        return false
    }
}
