package org.fullstacked

import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.os.Bundle

// Receives fullstacked:// deeplinks: the core routes each to one main context
// (Core.routeLink), or the app's main window starts with the link
// (MainActivity routes it once started): when nothing runs, or no main
// context may take it. The main window is the shell, or the project of
// initialDirectory, as at launch.
class DeepLinkActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        handleIntent(intent)
        finish()
    }

    override fun onNewIntent(intent: Intent?) {
        super.onNewIntent(intent)
        handleIntent(intent)
        finish()
    }

    private fun handleIntent(intent: Intent?) {
        val data: Uri = intent?.data ?: return

        val url = data.toString()
        val running = MainActivity.activeActivities.filter { !it.isFinishing && !it.isDestroyed }
        if (running.isEmpty()) {
            startActivity(Intent(this, MainActivity::class.java).apply {
                putExtra(EXTRA_DEEPLINK, url)
                flags = Intent.FLAG_ACTIVITY_NEW_TASK
            })
            return
        }
        if (!Core.routeLink(url)) {
            // the app's own activity (not a project's) gets the main context
            val main = running.firstOrNull { !it.intent.hasExtra(EXTRA_CTX_ID) } ?: running.first()
            main.openMainContext(url)
            AuthCallbackActivity.bringToFront(this, main)
            return
        }
        AuthCallbackActivity.bringToFront(this, running.last())
    }
}
