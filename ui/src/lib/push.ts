// Notifications through the browser's push service.
import {clearNative, native} from '@/lib/native'

export type PushSupport = 'yes' | 'install' | 'no'

export function pushSupport(): PushSupport {
  if ('serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window) return 'yes'
  // iPhones and iPads offer notifications only to pages on the Home Screen.
  const apple = /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1)
  return apple && !(navigator as {standalone?: boolean}).standalone ? 'install' : 'no'
}

function keyBytes(key: string) {
  const text = atob(key.replaceAll('-', '+').replaceAll('_', '/'))
  return Uint8Array.from(text, char => char.charCodeAt(0))
}

async function subscribe(registration: ServiceWorkerRegistration, key: string) {
  const wanted = keyBytes(key)
  const existing = await registration.pushManager.getSubscription()
  if (existing) {
    const current = new Uint8Array(existing.options.applicationServerKey ?? new ArrayBuffer(0))
    if (current.length === wanted.length && current.every((byte, i) => byte === wanted[i])) return existing
    await existing.unsubscribe() // made for a server with other keys
  }
  // Some browsers never answer when their notification service is unavailable.
  return Promise.race([
    registration.pushManager.subscribe({userVisibleOnly: true, applicationServerKey: wanted}),
    new Promise<never>((_, reject) => setTimeout(() => reject(new Error('The notification service did not respond. Try again.')), 20000)),
  ])
}

// Call this from a click, because browsers ignore permission requests at other times.
export async function turnOnPush(key: string) {
  if (await Notification.requestPermission() !== 'granted') {
    throw new Error('Notifications are blocked. Allow them for this site in your browser or phone settings.')
  }
  await navigator.serviceWorker.register('/sw.js')
  return (await subscribe(await navigator.serviceWorker.ready, key)).toJSON()
}

// Browsers can replace a subscription at any time, so it is checked at each connection.
export async function currentPush(key: string) {
  if (pushSupport() !== 'yes' || Notification.permission !== 'granted') return undefined
  await navigator.serviceWorker.register('/sw.js')
  return (await subscribe(await navigator.serviceWorker.ready, key)).toJSON()
}

export async function turnOffPush() {
  const registration = await navigator.serviceWorker?.getRegistration()
  await (await registration?.pushManager?.getSubscription())?.unsubscribe()
}

export async function clearNotifications(kind: 'call' | 'broadcast') {
  if (native) return clearNative(kind)
  try {
    const registration = await navigator.serviceWorker?.getRegistration()
    for (const shown of await registration?.getNotifications() ?? []) if (shown.tag.startsWith(kind)) shown.close()
  } catch { /* nothing to clear */ }
}

export function showBadge(count: number) {
  document.title = (count ? '(' + count + ') ' : '') + 'mDNS Intercom'
  void navigator.setAppBadge?.(count).catch(() => {})
}
