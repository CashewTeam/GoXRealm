export type BotMotionMode = "idle" | "move_to" | "follow" | "look_at" | "joystick";

export interface BotMoveCommand {
  mode: "move_to" | "follow" | "look_at" | "stop";
  x?: number;
  z?: number;
  playerId?: number;
  distance?: number;
  yaw?: number;
  pitch?: number;
  sprint?: boolean;
}

export interface BotJoystickInput {
  moveX: number;
  moveZ: number;
  yaw?: number;
  pitch?: number;
  sprint?: boolean;
  ttlMs?: number;
}

export interface BotControllerState {
  mode: BotMotionMode;
  paused: boolean;
  targetPos?: [number, number];
  targetPlayerId?: number;
  followDistance?: number;
  sprint: boolean;
  arrived: boolean;
}

export interface BotVec3 {
  x: number;
  y: number;
  z: number;
}

export interface BotMotionContext {
  localPos: BotVec3;
  localYaw: number;
  eyeHeight?: number;
  getPlayerPos: (playerId: number) => BotVec3 | null;
}

export interface BotMotionOutput {
  worldMoveX: number;
  worldMoveZ: number;
  speedMultiplier: number;
  sprint: boolean;
  targetBodyYaw: number | null;
  targetCamYaw: number | null;
  targetLookPitch: number | null;
  arrived: boolean;
}

function clamp(v: number, min: number, max: number): number {
  return v < min ? min : v > max ? max : v;
}

export function normalizeAngle(rad: number): number {
  let a = rad;
  while (a > Math.PI) a -= Math.PI * 2;
  while (a < -Math.PI) a += Math.PI * 2;
  return a;
}

export function lerpAngle(current: number, target: number, alpha: number): number {
  const diff = normalizeAngle(target - current);
  return normalizeAngle(current + diff * alpha);
}

/**
 * Pure TypeScript motion controller for AI Bot navigation, player following,
 * head/body gaze tracking, and high-frequency joystick streaming.
 */
export class BotController {
  private static readonly ARRIVAL_STOP_RADIUS = 0.12;
  private static readonly ARRIVAL_SLOW_RADIUS = 0.85;
  private static readonly FOLLOW_HYSTERESIS = 0.18;

  private mode: BotMotionMode = "idle";
  private paused = false;
  private targetX = 0;
  private targetZ = 0;
  private targetPlayerId = 0;
  private followDistance = 1.6;
  private explicitYaw: number | null = null;
  private explicitPitch: number | null = null;
  private sprint = false;
  private arrived = true;

  private joyX = 0;
  private joyZ = 0;
  private joyYaw: number | null = null;
  private joyPitch: number | null = null;
  private joyTtlRemaining = 0;

  public setPaused(paused: boolean): void {
    this.paused = paused;
  }

  public isPaused(): boolean {
    return this.paused;
  }

  public stop(): BotControllerState {
    this.mode = "idle";
    this.targetPlayerId = 0;
    this.explicitYaw = null;
    this.explicitPitch = null;
    this.sprint = false;
    this.arrived = true;
    this.joyX = 0;
    this.joyZ = 0;
    this.joyYaw = null;
    this.joyPitch = null;
    this.joyTtlRemaining = 0;
    return this.getState();
  }

  public setCommand(cmd: BotMoveCommand): BotControllerState {
    if (cmd.mode === "stop") {
      return this.stop();
    }

    this.joyX = 0;
    this.joyZ = 0;
    this.joyYaw = null;
    this.joyPitch = null;
    this.joyTtlRemaining = 0;

    if (cmd.mode === "move_to") {
      this.mode = "move_to";
      this.targetX = Number.isFinite(cmd.x) ? Number(cmd.x) : 0;
      this.targetZ = Number.isFinite(cmd.z) ? Number(cmd.z) : 0;
      this.targetPlayerId = 0;
      this.explicitYaw = typeof cmd.yaw === "number" && Number.isFinite(cmd.yaw) ? cmd.yaw : null;
      this.explicitPitch =
        typeof cmd.pitch === "number" && Number.isFinite(cmd.pitch) ? clamp(cmd.pitch, -1.2, 1.2) : null;
      this.sprint = Boolean(cmd.sprint);
      this.arrived = false;
      return this.getState();
    }

    if (cmd.mode === "follow") {
      this.mode = "follow";
      this.targetPlayerId = typeof cmd.playerId === "number" && cmd.playerId > 0 ? Math.floor(cmd.playerId) : 0;
      this.followDistance =
        typeof cmd.distance === "number" && Number.isFinite(cmd.distance)
          ? clamp(cmd.distance, 0.5, 10.0)
          : 1.6;
      this.explicitYaw = null;
      this.explicitPitch = null;
      this.sprint = Boolean(cmd.sprint);
      this.arrived = false;
      return this.getState();
    }

    // look_at
    this.mode = "look_at";
    this.targetPlayerId = typeof cmd.playerId === "number" && cmd.playerId > 0 ? Math.floor(cmd.playerId) : 0;
    this.targetX = Number.isFinite(cmd.x) ? Number(cmd.x) : 0;
    this.targetZ = Number.isFinite(cmd.z) ? Number(cmd.z) : 0;
    this.explicitYaw = typeof cmd.yaw === "number" && Number.isFinite(cmd.yaw) ? cmd.yaw : null;
    this.explicitPitch =
      typeof cmd.pitch === "number" && Number.isFinite(cmd.pitch) ? clamp(cmd.pitch, -1.2, 1.2) : null;
    this.sprint = false;
    this.arrived = true;
    return this.getState();
  }

  public pushJoystick(input: BotJoystickInput): void {
    const rawX = Number.isFinite(input.moveX) ? input.moveX : 0;
    const rawZ = Number.isFinite(input.moveZ) ? input.moveZ : 0;
    const mag = Math.hypot(rawX, rawZ);
    if (mag > 1) {
      this.joyX = rawX / mag;
      this.joyZ = rawZ / mag;
    } else {
      this.joyX = clamp(rawX, -1, 1);
      this.joyZ = clamp(rawZ, -1, 1);
    }
    this.joyYaw = typeof input.yaw === "number" && Number.isFinite(input.yaw) ? input.yaw : null;
    this.joyPitch =
      typeof input.pitch === "number" && Number.isFinite(input.pitch) ? clamp(input.pitch, -1.2, 1.2) : null;
    this.sprint = Boolean(input.sprint);
    this.joyTtlRemaining = clamp((input.ttlMs ?? 350) / 1000, 0.05, 2.0);
    this.mode = "joystick";
    this.arrived = false;
  }

  public getState(): BotControllerState {
    const st: BotControllerState = {
      mode: this.mode,
      paused: this.paused,
      sprint: this.sprint,
      arrived: this.arrived,
    };
    if (this.mode === "move_to" || (this.mode === "look_at" && this.targetPlayerId === 0 && this.explicitYaw === null)) {
      st.targetPos = [this.targetX, this.targetZ];
    }
    if (this.targetPlayerId > 0) {
      st.targetPlayerId = this.targetPlayerId;
    }
    if (this.mode === "follow") {
      st.followDistance = this.followDistance;
    }
    return st;
  }

  public step(dt: number, ctx: BotMotionContext): BotMotionOutput {
    const idleOutput: BotMotionOutput = {
      worldMoveX: 0,
      worldMoveZ: 0,
      speedMultiplier: 0,
      sprint: false,
      targetBodyYaw: null,
      targetCamYaw: null,
      targetLookPitch: null,
      arrived: this.arrived,
    };
    if (this.paused || this.mode === "idle") {
      return idleOutput;
    }

    const safeDt = Math.max(0, Math.min(dt, 0.2));
    const eyeY = ctx.localPos.y + (ctx.eyeHeight ?? 1.5);

    if (this.mode === "move_to") {
      const dx = this.targetX - ctx.localPos.x;
      const dz = this.targetZ - ctx.localPos.z;
      const dist = Math.hypot(dx, dz);
      if (dist <= BotController.ARRIVAL_STOP_RADIUS) {
        const finalYaw = this.explicitYaw;
        const finalPitch = this.explicitPitch;
        this.mode = "idle";
        this.sprint = false;
        this.arrived = true;
        return {
          worldMoveX: 0,
          worldMoveZ: 0,
          speedMultiplier: 0,
          sprint: false,
          targetBodyYaw: finalYaw,
          targetCamYaw: finalYaw !== null ? normalizeAngle(finalYaw + Math.PI) : null,
          targetLookPitch: finalPitch,
          arrived: true,
        };
      }

      const dirX = dx / dist;
      const dirZ = dz / dist;
      const speedMultiplier =
        dist < BotController.ARRIVAL_SLOW_RADIUS
          ? clamp(dist / BotController.ARRIVAL_SLOW_RADIUS, 0.25, 1.0)
          : 1.0;
      const bodyYaw = Math.atan2(dirX, dirZ);
      return {
        worldMoveX: dirX,
        worldMoveZ: dirZ,
        speedMultiplier,
        sprint: this.sprint && dist > BotController.ARRIVAL_SLOW_RADIUS,
        targetBodyYaw: bodyYaw,
        targetCamYaw: normalizeAngle(bodyYaw + Math.PI),
        targetLookPitch: this.explicitPitch,
        arrived: false,
      };
    }

    if (this.mode === "follow") {
      const target = this.targetPlayerId > 0 ? ctx.getPlayerPos(this.targetPlayerId) : null;
      if (!target) {
        return idleOutput;
      }
      const dx = target.x - ctx.localPos.x;
      const dz = target.z - ctx.localPos.z;
      const dist = Math.hypot(dx, dz);
      const faceYaw = dist > 1e-3 ? Math.atan2(dx, dz) : ctx.localYaw;
      const targetHeadY = target.y + 1.48;
      const lookPitch = clamp(-Math.atan2(targetHeadY - eyeY, Math.max(0.25, dist)), -1.2, 1.2);

      if (dist <= this.followDistance + BotController.FOLLOW_HYSTERESIS) {
        this.arrived = true;
        return {
          worldMoveX: 0,
          worldMoveZ: 0,
          speedMultiplier: 0,
          sprint: false,
          targetBodyYaw: faceYaw,
          targetCamYaw: normalizeAngle(faceYaw + Math.PI),
          targetLookPitch: lookPitch,
          arrived: true,
        };
      }

      this.arrived = false;
      const remaining = dist - this.followDistance;
      const speedMultiplier =
        remaining < BotController.ARRIVAL_SLOW_RADIUS
          ? clamp(remaining / BotController.ARRIVAL_SLOW_RADIUS, 0.3, 1.0)
          : 1.0;
      const shouldSprint = this.sprint || remaining > 3.0;
      return {
        worldMoveX: dx / dist,
        worldMoveZ: dz / dist,
        speedMultiplier,
        sprint: shouldSprint,
        targetBodyYaw: faceYaw,
        targetCamYaw: normalizeAngle(faceYaw + Math.PI),
        targetLookPitch: lookPitch,
        arrived: false,
      };
    }

    if (this.mode === "look_at") {
      if (this.targetPlayerId > 0) {
        const target = ctx.getPlayerPos(this.targetPlayerId);
        if (!target) {
          return idleOutput;
        }
        const dx = target.x - ctx.localPos.x;
        const dz = target.z - ctx.localPos.z;
        const dist = Math.hypot(dx, dz);
        const bodyYaw = dist > 1e-3 ? Math.atan2(dx, dz) : ctx.localYaw;
        const targetHeadY = target.y + 1.48;
        const lookPitch = clamp(-Math.atan2(targetHeadY - eyeY, Math.max(0.25, dist)), -1.2, 1.2);
        return {
          worldMoveX: 0,
          worldMoveZ: 0,
          speedMultiplier: 0,
          sprint: false,
          targetBodyYaw: bodyYaw,
          targetCamYaw: normalizeAngle(bodyYaw + Math.PI),
          targetLookPitch: lookPitch,
          arrived: true,
        };
      }

      if (this.explicitYaw !== null || this.explicitPitch !== null) {
        const yaw = this.explicitYaw;
        return {
          worldMoveX: 0,
          worldMoveZ: 0,
          speedMultiplier: 0,
          sprint: false,
          targetBodyYaw: yaw,
          targetCamYaw: yaw !== null ? normalizeAngle(yaw + Math.PI) : null,
          targetLookPitch: this.explicitPitch,
          arrived: true,
        };
      }

      const dx = this.targetX - ctx.localPos.x;
      const dz = this.targetZ - ctx.localPos.z;
      const dist = Math.hypot(dx, dz);
      const bodyYaw = dist > 1e-3 ? Math.atan2(dx, dz) : ctx.localYaw;
      return {
        worldMoveX: 0,
        worldMoveZ: 0,
        speedMultiplier: 0,
        sprint: false,
        targetBodyYaw: bodyYaw,
        targetCamYaw: normalizeAngle(bodyYaw + Math.PI),
        targetLookPitch: this.explicitPitch ?? 0,
        arrived: true,
      };
    }

    // joystick continuous input with safety TTL expiry
    this.joyTtlRemaining -= safeDt;
    if (this.joyTtlRemaining <= 0) {
      this.stop();
      return {
        ...idleOutput,
        arrived: true,
      };
    }

    const baseYaw = this.joyYaw ?? ctx.localYaw;
    // Character local forward (+Z in VRM) is (sin(yaw), cos(yaw)), local right relative to forward is (-cos(yaw), sin(yaw)) or screen-right (+X)
    const fwdX = Math.sin(baseYaw);
    const fwdZ = Math.cos(baseYaw);
    const rightX = Math.cos(baseYaw);
    const rightZ = -Math.sin(baseYaw);
    const wx = fwdX * this.joyZ + rightX * this.joyX;
    const wz = fwdZ * this.joyZ + rightZ * this.joyX;
    const wMag = Math.hypot(wx, wz);

    return {
      worldMoveX: wMag > 1e-4 ? wx / Math.max(1, wMag) : 0,
      worldMoveZ: wMag > 1e-4 ? wz / Math.max(1, wMag) : 0,
      speedMultiplier: clamp(Math.hypot(this.joyX, this.joyZ), 0, 1),
      sprint: this.sprint,
      targetBodyYaw: this.joyYaw ?? (wMag > 0.15 ? Math.atan2(wx, wz) : null),
      targetCamYaw: this.joyYaw !== null ? normalizeAngle(this.joyYaw + Math.PI) : null,
      targetLookPitch: this.joyPitch,
      arrived: false,
    };
  }
}

interface ExpressionTrack {
  target: number;
  current: number;
  holdRemaining: number; // Infinity for persistent until cleared/overwritten
  fadeSec: number;
  phase: "in" | "hold" | "out";
}

/**
 * Automated expression fade-in / hold / fade-out mixer for Bot expression commands.
 */
export class BotExpressionMixer {
  private tracks = new Map<string, ExpressionTrack>();

  public setExpressions(
    blends: Record<string, number>,
    durationMs = 0,
    fadeMs = 250
  ): Record<string, number> {
    const fadeSec = clamp(Number.isFinite(fadeMs) ? fadeMs : 250, 0, 5000) / 1000;
    const holdSec = durationMs > 0 && Number.isFinite(durationMs) ? durationMs / 1000 : Infinity;

    const cleanBlends = new Map<string, number>();
    for (const [k, rawVal] of Object.entries(blends)) {
      const name = k.trim();
      if (!name || typeof rawVal !== "number" || !Number.isFinite(rawVal)) continue;
      const val = clamp(rawVal, 0, 1);
      if (val > 0.001) {
        cleanBlends.set(name, val);
      }
    }

    // Empty blends resets active automated expressions smoothly (or immediately if fadeSec == 0)
    if (cleanBlends.size === 0) {
      if (fadeSec <= 0.001) {
        for (const t of this.tracks.values()) {
          t.target = 0;
          t.current = 0;
          t.phase = "out";
        }
        return {};
      }
      for (const t of this.tracks.values()) {
        t.target = 0;
        t.fadeSec = fadeSec;
        t.phase = "out";
      }
      return this.getActiveSnapshot();
    }

    // Fade out existing expressions omitted from the new blend set
    for (const [name, t] of this.tracks.entries()) {
      if (!cleanBlends.has(name)) {
        t.target = 0;
        t.fadeSec = fadeSec;
        t.phase = "out";
      }
    }

    for (const [name, target] of cleanBlends.entries()) {
      const prev = this.tracks.get(name);
      const startCurrent = prev ? prev.current : 0;
      const immediate = fadeSec <= 0.001;
      this.tracks.set(name, {
        target,
        current: immediate ? target : startCurrent,
        holdRemaining: holdSec,
        fadeSec,
        phase: immediate ? "hold" : "in",
      });
    }

    return this.getActiveSnapshot();
  }

  public update(dt: number): { values: Map<string, number>; cleared: string[] } {
    const safeDt = Math.max(0, Math.min(dt, 0.2));
    const values = new Map<string, number>();
    const cleared: string[] = [];

    for (const [name, t] of this.tracks.entries()) {
      const stepRate = t.fadeSec > 0.001 ? safeDt / t.fadeSec : 1;

      if (t.phase === "in") {
        if (t.fadeSec <= 0.001) {
          t.current = t.target;
          t.phase = "hold";
        } else {
          const delta = (t.target - t.current) * clamp(stepRate * 2.2, 0, 1);
          t.current += delta;
          if (Math.abs(t.target - t.current) <= 0.015) {
            t.current = t.target;
            t.phase = "hold";
          }
        }
      }

      if (t.phase === "hold") {
        t.current = t.target;
        if (Number.isFinite(t.holdRemaining)) {
          t.holdRemaining -= safeDt;
          if (t.holdRemaining <= 0) {
            t.target = 0;
            t.phase = "out";
          }
        }
      }

      if (t.phase === "out") {
        if (t.fadeSec <= 0.001) {
          t.current = 0;
        } else {
          t.current = Math.max(0, t.current - Math.max(0.25, t.current) * stepRate * 2.0);
        }
        if (t.current <= 0.005) {
          this.tracks.delete(name);
          cleared.push(name);
          continue;
        }
      }

      values.set(name, clamp(t.current, 0, 1));
    }

    return { values, cleared };
  }

  public getActiveSnapshot(): Record<string, number> {
    const out: Record<string, number> = {};
    for (const [name, t] of this.tracks.entries()) {
      if (t.phase !== "out" || t.current > 0.005) {
        out[name] = Number((t.phase === "out" ? t.current : t.target).toFixed(3));
      }
    }
    return out;
  }

  public clear(): string[] {
    const names = Array.from(this.tracks.keys());
    this.tracks.clear();
    return names;
  }
}
