package io.github.ericgla.mdnsintercom

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.media.AudioAttributes
import android.media.RingtoneManager
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.wifi.WifiManager
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.Person
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import org.json.JSONObject
import java.io.File
import java.net.Inet4Address
import java.net.NetworkInterface
import kotlin.concurrent.thread

/**
 * Keeps the phone on the network as an intercom device while the app is closed. It runs in its
 * own process, so closing the app's page cannot stop it.
 */
class IntercomService : Service() {
  companion object {
    const val DECLINE = "decline"
    const val CLEAR = "clear"
    const val TALKING = "talking"

    private const val ONLINE = 1
    private const val CALL = 2
    private const val MISSED = 3
    private const val BROADCAST = "broadcast"

    private var current: IntercomService? = null
    private var reading = false

    /** Exists while the user wants to be online, also after the phone restarts. */
    fun wanted(context: Context) = File(context.filesDir, "online")

    /** Tells the page where to connect. */
    fun address(context: Context) = File(context.filesDir, "page.json")

    fun start(context: Context, action: String? = null, fill: Intent.() -> Unit = {}) {
      val intent = Intent(context, IntercomService::class.java).setAction(action).apply(fill)
      ContextCompat.startForegroundService(context, intent)
    }
  }

  private lateinit var notifications: NotificationManager
  private lateinit var worker: Handler
  private lateinit var multicast: WifiManager.MulticastLock
  private lateinit var awake: PowerManager.WakeLock
  private val networks = LinkedHashMap<Network, LinkProperties>()
  private var joined = ""
  private var ringing = false
  private var talking = false

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onCreate() {
    super.onCreate()
    current = this
    notifications = getSystemService(NotificationManager::class.java)
    createChannels()
    show()

    // Without this, Android drops the packets that devices use to find each other.
    multicast = applicationContext.getSystemService(WifiManager::class.java).createMulticastLock("intercom:discovery")
    multicast.setReferenceCounted(false)
    multicast.acquire()
    awake = getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "intercom:call")
    awake.setReferenceCounted(false)

    val page = Native.start(filesDir.path)
    if (JSONObject(page).has("error")) Log.e("Intercom", page)
    val file = File(filesDir, "page.json.new")
    file.writeText(page)
    file.renameTo(address(this))
    if (!reading) {
      reading = true
      thread(name = "events") { while (true) Native.nextEvent()?.let { body -> current?.let { it.worker.post { it.handle(JSONObject(String(body))) } } } }
    }

    worker = Handler(HandlerThread("intercom").apply { start() }.looper)
    val request = NetworkRequest.Builder()
      .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
      .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET)
      .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) // a home network can be without
      .build()
    getSystemService(ConnectivityManager::class.java).registerNetworkCallback(request, network, worker)
  }

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    when (intent?.action) {
      DECLINE -> worker.post { Native.decline() }
      CLEAR -> clear(intent.getStringExtra("kind"))
      TALKING -> talking = intent.getBooleanExtra("on", false)
    }
    show() // required after each start
    return START_STICKY
  }

  override fun onDestroy() {
    getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(network)
    worker.post {
      Native.network("", "", 0)
      worker.looper.quitSafely()
    }
    current = null
    notifications.cancel(CALL)
    multicast.release()
    awake.release()
    super.onDestroy()
  }

  private val network = object : ConnectivityManager.NetworkCallback() {
    override fun onLinkPropertiesChanged(network: Network, properties: LinkProperties) {
      networks[network] = properties
      join()
    }

    override fun onLost(network: Network) {
      networks.remove(network)
      join()
    }
  }

  private fun join() {
    val found = networks.values.firstNotNullOfOrNull { properties ->
      val ip = properties.linkAddresses.firstOrNull { it.address is Inet4Address }?.address?.hostAddress
      val name = properties.interfaceName
      if (ip != null && name != null) ip to name else null
    }
    val next = found?.let { it.first + " " + it.second } ?: ""
    if (next == joined) return
    joined = next
    val index = found?.let { NetworkInterface.getByName(it.second)?.index } ?: 0
    Native.network(found?.first ?: "", found?.second ?: "", index)
    show()
  }

  private fun handle(event: JSONObject) {
    val from = event.optString("from")
    when (event.optString("type")) {
      "call" -> if (!ringing) { // repeated while it rings
        ringing = true
        awake.acquire(65_000)
        notifications.notify(CALL, callNotification(from))
      }
      "call_active", "call_end" -> {
        ringing = false
        notifications.cancel(CALL)
      }
      "missed" -> {
        val count = event.optInt("missed", 1)
        notifications.notify(MISSED, builder("missed").setContentTitle(if (count > 1) "$count missed calls" else "Missed call")
          .setContentText(if (count > 1) "Latest from $from" else from).setContentIntent(open()).setAutoCancel(true).build())
      }
      "broadcast" -> {
        val text = event.optString("text").ifEmpty { "Voice message. Tap to play it." }
        notifications.notify(BROADCAST, event.optLong("id").toInt(), builder("broadcasts").setContentTitle("Broadcast from $from")
          .setContentText(text).setStyle(NotificationCompat.BigTextStyle().bigText(text))
          .setContentIntent(open()).setAutoCancel(true).build())
      }
    }
  }

  /** The page shows these itself once it is open. */
  private fun clear(kind: String?) {
    if (kind == "call") {
      notifications.cancel(CALL)
      notifications.cancel(MISSED)
    } else if (kind == BROADCAST) {
      notifications.activeNotifications.filter { it.tag == BROADCAST }.forEach { notifications.cancel(it.tag, it.id) }
    }
  }

  private fun builder(channel: String) = NotificationCompat.Builder(this, channel).setSmallIcon(R.drawable.ic_intercom)

  private fun open(extra: String? = null): PendingIntent {
    val intent = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    if (extra != null) intent.putExtra(extra, true)
    return PendingIntent.getActivity(this, extra.hashCode(), intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
  }

  private fun callNotification(from: String): Notification {
    val decline = PendingIntent.getForegroundService(this, 0, Intent(this, IntercomService::class.java).setAction(DECLINE), PendingIntent.FLAG_IMMUTABLE)
    val caller = Person.Builder().setName(from).setImportant(true).build()
    return builder("calls").setContentTitle(from).setContentText("Incoming call")
      .setStyle(NotificationCompat.CallStyle.forIncomingCall(caller, decline, open(MainActivity.ANSWER)))
      .setContentIntent(open(MainActivity.CALL)).setFullScreenIntent(open(MainActivity.CALL), true)
      .setCategory(NotificationCompat.CATEGORY_CALL).setPriority(NotificationCompat.PRIORITY_MAX)
      .setOngoing(true).setTimeoutAfter(60_000).build()
      .apply { this.flags = this.flags or Notification.FLAG_INSISTENT } // keeps ringing
  }

  /** The permanent notification that Android requires. During a call it also keeps the microphone on. */
  private fun show() {
    val notification = builder("online")
      .setContentTitle(if (joined.isEmpty()) "Waiting for Wi-Fi" else "Ready for calls and broadcasts")
      .setContentIntent(open()).setOngoing(true).setSilent(true).build()
    var type = ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE
    if (talking && checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
      type = type or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
    }
    try {
      ServiceCompat.startForeground(this, ONLINE, notification, type)
    } catch (error: SecurityException) { // the microphone needs the app to be in view
      ServiceCompat.startForeground(this, ONLINE, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE)
    }
  }

  private fun createChannels() {
    fun channel(id: String, name: String, importance: Int, change: NotificationChannel.() -> Unit = {}) =
      notifications.createNotificationChannel(NotificationChannel(id, name, importance).apply(change))
    channel("online", "Online", NotificationManager.IMPORTANCE_LOW) { setShowBadge(false) }
    channel("calls", "Incoming calls", NotificationManager.IMPORTANCE_HIGH) {
      setSound(RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE),
        AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE).build())
      enableVibration(true)
      vibrationPattern = longArrayOf(0, 800, 600)
      lockscreenVisibility = Notification.VISIBILITY_PUBLIC
    }
    channel("broadcasts", "Broadcasts", NotificationManager.IMPORTANCE_HIGH)
    channel("missed", "Missed calls", NotificationManager.IMPORTANCE_DEFAULT)
  }
}
