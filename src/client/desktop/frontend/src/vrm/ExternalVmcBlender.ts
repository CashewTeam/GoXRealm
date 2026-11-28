import * as THREE from "three";
import { VRM, VRMHumanBoneName } from "@pixiv/three-vrm";
import { VmcBlendMode } from "../bridge/protocol";
import { vmcToVrmBonePosition, vmcToVrmBoneRotation, VmcFrame } from "./oscVmc";

/**
 * Bones overridden in `upper_body` VMC mode so Layer 0 CharacterAnimator keeps
 * driving Hips locomotion height and legs/feet while upper-body tracking runs on Layer 1.
 */
export const UPPER_BODY_VMC_BONES: ReadonlySet<VRMHumanBoneName> = new Set<VRMHumanBoneName>([
  VRMHumanBoneName.Spine,
  VRMHumanBoneName.Chest,
  VRMHumanBoneName.UpperChest,
  VRMHumanBoneName.Neck,
  VRMHumanBoneName.Head,
  VRMHumanBoneName.LeftEye,
  VRMHumanBoneName.RightEye,
  VRMHumanBoneName.Jaw,
  VRMHumanBoneName.LeftShoulder,
  VRMHumanBoneName.LeftUpperArm,
  VRMHumanBoneName.LeftLowerArm,
  VRMHumanBoneName.LeftHand,
  VRMHumanBoneName.RightShoulder,
  VRMHumanBoneName.RightUpperArm,
  VRMHumanBoneName.RightLowerArm,
  VRMHumanBoneName.RightHand,
  VRMHumanBoneName.LeftThumbMetacarpal,
  VRMHumanBoneName.LeftThumbProximal,
  VRMHumanBoneName.LeftThumbDistal,
  VRMHumanBoneName.LeftIndexProximal,
  VRMHumanBoneName.LeftIndexIntermediate,
  VRMHumanBoneName.LeftIndexDistal,
  VRMHumanBoneName.LeftMiddleProximal,
  VRMHumanBoneName.LeftMiddleIntermediate,
  VRMHumanBoneName.LeftMiddleDistal,
  VRMHumanBoneName.LeftRingProximal,
  VRMHumanBoneName.LeftRingIntermediate,
  VRMHumanBoneName.LeftRingDistal,
  VRMHumanBoneName.LeftLittleProximal,
  VRMHumanBoneName.LeftLittleIntermediate,
  VRMHumanBoneName.LeftLittleDistal,
  VRMHumanBoneName.RightThumbMetacarpal,
  VRMHumanBoneName.RightThumbProximal,
  VRMHumanBoneName.RightThumbDistal,
  VRMHumanBoneName.RightIndexProximal,
  VRMHumanBoneName.RightIndexIntermediate,
  VRMHumanBoneName.RightIndexDistal,
  VRMHumanBoneName.RightMiddleProximal,
  VRMHumanBoneName.RightMiddleIntermediate,
  VRMHumanBoneName.RightMiddleDistal,
  VRMHumanBoneName.RightRingProximal,
  VRMHumanBoneName.RightRingIntermediate,
  VRMHumanBoneName.RightRingDistal,
  VRMHumanBoneName.RightLittleProximal,
  VRMHumanBoneName.RightLittleIntermediate,
  VRMHumanBoneName.RightLittleDistal,
]);

export interface ExternalVmcResult {
  weight: number;
  blends: Map<string, number>;
  clearedBlends: string[];
}

/**
 * ExternalVmcBlender implements Layer 1 external UDP/WS VMC pose & blend-shape
 * overriding on top of Layer 0 (CharacterAnimator / VRMA), supporting `upper_body`
 * and `full` blend modes with automatic 400ms timeout + 0.25s Smoothstep fallback.
 */
export class ExternalVmcBlender {
  public static readonly TIMEOUT_SEC = 0.4;
  public static readonly FALLBACK_FADE_SEC = 0.25;
  public static readonly FADE_IN_SEC = 0.12;

  private blendMode: VmcBlendMode = "upper_body";
  private boneTargets = new Map<VRMHumanBoneName, THREE.Quaternion>();
  private hipsPosTarget: THREE.Vector3 | null = null;
  private blendTargets = new Map<string, number>();
  private prevActiveBlendKeys = new Set<string>();

  private active = false;
  private sinceLastFrame = 0;
  private rawWeight = 0;

  public setBlendMode(mode: VmcBlendMode): void {
    this.blendMode = mode === "full" ? "full" : "upper_body";
  }

  public getBlendMode(): VmcBlendMode {
    return this.blendMode;
  }

  public get isActive(): boolean {
    return this.active || this.rawWeight > 0.001;
  }

  public shouldOverrideBone(bone: VRMHumanBoneName): boolean {
    if (this.blendMode === "full") {
      return true;
    }
    return UPPER_BODY_VMC_BONES.has(bone);
  }

  public applyFrame(frame: VmcFrame, isVrm0: boolean): void {
    for (const b of frame.bones) {
      let q = this.boneTargets.get(b.bone);
      if (!q) {
        q = new THREE.Quaternion();
        this.boneTargets.set(b.bone, q);
      }
      const rot = vmcToVrmBoneRotation(b.rot, isVrm0);
      q.set(rot[0], rot[1], rot[2], rot[3]).normalize();

      if (b.bone === VRMHumanBoneName.Hips && (b.pos[0] !== 0 || b.pos[1] !== 0 || b.pos[2] !== 0)) {
        if (!this.hipsPosTarget) {
          this.hipsPosTarget = new THREE.Vector3();
        }
        const pos = vmcToVrmBonePosition(b.pos, isVrm0);
        this.hipsPosTarget.set(pos[0], pos[1], pos[2]);
      }
    }
    for (const [k, v] of Object.entries(frame.blends)) {
      if (typeof v === "number" && Number.isFinite(v)) {
        this.blendTargets.set(k, THREE.MathUtils.clamp(v, 0, 1));
      }
    }
    this.active = true;
    this.sinceLastFrame = 0;
  }

  /**
   * Advances timeout / Smoothstep blend factor [0..1] for the frame delta `dt`.
   */
  public advance(dt: number): number {
    const safeDt = Math.max(0, Math.min(dt, 0.2));
    if (!this.active && this.rawWeight <= 0) {
      return 0;
    }

    if (this.active) {
      this.sinceLastFrame += safeDt;
      if (this.sinceLastFrame <= ExternalVmcBlender.TIMEOUT_SEC) {
        this.rawWeight = Math.min(1, this.rawWeight + safeDt / ExternalVmcBlender.FADE_IN_SEC);
      } else {
        this.rawWeight = Math.max(0, this.rawWeight - safeDt / ExternalVmcBlender.FALLBACK_FADE_SEC);
        if (this.rawWeight <= 0) {
          this.active = false;
          this.boneTargets.clear();
          this.hipsPosTarget = null;
          this.blendTargets.clear();
          return 0;
        }
      }
    }

    const u = THREE.MathUtils.clamp(this.rawWeight, 0, 1);
    return u * u * (3 - 2 * u);
  }

  /**
   * Pure blending pass usable in both WebGL VRM scenes and unit tests.
   */
  public blendNodes(
    getBoneNode: (bone: VRMHumanBoneName) => { quaternion: THREE.Quaternion; position: THREE.Vector3 } | null,
    dt: number
  ): ExternalVmcResult {
    const weight = this.advance(dt);
    const outBlends = new Map<string, number>();
    const clearedBlends: string[] = [];

    if (weight <= 0.001) {
      for (const prevKey of this.prevActiveBlendKeys) {
        clearedBlends.push(prevKey);
      }
      this.prevActiveBlendKeys.clear();
      return { weight: 0, blends: outBlends, clearedBlends };
    }

    for (const [bone, targetQ] of this.boneTargets.entries()) {
      if (!this.shouldOverrideBone(bone)) continue;
      const node = getBoneNode(bone);
      if (node) {
        node.quaternion.slerp(targetQ, weight);
      }
    }

    if (this.blendMode === "full" && this.hipsPosTarget) {
      const hipsNode = getBoneNode(VRMHumanBoneName.Hips);
      if (hipsNode) {
        hipsNode.position.lerp(this.hipsPosTarget, weight);
      }
    }

    for (const [name, targetVal] of this.blendTargets.entries()) {
      const scaled = THREE.MathUtils.clamp(targetVal * weight, 0, 1);
      if (scaled > 0.001) {
        outBlends.set(name, scaled);
        this.prevActiveBlendKeys.add(name);
      }
    }
    for (const prevKey of Array.from(this.prevActiveBlendKeys)) {
      if (!outBlends.has(prevKey)) {
        clearedBlends.push(prevKey);
        this.prevActiveBlendKeys.delete(prevKey);
      }
    }

    return { weight, blends: outBlends, clearedBlends };
  }

  public applyToVrm(vrm: VRM, dt: number): ExternalVmcResult {
    return this.blendNodes((bone) => vrm.humanoid.getNormalizedBoneNode(bone), dt);
  }

  public reset(): string[] {
    const cleared = Array.from(this.prevActiveBlendKeys);
    this.prevActiveBlendKeys.clear();
    this.boneTargets.clear();
    this.hipsPosTarget = null;
    this.blendTargets.clear();
    this.active = false;
    this.sinceLastFrame = 0;
    this.rawWeight = 0;
    return cleared;
  }
}
