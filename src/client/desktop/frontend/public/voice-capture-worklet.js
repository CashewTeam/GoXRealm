// Static AudioWorkletProcessor: downsamples hardware sampleRate -> 16kHz mono,
// accumulates 320 samples (20ms), computes RMS, and posts Int16 LE frames.
class VoiceCaptureProcessor extends AudioWorkletProcessor {
  constructor(options) {
    super();
    const opts = (options && options.processorOptions) || {};
    this.targetRate = typeof opts.targetRate === "number" && opts.targetRate > 0 ? opts.targetRate : 16000;
    this.frameSize = typeof opts.frameSize === "number" && opts.frameSize > 0 ? opts.frameSize : 320;
    this.ratio = sampleRate / this.targetRate;
    this.readPos = 0;
    this.buffer = new Float32Array(this.frameSize);
    this.writeIdx = 0;
  }

  process(inputs) {
    const input = inputs[0];
    if (!input || input.length === 0) return true;
    const ch = input[0];
    if (!ch || ch.length === 0) return true;

    let pos = this.readPos;
    while (pos < ch.length) {
      const idx = Math.floor(pos);
      const frac = pos - idx;
      const s0 = ch[idx];
      const s1 = idx + 1 < ch.length ? ch[idx + 1] : s0;
      this.buffer[this.writeIdx++] = s0 + (s1 - s0) * frac;

      if (this.writeIdx >= this.frameSize) {
        let sumSq = 0;
        const out = new ArrayBuffer(this.frameSize * 2);
        const view = new DataView(out);
        for (let i = 0; i < this.frameSize; i++) {
          const s = this.buffer[i];
          sumSq += s * s;
          const c = Math.max(-1, Math.min(1, s));
          view.setInt16(i * 2, c < 0 ? Math.round(c * 32768) : Math.round(c * 32767), true);
        }
        const rms = Math.sqrt(sumSq / this.frameSize);
        this.port.postMessage({ pcm: out, rms }, [out]);
        this.writeIdx = 0;
      }
      pos += this.ratio;
    }
    this.readPos = pos - ch.length;
    return true;
  }
}

registerProcessor("vrm-voice-capture", VoiceCaptureProcessor);
