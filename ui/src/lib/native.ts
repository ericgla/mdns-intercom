// The Android app shows this same page. There, a background service on the phone takes the
// server's place, and IntercomPlugin.kt answers these requests.
export type NativeStatus = {
  online: boolean // the user wants to be reachable
  url: string
  code: string
  device: string
  notifications: boolean
  battery: boolean
  fullScreen: boolean
}

type Internals = {invoke(command: string, args?: object): Promise<unknown>}
const internals = (window as {__TAURI_INTERNALS__?: Internals}).__TAURI_INTERNALS__

export const native = Boolean(internals)

function ask<T = void>(command: string, args?: object) {
  return internals!.invoke('plugin:intercom|' + command, args) as Promise<T>
}

export const nativeStatus = () => ask<NativeStatus>('status')
export const goOnline = () => ask('setup')
export const goOffline = () => ask('stop')
export const allow = (kind: 'notifications' | 'battery' | 'fullScreen') => ask('allow', {kind})
export const clearNative = (kind: 'call' | 'broadcast') => ask('clear', {kind})
export const talking = (on: boolean) => ask('talking', {on})
export const takeAnswer = async () => (await ask<{answer: boolean}>('take_answer')).answer

if (native) {
  const report = () => void ask('theme', {dark: document.documentElement.classList.contains('dark')})
  new MutationObserver(report).observe(document.documentElement, {attributeFilter: ['class']})
  report()
}

// The same kind of word as the server makes, without characters that look alike.
export function newChannel() {
  const alphabet = 'abcdefghjkmnpqrstuvwxyz123456789'
  const letters = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => alphabet[byte % 32])
  return [0, 4, 8, 12].map(i => letters.slice(i, i + 4).join('')).join('-')
}
