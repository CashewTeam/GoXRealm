import * as THREE from "three";
import { FLAG_VOICE_PCM16 } from "../bridge/protocol";
import { decodePcm16, VOICE_FRAME_SAMPLES, VOICE_SAMPLE_RATE } from "./voiceCodec";

export type VoiceMode = "vad" | "ptt";

export interface VoiceCallbacks {
  onSendVoiceFrame: (codecFlag: number, payload: Uint8Array) => void;
  onLocalActivity?: (rms: number, transmitting: boolean) => void;
}

interface RemoteAudioChannel {
  positional: THREE.PositionalAudio;
  nextPlayTime: number;
  lastVoiceAt: number;
}

/**
 * Normalizes browser/WebView microphone & AudioWorklet errors into user-facing Chinese messages.
 */
export function formatMicCaptureError(err: unknown): Error {
  const name =
    err && typeof err === "object" && "name" in err && typeof (err as { name?: unknown }).name === "string"
      ? (err as { name: string }).name
      : "";
  const message =
    err instanceof Error
      ? err.message
      : err && typeof err === "object" && "message" in err && typeof (err as { message?: unknown }).message === "string"
        ? (err as { message: string }).message
        : String(err ?? "未知音频采集错误");

  switch (name) {
    case "NotAllowedError":
    case "PermissionDeniedError":
      return new Error("麦克风权限被拒绝，请在系统隐私设置中允许应用访问麦克风");
    case "NotFoundError":
    case "DevicesNotFoundError":
      return new Error("未检测到可用的麦克风设备");
    case "NotReadableError":
    case "TrackStartError":
      return new Error("麦克风正被其他应用占用或无法打开");
    case "SecurityError":
      return new Error("当前运行环境限制了音频采集或 AudioWorklet 加载");
    default:
      return err instanceof Error ? err : new Error(message || "打开麦克风失败");
  }
}

/**
 * VoiceManager owns the Three.js AudioListener, microphone capture via AudioWorklet + VAD/PTT,
 * and per-remote-player 3D HRTF PositionalAudio playback with jitter buffering.
 */
export class VoiceManager {
  public readonly listener: THREE.AudioListener;
  private callbacks: VoiceCallbacks;

  private micActive = false;
  private muted = false;
  private outputMuted = false;
  private mode: VoiceMode = "vad";
  private pttPressed = false;
  private vadThreshold = 0.018;
  private vadHangoverFrames = 0;
  private loopbackTest = false;
  private selectedDeviceId = "";

  private stream: MediaStream | null = null;
  private sourceNode: MediaStreamAudioSourceNode | null = null;
  private workletNode: AudioWorkletNode | null = null;
  private silentGain: GainNode | null = null;
  private workletLoaded = false;

  private remotes = new Map<number, RemoteAudioChannel>();
  private loopbackNextTime = 0;

  constructor(callbacks: VoiceCallbacks) {
    this.callbacks = callbacks;
    this.listener = new THREE.AudioListener();
  }

  public get isMicActive(): boolean {
    return this.micActive;
  }

  public get isMuted(): boolean {
    return this.muted;
  }

  public get voiceMode(): VoiceMode {
    return this.mode;
  }

  public setMuted(muted: boolean): void {
    this.muted = muted;
    if (muted) {
      this.vadHangoverFrames = 0;
      this.callbacks.onLocalActivity?.(0, false);
    }
  }

  public get isOutputMuted(): boolean {
    return this.outputMuted;
  }

  /**
   * Mutes or unmutes local speaker output on AudioListener while keeping
   * handleRemoteVoice() RMS calculation active so VRM lip-sync works in headless/Bot mode.
   */
  public setOutputMuted(muted: boolean): void {
    this.outputMuted = muted;
    this.listener.setMasterVolume(muted ? 0 : 1);
  }

  public setMode(mode: VoiceMode): void {
    this.mode = mode;
    this.vadHangoverFrames = 0;
  }

  public setPttPressed(pressed: boolean): void {
    this.pttPressed = pressed;
  }

  public setVadThreshold(threshold: number): void {
    this.vadThreshold = Math.max(0.002, Math.min(0.2, threshold));
  }

  public get currentVadThreshold(): number {
    return this.vadThreshold;
  }

  public get vadHangoverRemaining(): number {
    return this.vadHangoverFrames;
  }

  public setLoopbackTest(enabled: boolean): void {
    this.loopbackTest = enabled;
    this.loopbackNextTime = 0;
  }

  public get inputDeviceId(): string {
    return this.selectedDeviceId;
  }

  public async listInputDevices(): Promise<MediaDeviceInfo[]> {
    if (!navigator.mediaDevices || !navigator.mediaDevices.enumerateDevices) {
      return [];
    }
    const devices = await navigator.mediaDevices.enumerateDevices();
    return devices.filter((d) => d.kind === "audioinput");
  }

  /**
   * Chromium/WebView2 hides real audio device IDs and labels until getUserMedia has been
   * granted at least once. Calling this briefly probes permission and immediately releases
   * the track so all Windows microphones appear in the dropdown before opening the mic.
   */
  public async listInputDevicesWithPermission(): Promise<MediaDeviceInfo[]> {
    let inputs = await this.listInputDevices();
    const hasLabels = inputs.some((d) => Boolean(d.deviceId) && Boolean(d.label));
    if (!hasLabels && navigator.mediaDevices && navigator.mediaDevices.getUserMedia) {
      const probe = await navigator.mediaDevices.getUserMedia({ audio: true, video: false });
      for (const track of probe.getTracks()) {
        track.stop();
      }
      inputs = await this.listInputDevices();
    }
    return inputs;
  }

  public async setInputDevice(deviceId: string): Promise<void> {
    if (this.selectedDeviceId === deviceId) return;
    this.selectedDeviceId = deviceId;
    if (this.micActive) {
      this.stopMic();
      await this.startMic();
    }
  }

  public async resumeAudioContext(): Promise<void> {
    if (this.listener.context.state === "suspended") {
      await this.listener.context.resume();
    }
  }

  public async startMic(): Promise<void> {
    if (this.micActive) return;
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
      throw new Error("当前环境不支持麦克风采集 (getUserMedia 不可用)");
    }

    await this.resumeAudioContext();
    const ctx = this.listener.context;

    const baseAudioConstraints: MediaTrackConstraints = {
      channelCount: 1,
      echoCancellation: true,
      noiseSuppression: true,
      autoGainControl: true,
    };

    let stream: MediaStream;
    try {
      if (this.selectedDeviceId) {
        try {
          stream = await navigator.mediaDevices.getUserMedia({
            audio: { ...baseAudioConstraints, deviceId: { exact: this.selectedDeviceId } },
            video: false,
          });
        } catch {
          // Selected device may have been unplugged; fall back to system default.
          this.selectedDeviceId = "";
          stream = await navigator.mediaDevices.getUserMedia({
            audio: baseAudioConstraints,
            video: false,
          });
        }
      } else {
        stream = await navigator.mediaDevices.getUserMedia({
          audio: baseAudioConstraints,
          video: false,
        });
      }
    } catch (err) {
      throw formatMicCaptureError(err);
    }

    let source: MediaStreamAudioSourceNode;
    let worklet: AudioWorkletNode;
    let sink: GainNode;
    try {
      if (!ctx.audioWorklet || typeof ctx.audioWorklet.addModule !== "function") {
        throw new Error("当前运行环境不支持 AudioWorklet 语音采集");
      }
      if (!this.workletLoaded) {
        const workletUrl = new URL("./voice-capture-worklet.js", window.location.href).href;
        await ctx.audioWorklet.addModule(workletUrl);
        this.workletLoaded = true;
      }

      source = ctx.createMediaStreamSource(stream);
      worklet = new AudioWorkletNode(ctx, "vrm-voice-capture", {
        processorOptions: {
          targetRate: VOICE_SAMPLE_RATE,
          frameSize: VOICE_FRAME_SAMPLES,
        },
      });
      // Connect worklet through a 0-gain sink so Web Audio keeps pulling frames without echoing locally.
      sink = ctx.createGain();
      sink.gain.value = 0;
    } catch (err) {
      for (const track of stream.getTracks()) {
        track.stop();
      }
      throw formatMicCaptureError(err);
    }

    worklet.port.onmessage = (ev: MessageEvent<{ pcm: ArrayBuffer; rms: number }>) => {
      if (!this.micActive) return;
      const { pcm, rms } = ev.data;

      let shouldSend = false;
      if (!this.muted) {
        if (this.mode === "ptt") {
          shouldSend = this.pttPressed;
        } else {
          if (rms >= this.vadThreshold) {
            this.vadHangoverFrames = 12; // ~240ms hangover tail
          }
          if (this.vadHangoverFrames > 0) {
            this.vadHangoverFrames--;
            shouldSend = true;
          }
        }
      }

      this.callbacks.onLocalActivity?.(this.muted ? 0 : rms, shouldSend);

      if (shouldSend) {
        const bytes = new Uint8Array(pcm);
        this.callbacks.onSendVoiceFrame(FLAG_VOICE_PCM16, bytes);
        if (this.loopbackTest) {
          this.playLocalLoopback(bytes);
        }
      }
    };

    source.connect(worklet);
    worklet.connect(sink);
    sink.connect(ctx.destination);

    this.stream = stream;
    this.sourceNode = source;
    this.workletNode = worklet;
    this.silentGain = sink;
    this.micActive = true;
    this.vadHangoverFrames = 0;
  }

  public stopMic(): void {
    this.micActive = false;
    this.vadHangoverFrames = 0;
    if (this.workletNode) {
      this.workletNode.port.onmessage = null;
      this.workletNode.disconnect();
      this.workletNode = null;
    }
    if (this.sourceNode) {
      this.sourceNode.disconnect();
      this.sourceNode = null;
    }
    if (this.silentGain) {
      this.silentGain.disconnect();
      this.silentGain = null;
    }
    if (this.stream) {
      for (const track of this.stream.getTracks()) {
        track.stop();
      }
      this.stream = null;
    }
    this.callbacks.onLocalActivity?.(0, false);
  }

  /**
   * Creates a 3D HRTF PositionalAudio node to attach to a remote player's head/root group.
   */
  public createRemoteChannel(playerId: number): THREE.PositionalAudio {
    this.removeRemoteChannel(playerId);
    const positional = new THREE.PositionalAudio(this.listener);
    positional.panner.panningModel = "HRTF";
    positional.panner.distanceModel = "inverse";
    positional.setRefDistance(2.0);
    positional.setRolloffFactor(1.35);
    positional.setMaxDistance(35.0);
    positional.setVolume(1.0);

    this.remotes.set(playerId, {
      positional,
      nextPlayTime: 0,
      lastVoiceAt: 0,
    });
    return positional;
  }

  public removeRemoteChannel(playerId: number): void {
    const ch = this.remotes.get(playerId);
    if (ch) {
      ch.positional.disconnect();
      this.remotes.delete(playerId);
    }
  }

  /**
   * Schedules an incoming remote PCM16 voice packet into that player's 3D PositionalAudio node.
   * Returns RMS amplitude in [0, 1] for lip-sync and speaking indicators.
   */
  public handleRemoteVoice(playerId: number, flags: number, audioBytes: Uint8Array): number {
    if ((flags & 0x000f) !== FLAG_VOICE_PCM16 || audioBytes.byteLength < 2) {
      return 0;
    }
    const ch = this.remotes.get(playerId);
    if (!ch) return 0;

    const ctx = this.listener.context;
    if (ctx.state === "suspended") {
      void ctx.resume();
    }

    const { samples, rms } = decodePcm16(audioBytes);
    if (samples.length === 0) return 0;

    const now = ctx.currentTime;
    const isFreshBurst = ch.nextPlayTime < now + 0.01;
    if (isFreshBurst) {
      // 60ms adaptive jitter cushion on speech onset / underrun
      ch.nextPlayTime = now + 0.06;
      // Short 1ms fade-in prevents audible clicks on burst onset
      const fadeSamples = Math.min(16, samples.length);
      for (let i = 0; i < fadeSamples; i++) {
        samples[i] *= i / fadeSamples;
      }
    } else if (ch.nextPlayTime > now + 0.28) {
      // Prevent runaway latency buildup
      ch.nextPlayTime = now + 0.08;
    }

    const audioBuf = ctx.createBuffer(1, samples.length, VOICE_SAMPLE_RATE);
    audioBuf.copyToChannel(samples, 0);

    const src = ctx.createBufferSource();
    src.buffer = audioBuf;
    // Route directly into PositionalAudio.gain -> panner (HRTF 3D) -> AudioListener
    src.connect(ch.positional.gain);
    src.start(ch.nextPlayTime);

    ch.nextPlayTime += audioBuf.duration;
    ch.lastVoiceAt = performance.now();
    return rms;
  }

  private playLocalLoopback(audioBytes: Uint8Array): void {
    const ctx = this.listener.context;
    const { samples } = decodePcm16(audioBytes);
    if (samples.length === 0) return;

    const now = ctx.currentTime;
    if (this.loopbackNextTime < now + 0.01 || this.loopbackNextTime > now + 0.28) {
      this.loopbackNextTime = now + 0.06;
    }
    const audioBuf = ctx.createBuffer(1, samples.length, VOICE_SAMPLE_RATE);
    audioBuf.copyToChannel(samples, 0);
    const src = ctx.createBufferSource();
    src.buffer = audioBuf;
    src.connect(ctx.destination);
    src.start(this.loopbackNextTime);
    this.loopbackNextTime += audioBuf.duration;
  }
}
