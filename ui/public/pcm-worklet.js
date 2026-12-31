class IntercomCapture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.ratio = sampleRate / 16000;
    this.left = this.ratio;
    this.sum = 0;
    this.frame = new DataView(new ArrayBuffer(640));
    this.index = 0;
  }

  process(inputs) {
    const samples = inputs[0]?.[0];
    if (!samples) return true;
    for (const sample of samples) {
      let weight = 1;
      while (weight > 0) {
        const used = Math.min(this.left, weight);
        this.left -= used;
        weight -= used;
        this.sum += sample * used;
        if (this.left > 1e-8) continue;
        const value = Math.max(-1, Math.min(1, this.sum / this.ratio));
        this.frame.setInt16(this.index, value * (value < 0 ? 32768 : 32767), true);
        this.left = this.ratio;
        this.sum = 0;
        this.index += 2;
        if (this.index === 640) {
          this.port.postMessage(this.frame.buffer, [this.frame.buffer]);
          this.frame = new DataView(new ArrayBuffer(640));
          this.index = 0;
        }
      }
    }
    return true;
  }
}

registerProcessor('intercom-capture', IntercomCapture);
