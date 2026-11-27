import { describe, expect, test } from "bun:test";
import {
  computeRmsFloat32,
  decodePcm16,
  encodePcm16,
  resampleLinear,
  VOICE_FRAME_BYTES,
  VOICE_FRAME_SAMPLES,
} from "./voiceCodec";

describe("Voice PCM16 codec & resampler", () => {
  test("encodes and decodes 20ms 16kHz PCM16 frame cleanly", () => {
    const src = new Float32Array(VOICE_FRAME_SAMPLES);
    for (let i = 0; i < src.length; i++) {
      src[i] = Math.sin((2 * Math.PI * 440 * i) / 16000) * 0.5;
    }
    const bytes = encodePcm16(src);
    expect(bytes.byteLength).toBe(VOICE_FRAME_BYTES);

    const { samples, rms } = decodePcm16(bytes);
    expect(samples.length).toBe(VOICE_FRAME_SAMPLES);
    expect(samples[10]).toBeCloseTo(src[10], 3);
    expect(rms).toBeCloseTo(computeRmsFloat32(src), 3);
  });

  test("downsamples 48kHz to 16kHz at 3:1 ratio", () => {
    const src = new Float32Array(960).fill(0.25);
    const dst = resampleLinear(src, 48000, 16000);
    expect(dst.length).toBe(320);
    expect(dst[0]).toBeCloseTo(0.25, 5);
    expect(dst[319]).toBeCloseTo(0.25, 5);
  });
});
