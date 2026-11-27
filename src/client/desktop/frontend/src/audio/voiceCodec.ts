export const VOICE_SAMPLE_RATE = 16000;
export const VOICE_FRAME_SAMPLES = 320; // 20ms @ 16kHz
export const VOICE_FRAME_BYTES = VOICE_FRAME_SAMPLES * 2; // 640 bytes PCM16 LE

/**
 * Computes root-mean-square amplitude in [0, 1] for a Float32 audio slice.
 */
export function computeRmsFloat32(samples: Float32Array): number {
  if (samples.length === 0) return 0;
  let sum = 0;
  for (let i = 0; i < samples.length; i++) {
    const s = samples[i];
    sum += s * s;
  }
  return Math.sqrt(sum / samples.length);
}

/**
 * Encodes Float32 samples [-1, 1] into little-endian signed 16-bit PCM bytes.
 */
export function encodePcm16(samples: Float32Array): Uint8Array {
  const buf = new ArrayBuffer(samples.length * 2);
  const view = new DataView(buf);
  for (let i = 0; i < samples.length; i++) {
    const clamped = Math.max(-1, Math.min(1, samples[i]));
    const intVal = clamped < 0 ? Math.round(clamped * 32768) : Math.round(clamped * 32767);
    view.setInt16(i * 2, intVal, true);
  }
  return new Uint8Array(buf);
}

/**
 * Decodes little-endian signed 16-bit PCM bytes into Float32 samples [-1, 1]
 * and returns both the decoded samples and their RMS energy.
 */
export function decodePcm16(bytes: Uint8Array): { samples: Float32Array<ArrayBuffer>; rms: number } {
  const count = Math.floor(bytes.byteLength / 2);
  const samples = new Float32Array(new ArrayBuffer(count * 4));
  const view = new DataView(bytes.buffer, bytes.byteOffset, count * 2);
  let sumSq = 0;
  for (let i = 0; i < count; i++) {
    const f = view.getInt16(i * 2, true) / 32768;
    samples[i] = f;
    sumSq += f * f;
  }
  return {
    samples,
    rms: count > 0 ? Math.sqrt(sumSq / count) : 0,
  };
}

/**
 * Resamples mono Float32 audio from srcRate to dstRate via linear interpolation.
 */
export function resampleLinear(input: Float32Array, srcRate: number, dstRate: number): Float32Array {
  if (srcRate === dstRate || input.length === 0) {
    return new Float32Array(input);
  }
  const ratio = srcRate / dstRate;
  const outLen = Math.max(1, Math.floor(input.length / ratio));
  const out = new Float32Array(outLen);
  for (let i = 0; i < outLen; i++) {
    const pos = i * ratio;
    const idx = Math.floor(pos);
    const frac = pos - idx;
    const s0 = input[idx] ?? 0;
    const s1 = input[Math.min(idx + 1, input.length - 1)] ?? s0;
    out[i] = s0 + (s1 - s0) * frac;
  }
  return out;
}
