import * as THREE from "three";
import { GLTFLoader } from "three/examples/jsm/loaders/GLTFLoader.js";
import { VRM, VRMHumanBoneName, VRMLoaderPlugin, VRMUtils } from "@pixiv/three-vrm";
import {
  createVRMAnimationClip,
  VRMAnimation,
  VRMAnimationLoaderPlugin,
} from "@pixiv/three-vrm-animation";
import {
  ALL_VRM_BONES,
  isCoreBone,
  packVmcBundle,
  SYNC_EXPRESSION_PRESETS,
  VmcBonePose,
  VmcFrame,
} from "./oscVmc";

function createVrmLoader(): GLTFLoader {
  const loader = new GLTFLoader();
  loader.register((parser) => new VRMLoaderPlugin(parser));
  return loader;
}

function createVrmaLoader(): GLTFLoader {
  const loader = new GLTFLoader();
  loader.register((parser) => new VRMAnimationLoaderPlugin(parser));
  return loader;
}

export async function loadVrmFromBuffer(buffer: ArrayBuffer): Promise<VRM> {
  const loader = createVrmLoader();
  const gltf = await loader.parseAsync(buffer, "");
  const vrm = gltf.userData.vrm as VRM | undefined;
  if (!vrm) {
    throw new Error("所选文件不是有效的 VRM 模型");
  }
  prepareVrm(vrm);
  return vrm;
}

export async function loadVrmFromUrl(url: string): Promise<VRM> {
  const loader = createVrmLoader();
  const gltf = await loader.loadAsync(url);
  const vrm = gltf.userData.vrm as VRM | undefined;
  if (!vrm) {
    throw new Error("下载的模型不是有效的 VRM 文件");
  }
  prepareVrm(vrm);
  return vrm;
}

export async function loadVrmaFromBuffer(buffer: ArrayBuffer): Promise<VRMAnimation> {
  const loader = createVrmaLoader();
  const gltf = await loader.parseAsync(buffer, "");
  const anims = gltf.userData.vrmAnimations as VRMAnimation[] | undefined;
  if (!anims || anims.length === 0) {
    throw new Error("所选文件不包含有效的 VRMA 骨骼动画");
  }
  return anims[0];
}

function prepareVrm(vrm: VRM): void {
  VRMUtils.removeUnnecessaryVertices(vrm.scene);
  VRMUtils.combineSkeletons(vrm.scene);
  // Align VRM 0.x models to face +Z so VRM 0.x and VRM 1.0 share identical orientation.
  VRMUtils.rotateVRM0(vrm);

  vrm.scene.traverse((obj) => {
    obj.frustumCulled = false;
    if (obj instanceof THREE.Mesh) {
      obj.castShadow = true;
      obj.receiveShadow = true;
    }
  });
}

/**
 * VrmAvatarController wraps a loaded VRM model for either local animation/VMC sampling
 * or remote VMC pose playback with smooth interpolation.
 */
export class VrmAvatarController {
  public readonly vrm: VRM;
  private readonly isVrm0: boolean;
  private mixer: THREE.AnimationMixer;
  private currentAction: THREE.AnimationAction | null = null;
  private vrmaPaused = false;
  private vrmaName = "";
  private restHipsPos = new THREE.Vector3(0, 0.9, 0);

  // Remote VMC interpolation targets
  private targetBoneQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();
  private targetHipsPos: THREE.Vector3 | null = null;
  private targetBlends = new Map<string, number>();

  // Local procedural fallback timer
  private procTime = 0;
  private blinkTimer = 2.0;

  // Voice lip-sync state (smoothed [0, 1])
  private targetLipLevel = 0;
  private currentLipLevel = 0;

  constructor(vrm: VRM) {
    this.vrm = vrm;
    this.isVrm0 = vrm.meta?.metaVersion === "0";
    this.mixer = new THREE.AnimationMixer(vrm.scene);
    const hips = vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Hips);
    if (hips) {
      this.restHipsPos.copy(hips.position);
    }
    this.vrm.update(0);
    this.vrm.scene.updateMatrixWorld(true);
  }

  public get headHeight(): number {
    this.vrm.scene.updateMatrixWorld(true);
    const head = this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Head);
    if (head) {
      const worldPos = new THREE.Vector3();
      head.getWorldPosition(worldPos);
      const rootPos = new THREE.Vector3();
      this.vrm.scene.getWorldPosition(rootPos);
      const h = worldPos.y - rootPos.y;
      if (h > 0.5 && h < 3.5) return h + 0.42;
    }
    return 1.95;
  }

  public get hasVrma(): boolean {
    return this.currentAction !== null;
  }

  public get isVrmaPaused(): boolean {
    return this.vrmaPaused;
  }

  public get activeVrmaName(): string {
    return this.vrmaName;
  }

  public playVrma(anim: VRMAnimation, name: string): void {
    this.stopVrma();
    const clip = createVRMAnimationClip(anim, this.vrm);
    const action = this.mixer.clipAction(clip);
    action.reset();
    action.setLoop(THREE.LoopRepeat, Infinity);
    action.play();
    this.currentAction = action;
    this.vrmaPaused = false;
    this.vrmaName = name;
  }

  public toggleVrmaPause(): boolean {
    if (!this.currentAction) return false;
    this.vrmaPaused = !this.vrmaPaused;
    this.currentAction.paused = this.vrmaPaused;
    return this.vrmaPaused;
  }

  public stopVrma(): void {
    if (this.currentAction) {
      this.currentAction.stop();
      this.mixer.stopAllAction();
      this.currentAction = null;
      this.vrmaPaused = false;
      this.vrmaName = "";
      this.vrm.humanoid.resetNormalizedPose();
      const hips = this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Hips);
      if (hips) hips.position.copy(this.restHipsPos);
    }
  }

  /**
   * Feeds voice RMS amplitude [0..1] to drive subtle mouth lip-sync ("aa" expression).
   */
  public setSpeechLevel(rms: number): void {
    this.targetLipLevel = Math.min(1, Math.max(0, rms * 5.5));
  }

  /**
   * Advances local animation (VRMA if loaded, otherwise procedural idle/walk + auto-blink)
   * and updates VRM internal constraints & spring bones.
   */
  public updateLocal(dt: number, moveSpeed: number): void {
    if (this.currentAction) {
      this.mixer.update(dt);
    } else {
      this.updateProceduralPose(dt, moveSpeed);
    }
    this.applyLipSync(dt);
    this.vrm.update(dt);
  }

  private applyLipSync(dt: number): void {
    const smooth = 1 - Math.exp(-22 * dt);
    this.currentLipLevel += (this.targetLipLevel - this.currentLipLevel) * smooth;
    this.targetLipLevel = Math.max(0, this.targetLipLevel - dt * 4.5);
    if (this.currentLipLevel > 0.01) {
      this.vrm.expressionManager?.setValue("aa", this.currentLipLevel);
    } else if (this.currentLipLevel > 0) {
      this.currentLipLevel = 0;
      this.vrm.expressionManager?.setValue("aa", 0);
    }
  }

  private updateProceduralPose(dt: number, moveSpeed: number): void {
    this.procTime += dt;
    const walking = moveSpeed > 0.2;
    const walkFreq = moveSpeed > 5.0 ? 10.5 : 7.2;
    const amp = walking ? Math.min(0.65, moveSpeed * 0.13) : 0.0;
    const phase = this.procTime * walkFreq;

    // Canonical VRM 1.0 normalized bone axes (+Z forward, +Y up, left arm along +X).
    // VRM 0.x normalized bones are rotated 180 deg around Y, so X and Z rotations negate.
    const signXZ = this.isVrm0 ? -1 : 1;
    const setEuler = (bone: VRMHumanBoneName, x: number, y: number, z: number) => {
      const node = this.vrm.humanoid.getNormalizedBoneNode(bone);
      if (node) node.rotation.set(x * signXZ, y, z * signXZ);
    };

    const breath = Math.sin(this.procTime * 2.2) * 0.025;
    const hips = this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Hips);
    if (hips) {
      hips.position.set(
        this.restHipsPos.x,
        this.restHipsPos.y + (walking ? Math.abs(Math.sin(phase)) * 0.045 : breath * 0.25),
        this.restHipsPos.z
      );
      hips.rotation.set(0, walking ? Math.sin(phase) * 0.06 : 0, 0);
    }

    setEuler(VRMHumanBoneName.Spine, breath * 0.6, 0, 0);
    setEuler(VRMHumanBoneName.Chest, breath * 0.8, 0, 0);
    setEuler(VRMHumanBoneName.Head, Math.sin(this.procTime * 1.1) * 0.03, Math.sin(this.procTime * 0.7) * 0.04, 0);

    // Relaxed natural arms down instead of T-pose:
    // In VRM 1.0 (+X = left arm, +Z = forward), negative Z lowers left arm and positive Z lowers right arm.
    const armSwing = Math.sin(phase) * amp;
    setEuler(VRMHumanBoneName.LeftUpperArm, armSwing * 0.65, 0, -1.22);
    setEuler(VRMHumanBoneName.RightUpperArm, -armSwing * 0.65, 0, 1.22);
    setEuler(VRMHumanBoneName.LeftLowerArm, 0, walking ? -0.28 - Math.max(0, -armSwing) * 0.4 : -0.18, -0.06);
    setEuler(VRMHumanBoneName.RightLowerArm, 0, walking ? 0.28 + Math.max(0, armSwing) * 0.4 : 0.18, 0.06);

    // Walking legs (in VRM 1.0, negative X swings leg forward, positive X bends knee backward)
    const legSwing = Math.sin(phase) * amp;
    setEuler(VRMHumanBoneName.LeftUpperLeg, -legSwing, 0, 0);
    setEuler(VRMHumanBoneName.RightUpperLeg, legSwing, 0, 0);
    setEuler(VRMHumanBoneName.LeftLowerLeg, walking ? Math.max(0, -legSwing) * 1.1 : 0, 0, 0);
    setEuler(VRMHumanBoneName.RightLowerLeg, walking ? Math.max(0, legSwing) * 1.1 : 0, 0, 0);
    setEuler(VRMHumanBoneName.LeftFoot, 0, 0, 0);
    setEuler(VRMHumanBoneName.RightFoot, 0, 0, 0);

    // Auto blink
    this.blinkTimer -= dt;
    let blinkVal = 0;
    if (this.blinkTimer <= 0) {
      if (this.blinkTimer > -0.14) {
        blinkVal = Math.sin(((0 - this.blinkTimer) / 0.14) * Math.PI);
      } else {
        this.blinkTimer = 2.4 + Math.random() * 2.8;
      }
    }
    this.vrm.expressionManager?.setValue("blink", blinkVal);
  }

  /**
   * Samples current normalized humanoid bones & expressions and packs into standard VMC/OSC bundle
   * using canonical VRM 1.0 bone orientation so VRM 0.x and VRM 1.0 clients stay mutually consistent.
   */
  public sampleVmcBundle(): Uint8Array {
    const signXZ = this.isVrm0 ? -1 : 1;
    const bones: VmcBonePose[] = [];
    for (const boneName of ALL_VRM_BONES) {
      const node = this.vrm.humanoid.getNormalizedBoneNode(boneName);
      if (!node) continue;
      const q = node.quaternion;
      if (!isCoreBone(boneName)) {
        const isIdentity =
          Math.abs(q.x) < 1e-4 &&
          Math.abs(q.y) < 1e-4 &&
          Math.abs(q.z) < 1e-4 &&
          Math.abs(Math.abs(q.w) - 1) < 1e-4;
        if (isIdentity) continue;
      }
      const p = node.position;
      bones.push({
        bone: boneName,
        pos: boneName === VRMHumanBoneName.Hips ? [p.x * signXZ, p.y, p.z * signXZ] : [0, 0, 0],
        rot: [q.x * signXZ, q.y, q.z * signXZ, q.w],
      });
    }

    const blends: Record<string, number> = {};
    const expr = this.vrm.expressionManager;
    if (expr) {
      for (const preset of SYNC_EXPRESSION_PRESETS) {
        const val = expr.getValue(preset);
        if (typeof val === "number" && (val > 0.005 || preset === "blink")) {
          blends[preset] = val;
        }
      }
    }
    return packVmcBundle(bones, blends);
  }

  /**
   * Queues incoming canonical VMC frame targets for smooth remote playback.
   */
  public applyVmcFrame(frame: VmcFrame): void {
    const signXZ = this.isVrm0 ? -1 : 1;
    for (const b of frame.bones) {
      let q = this.targetBoneQuats.get(b.bone);
      if (!q) {
        q = new THREE.Quaternion();
        this.targetBoneQuats.set(b.bone, q);
      }
      q.set(b.rot[0] * signXZ, b.rot[1], b.rot[2] * signXZ, b.rot[3]).normalize();

      if (b.bone === VRMHumanBoneName.Hips) {
        if (!this.targetHipsPos) {
          this.targetHipsPos = new THREE.Vector3();
        }
        if (b.pos[0] !== 0 || b.pos[1] !== 0 || b.pos[2] !== 0) {
          this.targetHipsPos.set(b.pos[0] * signXZ, b.pos[1], b.pos[2] * signXZ);
        }
      }
    }
    for (const [preset, val] of Object.entries(frame.blends)) {
      this.targetBlends.set(preset, val);
    }
  }

  /**
   * Smoothly interpolates remote VRM bones and expressions toward latest VMC targets.
   */
  public updateRemote(dt: number): void {
    const alpha = 1 - Math.exp(-18 * dt);
    for (const [boneName, targetQ] of this.targetBoneQuats.entries()) {
      const node = this.vrm.humanoid.getNormalizedBoneNode(boneName);
      if (node) {
        node.quaternion.slerp(targetQ, alpha);
      }
    }
    if (this.targetHipsPos) {
      const hips = this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Hips);
      if (hips) {
        hips.position.lerp(this.targetHipsPos, alpha);
      }
    }
    const expr = this.vrm.expressionManager;
    if (expr) {
      for (const [preset, val] of this.targetBlends.entries()) {
        expr.setValue(preset, val);
      }
    }
    this.applyLipSync(dt);
    this.vrm.update(dt);
  }

  public dispose(): void {
    this.stopVrma();
    VRMUtils.deepDispose(this.vrm.scene);
  }
}
