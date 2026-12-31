// Connection, call and broadcast state. The UI subscribes with useIntercom().
import {useSyncExternalStore} from 'react'

import {
  capture, clearCallAudio, enableAudio, onAudioState, playAnnouncement, playCall, ring, stopAnnouncement, stopRing, type Mic,
} from '@/lib/audio'

export type Peer = {name: string; ip: string; port: number; announce_only?: boolean; browser?: boolean}
export type Phase = 'idle' | 'incoming' | 'dialing' | 'ringing' | 'active'
export type Announcement = {id: number; from: string; text: string; received: Date; audio?: ArrayBuffer}

const savedCode = 'intercom-access-code'
const savedName = 'intercom-device-name'
const savedChannel = 'intercom-channel'
const savedBrowser = 'intercom-browser-id'
const nameOffered = 'intercom-name-offered'
const audioPrompt = 'Click anywhere to turn on sound for calls and broadcasts.'

const offline = {
  connected: false,
  connecting: false,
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
}
let state = {...offline, notice: '', code: load(savedCode), message: '', audioBlocked: false, menuOpen: false}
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

function callChanged(message: {phase: Phase; id: number; peer: string; detail?: string}) {
  callID = message.id
  set({phase: message.phase, callPeer: message.peer})
  clearInterval(ringTimer)
  stopRing()
  if (message.phase === 'incoming') {
    set({menuOpen: false}) // it would cover the Answer button
    if (state.recording) stopRecording()
    else releaseMic()
    ring()
    ringTimer = setInterval(ring, 2300)
  }
  if (message.phase === 'idle') {
    releaseMic()
    clearCallAudio()
    set({muted: false})
  }
  if (message.detail) set({notice: message.detail})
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

function addAnnouncement(message: {from?: string; text?: string; voice?: string}) {
  const audio = message.voice ? Uint8Array.from(atob(message.voice), char => char.charCodeAt(0)).buffer : undefined
  const entry = {id: ++announcementID, from: message.from || 'Another device', text: message.text ?? '', received: new Date(), audio}
  set({announcements: [entry, ...state.announcements].slice(0, 8)})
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
function takeLinkCode() {
  const code = new URLSearchParams(location.hash.slice(1)).get('code') ?? ''
  if (code) history.replaceState(null, '', location.pathname + location.search)
  return code
}

export function connect(code: string) {
  if (socket) return
  if (!window.isSecureContext) {
    set({notice: 'Open the intercom over HTTPS to enable the microphone.'})
    return
  }
  void unlockAudio()
  denied = false
  set({notice: '', code, connecting: true})
  const url = new URL('/socket', location.href)
  url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
  const current = new WebSocket(url)
  socket = current
  current.binaryType = 'arraybuffer'
  current.onopen = async () => {
    current.send(JSON.stringify({action: 'hello', code, name: load(savedName), channel: load(savedChannel), device: await device, browser: browserID()}))
  }
  current.onmessage = ({data}) => {
    if (current !== socket) return
    if (data instanceof ArrayBuffer) {
      if (state.phase === 'active') playCall(data)
      return
    }
    const message = JSON.parse(data)
    switch (message.type) {
      case 'ready':
        save(savedCode, code)
        set({connected: true, connecting: false, scanning: true, deviceName: message.name, channel: load(savedChannel)})
        if (!audioReady) set({audioBlocked: true, notice: audioPrompt})
        // Offer the default name for editing once per browser.
        if (!load(savedName) && !load(nameOffered)) {
          save(nameOffered, 'yes')
          set({menuOpen: true})
        }
        break
      case 'denied':
        denied = true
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
    const wasConnected = state.connected
    socket = undefined
    recorded = []
    unheard = undefined
    clearInterval(ringTimer)
    stopRing()
    releaseMic()
    clearCallAudio()
    stopAnnouncement()
    set(offline)
    if (!denied) {
      set({notice: wasConnected ? 'Disconnected. Connect again to receive calls.' : 'Could not connect to the bridge.'})
    }
  }
}

export function disconnect() {
  socket?.close()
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

export function start() {
  onAudioState(audioChanged)
  window.addEventListener('pagehide', () => {
    releaseMic()
    socket?.close()
  })
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible' && state.connected && state.phase === 'idle') void unlockAudio()
  })
  // Browsers keep audio suspended until the page is used, so an automatic login needs one click to ring.
  for (const type of ['click', 'keydown']) {
    document.addEventListener(type, () => {
      if (state.connected && !audioReady) void unlockAudio()
    })
  }
  window.addEventListener('hashchange', () => {
    const code = takeLinkCode()
    if (code && !socket) connect(code)
  })
  const linkCode = takeLinkCode()
  if (linkCode) connect(linkCode)
  else if (state.code) connect(state.code)
}
