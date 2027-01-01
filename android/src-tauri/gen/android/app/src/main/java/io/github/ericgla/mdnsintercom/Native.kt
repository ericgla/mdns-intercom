package io.github.ericgla.mdnsintercom

/** The Go program in libintercom.so. Only the service's process loads it. */
object Native {
  init {
    System.loadLibrary("intercom")
  }

  /** Starts once per process and returns the address and access code for the page, as JSON. */
  external fun start(dir: String): String

  /** Moves to another network. An empty address takes the phone off the network. */
  external fun network(ip: String, name: String, index: Int)

  /** Waits for an event and returns it as JSON. */
  external fun nextEvent(): ByteArray?

  external fun decline()
}
