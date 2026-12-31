// Reads a sign-in QR code with the camera.
import {linkCode} from '@/lib/intercom'

type Detector = {detect(source: CanvasImageSource): Promise<{rawValue: string}[]>}
type DetectorClass = {new(options: {formats: string[]}): Detector; getSupportedFormats(): Promise<string[]>}

// Uses the browser's own reader if it has one. iPhones do not.
async function reader(): Promise<(canvas: HTMLCanvasElement) => Promise<string>> {
  const Native = (window as {BarcodeDetector?: DetectorClass}).BarcodeDetector
  if ((await Native?.getSupportedFormats().catch((): string[] => []))?.includes('qr_code')) {
    const detector = new Native!({formats: ['qr_code']})
    return async canvas => (await detector.detect(canvas))[0]?.rawValue ?? ''
  }
  const {default: jsQR} = await import('jsqr')
  return async canvas => {
    const {data, width, height} = canvas.getContext('2d')!.getImageData(0, 0, canvas.width, canvas.height)
    return jsQR(data, width, height, {inversionAttempts: 'dontInvert'})?.data ?? ''
  }
}

// Shows the camera in the video and returns the access code from the first intercom QR code it sees.
export async function scan(video: HTMLVideoElement, signal: AbortSignal, onOther: () => void) {
  let stream: MediaStream
  try {
    stream = await navigator.mediaDevices.getUserMedia({video: {facingMode: 'environment'}})
  } catch (error) {
    throw new Error((error as Error).name === 'NotFoundError' ? 'No camera was found.' : 'Allow camera access to scan the code.')
  }
  try {
    signal.throwIfAborted()
    video.srcObject = stream
    await video.play()
    const read = await reader()
    const canvas = document.createElement('canvas')
    canvas.getContext('2d', {willReadFrequently: true})
    for (;;) {
      await new Promise(resolve => setTimeout(resolve, 120))
      signal.throwIfAborted()
      if (!video.videoWidth) continue
      const scale = Math.min(1, 720 / Math.max(video.videoWidth, video.videoHeight))
      canvas.width = video.videoWidth * scale
      canvas.height = video.videoHeight * scale
      canvas.getContext('2d')!.drawImage(video, 0, 0, canvas.width, canvas.height)
      const text = await read(canvas)
      const code = text && linkCode(text)
      if (code) return code
      if (text) onOther()
    }
  } finally {
    stream.getTracks().forEach(track => track.stop())
    video.srcObject = null
  }
}
