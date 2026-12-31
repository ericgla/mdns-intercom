let context: AudioContext | undefined;
let moduleLoaded: Promise<void> | undefined;
let callQueue = 0;
const shortestDelay = .035;
let callDelay = shortestDelay; // grows when audio arrives unevenly, as on a cellular network
let callSources = new Set<AudioBufferSourceNode>();
let announcementSource: AudioBufferSourceNode | undefined;

export type Mic = {stop(): void};

let stateChanged = (_running: boolean) => {};

// Phones turn sound off again when the screen locks or another app takes over.
export function onAudioState(callback: (running: boolean) => void) {
  stateChanged = callback;
}

export async function enableAudio() {
  if (!context) {
    const created = new AudioContext({latencyHint:'interactive'});
    created.onstatechange = () => stateChanged(created.state === 'running');
    context = created;
  }
  if (context.state !== 'running') await context.resume();
  return context;
}

export async function capture(onFrame: (frame: ArrayBuffer) => void): Promise<Mic> {
  if (!navigator.mediaDevices?.getUserMedia) {
    throw new Error('Microphone access requires HTTPS or localhost.');
  }
  const audioReady = enableAudio();
  // The permission request starts during the tap that initiated the call or recording.
  const streamReady = navigator.mediaDevices.getUserMedia({
    audio:{channelCount:1, echoCancellation:true, noiseSuppression:true, autoGainControl:true},
  });
  const [audioResult, streamResult] = await Promise.allSettled([audioReady, streamReady]);
  if (streamResult.status === 'rejected') throw new Error('Allow microphone access to talk.');
  const stream = streamResult.value;
  try {
    if (audioResult.status === 'rejected') throw audioResult.reason;
    const audio = audioResult.value;
    if (!audio.audioWorklet) throw new Error('This browser needs HTTPS and AudioWorklet support.');
    moduleLoaded ??= audio.audioWorklet.addModule('/pcm-worklet.js').catch(error => {
      moduleLoaded = undefined;
      throw error;
    });
    await moduleLoaded;
    const source = audio.createMediaStreamSource(stream);
    const worklet = new AudioWorkletNode(audio, 'intercom-capture');
    worklet.port.onmessage = event => onFrame(event.data);
    source.connect(worklet).connect(audio.destination);
    return {
      stop() {
        worklet.port.onmessage = null;
        worklet.port.close();
        worklet.disconnect();
        source.disconnect();
        stream.getTracks().forEach(track => track.stop());
      },
    };
  } catch (error) {
    stream.getTracks().forEach(track => track.stop());
    throw error;
  }
}

function sourceFor(context: AudioContext, bytes: ArrayBuffer) {
  const view = new DataView(bytes);
  const buffer = context.createBuffer(1, view.byteLength / 2, 16000);
  const samples = buffer.getChannelData(0);
  for (let i = 0; i < samples.length; i++) {
    samples[i] = view.getInt16(i * 2, true) / 32768;
  }
  const source = context.createBufferSource();
  source.buffer = buffer;
  source.connect(context.destination);
  return source;
}

export function playCall(bytes: ArrayBuffer) {
  if (context?.state !== 'running' || bytes.byteLength !== 640) return;
  const now = context.currentTime;
  if (callQueue > now + callDelay + .2) return;
  if (callQueue < now) {
    if (callQueue) callDelay = Math.min(.25, callDelay * 2);
    callQueue = now + callDelay;
  }
  const source = sourceFor(context, bytes);
  callSources.add(source);
  source.onended = () => callSources.delete(source);
  source.start(callQueue);
  callQueue += source.buffer!.duration;
}

export function clearCallAudio() {
  for (const source of callSources) source.stop();
  callSources = new Set();
  callQueue = 0;
  callDelay = shortestDelay;
}

export function stopAnnouncement() {
  announcementSource?.stop();
  announcementSource = undefined;
  updateSilentMode();
}

export function playAnnouncement(bytes: ArrayBuffer) {
  if (context?.state !== 'running') return false;
  stopAnnouncement();
  const source = sourceFor(context, bytes);
  announcementSource = source;
  updateSilentMode();
  source.onended = () => {
    if (announcementSource !== source) return;
    announcementSource = undefined;
    updateSilentMode();
  };
  source.start();
  return true;
}

let ringing: GainNode | undefined;

// iPhones mute web pages in silent mode unless they play media. Media also pauses other apps,
// so this is only while a call rings or a broadcast plays.
function updateSilentMode() {
  const session = (navigator as {audioSession?: {type: string}}).audioSession;
  const type = ringing || announcementSource ? 'playback' : 'auto';
  if (session && session.type !== type) session.type = type;
}

// Three bursts of a two-pitch warble. The pitches sit where small phone speakers are loudest.
export function ring() {
  if (context?.state !== 'running') return;
  ringing?.disconnect();
  const output = context.createGain();
  output.connect(context.destination);
  ringing = output;
  updateSilentMode();
  for (const offset of [0, .5, 1]) {
    const start = context.currentTime + .02 + offset;
    const end = start + .4;
    const envelope = context.createGain();
    envelope.gain.setValueAtTime(0, start);
    envelope.gain.linearRampToValueAtTime(1, start + .015);
    envelope.gain.setValueAtTime(1, end - .04);
    envelope.gain.linearRampToValueAtTime(0, end);
    envelope.connect(output);
    // The two levels add up to less than 1, so the sound cannot clip.
    for (const [type, multiple, level] of [['triangle', 1, .6], ['sine', 2, .3]] as const) {
      const tone = context.createOscillator();
      const gain = context.createGain();
      tone.type = type;
      gain.gain.value = level;
      for (let step = 0; step * .05 < .4; step++) {
        tone.frequency.setValueAtTime((step % 2 ? 1175 : 880) * multiple, start + step * .05);
      }
      tone.connect(gain).connect(envelope);
      tone.start(start);
      tone.stop(end);
    }
  }
}

export function stopRing() {
  if (!ringing) return;
  ringing.disconnect();
  ringing = undefined;
  updateSilentMode();
}
