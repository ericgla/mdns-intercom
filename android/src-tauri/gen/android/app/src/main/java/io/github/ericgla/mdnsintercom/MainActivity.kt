package io.github.ericgla.mdnsintercom

import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.view.View
import android.view.WindowManager
import androidx.activity.enableEdgeToEdge
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat

class MainActivity : TauriActivity() {
  companion object {
    const val CALL = "call"
    const val ANSWER = "answer"

    /** The user tapped Answer, and the page has not picked it up yet. */
    @Volatile var answer = false
  }

  override fun onCreate(savedInstanceState: Bundle?) {
    enableEdgeToEdge()
    super.onCreate(savedInstanceState)
    ViewCompat.setOnApplyWindowInsetsListener(findViewById<View>(android.R.id.content)) { view, insets ->
      val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.ime())
      view.setPadding(bars.left, bars.top, bars.right, bars.bottom)
      WindowInsetsCompat.CONSUMED
    }
    if (savedInstanceState == null) opened(intent)
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    opened(intent)
  }

  private fun opened(intent: Intent) {
    val answering = intent.getBooleanExtra(ANSWER, false)
    if (answering) answer = true
    if (answering || intent.getBooleanExtra(CALL, false)) overLockScreen(true)
  }

  /** Shows a call without unlocking the phone. The rest of the time, the app stays behind the lock. */
  fun overLockScreen(on: Boolean) {
    if (Build.VERSION.SDK_INT >= 27) {
      setShowWhenLocked(on)
      setTurnScreenOn(on)
    } else {
      @Suppress("DEPRECATION")
      val flags = WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON
      if (on) window.addFlags(flags) else window.clearFlags(flags)
    }
  }
}
