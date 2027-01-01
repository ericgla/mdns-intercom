package io.github.ericgla.mdnsintercom

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Goes back online after the phone restarts or the app is updated. */
class BootReceiver : BroadcastReceiver() {
  override fun onReceive(context: Context, intent: Intent) {
    val expected = intent.action == Intent.ACTION_BOOT_COMPLETED || intent.action == Intent.ACTION_MY_PACKAGE_REPLACED
    if (expected && IntercomService.wanted(context).exists()) IntercomService.start(context)
  }
}
