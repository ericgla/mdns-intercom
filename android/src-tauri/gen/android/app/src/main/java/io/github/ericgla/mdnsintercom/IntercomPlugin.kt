package io.github.ericgla.mdnsintercom

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.app.NotificationManager
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import android.view.WindowManager
import androidx.core.view.WindowCompat
import app.tauri.annotation.Command
import app.tauri.annotation.InvokeArg
import app.tauri.annotation.Permission
import app.tauri.annotation.PermissionCallback
import app.tauri.annotation.TauriPlugin
import app.tauri.plugin.Invoke
import app.tauri.plugin.JSObject
import app.tauri.plugin.Plugin
import org.json.JSONObject

@InvokeArg
class Kind {
  var kind: String = ""
}

@InvokeArg
class Theme {
  var dark: Boolean = false
}

@InvokeArg
class Talking {
  var on: Boolean = false
}

/** What the page can ask of the phone. See ui/src/lib/native.ts. */
@TauriPlugin(permissions = [
  Permission(strings = [Manifest.permission.POST_NOTIFICATIONS], alias = "notifications"),
  Permission(strings = [Manifest.permission.RECORD_AUDIO], alias = "microphone"),
])
class IntercomPlugin(private val activity: Activity) : Plugin(activity) {
  private val notifications = activity.getSystemService(NotificationManager::class.java)

  @Command
  fun status(invoke: Invoke) {
    val page = IntercomService.address(activity).let { if (it.exists()) JSONObject(it.readText()) else JSONObject() }
    invoke.resolve(JSObject().apply {
      put("online", IntercomService.wanted(activity).exists())
      put("url", page.optString("url"))
      put("code", page.optString("code"))
      put("device", Settings.Global.getString(activity.contentResolver, Settings.Global.DEVICE_NAME) ?: Build.MODEL)
      put("notifications", notifications.areNotificationsEnabled())
      put("battery", activity.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(activity.packageName))
      put("fullScreen", Build.VERSION.SDK_INT < 34 || notifications.canUseFullScreenIntent())
    })
  }

  /**
   * Goes online, and stays online until stop. It asks for the microphone now, because Android
   * cannot ask while a call rings on a locked phone.
   */
  @Command
  fun setup(invoke: Invoke) {
    IntercomService.wanted(activity).createNewFile()
    IntercomService.start(activity)
    val missing = mutableListOf<String>()
    if (Build.VERSION.SDK_INT >= 33 && !notifications.areNotificationsEnabled()) missing += "notifications"
    if (activity.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) missing += "microphone"
    if (missing.isEmpty()) invoke.resolve()
    else requestPermissionForAliases(missing.toTypedArray(), invoke, "asked")
  }

  @Command
  fun stop(invoke: Invoke) {
    IntercomService.wanted(activity).delete()
    activity.stopService(Intent(activity, IntercomService::class.java))
    invoke.resolve()
  }

  @SuppressLint("BatteryLife") // a device that is asleep misses calls
  @Command
  fun allow(invoke: Invoke) {
    val app = Uri.parse("package:" + activity.packageName)
    when (invoke.parseArgs(Kind::class.java).kind) {
      "notifications" -> activity.startActivity(
        Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, activity.packageName))
      "battery" -> activity.startActivity(Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, app))
      "fullScreen" -> if (Build.VERSION.SDK_INT >= 34) {
        activity.startActivity(Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, app))
      }
    }
    invoke.resolve()
  }

  @PermissionCallback
  fun asked(invoke: Invoke) {
    invoke.resolve()
  }

  @Command
  fun clear(invoke: Invoke) {
    val kind = invoke.parseArgs(Kind::class.java).kind
    if (IntercomService.wanted(activity).exists()) {
      IntercomService.start(activity, IntercomService.CLEAR) { putExtra("kind", kind) }
    }
    invoke.resolve()
  }

  /** Gives the system bars the page's colors. */
  @Command
  fun theme(invoke: Invoke) {
    val dark = invoke.parseArgs(Theme::class.java).dark
    activity.runOnUiThread {
      activity.window.decorView.setBackgroundColor(if (dark) 0xFF131416.toInt() else 0xFFF2F2F2.toInt())
      WindowCompat.getInsetsController(activity.window, activity.window.decorView).apply {
        isAppearanceLightStatusBars = !dark
        isAppearanceLightNavigationBars = !dark
      }
    }
    invoke.resolve()
  }

  /** Reports once whether the user tapped Answer in the notification. */
  @Command
  fun takeAnswer(invoke: Invoke) {
    invoke.resolve(JSObject().apply { put("answer", MainActivity.answer) })
    MainActivity.answer = false
  }

  /** During a call the screen stays on and the microphone keeps working behind other apps. */
  @Command
  fun talking(invoke: Invoke) {
    val on = invoke.parseArgs(Talking::class.java).on
    activity.runOnUiThread {
      if (on) activity.window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
      else {
        activity.window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        (activity as? MainActivity)?.overLockScreen(false)
      }
    }
    if (IntercomService.wanted(activity).exists()) {
      IntercomService.start(activity, IntercomService.TALKING) { putExtra("on", on) }
    }
    invoke.resolve()
  }
}
