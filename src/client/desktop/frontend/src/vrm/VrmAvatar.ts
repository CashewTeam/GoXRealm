import * as THREE from "three";
import { GLTF, GLTFLoader } from "three/examples/jsm/loaders/GLTFLoader.js";
import {
  VRM,
  VRMExpression,
  VRMExpressionMorphTargetBind,
  VRMFirstPerson,
  VRMHumanBoneName,
  VRMLoaderPlugin,
  VRMUtils,
} from "@pixiv/three-vrm";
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
  vmcToVrmBonePosition,
  vmcToVrmBoneRotation,
  vrmToVmcBonePosition,
  vrmToVmcBoneRotation,
} from "./oscVmc";
import { CharacterAnimator } from "./animations/CharacterAnimator";
import { LocomotionInput } from "./animations/types";
import { BotExpressionMixer } from "../bot/BotController";
import { ExternalVmcBlender } from "./ExternalVmcBlender";
import { VmcBlendMode } from "../bridge/protocol";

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
  await repairVrmExpressionBinds(gltf, vrm);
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
  await repairVrmExpressionBinds(gltf, vrm);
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

export interface LipSyncDebugState {
  enabled: boolean;
  autoBlink: boolean;
  gain: number;
  lastRms: number;
  targetLevel: number;
  currentLevel: number;
}

export interface ExpressionListInfo {
  presets: string[];
  custom: string[];
}

const V0_TO_V1_PRESET_MAP: Record<string, string> = {
  a: "aa",
  i: "ih",
  u: "ou",
  e: "ee",
  o: "oh",
  blink: "blink",
  joy: "happy",
  angry: "angry",
  sorrow: "sad",
  fun: "relaxed",
  lookup: "lookUp",
  lookdown: "lookDown",
  lookleft: "lookLeft",
  lookright: "lookRight",
  blink_l: "blinkLeft",
  blink_r: "blinkRight",
  neutral: "neutral",
};

const EXPRESSION_MORPH_ALIASES: Record<string, string[]> = {
  aa: ["aa", "a", "あ", "moutha", "mtha", "vrcvaa", "jawopen"],
  ih: ["ih", "i", "い", "mouthi", "mthi", "vrcvih"],
  ou: ["ou", "u", "う", "mouthu", "mthu", "vrcvou"],
  ee: ["ee", "e", "え", "mouthe", "mthe", "vrcvee"],
  oh: ["oh", "o", "お", "moutho", "mtho", "vrcvoh"],
  blink: ["blink", "eyeclose", "close", "まばたき"],
  blinkLeft: ["blinkleft", "blinkl", "eyeblinkleft", "winkl"],
  blinkRight: ["blinkright", "blinkr", "eyeblinkright", "winkr"],
  happy: ["happy", "joy", "smile", "笑い"],
  angry: ["angry", "anger", "eyebrowangry", "怒り"],
  sad: ["sad", "sorrow", "eyebrowsad", "悲しみ"],
  relaxed: ["relaxed", "fun", "nagomi", "smile2", "楽し"],
  surprised: ["surprised", "surprise", "shocked", "驚き"],
};

function normalizeMorphKey(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/^face_blendshape\./i, "")
    .replace(/^fcl_(all|mth|eye|brw)_/i, "")
    .replace(/[\s_\-.]+/g, "");
}

function hasMorphBind(expr: VRMExpression, mesh: THREE.Mesh, index: number): boolean {
  return expr.binds.some(
    (b) => b instanceof VRMExpressionMorphTargetBind && b.index === index && b.primitives.includes(mesh)
  );
}

function collectValidMorphPrimitives(node: THREE.Object3D, morphIndex: number): THREE.Mesh[] {
  const result: THREE.Mesh[] = [];
  node.traverse((obj) => {
    if (
      obj instanceof THREE.Mesh &&
      Array.isArray(obj.morphTargetInfluences) &&
      morphIndex >= 0 &&
      morphIndex < obj.morphTargetInfluences.length
    ) {
      result.push(obj);
    }
  });
  return result;
}

/**
 * Repairs missing VRM morph target binds that @pixiv/three-vrm silently drops:
 * 1) VRM 0.x & 1.0 multi-primitive meshes where only some sub-meshes carry morph targets
 *    (e.g. AliciaSolid.vrm face mesh has 3 primitives with [49, 0, 0] targets, which fails
 *    three-vrm's strict `primitives.every(...)` check and also races due to unawaited `forEach`).
 * 2) Models exported with empty `blendShapeGroups[].binds` whose face meshes still carry
 *    named morph targets (e.g. a/i/u/e/o/blink/smile/custom names in `morphTargetDictionary`).
 */
export async function repairVrmExpressionBinds(gltf: GLTF, vrm: VRM): Promise<void> {
  const exprMgr = vrm.expressionManager;
  if (!exprMgr) return;

  const json = gltf.parser?.json as
    | {
        nodes?: Array<{ mesh?: number }>;
        extensions?: {
          VRM?: {
            blendShapeMaster?: {
              blendShapeGroups?: Array<{
                name?: string;
                presetName?: string;
                binds?: Array<{ mesh?: number; index?: number; weight?: number }>;
              }>;
            };
          };
          VRMC_vrm?: {
            expressions?: {
              preset?: Record<string, { morphTargetBinds?: Array<{ node?: number; index?: number; weight?: number }> }>;
              custom?: Record<string, { morphTargetBinds?: Array<{ node?: number; index?: number; weight?: number }> }>;
            };
          };
        };
      }
    | undefined;

  // 1a. Repair VRM 0.x multi-primitive morph target binds
  const v0Groups = json?.extensions?.VRM?.blendShapeMaster?.blendShapeGroups;
  if (Array.isArray(v0Groups)) {
    for (const group of v0Groups) {
      const presetKey = group.presetName?.toLowerCase() ?? "";
      const exprName = V0_TO_V1_PRESET_MAP[presetKey] ?? group.name;
      if (!exprName || !Array.isArray(group.binds) || group.binds.length === 0) continue;

      let expr = exprMgr.getExpression(exprName);
      if (!expr) {
        expr = new VRMExpression(exprName);
        vrm.scene.add(expr);
        exprMgr.registerExpression(expr);
      }

      for (const bind of group.binds) {
        if (bind.mesh === undefined || bind.index === undefined) continue;
        const nodeIndices: number[] = [];
        json?.nodes?.forEach((n, idx) => {
          if (n.mesh === bind.mesh) nodeIndices.push(idx);
        });
        for (const nodeIdx of nodeIndices) {
          const node = (await gltf.parser.getDependency("node", nodeIdx)) as THREE.Object3D | undefined;
          if (!node) continue;
          const missing = collectValidMorphPrimitives(node, bind.index).filter(
            (m) => !hasMorphBind(expr!, m, bind.index!)
          );
          if (missing.length > 0) {
            expr.addBind(
              new VRMExpressionMorphTargetBind({
                primitives: missing,
                index: bind.index,
                weight: 0.01 * (bind.weight ?? 100),
              })
            );
          }
        }
      }
    }
  }

  // 1b. Repair VRM 1.0 partial-primitive morph target binds if any were dropped
  const v1Exprs = json?.extensions?.VRMC_vrm?.expressions;
  if (v1Exprs) {
    const entries = [
      ...Object.entries(v1Exprs.preset ?? {}),
      ...Object.entries(v1Exprs.custom ?? {}),
    ];
    for (const [exprName, schema] of entries) {
      if (!Array.isArray(schema?.morphTargetBinds) || schema.morphTargetBinds.length === 0) continue;
      const expr = exprMgr.getExpression(exprName);
      if (!expr) continue;
      for (const bind of schema.morphTargetBinds) {
        if (bind.node === undefined || bind.index === undefined) continue;
        const node = (await gltf.parser.getDependency("node", bind.node)) as THREE.Object3D | undefined;
        if (!node) continue;
        const missing = collectValidMorphPrimitives(node, bind.index).filter(
          (m) => !hasMorphBind(expr, m, bind.index!)
        );
        if (missing.length > 0) {
          expr.addBind(
            new VRMExpressionMorphTargetBind({
              primitives: missing,
              index: bind.index,
              weight: bind.weight ?? 1.0,
            })
          );
        }
      }
    }
  }

  // 2. Fallback: for models whose VRM blendShapeGroups have empty binds[], bind by morphTargetDictionary name
  const morphLookup = new Map<string, Array<{ mesh: THREE.Mesh; index: number }>>();
  vrm.scene.traverse((obj) => {
    if (
      obj instanceof THREE.Mesh &&
      obj.morphTargetDictionary &&
      Array.isArray(obj.morphTargetInfluences) &&
      obj.morphTargetInfluences.length > 0
    ) {
      for (const [rawName, index] of Object.entries(obj.morphTargetDictionary)) {
        const norm = normalizeMorphKey(rawName);
        if (!norm) continue;
        let list = morphLookup.get(norm);
        if (!list) {
          list = [];
          morphLookup.set(norm, list);
        }
        list.push({ mesh: obj, index });
      }
    }
  });

  if (morphLookup.size === 0) return;

  for (const expr of exprMgr.expressions) {
    if (expr.binds.length > 0) continue;
    if (expr.expressionName === "neutral") continue;

    const candidates: string[] = [];
    const exactNorm = normalizeMorphKey(expr.expressionName);
    if (exactNorm) candidates.push(exactNorm);
    const aliases = EXPRESSION_MORPH_ALIASES[expr.expressionName];
    if (aliases) {
      for (const alias of aliases) {
        if (!candidates.includes(alias)) candidates.push(alias);
      }
    }

    for (const candidate of candidates) {
      const matched = morphLookup.get(candidate);
      if (!matched || matched.length === 0) continue;

      const byIndex = new Map<number, THREE.Mesh[]>();
      for (const { mesh, index } of matched) {
        let meshes = byIndex.get(index);
        if (!meshes) {
          meshes = [];
          byIndex.set(index, meshes);
        }
        if (!meshes.includes(mesh)) meshes.push(mesh);
      }
      for (const [index, primitives] of byIndex.entries()) {
        expr.addBind(
          new VRMExpressionMorphTargetBind({
            primitives,
            index,
            weight: 1.0,
          })
        );
      }
      break;
    }
  }
}

function deduplicateSpringBoneJoints(vrm: VRM): void {
  const sb = vrm.springBoneManager;
  if (!sb) return;
  const seenBones = new Set<THREE.Object3D>();
  const duplicates = [];
  for (const joint of sb.joints) {
    if (seenBones.has(joint.bone)) {
      duplicates.push(joint);
    } else {
      seenBones.add(joint.bone);
    }
  }
  for (const dup of duplicates) {
    sb.deleteJoint(dup);
  }
}

function prepareVrm(vrm: VRM): void {
  VRMUtils.removeUnnecessaryVertices(vrm.scene);
  VRMUtils.combineSkeletons(vrm.scene);
  // Align VRM 0.x models to face +Z so VRM 0.x and VRM 1.0 share identical orientation.
  VRMUtils.rotateVRM0(vrm);
  deduplicateSpringBoneJoints(vrm);
  vrm.scene.updateMatrixWorld(true);
  vrm.springBoneManager?.reset();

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
  // VRM SpringBone Verlet integrator assumes a fixed 60 Hz step (dragForce is applied per step).
  private static readonly SPRING_FIXED_DT = 1 / 60;
  private static readonly MAX_SPRING_SUBSTEPS = 4;

  public readonly vrm: VRM;
  private readonly isVrm0: boolean;
  private mixer: THREE.AnimationMixer;
  private currentAction: THREE.AnimationAction | null = null;
  private vrmaPaused = false;
  private vrmaName = "";
  private restHipsPos = new THREE.Vector3(0, 0.9, 0);

  // Fixed-timestep SpringBone accumulator + render-frame slerp cache
  private springAccumulator = 0;
  private springPrevQuats = new Map<THREE.Object3D, THREE.Quaternion>();
  private springCurrQuats = new Map<THREE.Object3D, THREE.Quaternion>();

  // Remote VMC interpolation targets
  private targetBoneQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();
  private targetHipsPos: THREE.Vector3 | null = null;
  private targetBlends = new Map<string, number>();

  // Data-driven procedural animator & auto-blink timer
  private animator = new CharacterAnimator();
  private blinkTimer = 2.0;

  // Voice lip-sync & expression debug state
  private lipSyncEnabled = true;
  private autoBlinkEnabled = true;
  private lipGain = 5.5;
  private lastSpeechRms = 0;
  private targetLipLevel = 0;
  private currentLipLevel = 0;
  private manualExpressions = new Map<string, number>();
  private botExpressionMixer = new BotExpressionMixer();
  private externalVmcBlender = new ExternalVmcBlender();
  private lastSentBlends = new Map<string, number>();
  private firstPersonSetupDone = false;
  private hasFirstPersonAnnotations = false;
  private lookPitch = 0;
  private cachedEyeHeight = 1.52;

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
    this.cachedEyeHeight = this.measureRestEyeHeight();
    this.snapshotSpringQuats();
  }

  private snapshotSpringQuats(): void {
    this.springPrevQuats.clear();
    this.springCurrQuats.clear();
    const sb = this.vrm.springBoneManager;
    if (!sb) return;
    for (const joint of sb.joints) {
      this.springPrevQuats.set(joint.bone, joint.bone.quaternion.clone());
      this.springCurrQuats.set(joint.bone, joint.bone.quaternion.clone());
    }
  }

  /**
   * Resets SpringBone tail history to current world-space pose.
   * Must be called after attaching vrm.scene to a moved/rotated parent root or teleporting.
   */
  public resetSpringBones(): void {
    this.vrm.scene.updateWorldMatrix(true, true);
    this.vrm.springBoneManager?.reset();
    this.springAccumulator = 0;
    this.snapshotSpringQuats();
  }

  /**
   * Updates humanoid/expressions/constraints/materials at full render framerate while
   * stepping SpringBone physics on a deterministic 60 Hz fixed timestep with render-frame
   * quaternion interpolation so high-refresh (120-240Hz) and low-FPS displays stay stable.
   */
  private stepVrm(dt: number): void {
    this.vrm.humanoid.update();
    this.vrm.lookAt?.update(dt);
    this.vrm.expressionManager?.update();
    this.vrm.nodeConstraintManager?.update();
    if (this.vrm.materials) {
      for (const material of this.vrm.materials) {
        const updatable = material as unknown as { update?: (delta: number) => void };
        updatable.update?.(dt);
      }
    }

    const sb = this.vrm.springBoneManager;
    if (!sb || sb.joints.size === 0) return;

    const fixedDt = VrmAvatarController.SPRING_FIXED_DT;
    const maxStepTime = fixedDt * VrmAvatarController.MAX_SPRING_SUBSTEPS;
    this.springAccumulator += Math.min(Math.max(dt, 0), maxStepTime);

    if (this.springAccumulator >= fixedDt) {
      // Restore exact physics-step quaternions before advancing the solver
      for (const joint of sb.joints) {
        const curr = this.springCurrQuats.get(joint.bone);
        if (curr) joint.bone.quaternion.copy(curr);
      }

      let steps = 0;
      while (this.springAccumulator >= fixedDt && steps < VrmAvatarController.MAX_SPRING_SUBSTEPS) {
        for (const joint of sb.joints) {
          let prev = this.springPrevQuats.get(joint.bone);
          if (!prev) {
            prev = new THREE.Quaternion();
            this.springPrevQuats.set(joint.bone, prev);
          }
          prev.copy(joint.bone.quaternion);
        }

        sb.update(fixedDt);

        for (const joint of sb.joints) {
          let curr = this.springCurrQuats.get(joint.bone);
          if (!curr) {
            curr = new THREE.Quaternion();
            this.springCurrQuats.set(joint.bone, curr);
          }
          curr.copy(joint.bone.quaternion);
        }

        this.springAccumulator -= fixedDt;
        steps++;
      }

      if (this.springAccumulator > fixedDt) {
        this.springAccumulator = fixedDt;
      }
    }

    // Interpolate between previous and current 60 Hz physics ticks for smooth high-Hz rendering
    const alpha = THREE.MathUtils.clamp(this.springAccumulator / fixedDt, 0, 1);
    for (const joint of sb.joints) {
      const prev = this.springPrevQuats.get(joint.bone);
      const curr = this.springCurrQuats.get(joint.bone);
      if (prev && curr) {
        joint.bone.quaternion.copy(prev).slerp(curr, alpha);
      }
    }
  }

  private measureRestEyeHeight(): number {
    const rootPos = new THREE.Vector3();
    this.vrm.scene.getWorldPosition(rootPos);
    const head =
      this.vrm.humanoid.getRawBoneNode(VRMHumanBoneName.Head) ??
      this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Head);
    if (head) {
      const headPos = new THREE.Vector3();
      head.getWorldPosition(headPos);
      const h = headPos.y - rootPos.y + 0.08;
      if (h > 0.5 && h < 3.0) {
        return h;
      }
    }
    return 1.52;
  }

  /**
   * Returns static rest-pose eye height relative to model root so first-person
   * camera stays rock-steady without bobbing from breathing or VRMA animations.
   */
  public get restEyeHeight(): number {
    return this.cachedEyeHeight;
  }

  /**
   * Initializes VRMFirstPerson camera layers ONLY for the local player's VRM so
   * first-person hides the local avatar's head without affecting remote players.
   */
  public setupLocalFirstPerson(): void {
    if (this.firstPersonSetupDone) return;
    this.firstPersonSetupDone = true;
    if (this.vrm.firstPerson) {
      this.hasFirstPersonAnnotations = (this.vrm.firstPerson.meshAnnotations?.length ?? 0) > 0;
      this.vrm.firstPerson.setup({
        firstPersonOnlyLayer: VRMFirstPerson.DEFAULT_FIRSTPERSON_ONLY_LAYER,
        thirdPersonOnlyLayer: VRMFirstPerson.DEFAULT_THIRDPERSON_ONLY_LAYER,
      });
    }
  }

  public get supportsFirstPersonLayers(): boolean {
    return this.hasFirstPersonAnnotations;
  }

  public setLookPitch(pitchRad: number): void {
    this.lookPitch = pitchRad;
  }

  /**
   * Returns world-space eye position for first-person camera placement.
   */
  public getEyeWorldPosition(out: THREE.Vector3): THREE.Vector3 {
    const rawHead = this.vrm.humanoid.getRawBoneNode(VRMHumanBoneName.Head);
    if (rawHead) {
      rawHead.getWorldPosition(out);
      out.y += 0.08;
      return out;
    }
    const normHead = this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Head);
    if (normHead) {
      normHead.getWorldPosition(out);
      out.y += 0.08;
      return out;
    }
    this.vrm.scene.getWorldPosition(out);
    out.y += 1.5;
    return out;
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

  public get activeAnimState(): string {
    return this.currentAction ? "vrma" : this.animator.activeState;
  }

  public playVrma(anim: VRMAnimation, name: string, loop = true): void {
    this.stopVrma();
    const clip = createVRMAnimationClip(anim, this.vrm);
    const action = this.mixer.clipAction(clip);
    action.reset();
    if (loop) {
      action.setLoop(THREE.LoopRepeat, Infinity);
    } else {
      action.setLoop(THREE.LoopOnce, 1);
      action.clampWhenFinished = false;
    }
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
      this.animator.reset("idle");
      this.vrm.humanoid.resetNormalizedPose();
      const hips = this.vrm.humanoid.getNormalizedBoneNode(VRMHumanBoneName.Hips);
      if (hips) hips.position.copy(this.restHipsPos);
    }
  }

  /**
   * Feeds voice RMS amplitude [0..1] to drive subtle mouth lip-sync ("aa" expression).
   */
  public setSpeechLevel(rms: number): void {
    this.lastSpeechRms = rms;
    if (!this.lipSyncEnabled) {
      this.targetLipLevel = 0;
      return;
    }
    this.targetLipLevel = Math.min(1, Math.max(0, rms * this.lipGain));
  }

  public setLipSyncEnabled(enabled: boolean): void {
    this.lipSyncEnabled = enabled;
    if (!enabled) {
      this.targetLipLevel = 0;
      this.currentLipLevel = 0;
      if (!this.manualExpressions.has("aa")) {
        this.vrm.expressionManager?.setValue("aa", 0);
      }
    }
  }

  public setLipGain(gain: number): void {
    this.lipGain = THREE.MathUtils.clamp(gain, 1.0, 15.0);
  }

  public setAutoBlinkEnabled(enabled: boolean): void {
    this.autoBlinkEnabled = enabled;
    if (!enabled && !this.manualExpressions.has("blink")) {
      this.vrm.expressionManager?.setValue("blink", 0);
    }
  }

  public getLipSyncDebugState(): LipSyncDebugState {
    return {
      enabled: this.lipSyncEnabled,
      autoBlink: this.autoBlinkEnabled,
      gain: this.lipGain,
      lastRms: this.lastSpeechRms,
      targetLevel: this.targetLipLevel,
      currentLevel: this.currentLipLevel,
    };
  }

  public getExpressionList(): ExpressionListInfo {
    const expr = this.vrm.expressionManager;
    if (!expr) return { presets: [], custom: [] };
    return {
      presets: Object.keys(expr.presetExpressionMap),
      custom: Object.keys(expr.customExpressionMap),
    };
  }

  public getExpressionValue(name: string): number {
    return this.vrm.expressionManager?.getValue(name) ?? 0;
  }

  public getExpressionBindCount(name: string): number {
    return this.vrm.expressionManager?.getExpression(name)?.binds.length ?? 0;
  }

  public setManualExpression(name: string, value: number): void {
    const clamped = THREE.MathUtils.clamp(value, 0, 1);
    if (clamped <= 0.001) {
      this.manualExpressions.delete(name);
      this.vrm.expressionManager?.setValue(name, 0);
    } else {
      this.manualExpressions.set(name, clamped);
      this.vrm.expressionManager?.setValue(name, clamped);
    }
  }

  public resetManualExpressions(): void {
    for (const name of this.manualExpressions.keys()) {
      this.vrm.expressionManager?.setValue(name, 0);
    }
    this.manualExpressions.clear();
  }

  public setBotExpressions(
    blends: Record<string, number>,
    durationMs = 0,
    fadeMs = 250
  ): Record<string, number> {
    const snap = this.botExpressionMixer.setExpressions(blends, durationMs, fadeMs);
    if (Object.keys(blends).length === 0 && fadeMs <= 0) {
      const expr = this.vrm.expressionManager;
      if (expr) {
        for (const e of expr.expressions) {
          if (!this.manualExpressions.has(e.expressionName) && e.expressionName !== "aa" && e.expressionName !== "blink") {
            expr.setValue(e.expressionName, 0);
          }
        }
      }
    }
    return snap;
  }

  public getBotExpressions(): Record<string, number> {
    return this.botExpressionMixer.getActiveSnapshot();
  }

  public setExternalVmcBlendMode(mode: VmcBlendMode): void {
    this.externalVmcBlender.setBlendMode(mode);
  }

  public applyLocalExternalVmcFrame(frame: VmcFrame): void {
    this.externalVmcBlender.applyFrame(frame, this.isVrm0);
  }

  /**
   * Advances local animation across 3 layers:
   * Layer 0 (VRMA / CharacterAnimator) -> Layer 1 (External VMC upper_body/full)
   * -> Layer 2 (manual debug > automated Bot expression > VMC blend > lip-sync > auto-blink)
   * and updates VRM internal constraints & SpringBones.
   */
  public updateLocal(dt: number, locomotion: LocomotionInput | number): void {
    const input: LocomotionInput =
      typeof locomotion === "number"
        ? {
            moveSpeed: locomotion,
            isSprinting: locomotion > 5.0,
            isGrounded: true,
            verticalVelocity: 0,
            justJumped: false,
            justLanded: false,
            posture: "stand",
            lookPitch: this.lookPitch,
          }
        : {
            ...locomotion,
            lookPitch: locomotion.lookPitch ?? this.lookPitch,
          };

    // Layer 0: Base locomotion / VRMA clip
    if (this.currentAction) {
      this.mixer.update(dt);
      if (!this.vrmaPaused && !this.currentAction.isRunning()) {
        this.stopVrma();
      }
    } else {
      this.animator.update(this.vrm, this.isVrm0, this.restHipsPos, dt, input);
    }

    // Layer 1: External UDP/WS VMC override (with 400ms timeout + 0.25s Smoothstep fallback)
    const extVmc = this.externalVmcBlender.applyToVrm(this.vrm, dt);

    // Layer 2: Layered facial expressions & lip-sync
    this.applyAutoBlink(dt);
    this.applyLipSync(dt);

    const expr = this.vrm.expressionManager;
    const botExpr = this.botExpressionMixer.update(dt);
    if (expr) {
      for (const name of extVmc.clearedBlends) {
        if (
          !this.manualExpressions.has(name) &&
          !botExpr.values.has(name) &&
          name !== "aa" &&
          name !== "blink"
        ) {
          expr.setValue(name, 0);
        }
      }
      for (const [name, val] of extVmc.blends.entries()) {
        if (!this.manualExpressions.has(name) && !botExpr.values.has(name)) {
          expr.setValue(name, val);
        }
      }
      for (const name of botExpr.cleared) {
        if (
          !this.manualExpressions.has(name) &&
          !extVmc.blends.has(name) &&
          name !== "aa" &&
          name !== "blink"
        ) {
          expr.setValue(name, 0);
        }
      }
      for (const [name, val] of botExpr.values.entries()) {
        if (!this.manualExpressions.has(name)) {
          expr.setValue(name, val);
        }
      }
      // Apply manual debug slider overrides on top so user can inspect & stream any expression live
      for (const [name, val] of this.manualExpressions.entries()) {
        expr.setValue(name, val);
      }
    }
    this.stepVrm(dt);
  }

  private applyAutoBlink(dt: number): void {
    if (!this.autoBlinkEnabled || this.manualExpressions.has("blink")) {
      return;
    }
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

  private applyLipSync(dt: number): void {
    const smooth = 1 - Math.exp(-22 * dt);
    this.currentLipLevel += (this.targetLipLevel - this.currentLipLevel) * smooth;
    this.targetLipLevel = Math.max(0, this.targetLipLevel - dt * 4.5);
    this.lastSpeechRms = Math.max(0, this.lastSpeechRms - dt * 1.5);
    if (this.manualExpressions.has("aa")) {
      return;
    }
    if (this.currentLipLevel > 0.01) {
      this.vrm.expressionManager?.setValue("aa", this.currentLipLevel);
    } else if (this.currentLipLevel > 0) {
      this.currentLipLevel = 0;
      this.vrm.expressionManager?.setValue("aa", 0);
    }
  }

  /**
   * Samples current normalized humanoid bones & expressions and packs into standard Unity VMC/OSC bundle
   * so both external VMC receivers and VRM 0.x / VRM 1.0 clients decode identical anatomical poses.
   */
  public sampleVmcBundle(): Uint8Array {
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
        pos:
          boneName === VRMHumanBoneName.Hips
            ? vrmToVmcBonePosition([p.x, p.y, p.z], this.isVrm0)
            : [0, 0, 0],
        rot: vrmToVmcBoneRotation([q.x, q.y, q.z, q.w], this.isVrm0),
      });
    }

    const blends: Record<string, number> = {};
    const expr = this.vrm.expressionManager;
    if (expr) {
      const names = new Set<string>(SYNC_EXPRESSION_PRESETS);
      for (const e of expr.expressions) {
        names.add(e.expressionName);
      }
      for (const name of names) {
        const val = expr.getValue(name);
        if (typeof val !== "number") continue;
        const prev = this.lastSentBlends.get(name) ?? 0;
        if (val > 0.005 || prev > 0.005 || name === "blink") {
          blends[name] = val;
          if (val > 0.005) {
            this.lastSentBlends.set(name, val);
          } else {
            this.lastSentBlends.delete(name);
          }
        }
      }
    }
    return packVmcBundle(bones, blends);
  }

  /**
   * Queues incoming standard Unity VMC/OSC frame targets for smooth remote playback.
   */
  public applyVmcFrame(frame: VmcFrame): void {
    for (const b of frame.bones) {
      let q = this.targetBoneQuats.get(b.bone);
      if (!q) {
        q = new THREE.Quaternion();
        this.targetBoneQuats.set(b.bone, q);
      }
      const rot = vmcToVrmBoneRotation(b.rot, this.isVrm0);
      q.set(rot[0], rot[1], rot[2], rot[3]).normalize();

      if (b.bone === VRMHumanBoneName.Hips) {
        if (!this.targetHipsPos) {
          this.targetHipsPos = new THREE.Vector3();
        }
        if (b.pos[0] !== 0 || b.pos[1] !== 0 || b.pos[2] !== 0) {
          const pos = vmcToVrmBonePosition(b.pos, this.isVrm0);
          this.targetHipsPos.set(pos[0], pos[1], pos[2]);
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
    this.stepVrm(dt);
  }

  public dispose(): void {
    this.stopVrma();
    VRMUtils.deepDispose(this.vrm.scene);
  }
}
