// Connection, call and broadcast state. The UI subscribes with useIntercom().
import {useSyncExternalStore} from 'react'

import {
  capture, clearCallAudio, enableAudio, onAudioState, playAnnouncement, playCall, ring, stopAnnouncement, stopRing, type Mic,
} from '@/lib/audio'
import {goOffline, goOnline, native, nativeStatus, takeAnswer, talking, type NativeStatus} from '@/lib/native'
import {clearNotifications, currentPush, showBadge, turnOffPush, turnOnPush} from '@/lib/push'

export type Peer = {name: string; ip: string; port: number; announce_only?: boolean; browser?: boolean; away?: boolean; other_channel?: boolean}
export type Phase = 'idle' | 'incoming' | 'dialing' | 'ringing' | 'active'
export type MissedCall = {id: number; from: string; time: string}
export type Announcement = {id: number; from: string; text: string; received: Date; audio?: ArrayBuffer}

const savedCode = 'intercom-access-code'
const savedName = 'intercom-device-name'
const savedChannel = 'intercom-channel'
const savedBrowser = 'intercom-browser-id'
const pushWanted = 'intercom-notifications' // set while the user wants them
const nameOffered = 'intercom-name-offered'
const audioPrompt = 'Click anywhere to turn on sound for calls and broadcasts.'

const offline = {
  connected: false,
  connecting: false,
  reconnecting: false, // lost the connection and trying again by itself
  deviceName: '',
  savingName: false,
  nameError: '',
  nameStatus: '',
  channel: '',
  savingChannel: false,
  channelError: '',
  channelStatus: '',
  phase: 'idle' as Phase,
  callPeer: '',
  muted: false,
  startingMic: false,
  micOn: false,
  peers: [] as Peer[],
  scanning: false,
  recording: false,
  clipFrames: 0,
  saving: false,
  broadcastStatus: '',
  sendTo: '', // empty for all devices
  announcements: [] as Announcement[],
  missed: [] as MissedCall[],
  pushOn: false,
  pushLost: false, // turned off by something other than the user
  savingPush: false,
  pushError: '',
}
let state = {...offline, phone: undefined as NativeStatus | undefined, updateReady: false, newest: 0, notice: '', code: load(savedCode), message: '', audioBlocked: false, menuOpen: false}
export type State = typeof state

const listeners = new Set<() => void>()
function set(patch: Partial<State>) {
  state = {...state, ...patch}
  for (const listener of listeners) listener()
}
export function useIntercom() {
  return useSyncExternalStore(
    listener => {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    () => state,
  )
}

let socket: WebSocket | undefined
let denied = false
let callID = 0
let newVersion = '' // set when the server has a newer page
let pushKey = ''
let stayConnected = false // reconnect after losing the connection
let retryTimer: ReturnType<typeof setTimeout> | undefined
let retries = 0
let connectTimer: ReturnType<typeof setTimeout> | undefined
let lastHeard = 0
const pageID = crypto.randomUUID?.() ?? '' // missing on insecure pages, which cannot connect
let ringTimer: ReturnType<typeof setInterval> | undefined
let mic: Mic | undefined
let micVersion = 0
let recorded: ArrayBuffer[] = []
let audioReady = false
let announcementID = 0
let lastPlayed: ArrayBuffer | undefined
let unheard: ArrayBuffer | undefined // arrived while sound was off

// Storage throws when the browser blocks site data; login still works without it.
function load(key: string) {
  try { return localStorage.getItem(key) ?? '' } catch { return '' }
}
function save(key: string, value: string) {
  try {
    if (value) localStorage.setItem(key, value)
    else localStorage.removeItem(key)
  } catch { /* not remembered */ }
}

// Tells the server that a new connection is this browser again, and not another device.
let newBrowserID = ''
function browserID() {
  const saved = load(savedBrowser)
  if (saved) return saved
  newBrowserID ||= crypto.randomUUID()
  save(savedBrowser, newBrowserID)
  return newBrowserID
}

// Browsers do not reveal the device's own name, so the default is its type.
async function deviceType() {
  if (native) return (await nativeStatus()).device
  const agent = navigator.userAgent
  if (/iPhone|iPod/.test(agent)) return 'iPhone'
  // iPads ask for desktop sites by default and then claim to be Macs, but Macs have no touch screen.
  if (/iPad/.test(agent) || (/Macintosh/.test(agent) && navigator.maxTouchPoints > 1)) return 'iPad'
  if (/Android/.test(agent)) {
    type Hints = {getHighEntropyValues?(hints: string[]): Promise<{model?: string}>}
    try {
      const hints = await (navigator as {userAgentData?: Hints}).userAgentData?.getHighEntropyValues?.(['model'])
      if (hints?.model) return hints.model
    } catch { /* the browser declined */ }
    return /Mobile/.test(agent) ? 'Android phone' : 'Android tablet'
  }
  if (/Macintosh/.test(agent)) return 'Mac'
  if (/Windows/.test(agent)) return 'Windows PC'
  if (/CrOS/.test(agent)) return 'Chromebook'
  if (/Linux/.test(agent)) return 'Linux PC'
  return ''
}
const device = deviceType()

function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

export async function unlockAudio() {
  try {
    await enableAudio()
    audioChanged(true)
  } catch {
    audioChanged(false)
  }
}

function audioChanged(running: boolean) {
  audioReady = running
  if (!running) {
    set({audioBlocked: state.connected})
    return
  }
  set({audioBlocked: false, notice: state.notice === audioPrompt ? '' : state.notice})
  if (state.phase === 'incoming' && !state.startingMic && !mic) startRinging()
  if (unheard && canPlay()) play(unheard)
}

function canPlay() {
  return state.phase === 'idle' && !state.recording && !state.startingMic
}

function send(payload: object) {
  if (state.connected && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(payload))
}

function releaseMic() {
  micVersion++
  mic?.stop()
  mic = undefined
  set({startingMic: false, micOn: false})
}

async function startMic(onFrame: (frame: ArrayBuffer) => void) {
  const version = ++micVersion
  set({startingMic: true})
  try {
    const stream = await capture(onFrame)
    if (version !== micVersion || !state.connected) {
      stream.stop()
      return false
    }
    mic = stream
    set({micOn: true})
    return true
  } catch (error) {
    if (version === micVersion) set({notice: errorText(error)})
    return false
  } finally {
    if (version === micVersion) set({startingMic: false})
  }
}

function relay(frame: ArrayBuffer) {
  if (state.phase !== 'active' || socket?.readyState !== WebSocket.OPEN || socket.bufferedAmount > 6400) return
  const packet = new Uint8Array(frame.byteLength + 4)
  new DataView(packet.buffer).setUint32(0, callID)
  if (!state.muted) packet.set(new Uint8Array(frame), 4)
  socket.send(packet)
}

export async function startCall(name: string) {
  if (state.phase !== 'idle' || state.startingMic || state.recording || mic) return
  set({notice: ''})
  stopAnnouncement()
  if (await startMic(relay)) send({action: 'dial', peer: name})
}

export async function answer() {
  if (state.startingMic || state.phase !== 'incoming') return
  clearInterval(ringTimer)
  stopRing()
  const incomingID = callID
  set({notice: ''})
  stopAnnouncement()
  if (await startMic(relay)) {
    // The call may have ended while the browser asked for the microphone.
    if ((state.phase as Phase) === 'incoming' && incomingID === callID) send({action: 'answer', id: incomingID})
    else releaseMic()
  }
}

export function hangup() {
  releaseMic()
  send({action: 'hangup', id: callID})
}

export function toggleMute() {
  set({muted: !state.muted})
}

function startRinging() {
  clearInterval(ringTimer)
  if (native && document.hidden) return // the notification rings
  ring()
  ringTimer = setInterval(ring, 2300)
}

function callChanged(message: {phase: Phase; id: number; peer: string; detail?: string}) {
  if (message.phase === 'active' || (message.phase === 'idle' && state.phase === 'incoming')) void clearNotifications('call')
  callID = message.id
  set({phase: message.phase, callPeer: message.peer})
  clearInterval(ringTimer)
  stopRing()
  if (message.phase === 'incoming') {
    set({menuOpen: false}) // it would cover the Answer button
    if (state.recording) stopRecording()
    else releaseMic()
    startRinging()
    if (native) void answerFromNotification()
    if (!audioReady) {
      set({audioBlocked: true})
      void unlockAudio() // rings if the browser allows it, otherwise at the next tap
    }
  }
  if (native && (message.phase === 'active' || message.phase === 'idle')) void talking(message.phase === 'active')
  if (message.phase === 'idle') {
    releaseMic()
    clearCallAudio()
    set({muted: false})
  }
  if (message.detail) set({notice: message.detail})
}

// Answer in the phone's notification opens the app, which needs the microphone before it can answer.
async function answerFromNotification() {
  if (document.hidden) return
  void clearNotifications('call')
  if (await takeAnswer() && state.phase === 'incoming') void answer()
}

function play(audio: ArrayBuffer) {
  if (!playAnnouncement(audio)) return false
  lastPlayed = audio
  unheard = undefined
  return true
}

export function removeAnnouncement(id: number) {
  const removed = state.announcements.find(entry => entry.id === id)
  if (removed?.audio && removed.audio === lastPlayed) stopAnnouncement()
  if (removed?.audio === unheard) unheard = undefined
  set({announcements: state.announcements.filter(entry => entry.id !== id)})
}

// Hides the newest broadcast from the top of the page. It stays in the list.
export function dismissNewest() {
  set({newest: 0})
}

let shownAt = 0 // when the page last came into view
const receivedIDs = new Set<number>()
function addAnnouncement(message: {id: number; from?: string; text?: string; voice?: string; time: string}) {
  send({action: 'received', id: message.id})
  if (receivedIDs.has(message.id)) return // sent again after a lost connection
  receivedIDs.add(message.id)
  const audio = message.voice ? Uint8Array.from(atob(message.voice), char => char.charCodeAt(0)).buffer : undefined
  const entry = {id: ++announcementID, from: message.from || 'Another device', text: message.text ?? '', received: new Date(message.time), audio}
  // iPhones may show the page without saying that a notification was tapped.
  if (document.hidden || Date.now() - shownAt < 5000) set({menuOpen: false})
  set({newest: entry.id, announcements: [entry, ...state.announcements].slice(0, 8)})
  if (audio && canPlay() && !play(audio)) {
    // Turn sound back on if the browser allows it. Otherwise this plays at the next click.
    unheard = audio
    set({audioBlocked: true})
    void unlockAudio()
  }
}

export async function replay(audio: ArrayBuffer) {
  if (state.phase !== 'idle' || state.recording) {
    set({notice: 'Finish the call or recording before playing the broadcast.'})
    return
  }
  try {
    await enableAudio()
    play(audio)
    set({audioBlocked: false})
  } catch (error) {
    set({notice: errorText(error)})
  }
}

// Links carry the code in the fragment, which browsers never send to a server.
export function linkFor(code: string) {
  return location.origin + '/#' + new URLSearchParams({code})
}
// The access code in such a link, or nothing if it is another kind of text.
export function linkCode(link: string) {
  return URL.canParse(link) ? new URLSearchParams(new URL(link).hash.slice(1)).get('code') ?? '' : ''
}
function takeLinkCode() {
  const code = linkCode(location.href)
  if (code) history.replaceState(null, '', location.pathname + location.search)
  return code
}

export function connect(code: string) {
  if (socket) return
  clearTimeout(retryTimer)
  if (!window.isSecureContext) {
    set({notice: 'Open the intercom over HTTPS to enable the microphone.'})
    return
  }
  void unlockAudio()
  denied = false
  // A code that worked before is worth retrying until it is refused.
  stayConnected ||= code === load(savedCode)
  set({notice: state.reconnecting ? state.notice : '', code, connecting: true})
  const url = new URL(state.phone?.url || '/socket', location.href)
  if (!native) url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
  const current = new WebSocket(url)
  socket = current
  current.binaryType = 'arraybuffer'
  connectTimer = setTimeout(dropConnection, 10000) // without the VPN or home network, attempts can hang for minutes
  current.onopen = async () => {
    current.send(JSON.stringify({action: 'hello', code, name: load(savedName), channel: load(savedChannel), device: await device, browser: browserID(), hidden: document.hidden, page: pageID}))
  }
  current.onmessage = ({data}) => {
    if (current !== socket) return
    lastHeard = Date.now()
    if (data instanceof ArrayBuffer) {
      if (state.phase === 'active') playCall(data)
      return
    }
    const message = JSON.parse(data)
    switch (message.type) {
      case 'ready':
        if (!native) save(savedCode, code)
        stayConnected = true
        retries = 0
        clearTimeout(connectTimer)
        pushKey = message.push_key ?? ''
        newVersion = (message.files ?? []).some((file: string) => !document.querySelector(`[src="${file}"], [href="${file}"]`))
          ? message.files.join() : ''
        if (!newVersion) set({updateReady: false})
        set({connected: true, connecting: false, reconnecting: false, notice: '', scanning: true, deviceName: message.name, channel: load(savedChannel), pushOn: Boolean(message.push)})
        if (message.push && !native) save(pushWanted, 'yes')
        if (load(pushWanted)) void renewPush()
        if (!document.hidden) void clearNotifications('broadcast')
        void navigator.serviceWorker?.ready.then(worker => worker.active?.postMessage('save'))
        if (!audioReady) set({audioBlocked: true, notice: audioPrompt})
        // Offer the default name for editing once per browser.
        if (!native && !load(savedName) && !load(nameOffered)) {
          save(nameOffered, 'yes')
          set({menuOpen: true})
        }
        break
      case 'denied':
        clearTimeout(connectTimer)
        denied = true
        if (!message.retry) stayConnected = false
        set({notice: message.text})
        if (message.text === 'Access code did not match.') {
          if (code === load(savedCode)) save(savedCode, '')
          set({code: ''})
        }
        break
      case 'name':
        if (message.error) {
          set({nameError: message.error, savingName: false})
          break
        }
        save(savedName, message.saved)
        set({deviceName: message.name, savingName: false, nameError: '', nameStatus: message.text || 'Saved.'})
        break
      case 'channel':
        if (message.error) {
          set({channelError: message.error, savingChannel: false})
          break
        }
        save(savedChannel, message.saved)
        set({
          channel: message.saved, savingChannel: false, channelError: '', scanning: true,
          channelStatus: message.saved ? 'Switched channel.' : 'Using the default channel.',
        })
        break
      case 'renamed':
        set({deviceName: message.name, notice: message.text})
        break
      case 'call':
        callChanged(message)
        break
      case 'missed':
        set({missed: message.calls})
        showBadge(message.calls.length)
        break
      case 'push':
        if (message.on) save(pushWanted, 'yes')
        set({pushOn: message.on, pushLost: !message.on && Boolean(load(pushWanted)), savingPush: false, pushError: message.error ?? ''})
        break
      case 'peers':
        set({scanning: false, peers: message.peers})
        break
      case 'notice':
        if (state.phase === 'idle' && !state.recording && !state.startingMic) releaseMic()
        set({notice: message.text})
        break
      case 'announcement':
        addAnnouncement(message)
        break
      case 'broadcast':
        set({saving: false, broadcastStatus: message.text})
        if (message.delivered) {
          recorded = []
          set({clipFrames: 0, message: '', sendTo: ''})
        }
        break
    }
  }
  current.onclose = () => {
    if (current === socket) connectionLost()
  }
}

function connectionLost() {
  const {connected: wasConnected, pushOn, announcements, missed} = state
  socket = undefined
  recorded = []
  unheard = undefined
  clearTimeout(connectTimer)
  clearInterval(ringTimer)
  stopRing()
  releaseMic()
  clearCallAudio()
  stopAnnouncement()
  set({...offline, ...(stayConnected && {reconnecting: true, announcements, missed})})
  if (stayConnected) {
    clearTimeout(retryTimer)
    retryTimer = setTimeout(reconnect, Math.min(15000, 1000 * 2 ** retries++))
  } else if (!denied) {
    set({notice: !wasConnected ? 'Could not connect to the bridge.'
      : pushOn ? 'Disconnected. Calls and broadcasts to this device still arrive as notifications.'
      : 'Disconnected. Connect again to receive calls.'})
  }
}

// Closing a dead connection can take minutes, so this does not wait for it.
function dropConnection() {
  const old = socket
  if (!old) return
  connectionLost()
  old.close()
}

function reconnect() {
  if (native) {
    void connectPhone()
    return
  }
  if (!socket && stayConnected && load(savedCode)) connect(load(savedCode))
}

export function retryNow() {
  retries = 0
  if (!state.connected) dropConnection()
  clearTimeout(retryTimer)
  reconnect()
}

// A phone may not notice that its connection died while the page was asleep or changed networks.
function checkConnection() {
  if (!stayConnected) return
  if (!state.connected) {
    retryNow()
    return
  }
  const asked = Date.now()
  const checked = socket
  send({action: 'alive'})
  setTimeout(() => {
    if (checked === socket && lastHeard < asked) {
      dropConnection()
      retryNow()
    }
  }, 5000) // a VPN can need a moment to wake up
}

// The service can move to another port when Android restarts it, so this asks each time.
async function connectPhone() {
  const phone = await nativeStatus()
  set({phone})
  if (socket || !phone.online) return
  stayConnected = true
  if (phone.url) connect(phone.code)
  else {
    set({reconnecting: true})
    clearTimeout(retryTimer)
    retryTimer = setTimeout(reconnect, 500) // still starting
  }
}

// Puts the phone on the network with a channel, until disconnect is called.
export async function startPhone(channel: string) {
  save(savedChannel, channel.trim())
  set({notice: '', reconnecting: true})
  try {
    await goOnline()
    await connectPhone()
  } catch (error) {
    set({notice: errorText(error), reconnecting: false})
  }
}

export async function refreshPhone() {
  if (native) set({phone: await nativeStatus()})
}

export const phoneChannel = () => load(savedChannel)

export function disconnect() {
  stayConnected = false
  if (native) void goOffline().then(refreshPhone)
  clearTimeout(retryTimer)
  if (socket) dropConnection()
  else set(offline)
}

async function renewPush() {
  try {
    const push = await currentPush(pushKey)
    if (push) send({action: 'push', push})
    else send({action: 'push'}) // permission was withdrawn
  } catch {
    if (!state.pushOn) set({pushLost: true}) // otherwise the old subscription may still work
  }
}

export async function setPush(on: boolean) {
  set({savingPush: true, pushError: ''})
  try {
    if (on) send({action: 'push', push: await turnOnPush(pushKey), test: true})
    else {
      save(pushWanted, '')
      set({pushLost: false})
      send({action: 'push'})
      await turnOffPush()
    }
  } catch (error) {
    set({savingPush: false, pushError: errorText(error)})
  }
}

// Without an ID, all missed calls are removed.
export function dismissMissed(id = 0) {
  send({action: 'dismiss', id})
  void clearNotifications('call')
}

export function refresh() {
  set({scanning: true})
  send({action: 'refresh'})
}

export function setMenu(menuOpen: boolean) {
  set({menuOpen, nameError: '', nameStatus: '', channelError: '', channelStatus: ''})
}

export function switchChannel(channel: string) {
  set({savingChannel: true, channelError: '', channelStatus: ''})
  send({action: 'channel', channel})
}

export function rename(name: string) {
  set({savingName: true, nameError: '', nameStatus: ''})
  send({action: 'rename', name})
}

export function setCode(code: string) {
  set({code})
}

export function setSendTo(sendTo: string) {
  set({sendTo, broadcastStatus: state.clipFrames ? state.broadcastStatus : ''})
}

export function setMessage(message: string) {
  set({message})
}

function stopRecording() {
  set({recording: false, clipFrames: recorded.length})
  releaseMic()
  set({
    broadcastStatus: recorded.length
      ? 'Voice clip ready · ' + (recorded.length / 50).toFixed(1) + ' s'
      : 'No audio captured.',
  })
}

export async function toggleRecording() {
  if (state.recording) {
    stopRecording()
    return
  }
  if (state.phase !== 'idle' || state.startingMic || mic) return
  set({notice: ''})
  stopAnnouncement()
  const frames: ArrayBuffer[] = []
  if (await startMic(frame => {
    if (!state.recording) return
    frames.push(frame)
    if (frames.length >= 750) stopRecording()
  })) {
    recorded = frames
    set({recording: true, clipFrames: 0, broadcastStatus: 'Recording up to 15 seconds…'})
  }
}

export function discardClip() {
  recorded = []
  set({clipFrames: 0, broadcastStatus: ''})
}

export function broadcast() {
  const pieces = recorded.map(frame => String.fromCharCode(...new Uint8Array(frame)))
  set({saving: true, broadcastStatus: 'Sending…'})
  send({action: 'announce', peer: state.sendTo, text: state.message, voice: btoa(pieces.join(''))})
}

// Reloads an outdated page, once per version, when that loses nothing.
function loadNewVersion() {
  if (!state.connected) return
  if (sessionStorage.getItem('intercom-reloaded') === newVersion || state.announcements.length) {
    if (!state.updateReady) set({updateReady: true})
    return
  }
  if (!canPlay() || mic || state.clipFrames || state.saving || state.message || state.menuOpen) return
  sessionStorage.setItem('intercom-reloaded', newVersion)
  location.reload()
}

export function start() {
  onAudioState(audioChanged)
  window.addEventListener('pagehide', () => {
    releaseMic()
    socket?.close()
  })
  document.addEventListener('visibilitychange', () => {
    send({action: 'hidden', hidden: document.hidden})
    if (document.hidden) {
      if (native) clearInterval(ringTimer)
      return
    }
    shownAt = Date.now()
    if (state.connected) void unlockAudio()
    if (native) {
      void refreshPhone() // permissions may have changed in the settings
      if (state.phase === 'incoming') {
        startRinging()
        void answerFromNotification()
      }
    }
    void clearNotifications('broadcast')
    checkConnection()
  })
  window.addEventListener('online', checkConnection)
  window.addEventListener('pageshow', event => { if (event.persisted) checkConnection() })
  setInterval(() => {
    if (newVersion) loadNewVersion()
    // The server is heard from every 12 seconds, and all the time during a call.
    if (state.connected && Date.now() - lastHeard > (state.phase === 'active' ? 4000 : 30000)) checkConnection()
  }, 2000)
  if (!native) navigator.serviceWorker?.register('/sw.js').catch(() => {}) // lets the page open away from home
  navigator.serviceWorker?.addEventListener('message', event => {
    if (event.data !== 'opened') return
    set({menuOpen: false}) // it would cover what the notification is about
    checkConnection()
  })
  // Browsers keep audio suspended until the page is used, so an automatic login needs one click to ring.
  // iPhones may not report a tap on an empty area as a click.
  for (const type of ['click', 'touchend', 'keydown']) {
    document.addEventListener(type, () => {
      if (state.connected && !audioReady) void unlockAudio()
    })
  }
  window.addEventListener('hashchange', () => {
    const code = takeLinkCode()
    if (code && !socket) connect(code)
  })
  if (native) {
    void connectPhone()
    return
  }
  const offered = takeLinkCode()
  if (offered) connect(offered)
  else if (state.code) connect(state.code)
}
