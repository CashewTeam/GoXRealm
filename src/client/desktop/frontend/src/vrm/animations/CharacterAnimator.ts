import * as THREE from "three";
import { VRM, VRMHumanBoneName } from "@pixiv/three-vrm";
import defaultAnimData from "./characterAnimations.json";
import {
  AnimClipSpec,
  CharacterAnimationSet,
  CharacterAnimStateName,
  LocomotionInput,
  WaveShape,
  WaveSpec,
} from "./types";

const defaultAnimationSet = defaultAnimData as unknown as CharacterAnimationSet;

function evaluateWave(phase: number, wave: WaveShape = "sin"): number {
  const s = Math.sin(phase);
  switch (wave) {
    case "cos":
      return Math.cos(phase);
    case "absSin":
      return Math.abs(s);
    case "posSin":
      return Math.max(0, s);
    case "negSin":
      return Math.max(0, -s);
    case "sin":
    default:
      return s;
  }
}

function accumulateWaves(base: readonly [number, number, number] | undefined, waves: WaveSpec[] | undefined, phase: number): [number, number, number] {
  let x = base ? base[0] : 0;
  let y = base ? base[1] : 0;
  let z = base ? base[2] : 0;
  if (waves) {
    for (const w of waves) {
      const freqMul = w.freqMul ?? 1;
      const offset = w.phaseOffset ?? 0;
      const delta = w.amp * evaluateWave(phase * freqMul + offset, w.wave);
      if (w.axis === "x") x += delta;
      else if (w.axis === "y") y += delta;
      else z += delta;
    }
  }
  return [x, y, z];
}

export class CharacterAnimator {
  private static readonly JUMP_START_DURATION = 0.16;
  private static readonly LAND_DURATION = 0.18;
  private static readonly IDENTITY_QUAT = new THREE.Quaternion();

  private readonly animSet: CharacterAnimationSet;
  private currentState: CharacterAnimStateName = "idle";
  private statePhase = 0;
  private jumpStartTimer = 0;
  private landTimer = 0;

  // Cross-fade transition snapshot & current rendered cache
  private blendElapsed = 0;
  private blendDuration = 0;
  private fromHipsPos = new THREE.Vector3(0, 0.9, 0);
  private fromBoneQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();
  private currHipsPos = new THREE.Vector3(0, 0.9, 0);
  private currBoneQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();
  private targetHipsPos = new THREE.Vector3(0, 0.9, 0);
  private targetBoneQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();
  private hasEvaluated = false;

  // Scratch math objects to avoid per-frame allocations
  private readonly tmpEuler = new THREE.Euler(0, 0, 0, "XYZ");
  private readonly tmpQuat = new THREE.Quaternion();
  private readonly animatedBones = new Set<VRMHumanBoneName>();

  constructor(animSet: CharacterAnimationSet = defaultAnimationSet) {
    this.animSet = animSet;
  }

  public get activeState(): CharacterAnimStateName {
    return this.currentState;
  }

  public get isTransitioning(): boolean {
    return this.blendDuration > 0 && this.blendElapsed < this.blendDuration;
  }

  public reset(state: CharacterAnimStateName = "idle"): void {
    this.currentState = state;
    this.statePhase = 0;
    this.jumpStartTimer = 0;
    this.landTimer = 0;
    this.blendElapsed = 0;
    this.blendDuration = 0;
    this.fromBoneQuats.clear();
    this.currBoneQuats.clear();
    this.targetBoneQuats.clear();
    this.hasEvaluated = false;
  }

  public lookupTransitionDuration(from: CharacterAnimStateName, to: CharacterAnimStateName): number {
    const map = this.animSet.transitions;
    const exact = map[`${from}->${to}`];
    if (typeof exact === "number") return exact;
    const wildFrom = map[`*->${to}`];
    if (typeof wildFrom === "number") return wildFrom;
    const wildTo = map[`${from}->*`];
    if (typeof wildTo === "number") return wildTo;
    return this.animSet.defaultTransitionSec;
  }

  public resolveState(input: LocomotionInput, dt: number): CharacterAnimStateName {
    if (input.justJumped) {
      this.jumpStartTimer = CharacterAnimator.JUMP_START_DURATION;
      this.landTimer = 0;
    }
    if (input.justLanded && input.posture !== "prone") {
      this.landTimer = CharacterAnimator.LAND_DURATION;
      this.jumpStartTimer = 0;
    }

    if (!input.isGrounded) {
      if (this.jumpStartTimer > 0) {
        this.jumpStartTimer = Math.max(0, this.jumpStartTimer - dt);
        if (input.verticalVelocity > 0.6) {
          return "jumpStart";
        }
      }
      return "jumpAir";
    }

    this.jumpStartTimer = 0;
    const moving = input.moveSpeed > 0.2;

    if (input.posture === "prone") {
      this.landTimer = 0;
      return moving ? "proneCrawl" : "proneIdle";
    }

    if (input.posture === "crouch") {
      if (this.landTimer > 0) {
        this.landTimer = Math.max(0, this.landTimer - dt);
      }
      return moving ? "crouchWalk" : "crouchIdle";
    }

    if (this.landTimer > 0) {
      this.landTimer = Math.max(0, this.landTimer - dt);
      if (!moving) {
        return "land";
      }
      this.landTimer = 0;
    }

    if (!moving) {
      return "idle";
    }
    if (input.isSprinting || input.moveSpeed > 5.0) {
      return "run";
    }
    return "walk";
  }

  public evaluatePose(
    stateName: CharacterAnimStateName,
    phase: number,
    restHipsPos: THREE.Vector3,
    lookPitch: number,
    outHipsPos: THREE.Vector3,
    outQuats: Map<VRMHumanBoneName, THREE.Quaternion>
  ): void {
    const clip: AnimClipSpec = this.animSet.states[stateName] ?? this.animSet.states.idle;

    // 1. Evaluate Hips position (scaled for stand / crouch / prone + optional bounce/sway waves)
    const [hx, hy, hz] = accumulateWaves(clip.hipsPosition.offset, clip.hipsPosition.waves, phase);
    outHipsPos.set(
      restHipsPos.x + hx,
      Math.max(0.08, restHipsPos.y * clip.hipsPosition.yScale + hy),
      restHipsPos.z + hz
    );

    // 2. Evaluate all body bone rotations from clip track specs
    outQuats.clear();
    for (const [boneKey, track] of Object.entries(clip.bones) as Array<
      [VRMHumanBoneName, NonNullable<AnimClipSpec["bones"][VRMHumanBoneName]>]
    >) {
      const [rx, ry, rz] = accumulateWaves(track.base, track.waves, phase);
      const q = new THREE.Quaternion();
      this.tmpEuler.set(rx, ry, rz, "XYZ");
      q.setFromEuler(this.tmpEuler);
      outQuats.set(boneKey, q);
    }

    // 3. Apply declarative hand / finger pose profile
    const handPose = this.animSet.handProfiles[clip.handProfile];
    if (handPose) {
      for (const [fingerBone, rot] of Object.entries(handPose) as Array<[VRMHumanBoneName, [number, number, number]]>) {
        if (outQuats.has(fingerBone)) continue;
        const q = new THREE.Quaternion();
        this.tmpEuler.set(rot[0], rot[1], rot[2], "XYZ");
        q.setFromEuler(this.tmpEuler);
        outQuats.set(fingerBone, q);
      }
    }

    // 4. Add clamped first-person/look pitch on head & neck
    const clampedPitch = THREE.MathUtils.clamp(lookPitch * clip.lookPitchWeight, -0.65, 0.65);
    if (Math.abs(clampedPitch) > 1e-4) {
      const headQ = outQuats.get(VRMHumanBoneName.Head) ?? new THREE.Quaternion();
      this.tmpEuler.set(clampedPitch, 0, 0, "XYZ");
      this.tmpQuat.setFromEuler(this.tmpEuler);
      headQ.multiply(this.tmpQuat);
      outQuats.set(VRMHumanBoneName.Head, headQ);
    }
  }

  public update(
    vrm: VRM,
    isVrm0: boolean,
    restHipsPos: THREE.Vector3,
    dt: number,
    input: LocomotionInput
  ): CharacterAnimStateName {
    const safeDt = Math.min(Math.max(dt, 0), 0.1);
    const nextState = this.resolveState(input, safeDt);

    if (!this.hasEvaluated) {
      this.currentState = nextState;
      this.hasEvaluated = true;
    } else if (nextState !== this.currentState) {
      const prevClip = this.animSet.states[this.currentState];
      const nextClip = this.animSet.states[nextState];

      // Capture current blended pose as the exact transition starting snapshot
      this.fromHipsPos.copy(this.currHipsPos);
      this.fromBoneQuats.clear();
      for (const [bone, q] of this.currBoneQuats.entries()) {
        this.fromBoneQuats.set(bone, q.clone());
      }

      this.blendDuration = Math.max(0.01, this.lookupTransitionDuration(this.currentState, nextState));
      this.blendElapsed = 0;

      // Keep phase continuity between locomotion clips in the same gait cycle (e.g. walk <-> run)
      const sameGaitGroup =
        prevClip?.syncPhaseGroup && prevClip.syncPhaseGroup === nextClip?.syncPhaseGroup;
      if (!sameGaitGroup) {
        this.statePhase = 0;
      }
      this.currentState = nextState;
    }

    const activeClip = this.animSet.states[this.currentState];
    const effectiveFreq = activeClip.freq + (activeClip.speedFreqScale ?? 0) * Math.max(0, input.moveSpeed);
    this.statePhase += safeDt * effectiveFreq;

    this.evaluatePose(
      this.currentState,
      this.statePhase,
      restHipsPos,
      input.lookPitch ?? 0,
      this.targetHipsPos,
      this.targetBoneQuats
    );

    let alpha = 1.0;
    if (this.blendDuration > 0 && this.blendElapsed < this.blendDuration) {
      this.blendElapsed += safeDt;
      const u = THREE.MathUtils.clamp(this.blendElapsed / this.blendDuration, 0, 1);
      // Smoothstep eases acceleration & deceleration naturally between postures
      alpha = u * u * (3 - 2 * u);
    }

    if (alpha < 1.0) {
      this.currHipsPos.copy(this.fromHipsPos).lerp(this.targetHipsPos, alpha);
    } else {
      this.currHipsPos.copy(this.targetHipsPos);
      this.blendDuration = 0;
    }

    // Blend all bones present in either fromBoneQuats or targetBoneQuats
    this.animatedBones.clear();
    for (const b of this.targetBoneQuats.keys()) this.animatedBones.add(b);
    for (const b of this.currBoneQuats.keys()) this.animatedBones.add(b);
    if (alpha < 1.0) {
      for (const b of this.fromBoneQuats.keys()) this.animatedBones.add(b);
    }

    const signXZ = isVrm0 ? -1 : 1;
    const hipsNode = vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Hips);
    if (hipsNode) {
      hipsNode.position.set(this.currHipsPos.x * signXZ, this.currHipsPos.y, this.currHipsPos.z * signXZ);
    }

    for (const bone of this.animatedBones) {
      const targetQ = this.targetBoneQuats.get(bone) ?? CharacterAnimator.IDENTITY_QUAT;
      let outQ = this.currBoneQuats.get(bone);
      if (!outQ) {
        outQ = new THREE.Quaternion();
        this.currBoneQuats.set(bone, outQ);
      }

      if (alpha < 1.0) {
        const fromQ = this.fromBoneQuats.get(bone) ?? CharacterAnimator.IDENTITY_QUAT;
        outQ.copy(fromQ).slerp(targetQ, alpha);
      } else if (!this.targetBoneQuats.has(bone)) {
        outQ.identity();
        this.currBoneQuats.delete(bone);
      } else {
        outQ.copy(targetQ);
      }

      const node = vrm.humanoid.getNormalizedBoneNode(bone);
      if (node) {
        node.quaternion.set(outQ.x * signXZ, outQ.y, outQ.z * signXZ, outQ.w);
      }
    }

    return this.currentState;
  }
}
