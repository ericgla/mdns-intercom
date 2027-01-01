import {useEffect, useRef, useState} from 'react'
import {
  Bell, BellOff, Info, LogOut, Megaphone, Menu as MenuIcon, Mic, MicOff, Monitor, Moon, Phone, PhoneMissed, PhoneOff, Play, QrCode, RefreshCw, Send,
  Square, Sun, Trash2, Volume2, WifiOff, X,
} from 'lucide-react'
import {QRCodeSVG} from 'qrcode.react'

import {Alert, AlertDescription} from '@/components/ui/alert'
import {Badge} from '@/components/ui/badge'
import {Button} from '@/components/ui/button'
import {Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle} from '@/components/ui/card'
import {Input} from '@/components/ui/input'
import {Label} from '@/components/ui/label'
import {Textarea} from '@/components/ui/textarea'
import {ToggleGroup, ToggleGroupItem} from '@/components/ui/toggle-group'
import * as intercom from '@/lib/intercom'
import {useIntercom} from '@/lib/intercom'
import {allow, native, newChannel} from '@/lib/native'
import {pushSupport} from '@/lib/push'
import {scan} from '@/lib/scan'

type Theme = 'system' | 'light' | 'dark'
declare global {
  interface Window { intercomTheme: {get(): Theme; set(value: Theme): void} }
}

const phases = {idle: '', incoming: 'Incoming call', dialing: 'Connecting', ringing: 'Ringing', active: 'On call'}

const selected = 'data-[state=on]:bg-primary data-[state=on]:text-primary-foreground'

function ThemePicker() {
  const [theme, setTheme] = useState(window.intercomTheme.get)
  return (
    <ToggleGroup
      type="single" variant="outline" spacing={0} aria-label="Theme" value={theme}
      onValueChange={value => {
        if (!value) return
        window.intercomTheme.set(value as Theme)
        setTheme(value as Theme)
      }}
    >
      <ToggleGroupItem className={selected} value="system" aria-label="System theme" title="System"><Monitor /> System</ToggleGroupItem>
      <ToggleGroupItem className={selected} value="light" aria-label="Light theme" title="Light"><Sun /> Light</ToggleGroupItem>
      <ToggleGroupItem className={selected} value="dark" aria-label="Dark theme" title="Dark"><Moon /> Dark</ToggleGroupItem>
    </ToggleGroup>
  )
}

function Header() {
  const {connected, connecting, reconnecting, deviceName, phase} = useIntercom()
  const onlyCall = native && phase !== 'idle'
  return (
    <header className="flex flex-wrap items-end justify-between gap-3">
      <h1 className="font-heading text-3xl font-bold tracking-tight sm:text-4xl">
        <span className="text-brand">mDNS</span> Intercom
      </h1>
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {connected ? (
          <Button
            variant="outline" className="min-w-0 shrink rounded-full px-3" title={native ? 'Go offline' : 'Disconnect'}
            aria-label={(native ? 'Go offline as ' : 'Disconnect ') + deviceName} onClick={intercom.disconnect}
          >
            <span className="size-2 shrink-0 rounded-full bg-success" />
            <span className="truncate">{deviceName}</span>
            <LogOut className="text-muted-foreground" />
          </Button>
        ) : (
          <Badge variant="outline" className="h-8 gap-2 px-3">
            <span className="size-2 shrink-0 rounded-full bg-muted-foreground" />
            {reconnecting ? 'Reconnecting' : connecting ? 'Connecting' : 'Disconnected'}
          </Badge>
        )}
        {!onlyCall && <Menu />}
      </div>
    </header>
  )
}

function Scanner({onClose}: {onClose(): void}) {
  const video = useRef<HTMLVideoElement>(null)
  const [message, setMessage] = useState('')
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const stop = new AbortController()
    scan(video.current!, stop.signal, () => setMessage('That is not an intercom QR code.')).then(
      code => { onClose(); intercom.connect(code) },
      error => {
        if (stop.signal.aborted) return
        setFailed(true)
        setMessage(error.message)
      },
    )
    return () => stop.abort()
  }, [])
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground">
        On a device that is signed in, open the menu and select <strong>Show QR code</strong>. Then point your camera at it.
      </p>
      <video
        ref={video} muted playsInline aria-label="Camera"
        className={'aspect-square w-full rounded-lg bg-black object-cover' + (failed ? ' hidden' : '')}
      />
      <p role="status" className="text-destructive empty:hidden">{message}</p>
      <Button variant="outline" className="justify-self-start" onClick={onClose}><X /> Cancel</Button>
    </div>
  )
}

function Login() {
  const {code, connecting} = useIntercom()
  const [scanning, setScanning] = useState(false)
  return (
    <Card className="w-full max-w-md">
      <CardHeader>
        <CardTitle><h2>Connect to your home</h2></CardTitle>
        <CardDescription>This browser remembers the code after you connect.</CardDescription>
      </CardHeader>
      <CardContent>
        {scanning ? <Scanner onClose={() => setScanning(false)} /> : <form className="grid gap-3" onSubmit={event => { event.preventDefault(); intercom.connect(code) }}>
          <Label htmlFor="code">Access code</Label>
          <Input
            id="code" type="password" required autoComplete="current-password"
            value={code} onChange={event => intercom.setCode(event.target.value)}
          />
          <div className="flex flex-wrap gap-2">
            <Button disabled={connecting}>Connect</Button>
            {navigator.mediaDevices && (
              <Button type="button" variant="outline" className="hidden pointer-coarse:inline-flex" disabled={connecting} onClick={() => setScanning(true)}>
                <QrCode /> Scan QR code
              </Button>
            )}
          </div>
        </form>}
      </CardContent>
    </Card>
  )
}

function PhoneSetup() {
  const [channel, setChannel] = useState(intercom.phoneChannel)
  return (
    <Card className="w-full max-w-md">
      <CardHeader>
        <CardTitle><h2>Go online</h2></CardTitle>
        <CardDescription>Enter the channel that your other devices use. TECHO5 devices call it the house word.</CardDescription>
      </CardHeader>
      <CardContent>
        <form className="grid gap-3" onSubmit={event => { event.preventDefault(); void intercom.startPhone(channel) }}>
          <Label htmlFor="setup-channel">Channel</Label>
          <Input
            id="setup-channel" required maxLength={64} value={channel} onChange={event => setChannel(event.target.value)}
            autoComplete="off" autoCapitalize="none" autoCorrect="off" spellCheck={false}
          />
          <p className="text-muted-foreground">Capitals matter. If you don't have a channel yet, create one here and enter it on your other devices.</p>
          <div className="flex flex-wrap gap-2">
            <Button>Go online</Button>
            <Button type="button" variant="outline" onClick={() => setChannel(newChannel())}>Create a channel</Button>
          </div>
        </form>
      </CardContent>
    </Card>
  )
}

function PhonePermissions() {
  const {phone} = useIntercom()
  if (!phone) return null
  const missing = ([
    ['notifications', 'Calls and broadcasts need notifications to reach you while the app is closed.', 'Allow notifications'],
    ['fullScreen', 'Let calls fill the screen when the phone is locked.', 'Allow full-screen calls'],
    ['battery', 'Android may put the app to sleep, and then calls are missed.', 'Allow in the background'],
  ] as const).filter(([kind]) => !phone[kind])
  return (
    <div className="grid gap-2">
      <p className="font-medium">Calls while the app is closed</p>
      {!missing.length && <p className="text-muted-foreground">On. Calls and broadcasts reach this phone on Wi-Fi until you go offline.</p>}
      {missing.map(([kind, reason, label]) => (
        <div key={kind} className="grid gap-2">
          <p className="text-muted-foreground">{reason}</p>
          <Button variant="outline" className="justify-self-start" onClick={() => void allow(kind)}><Bell /> {label}</Button>
        </div>
      ))}
    </div>
  )
}

function ReconnectingCard() {
  return (
    <Card className="w-full max-w-md">
      <CardHeader>
        <CardTitle><h2 role="status" className="flex items-center gap-2"><WifiOff className="size-4" /> {native ? 'Not on Wi-Fi' : "Can't reach the intercom"}</h2></CardTitle>
        <CardDescription>
          {native ? 'Connect to your home Wi-Fi. The intercom starts by itself.' : 'Check that you are on your home network or VPN. This device reconnects by itself.'}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        <Button onClick={intercom.retryNow}><RefreshCw /> Try now</Button>
        <Button variant="ghost" onClick={intercom.disconnect}>{native ? 'Go offline' : 'Stop trying'}</Button>
      </CardContent>
    </Card>
  )
}

function CallCard() {
  const {phase, callPeer, startingMic, muted, audioBlocked} = useIntercom()
  if (phase === 'idle') return null
  return (
    <Card className="ring-2 ring-success/60" role="region" aria-labelledby="call-title">
      <CardHeader>
        <p role="status" className="font-heading text-xs font-semibold tracking-wide text-success">{phases[phase]}</p>
        <CardTitle className="text-2xl wrap-anywhere"><h2 id="call-title">{callPeer}</h2></CardTitle>
        {phase === 'incoming' && audioBlocked && <p className="text-muted-foreground">Tap anywhere to hear it ring.</p>}
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        {phase === 'incoming' && (
          <Button
            size="lg" disabled={startingMic} onClick={intercom.answer}
            className="bg-success text-success-foreground hover:bg-success/85"
          >
            <Phone /> Answer
          </Button>
        )}
        {phase === 'active' && (
          <Button size="lg" variant="outline" aria-pressed={muted} onClick={intercom.toggleMute}>
            {muted ? <MicOff /> : <Mic />} {muted ? 'Unmute' : 'Mute'}
          </Button>
        )}
        <Button size="lg" variant="destructive" onClick={intercom.hangup}>
          <PhoneOff /> {phase === 'incoming' ? 'Decline' : 'Hang up'}
        </Button>
      </CardContent>
    </Card>
  )
}

// The QR code holds the access code, so it stays hidden until asked for.
function PhoneLink() {
  const {code} = useIntercom()
  const [shown, setShown] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  // On a phone, the QR code opens below the visible part of the menu.
  useEffect(() => { if (shown) box.current?.scrollIntoView({block: 'end'}) }, [shown])
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname)
  return (
    <div ref={box} className="grid gap-2">
      <p className="font-medium">Open on another device</p>
      <p className="text-muted-foreground">
        {local
          ? 'Open this page at its network address to get a QR code. Other devices cannot reach ' + location.hostname + '.'
          : 'Scan this QR code with a phone or tablet to sign in without typing the access code.'}
      </p>
      {!local && (
        <Button variant="outline" className="justify-self-start" aria-expanded={shown} onClick={() => setShown(!shown)}>
          <QrCode /> {shown ? 'Hide QR code' : 'Show QR code'}
        </Button>
      )}
      {shown && !local && (
        <>
          <QRCodeSVG
            value={intercom.linkFor(code)} size={208} marginSize={4} level="M"
            title="QR code that opens the intercom" className="rounded-lg"
          />
          <p className="text-muted-foreground">
            This includes your access code. Anyone on your network who scans it can use the intercom.
          </p>
        </>
      )}
    </div>
  )
}

function NotificationSettings() {
  const {pushOn, savingPush, pushError} = useIntercom()
  const support = pushSupport()
  return (
    <div className="grid gap-2">
      <p className="font-medium">Notifications</p>
      <p className="text-muted-foreground">
        {support === 'install' ? 'To get notifications, choose Share, then Add to Home Screen, and open the intercom from there.'
          : support === 'no' ? 'This browser does not support notifications.'
          : pushOn ? 'On. Calls and broadcasts reach this device when the page is closed or your screen is locked.'
          : 'Get notified of calls and broadcasts when the page is closed or your screen is locked.'}
      </p>
      {support === 'yes' && (
        <Button variant="outline" className="justify-self-start" disabled={savingPush} onClick={() => void intercom.setPush(!pushOn)}>
          {pushOn ? <BellOff /> : <Bell />} {pushOn ? 'Turn off' : 'Turn on'}
        </Button>
      )}
      <p role="status" className="text-destructive empty:hidden">{pushError}</p>
    </div>
  )
}

declare const __VERSION__: string // set by vite.config.ts

function Menu() {
  const {
    menuOpen, connected, deviceName, savingName, nameError, nameStatus, channel, savingChannel, channelError, channelStatus, phase,
  } = useIntercom()
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    if (menuOpen && !dialog.current?.open) dialog.current?.showModal()
    if (!menuOpen) dialog.current?.close()
  }, [menuOpen])
  const field = (form: HTMLFormElement, name: string) => String(new FormData(form).get(name))
  return (
    <>
      <Button variant="outline" size="icon-lg" aria-label="Menu" aria-haspopup="dialog" onClick={() => intercom.setMenu(true)}>
        <MenuIcon />
      </Button>
      {/* A native dialog, because the usual menu components inject styles that the CSP blocks. */}
      <dialog
        ref={dialog} aria-labelledby="menu-title" 
        // Background tabs deliver this event late, when the menu may be open again.
        onClose={event => { if (!event.currentTarget.open) intercom.setMenu(false) }}
        onClick={event => { if (event.target === event.currentTarget) intercom.setMenu(false) }}
        className="fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-none w-80 max-w-[88vw] border-l bg-popover text-sm text-popover-foreground shadow-xl backdrop:bg-black/60"
      >
        {menuOpen && (
          <div className="flex min-h-full flex-col gap-6 p-5">
            <div className="flex items-center justify-between">
              <h2 id="menu-title" className="font-heading text-lg font-medium">Settings</h2>
              <Button variant="ghost" size="icon-lg" aria-label="Close menu" onClick={() => intercom.setMenu(false)}><X /></Button>
            </div>
            {connected && (
              <>
                <form className="grid gap-2" onSubmit={event => { event.preventDefault(); intercom.rename(field(event.currentTarget, 'name')) }}>
                  <Label htmlFor="device-name">Device name</Label>
                  <div className="flex gap-2">
                    <Input
                      key={deviceName} id="device-name" name="name" defaultValue={deviceName} maxLength={40} autoComplete="off"
                      aria-invalid={Boolean(nameError)} aria-describedby="name-hint name-status"
                    />
                    <Button disabled={savingName}>Save</Button>
                  </div>
                  <p id="name-hint" className="text-muted-foreground">Other devices see this name. Leave it blank to use the type of device.</p>
                  <p id="name-status" role="status" className={(nameError ? 'text-destructive' : 'text-success') + ' empty:hidden'}>
                    {nameError || nameStatus}
                  </p>
                </form>
                <form className="grid gap-2" onSubmit={event => { event.preventDefault(); intercom.switchChannel(field(event.currentTarget, 'channel')) }}>
                  <Label htmlFor="channel">Channel</Label>
                  <div className="flex gap-2">
                    <Input
                      key={channel} id="channel" name="channel" defaultValue={channel} maxLength={64} required={native} placeholder="Default channel"
                      autoComplete="off" autoCapitalize="none" autoCorrect="off" spellCheck={false}
                      aria-invalid={Boolean(channelError)} aria-describedby="channel-hint channel-status"
                    />
                    <Button disabled={savingChannel || phase !== 'idle'}>Switch</Button>
                  </div>
                  <p id="channel-hint" className="text-muted-foreground">
                    You can only call and broadcast to devices on the same channel. Capitals matter.{!native && ' Leave it blank for the default channel.'}
                  </p>
                  <p id="channel-status" role="status" className={(channelError ? 'text-destructive' : 'text-success') + ' empty:hidden'}>
                    {channelError || channelStatus}
                  </p>
                </form>
              </>
            )}
            {connected && (native ? <PhonePermissions /> : <NotificationSettings />)}
            <div className="grid gap-2">
              <p className="font-medium">Theme</p>
              <ThemePicker />
            </div>
            {connected && !native && <PhoneLink />}
            <p className="mt-auto text-xs text-muted-foreground">Version {__VERSION__}</p>
          </div>
        )}
      </dialog>
    </>
  )
}

function MissedCallsCard() {
  const {missed, peers, phase, startingMic, recording, micOn} = useIntercom()
  if (!missed.length) return null
  const busy = phase !== 'idle' || startingMic || recording || micOn
  return (
    <Card className="ring-2 ring-destructive/60" role="region" aria-labelledby="missed-title">
      <CardHeader>
        <CardTitle><h2 id="missed-title" className="flex items-center gap-2">
          <PhoneMissed className="size-4 text-destructive" /> {missed.length === 1 ? 'Missed call' : missed.length + ' missed calls'}
        </h2></CardTitle>
        {missed.length > 1 && (
          <CardAction><Button variant="outline" onClick={() => intercom.dismissMissed()}>Clear all</Button></CardAction>
        )}
      </CardHeader>
      <CardContent>
        <ul className="divide-y" aria-live="polite">
          {missed.map(({id, from, time}) => (
            <li key={id} className="flex items-center justify-between gap-3 py-2">
              <div className="min-w-0 wrap-anywhere">
                <strong className="mr-2 font-medium text-name">{from}</strong>
                <time dateTime={time} className="text-xs text-muted-foreground">{receivedFormat.format(new Date(time))}</time>
              </div>
              <div className="flex shrink-0 gap-2">
                {peers.some(peer => peer.name === from && !peer.announce_only) && (
                  <Button
                    disabled={busy} aria-label={'Call back ' + from}
                    onClick={() => { intercom.dismissMissed(id); void intercom.startCall(from) }}
                  >
                    <Phone /> Call back
                  </Button>
                )}
                <Button
                  variant="ghost" size="icon" title="Remove" aria-label={'Remove missed call from ' + from}
                  onClick={() => intercom.dismissMissed(id)}
                >
                  <Trash2 />
                </Button>
              </div>
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  )
}

function RoomsCard() {
  const {peers, scanning, phase, startingMic, recording, micOn, channel} = useIntercom()
  const busy = phase !== 'idle' || startingMic || recording || micOn
  return (
    <Card>
      <CardHeader>
        <CardTitle><h2>Online devices</h2></CardTitle>
        {channel && <CardDescription className="wrap-anywhere">On channel <span className="text-name">{channel}</span></CardDescription>}
        <CardAction>
          <Button variant="outline" disabled={scanning} onClick={intercom.refresh}>
            <RefreshCw className={scanning ? 'animate-spin' : ''} /> Refresh
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent>
        <p role="status" className="text-muted-foreground empty:hidden">
          {scanning ? 'Looking for devices…' : peers.length ? '' : 'No devices found. Check that they are on the same network and channel.'}
        </p>
        <ul className="divide-y">
          {peers.map(peer => (
            <li key={peer.name} className="flex min-h-12 items-center justify-between gap-3 py-2">
              <span className="min-w-0 wrap-anywhere text-name">
                {peer.name} <span className="text-xs whitespace-nowrap text-muted-foreground">({peer.browser ? peer.away ? 'Browser, away' : 'Browser' : 'Device'}{peer.other_channel && ', different channel'})</span>
              </span>
              {!peer.announce_only && (
                <Button disabled={busy} aria-label={'Call ' + peer.name} onClick={() => intercom.startCall(peer.name)}>
                  <Phone /> Call
                </Button>
              )}
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  )
}

function BroadcastCard() {
  const {message, recording, clipFrames, saving, phase, startingMic, micOn, broadcastStatus, peers, sendTo} = useIntercom()
  const hasClip = clipFrames > 0
  const busy = saving || phase !== 'idle' || startingMic
  return (
    <Card>
      <CardHeader>
        <CardTitle><h2>Broadcast</h2></CardTitle>
        <CardDescription>Send a voice recording, text or both.</CardDescription>
      </CardHeader>
      <CardContent>
        <form className="grid gap-3" onSubmit={event => { event.preventDefault(); intercom.broadcast() }}>
          <Label htmlFor="send-to">Send to</Label>
          <select
            id="send-to" value={sendTo} disabled={saving} onChange={event => intercom.setSendTo(event.target.value)}
            className="h-9 w-full min-w-0 rounded-lg border border-input bg-background px-2.5 text-base outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:opacity-50 md:text-sm dark:bg-muted pointer-coarse:h-11"
          >
            <option value="">All devices</option>
            {peers.map(peer => <option key={peer.name} value={peer.name}>{peer.name}</option>)}
            {sendTo && !peers.some(peer => peer.name === sendTo) && <option value={sendTo}>{sendTo} (offline)</option>}
          </select>
          <Label htmlFor="message">Optional message to display with the broadcast</Label>
          <Textarea
            id="message" rows={3} maxLength={160} placeholder="Dinner is ready"
            value={message} onChange={event => intercom.setMessage(event.target.value)}
          />
          <div className="flex flex-wrap gap-2">
            <Button
              type="button" variant={recording ? 'destructive' : 'outline'}
              disabled={busy || (micOn && !recording)} onClick={intercom.toggleRecording}
            >
              {recording ? <Square /> : <Mic />}
              {recording ? 'Stop recording' : hasClip ? 'Record again' : 'Record'}
            </Button>
            {hasClip && !recording && (
              <Button type="button" variant="ghost" disabled={saving} onClick={intercom.discardClip}>
                <Trash2 /> Discard
              </Button>
            )}
            <Button disabled={busy || recording || (!hasClip && !message.trim())}>{sendTo ? <Send /> : <Megaphone />} {sendTo ? 'Send' : 'Broadcast'}</Button>
          </div>
          <p role="status" className="text-muted-foreground empty:hidden">{broadcastStatus}</p>
        </form>
      </CardContent>
    </Card>
  )
}

const receivedFormat = new Intl.DateTimeFormat(undefined, {month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit'})

function PushLostCard() {
  const {pushLost, savingPush, pushError} = useIntercom()
  if (!pushLost) return null
  return (
    <Card className="ring-2 ring-destructive/60" role="region" aria-labelledby="push-lost-title">
      <CardHeader>
        <CardTitle><h2 id="push-lost-title">Notifications stopped working</h2></CardTitle>
        <p className="text-muted-foreground">Calls and broadcasts can't reach this device while the app is closed.</p>
        <p role="status" className="text-destructive empty:hidden">{pushError}</p>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        <Button disabled={savingPush} onClick={() => void intercom.setPush(true)}><Bell /> Turn on</Button>
        <Button variant="outline" disabled={savingPush} onClick={() => void intercom.setPush(false)}><BellOff /> Leave off</Button>
      </CardContent>
    </Card>
  )
}

// The list is below the fold on a phone, so a new broadcast also appears at the top.
function NewBroadcastCard() {
  const {announcements, newest, audioBlocked} = useIntercom()
  const entry = announcements.find(({id}) => id === newest)
  if (!entry) return null
  const {from, text, audio} = entry
  return (
    <Card className="ring-2 ring-name/60" role="region" aria-labelledby="new-broadcast-title">
      <CardHeader>
        <CardTitle className="wrap-anywhere"><h2 id="new-broadcast-title">Broadcast from {from}</h2></CardTitle>
        {text && <p className="text-base whitespace-pre-wrap wrap-anywhere">{text}</p>}
        {audio && audioBlocked && <p className="text-muted-foreground">Tap anywhere to hear it.</p>}
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        {audio && <Button onClick={() => void intercom.replay(audio)}><Play /> Play again</Button>}
        <Button variant="outline" onClick={intercom.dismissNewest}><X /> Dismiss</Button>
      </CardContent>
    </Card>
  )
}

function AnnouncementsCard() {
  const {announcements, audioBlocked} = useIntercom()
  return (
    <Card>
      <CardHeader>
        <CardTitle><h2>Received broadcasts</h2></CardTitle>
        {audioBlocked && (
          <CardAction>
            <Button variant="outline" onClick={() => void intercom.unlockAudio()}><Volume2 /> Enable audio</Button>
          </CardAction>
        )}
      </CardHeader>
      <CardContent>
        {!announcements.length && <p className="text-muted-foreground">Broadcasts from other devices appear here while you're connected.</p>}
        <ul className="divide-y" aria-live="polite">
          {announcements.map(({id, from, text, received, audio}) => (
            <li key={id} className="flex items-center justify-between gap-3 py-2">
              <div className="min-w-0 wrap-anywhere">
                <strong className="mr-2 font-medium text-name">{from}</strong>
                <time dateTime={received.toISOString()} className="text-xs text-muted-foreground">{receivedFormat.format(received)}</time>
                {text && <p className="whitespace-pre-wrap">{text}</p>}
              </div>
              <div className="flex shrink-0 gap-2">
                {audio && (
                  <Button variant="outline" aria-label={'Play broadcast from ' + from} onClick={() => void intercom.replay(audio)}>
                    <Play /> Play
                  </Button>
                )}
                <Button
                  variant="ghost" size="icon" title="Remove" aria-label={'Remove broadcast from ' + from}
                  onClick={() => intercom.removeAnnouncement(id)}
                >
                  <Trash2 />
                </Button>
              </div>
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  )
}

export function App() {
  const {connected, reconnecting, notice, updateReady, phase, recording, phone} = useIntercom()
  return (
    <main className="mx-auto grid max-w-4xl gap-4 p-4 sm:p-8">
      <Header />
      {notice && (
        <Alert role="status" className="border-notice/40">
          <Info className="text-notice" />
          <AlertDescription className="text-foreground">{notice}</AlertDescription>
        </Alert>
      )}
      {connected && updateReady && (
        <Alert role="status" className="flex flex-wrap items-center justify-between gap-3 border-notice/40">
          <span>A new version is available.</span>
          <Button disabled={phase !== 'idle' || recording} onClick={() => location.reload()}><RefreshCw /> Refresh now</Button>
        </Alert>
      )}
      {connected && native && phase !== 'idle' ? (
        <CallCard /> // the phone may be locked, so nothing else shows during a call
      ) : connected ? (
        <>
          <CallCard />
          <NewBroadcastCard />
          <PushLostCard />
          <MissedCallsCard />
          <div className="grid items-start gap-4 md:grid-cols-2">
            <RoomsCard />
            <BroadcastCard />
          </div>
          <AnnouncementsCard />
        </>
      ) : reconnecting ? (
        <>
          <ReconnectingCard />
          <AnnouncementsCard />
        </>
      ) : native ? phone && <PhoneSetup /> : <Login />}
    </main>
  )
}
