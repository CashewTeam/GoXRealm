import { BotNavWorld, findNavPath } from "./BotPathfinder";

export type BotMotionMode = "idle" | "move_to" | "follow" | "look_at" | "joystick";

export interface BotMoveCommand {
  mode: "move_to" | "follow" | "look_at" | "stop";
  x?: number;
  z?: number;
  playerId?: number;
  distance?: number;
  teleportDistance?: number;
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
  teleportDistance?: number;
  waypointCount?: number;
  pathBlocked?: boolean;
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
  postureHeight?: number;
  navWorld?: BotNavWorld;
  getPlayerPos: (playerId: number) => BotVec3 | null;
}

export interface BotTeleportTarget {
  x: number;
  y: number;
  z: number;
  yaw: number;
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
  teleportTo?: BotTeleportTarget | null;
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
  private static readonly WAYPOINT_REACH_RADIUS = 0.30;
  private static readonly REPLAN_GOAL_SHIFT = 0.65;
  private static readonly REPLAN_COOLDOWN_SEC = 0.45;
  private static readonly TELEPORT_COOLDOWN_SEC = 1.5;

  private mode: BotMotionMode = "idle";
  private paused = false;
  private targetX = 0;
  private targetZ = 0;
  private targetPlayerId = 0;
  private followDistance = 1.6;
  private teleportDistance: number | null = null;
  private explicitYaw: number | null = null;
  private explicitPitch: number | null = null;
  private sprint = false;
  private arrived = true;

  private waypoints: BotVec3[] = [];
  private waypointIndex = 0;
  private replanCooldown = 0;
  private lastPlannedGoal: BotVec3 | null = null;
  private lastGeometryVersion = -1;
  private pathBlocked = false;
  private stuckTimer = 0;
  private lastProgressPos: BotVec3 | null = null;
  private teleportCooldown = 0;

  private joyX = 0;
  private joyZ = 0;
  private joyYaw: number | null = null;
  private joyPitch: number | null = null;
  private joyTtlRemaining = 0;

  private resetNavigationState(): void {
    this.waypoints = [];
    this.waypointIndex = 0;
    this.replanCooldown = 0;
    this.lastPlannedGoal = null;
    this.lastGeometryVersion = -1;
    this.pathBlocked = false;
    this.stuckTimer = 0;
    this.lastProgressPos = null;
  }

  private effectiveTeleportDistance(): number {
    return this.teleportDistance ?? Math.max(this.followDistance + 6.0, 10.0);
  }

  private updateStuckProgress(localPos: BotVec3, dt: number): boolean {
    if (!this.lastProgressPos) {
      this.lastProgressPos = { x: localPos.x, y: localPos.y, z: localPos.z };
      this.stuckTimer = 0;
      return false;
    }
    const movedDist = Math.hypot(
      localPos.x - this.lastProgressPos.x,
      localPos.z - this.lastProgressPos.z
    );
    if (movedDist >= 0.1) {
      this.lastProgressPos = { x: localPos.x, y: localPos.y, z: localPos.z };
      this.stuckTimer = 0;
      return false;
    }
    this.stuckTimer += dt;
    return this.stuckTimer >= 0.7;
  }

  private ensureNavigationPath(
    navWorld: BotNavWorld,
    localPos: BotVec3,
    goal: BotVec3,
    goalRadius: number,
    playerHeight: number,
    forceReplan: boolean
  ): void {
    const geomChanged = navWorld.geometryVersion !== this.lastGeometryVersion;
    const goalShifted =
      !this.lastPlannedGoal ||
      Math.hypot(goal.x - this.lastPlannedGoal.x, goal.z - this.lastPlannedGoal.z) >
        BotController.REPLAN_GOAL_SHIFT ||
      Math.abs(goal.y - this.lastPlannedGoal.y) > 0.6;
    const needsInitial = !this.lastPlannedGoal || (this.waypoints.length === 0 && !this.pathBlocked);
    const shouldReplan =
      needsInitial ||
      geomChanged ||
      (this.replanCooldown <= 0 && (goalShifted || forceReplan || this.pathBlocked));

    if (!shouldReplan) {
      return;
    }

    const res = findNavPath(navWorld, localPos, goal, {
      goalRadius,
      playerHeight,
    });
    this.lastPlannedGoal = { x: goal.x, y: goal.y, z: goal.z };
    this.lastGeometryVersion = navWorld.geometryVersion;
    this.replanCooldown = BotController.REPLAN_COOLDOWN_SEC;

    if (res.reachable && res.waypoints.length > 0) {
      this.waypoints = res.waypoints;
      this.waypointIndex = 0;
      this.pathBlocked = false;
    } else {
      this.waypoints = [];
      this.waypointIndex = 0;
      this.pathBlocked = true;
    }
  }

  private advanceWaypoint(localPos: BotVec3): BotVec3 | null {
    while (this.waypointIndex < this.waypoints.length - 1) {
      const wp = this.waypoints[this.waypointIndex];
      const dXZ = Math.hypot(wp.x - localPos.x, wp.z - localPos.z);
      if (dXZ <= BotController.WAYPOINT_REACH_RADIUS && Math.abs(wp.y - localPos.y) <= 0.85) {
        this.waypointIndex++;
      } else {
        break;
      }
    }
    return this.waypoints[this.waypointIndex] ?? null;
  }

  public setPaused(paused: boolean): void {
    this.paused = paused;
  }

  public isPaused(): boolean {
    return this.paused;
  }

  public stop(): BotControllerState {
    this.mode = "idle";
    this.targetPlayerId = 0;
    this.teleportDistance = null;
    this.explicitYaw = null;
    this.explicitPitch = null;
    this.sprint = false;
    this.arrived = true;
    this.resetNavigationState();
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
    this.resetNavigationState();

    if (cmd.mode === "move_to") {
      this.mode = "move_to";
      this.targetX = Number.isFinite(cmd.x) ? Number(cmd.x) : 0;
      this.targetZ = Number.isFinite(cmd.z) ? Number(cmd.z) : 0;
      this.targetPlayerId = 0;
      this.teleportDistance = null;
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
      this.teleportDistance =
        typeof cmd.teleportDistance === "number" && Number.isFinite(cmd.teleportDistance)
          ? clamp(cmd.teleportDistance, 3.0, 50.0)
          : null;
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
    this.teleportDistance = null;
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
      st.teleportDistance = this.effectiveTeleportDistance();
    }
    if (this.mode === "follow" || this.mode === "move_to") {
      st.waypointCount = this.waypoints.length;
      st.pathBlocked = this.pathBlocked;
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
      teleportTo: null,
    };
    if (this.paused || this.mode === "idle") {
      return idleOutput;
    }

    const safeDt = Math.max(0, Math.min(dt, 0.2));
    this.replanCooldown = Math.max(0, this.replanCooldown - safeDt);
    this.teleportCooldown = Math.max(0, this.teleportCooldown - safeDt);
    const eyeY = ctx.localPos.y + (ctx.eyeHeight ?? 1.5);
    const postureHeight = ctx.postureHeight ?? 1.65;

    if (this.mode === "move_to") {
      const dxGoal = this.targetX - ctx.localPos.x;
      const dzGoal = this.targetZ - ctx.localPos.z;
      const distGoal = Math.hypot(dxGoal, dzGoal);
      if (distGoal <= BotController.ARRIVAL_STOP_RADIUS) {
        const finalYaw = this.explicitYaw;
        const finalPitch = this.explicitPitch;
        this.mode = "idle";
        this.sprint = false;
        this.arrived = true;
        this.resetNavigationState();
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

      let steerX = this.targetX;
      let steerZ = this.targetZ;
      let isFinalLeg = true;

      if (ctx.navWorld) {
        const stuck = this.updateStuckProgress(ctx.localPos, safeDt);
        const goalY = ctx.navWorld.probeGroundY(this.targetX, ctx.localPos.y, this.targetZ);
        this.ensureNavigationPath(
          ctx.navWorld,
          ctx.localPos,
          { x: this.targetX, y: goalY, z: this.targetZ },
          0,
          postureHeight,
          stuck
        );
        const wp = this.advanceWaypoint(ctx.localPos);
        if (wp) {
          steerX = wp.x;
          steerZ = wp.z;
          isFinalLeg = this.waypointIndex >= this.waypoints.length - 1;
        }
      }

      const dx = steerX - ctx.localPos.x;
      const dz = steerZ - ctx.localPos.z;
      const dist = Math.hypot(dx, dz);
      if (dist <= 1e-5) {
        return idleOutput;
      }

      const dirX = dx / dist;
      const dirZ = dz / dist;
      const slowDist = isFinalLeg ? distGoal : dist;
      const speedMultiplier =
        isFinalLeg && slowDist < BotController.ARRIVAL_SLOW_RADIUS
          ? clamp(slowDist / BotController.ARRIVAL_SLOW_RADIUS, 0.25, 1.0)
          : 1.0;
      const bodyYaw = Math.atan2(dirX, dirZ);
      return {
        worldMoveX: dirX,
        worldMoveZ: dirZ,
        speedMultiplier,
        sprint: this.sprint && (!isFinalLeg || slowDist > BotController.ARRIVAL_SLOW_RADIUS),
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
      const dy = target.y - ctx.localPos.y;
      const dz = target.z - ctx.localPos.z;
      const dist = Math.hypot(dx, dz);
      const dist3D = Math.hypot(dx, dy, dz);
      const faceYaw = dist > 1e-3 ? Math.atan2(dx, dz) : ctx.localYaw;
      const targetHeadY = target.y + 1.48;
      const lookPitch = clamp(-Math.atan2(targetHeadY - eyeY, Math.max(0.25, dist)), -1.2, 1.2);

      const hasClearLineToPlayer =
        !ctx.navWorld ||
        ctx.navWorld.canTraverseSegment(
          ctx.localPos.x,
          ctx.localPos.y,
          ctx.localPos.z,
          target.x,
          target.z,
          postureHeight,
          0
        ).passable;

      if (
        dist <= this.followDistance + BotController.FOLLOW_HYSTERESIS &&
        Math.abs(dy) <= 1.2 &&
        hasClearLineToPlayer
      ) {
        this.arrived = true;
        this.stuckTimer = 0;
        this.lastProgressPos = { x: ctx.localPos.x, y: ctx.localPos.y, z: ctx.localPos.z };
        this.pathBlocked = false;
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

      let stuck = false;
      if (ctx.navWorld) {
        stuck = this.updateStuckProgress(ctx.localPos, safeDt);
        this.ensureNavigationPath(
          ctx.navWorld,
          ctx.localPos,
          target,
          this.followDistance,
          postureHeight,
          stuck
        );
      }

      const teleportThreshold = this.effectiveTeleportDistance();
      const needsDistanceTeleport = dist3D >= teleportThreshold;
      const needsBlockedTeleport =
        (this.pathBlocked && dist3D > this.followDistance + 1.5 && this.stuckTimer >= 2.0) ||
        (this.stuckTimer >= 3.0 && dist3D > this.followDistance + 1.2);

      if (this.teleportCooldown <= 0 && (needsDistanceTeleport || needsBlockedTeleport)) {
        const tpDesiredDist = clamp(this.followDistance, 0.9, 2.0);
        let dest: BotVec3 | null = null;
        if (ctx.navWorld) {
          dest = ctx.navWorld.findSafePositionNear(
            target.x,
            target.y,
            target.z,
            -dx,
            -dz,
            tpDesiredDist,
            postureHeight
          );
        }
        if (!dest) {
          const inv = dist > 1e-3 ? 1 / dist : 0;
          dest = {
            x: target.x - (inv > 0 ? dx * inv * tpDesiredDist : 0),
            y: target.y,
            z: target.z - (inv > 0 ? dz * inv * tpDesiredDist : tpDesiredDist),
          };
        }
        const tpDx = target.x - dest.x;
        const tpDz = target.z - dest.z;
        const tpDist = Math.hypot(tpDx, tpDz);
        const tpYaw = tpDist > 1e-3 ? Math.atan2(tpDx, tpDz) : faceYaw;
        const tpLookPitch = clamp(
          -Math.atan2(target.y + 1.48 - (dest.y + (ctx.eyeHeight ?? 1.5)), Math.max(0.25, tpDist)),
          -1.2,
          1.2
        );
        this.teleportCooldown = BotController.TELEPORT_COOLDOWN_SEC;
        this.resetNavigationState();
        this.arrived = true;
        return {
          worldMoveX: 0,
          worldMoveZ: 0,
          speedMultiplier: 0,
          sprint: false,
          targetBodyYaw: tpYaw,
          targetCamYaw: normalizeAngle(tpYaw + Math.PI),
          targetLookPitch: tpLookPitch,
          arrived: true,
          teleportTo: {
            x: dest.x,
            y: dest.y,
            z: dest.z,
            yaw: tpYaw,
          },
        };
      }

      let steerX = target.x;
      let steerZ = target.z;
      let isFinalLeg = true;
      if (ctx.navWorld) {
        const wp = this.advanceWaypoint(ctx.localPos);
        if (wp) {
          steerX = wp.x;
          steerZ = wp.z;
          isFinalLeg = this.waypointIndex >= this.waypoints.length - 1;
        }
      }

      const stepDx = steerX - ctx.localPos.x;
      const stepDz = steerZ - ctx.localPos.z;
      const stepDist = Math.hypot(stepDx, stepDz);
      if (stepDist <= 1e-5) {
        return {
          worldMoveX: 0,
          worldMoveZ: 0,
          speedMultiplier: 0,
          sprint: false,
          targetBodyYaw: faceYaw,
          targetCamYaw: normalizeAngle(faceYaw + Math.PI),
          targetLookPitch: lookPitch,
          arrived: false,
        };
      }

      const dirX = stepDx / stepDist;
      const dirZ = stepDz / stepDist;
      const remaining = Math.max(0, dist - this.followDistance);
      const speedMultiplier =
        isFinalLeg && remaining < BotController.ARRIVAL_SLOW_RADIUS
          ? clamp(remaining / BotController.ARRIVAL_SLOW_RADIUS, 0.3, 1.0)
          : 1.0;
      const shouldSprint = this.sprint || remaining > 3.0;
      const moveYaw = isFinalLeg && hasClearLineToPlayer ? faceYaw : Math.atan2(dirX, dirZ);
      return {
        worldMoveX: dirX,
        worldMoveZ: dirZ,
        speedMultiplier,
        sprint: shouldSprint,
        targetBodyYaw: moveYaw,
        targetCamYaw: normalizeAngle(moveYaw + Math.PI),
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
