package org.fullstacked

import android.app.ActivityManager
import android.content.Context
import android.content.Intent
import android.content.pm.ShortcutInfo
import android.content.pm.ShortcutManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.drawable.Icon
import androidx.core.net.toUri
import org.json.JSONObject
import java.io.File

// A pinned project, as the core wrote it in
// <projects>/.git/fullstacked/pins/<key>/ (core/internal/pins)
data class PinData(
    val key: String,
    val project: String,
    val link: String,
    val name: String,
    val updated: Long,
    val dir: File
) {
    val adaptiveIcon: File get() = File(dir, "adaptive.png")
    val shortcutId: String get() = "pin-$key"

    fun icon(size: Int): Bitmap? = BitmapFactory.decodeFile(File(dir, "icon-$size.png").path)
}

// The pins' launchers on Android: a home screen shortcut per pin (the
// system's own "Add to Home screen" dialog), the four latest pins as dynamic
// shortcuts on the app's icon, and the window of a project started from its
// pin as its own task in Recents, with the pin's name and icon.
object Pins {
    private val keyPattern = Regex("^[a-z0-9-]+$")
    private const val DYNAMIC_SHORTCUTS = 4

    private fun pinsDir(context: Context) =
        File(context.filesDir, "projects/.git/fullstacked/pins")

    // the pin of key, read from the pins folder: a page names a pin, never
    // hands its link or icons to the host
    fun read(context: Context, key: String?): PinData? {
        if (key == null || !keyPattern.matches(key)) return null
        val dir = File(pinsDir(context), key)
        return try {
            val json = JSONObject(File(dir, "pin.json").readText())
            PinData(
                key = json.getString("key"),
                project = json.getString("project"),
                link = json.getString("link"),
                name = json.getString("name"),
                updated = json.optLong("updated"),
                dir = dir
            ).takeIf { it.key == key }
        } catch (_: Exception) {
            null
        }
    }

    fun all(context: Context): List<PinData> =
        pinsDir(context).listFiles()
            ?.filter { it.isDirectory && !it.name.startsWith(".") }
            ?.mapNotNull { read(context, it.name) }
            ?: emptyList()

    // the key of the pin in a /pin or /unpin request's data (the Pin JSON)
    fun keyOf(data: String?): String? = try {
        data?.let { JSONObject(it).getString("key") }
    } catch (_: Exception) {
        null
    }

    private fun shortcut(context: Context, pin: PinData): ShortcutInfo {
        val intent = Intent(Intent.ACTION_VIEW, pin.link.toUri())
            .setClass(context, DeepLinkActivity::class.java)
        val bitmap = BitmapFactory.decodeFile(pin.adaptiveIcon.path)
        return ShortcutInfo.Builder(context, pin.shortcutId)
            .setShortLabel(pin.name)
            .setLongLabel(pin.name)
            .setIntent(intent)
            .apply { if (bitmap != null) setIcon(Icon.createWithAdaptiveBitmap(bitmap)) }
            .build()
    }

    class Result(val status: Int, val message: String)

    // GET /pin: asks the launcher to add the pin's shortcut, or updates it
    // (name, icon, link) when it is on the home screen already
    fun pin(context: Context, key: String?): Result {
        val pin = read(context, key) ?: return Result(400, "no pin $key")
        val manager = context.getSystemService(ShortcutManager::class.java)
            ?: return Result(501, "this device has no launcher shortcuts")
        val info = shortcut(context, pin)

        val pinned = manager.pinnedShortcuts.any { it.id == pin.shortcutId }
        if (pinned) {
            // a pin unpinned earlier left a disabled icon: it works again
            manager.enableShortcuts(listOf(pin.shortcutId))
            manager.updateShortcuts(listOf(info))
            updateDynamicShortcuts(context)
            return Result(200, "${pin.name} is on the home screen, updated")
        }
        if (!manager.isRequestPinShortcutSupported) {
            updateDynamicShortcuts(context)
            return Result(501, "this launcher can't add shortcuts to the home screen")
        }
        manager.requestPinShortcut(info, null)
        updateDynamicShortcuts(context)
        return Result(200, "confirm to add ${pin.name} to the home screen")
    }

    // GET /unpin: Android can't take a shortcut off the home screen, it
    // disables it (greyed out, with this message when tapped)
    fun unpin(context: Context, key: String?): Result {
        if (key == null || !keyPattern.matches(key)) return Result(400, "no pin $key")
        val manager = context.getSystemService(ShortcutManager::class.java)
            ?: return Result(200, "")
        val id = "pin-$key"
        manager.removeDynamicShortcuts(listOf(id))
        if (manager.pinnedShortcuts.any { it.id == id }) {
            manager.disableShortcuts(listOf(id), "Unpinned in FullStacked")
        }
        updateDynamicShortcuts(context)
        return Result(200, "")
    }

    // the latest pins on a long press of the app's icon; also kept in step
    // when the app starts (pins added or removed while it was closed)
    fun updateDynamicShortcuts(context: Context) {
        try {
            val manager = context.getSystemService(ShortcutManager::class.java) ?: return
            val count = minOf(DYNAMIC_SHORTCUTS, manager.maxShortcutCountPerActivity)
            val latest = all(context).sortedByDescending { it.updated }.take(count)
            manager.dynamicShortcuts = latest.mapIndexed { i, pin ->
                ShortcutInfo.Builder(context, pin.shortcutId)
                    .setShortLabel(pin.name)
                    .setLongLabel(pin.name)
                    .setIntent(shortcut(context, pin).intent!!)
                    .setRank(i)
                    .apply {
                        BitmapFactory.decodeFile(pin.adaptiveIcon.path)?.let {
                            setIcon(Icon.createWithAdaptiveBitmap(it))
                        }
                    }
                    .build()
            }
        } catch (_: Exception) { }
    }

    // the Recents card of a project started from its pin
    @Suppress("DEPRECATION")
    fun taskDescription(pin: PinData): ActivityManager.TaskDescription =
        ActivityManager.TaskDescription(pin.name, pin.icon(192))
}
