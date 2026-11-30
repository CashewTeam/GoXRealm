import * as THREE from "three";
import { VRMFirstPerson } from "@pixiv/three-vrm";
import { VRMAnimation } from "@pixiv/three-vrm-animation";
import {
  normalizeRoomWorldType,
  PlayerState,
  RoomWorldType,
  Transform,
  VmcBlendMode,
  WORLD_TYPE_XR,
  XRWorldSyncData,
} from "../bridge/protocol";
import { VoiceManager } from "../audio/VoiceManager";
import { decodeVmcPacket } from "../vrm/oscVmc";
import {
  computeCameraYawForSeat,
  computeSeatTransform,
  extractYawFromQuat,
  normalizeRoomLayout,
  normalizeRoundRadius,
  ROOM_LAYOUT_ROUND,
  ROOM_LAYOUT_SIDE_BY_SIDE,
} from "./seating";
import {
  detectPointerLockSupport,
  isCameraToggleKey,
  normalizeWheelZoomDelta,
  shouldDisablePointerLockOnFailure,
  shouldPreventInWorldKeyDefault,
} from "./cameraInput";
import { XRWorldRenderer } from "./XRWorldRenderer";
import {
  JUMP_VELOCITY,
  PLAYER_HEIGHT_BY_POSTURE,
  StaticCylinderObstacle,
  XRWorldPhysics,
} from "./XRWorldPhysics";
import {
  ExpressionListInfo,
  LipSyncDebugState,
  loadVrmaFromBuffer,
  loadVrmFromBuffer,
  loadVrmFromUrl,
  VrmAvatarController,
} from "../vrm/VrmAvatar";
import { createStickmanVrm } from "../vrm/StickmanAvatar";
import { CharacterPosture, LocomotionInput } from "../vrm/animations/types";
import {
  BotController,
  BotControllerState,
  BotJoystickInput,
  BotMoveCommand,
  lerpAngle,
} from "../bot/BotController";
import {
  VisionCapture,
  VisionCaptureRequest,
  VisionCaptureResult,
  VisionMode,
  VisionPlayerCandidate,
} from "../bot/VisionCapture";
import { createChatBubbleSprite, createThinkingBubbleSprite } from "./chatBubble";
import { loadPhotoBubbleSprite, PHOTO_BUBBLE_DURATION_MS } from "./photoBubble";

interface NameTagHandle {
  sprite: THREE.Sprite;
  canvas: HTMLCanvasElement;
  texture: THREE.CanvasTexture;
  label: string;
  speaking: boolean;
}

interface ChatBubbleHandle {
  sprite: THREE.Sprite;
  expiresAt: number;
  isThinking?: boolean;
  drawThinkingDots?: (dotCount: number) => void;
  thinkingDotPhase?: number;
  nextThinkingDotAtMs?: number;
}

interface PhotoBubbleHandle {
  sprite: THREE.Sprite;
  worldHeight: number;
  expiresAt: number;
}

interface RemoteAvatar {
  playerId: number;
  name: string;
  root: THREE.Group;
  stickmanCtrl: VrmAvatarController;
  nameTag: NameTagHandle;
  chatBubble: ChatBubbleHandle | null;
  photoBubble: PhotoBubbleHandle | null;
  photoToken: number;
  audioNode: THREE.PositionalAudio | null;
  vrmCtrl: VrmAvatarController | null;
  avatarHash: string;
  loadToken: number;
  speakingUntil: number;
  targetPos: THREE.Vector3;
  targetQuat: THREE.Quaternion;
}

function drawNameTagCanvas(canvas: HTMLCanvasElement, text: string, speaking: boolean): void {
  const ctx = canvas.getContext("2d")!;
  ctx.clearRect(0, 0, canvas.width, canvas.height);

  ctx.fillStyle = speaking ? "rgba(20, 56, 36, 0.86)" : "rgba(15, 20, 32, 0.78)";
  ctx.beginPath();
  ctx.roundRect(12, 12, 232, 40, 12);
  ctx.fill();

  ctx.strokeStyle = speaking ? "#3fb950" : "rgba(255,255,255,0.22)";
  ctx.lineWidth = speaking ? 3 : 2;
  ctx.stroke();

  if (speaking) {
    ctx.fillStyle = "#3fb950";
    ctx.beginPath();
    ctx.arc(32, 32, 6, 0, Math.PI * 2);
    ctx.fill();
  }

  ctx.fillStyle = "#ffffff";
  ctx.font = "bold 22px 'Segoe UI', 'Microsoft YaHei', sans-serif";
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  const displayText = text.slice(0, 15);
  ctx.fillText(displayText, speaking ? 136 : 128, 33);
}

function createNameTag(text: string): NameTagHandle {
  const canvas = document.createElement("canvas");
  canvas.width = 256;
  canvas.height = 64;
  drawNameTagCanvas(canvas, text, false);

  const texture = new THREE.CanvasTexture(canvas);
  texture.colorSpace = THREE.SRGBColorSpace;
  const mat = new THREE.SpriteMaterial({ map: texture, transparent: true, depthTest: false });
  const sprite = new THREE.Sprite(mat);
  sprite.scale.set(1.6, 0.4, 1);
  sprite.position.set(0, 2.05, 0);
  return { sprite, canvas, texture, label: text, speaking: false };
}

function setNameTagSpeaking(tag: NameTagHandle, speaking: boolean): void {
  if (tag.speaking === speaking) return;
  tag.speaking = speaking;
  drawNameTagCanvas(tag.canvas, tag.label, speaking);
  tag.texture.needsUpdate = true;
}

function disposeSprite(sprite: THREE.Sprite): void {
  const mat = sprite.material as THREE.SpriteMaterial;
  mat.map?.dispose();
  mat.dispose();
}

export type CameraMode = "third" | "first";

export class World {
  private container: HTMLElement;
  private scene: THREE.Scene;
  private camera: THREE.PerspectiveCamera;
  private renderer: THREE.WebGLRenderer;
  private clock = new THREE.Clock();
  private voiceManager: VoiceManager | null = null;

  private localRoot: THREE.Group | null = null;
  private localStickman: VrmAvatarController | null = null;
  private localNameTag: NameTagHandle | null = null;
  private localChatBubble: ChatBubbleHandle | null = null;
  private localPhotoBubble: PhotoBubbleHandle | null = null;
  private localPhotoToken = 0;
  private localVrm: VrmAvatarController | null = null;
  private pendingVrma: { anim: VRMAnimation; name: string; loop: boolean } | null = null;

  private get activeLocalAvatar(): VrmAvatarController | null {
    return this.localVrm ?? this.localStickman;
  }

  private localPos = new THREE.Vector3(0, 0, 0);
  private localVelY = 0;
  private localQuat = new THREE.Quaternion();
  private posture: CharacterPosture = "stand";
  private isSprinting = false;
  private wasGrounded = true;
  private currentCameraHeightFactor = 1.0;
  private currentThirdTargetY = 1.35;
  private currentFirstForwardOffset = 0.12;
  private lastHideLocalBody = false;
  private assignedSeatIndex = 1;
  private assignedSpawnTransform: Transform = computeSeatTransform(ROOM_LAYOUT_ROUND, 1);
  private seatGuideGroup: THREE.Group | null = null;
  private defaultWorldGroup = new THREE.Group();
  private xrFallbackGrid: THREE.GridHelper | null = null;
  private xrWorldRenderer = new XRWorldRenderer();
  private xrPhysics = new XRWorldPhysics();
  private remotes = new Map<number, RemoteAvatar>();

  // Camera & game-style Pointer Lock look state
  private cameraMode: CameraMode = "third";
  private camYaw = 0;
  private camPitch = 0.25;
  private camDist = 4.2;
  private isPointerLocked = false;
  private isNativePointerLocked = false;
  private webPointerLockSupported = true;
  private nativePointerLockSupported = false;
  private pointerLockFailureCount = 0;
  private operationActive = false;
  private lastPointerLockExitAt = 0;
  private lastPointerLockEnterAt = 0;
  private pendingAutoLock = false;
  private autoLockRetryTimer: number | null = null;
  private lockAttemptInFlight = false;
  private waitingForEscapeLock = false;
  private escapeLockTimer: number | null = null;
  private isLeftDragging = false;
  private isRightDragging = false;
  private lastMouseX = 0;
  private lastMouseY = 0;
  private hasLastMouse = false;
  private trackedMouseX = 0;
  private trackedMouseY = 0;
  private hasTrackedMouse = false;
  private tempEyePos = new THREE.Vector3();
  private tempLookAt = new THREE.Vector3();

  private keys = new Set<string>();
  private inputEnabled = false;
  private userInputSuppressed = false;
  private botController = new BotController();
  private botControlActive = false;
  private pendingBotJump = false;
  private botLookPitch = 0;
  private vmcBlendMode: VmcBlendMode = "upper_body";
  private visionCapture = new VisionCapture();
  private sunLight: THREE.DirectionalLight | null = null;
  private lastFrameAt = performance.now();
  private bgLastTickAt = performance.now();
  private bgTickTimer: number | null = null;
  private syncAccumulator = 0;
  private onLocalTransform?: (tf: Transform) => void;
  private onLocalVmc?: (oscBytes: Uint8Array) => void;
  private onCoordsUpdate?: (pos: THREE.Vector3) => void;
  private onCameraModeChange?: (mode: CameraMode) => void;
  private onPointerLockChange?: (locked: boolean) => void;
  private onPointerLockSupportChange?: (supported: boolean) => void;
  private nativePointerLock?: {
    lock: () => Promise<boolean>;
    unlock: () => Promise<void>;
  };
  private onCanvasInteract?: () => void;

  constructor(
    container: HTMLElement,
    opts: {
      voiceManager?: VoiceManager;
      onLocalTransform?: (tf: Transform) => void;
      onLocalVmc?: (oscBytes: Uint8Array) => void;
      onCoordsUpdate?: (pos: THREE.Vector3) => void;
      onCameraModeChange?: (mode: CameraMode) => void;
      onPointerLockChange?: (locked: boolean) => void;
      onPointerLockSupportChange?: (supported: boolean) => void;
      nativePointerLock?: {
        lock: () => Promise<boolean>;
        unlock: () => Promise<void>;
      };
      onCanvasInteract?: () => void;
    }
  ) {
    this.container = container;
    this.voiceManager = opts.voiceManager ?? null;
    this.onLocalTransform = opts.onLocalTransform;
    this.onLocalVmc = opts.onLocalVmc;
    this.onCoordsUpdate = opts.onCoordsUpdate;
    this.onCameraModeChange = opts.onCameraModeChange;
    this.onPointerLockChange = opts.onPointerLockChange;
    this.onPointerLockSupportChange = opts.onPointerLockSupportChange;
    this.nativePointerLock = opts.nativePointerLock;
    this.onCanvasInteract = opts.onCanvasInteract;

    this.scene = new THREE.Scene();
    this.scene.background = new THREE.Color(0x111722);
    this.scene.fog = new THREE.Fog(0x111722, 24, 75);

    this.camera = new THREE.PerspectiveCamera(
      62,
      container.clientWidth / Math.max(1, container.clientHeight),
      0.06,
      200
    );
    this.applyCameraLayers();
    if (this.voiceManager) {
      this.camera.add(this.voiceManager.listener);
    }
    this.scene.add(this.camera);

    this.renderer = new THREE.WebGLRenderer({ antialias: true });
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
    this.renderer.setSize(container.clientWidth, container.clientHeight);
    this.renderer.outputColorSpace = THREE.SRGBColorSpace;
    this.renderer.shadowMap.enabled = true;
    this.renderer.shadowMap.type = THREE.PCFSoftShadowMap;
    container.appendChild(this.renderer.domElement);

    this.buildEnvironment();
    this.bindEvents();
    this.animate();
  }

  private buildEnvironment(): void {
    const hemi = new THREE.HemisphereLight(0xdce8ff, 0x263248, 1.0);
    this.scene.add(hemi);

    const sun = new THREE.DirectionalLight(0xffffff, 1.4);
    sun.position.set(12, 20, 10);
    sun.castShadow = true;
    sun.shadow.mapSize.set(1024, 1024);
    sun.shadow.camera.near = 1;
    sun.shadow.camera.far = 60;
    const d = 18;
    sun.shadow.camera.left = -d;
    sun.shadow.camera.right = d;
    sun.shadow.camera.top = d;
    sun.shadow.camera.bottom = -d;
    this.sunLight = sun;
    this.scene.add(sun);

    this.defaultWorldGroup.name = "DefaultWorldGroup";
    const floor = new THREE.Mesh(
      new THREE.PlaneGeometry(120, 120),
      new THREE.MeshStandardMaterial({ color: 0x1a2232, roughness: 0.9 })
    );
    floor.rotation.x = -Math.PI / 2;
    floor.receiveShadow = true;
    this.defaultWorldGroup.add(floor);

    const grid = new THREE.GridHelper(100, 100, 0x3b63a8, 0x24314a);
    grid.position.y = 0.004;
    this.defaultWorldGroup.add(grid);

    const pillarMat = new THREE.MeshStandardMaterial({ color: 0x2b3a55, roughness: 0.6 });
    const ringPoints: [number, number][] = [
      [8, 8],
      [-8, 8],
      [8, -8],
      [-8, -8],
    ];
    const staticPillars: StaticCylinderObstacle[] = [];
    for (const [x, z] of ringPoints) {
      const pillar = new THREE.Mesh(new THREE.CylinderGeometry(0.45, 0.55, 3.2, 12), pillarMat);
      pillar.position.set(x, 1.6, z);
      pillar.castShadow = true;
      pillar.receiveShadow = true;
      this.defaultWorldGroup.add(pillar);
      staticPillars.push({ x, z, radius: 0.55, minY: 0, maxY: 3.2 });
    }
    this.xrPhysics.setStaticObstacles(staticPillars);
    this.scene.add(this.defaultWorldGroup);

    const xrGrid = new THREE.GridHelper(60, 60, 0x2a3b58, 0x1a2436);
    xrGrid.position.y = -0.02;
    xrGrid.visible = false;
    this.xrFallbackGrid = xrGrid;
    this.scene.add(xrGrid);
    this.scene.add(this.xrWorldRenderer.root);
  }

  public setWorldType(worldType: RoomWorldType): void {
    const normalized = normalizeRoomWorldType(worldType);
    const isXR = normalized === WORLD_TYPE_XR;
    this.defaultWorldGroup.visible = !isXR;
    if (this.xrFallbackGrid) {
      this.xrFallbackGrid.visible = isXR;
    }
    this.xrWorldRenderer.root.visible = isXR;
    if (!isXR) {
      this.xrWorldRenderer.clear();
      this.xrPhysics.clear();
      this.xrPhysics.setStaticObstacles([
        { x: 8, z: 8, radius: 0.55, minY: 0, maxY: 3.2 },
        { x: -8, z: 8, radius: 0.55, minY: 0, maxY: 3.2 },
        { x: 8, z: -8, radius: 0.55, minY: 0, maxY: 3.2 },
        { x: -8, z: -8, radius: 0.55, minY: 0, maxY: 3.2 },
      ]);
    } else {
      this.xrPhysics.setStaticObstacles([]);
    }
  }

  public applyXRWorldSync(sync: XRWorldSyncData): number {
    this.xrPhysics.applySync(sync);
    return this.xrWorldRenderer.applySync(sync);
  }

  public setXRLabelsVisible(visible: boolean): void {
    this.xrWorldRenderer.setLabelsVisible(visible);
  }

  public setXRMeshWireframe(enabled: boolean): void {
    this.xrWorldRenderer.setMeshWireframe(enabled);
  }

  public getXRPlaneCount(): number {
    return this.xrWorldRenderer.itemCount;
  }

  public getXRItemCount(): number {
    return this.xrWorldRenderer.itemCount;
  }

  public setSessionActive(active: boolean, localName?: string, _localPlayerId?: number): void {
    this.inputEnabled = active;
    if (!active) {
      this.setWorldType(0);
      this.posture = "stand";
      this.isSprinting = false;
      this.wasGrounded = true;
      this.currentCameraHeightFactor = 1.0;
      this.currentThirdTargetY = 1.35;
      this.currentFirstForwardOffset = 0.12;
      this.botController.stop();
      this.pendingBotJump = false;
      this.botLookPitch = 0;
      this.exitOperationMode();
      this.clearSeatGuides();
    }
    this.clearLocalAvatar();
    this.clearRemotePlayers();

    if (active && localName) {
      this.localRoot = new THREE.Group();
      const stickmanCtrl = new VrmAvatarController(createStickmanVrm());
      stickmanCtrl.setupLocalFirstPerson();
      stickmanCtrl.setExternalVmcBlendMode(this.vmcBlendMode);
      this.localStickman = stickmanCtrl;
      this.localNameTag = createNameTag(localName);
      this.localNameTag.sprite.position.y = stickmanCtrl.headHeight;
      this.localRoot.add(stickmanCtrl.vrm.scene);
      this.localRoot.add(this.localNameTag.sprite);

      const initialTf = computeSeatTransform(ROOM_LAYOUT_ROUND, 1);
      this.scene.add(this.localRoot);
      this.applySeatPose(1, initialTf, false);
      this.applyCameraLayers();
    }
  }

  public applySeatPose(seatIndex: number, spawnTransform?: Transform, syncImmediately = true): void {
    const seat = Math.max(1, seatIndex || 1);
    const tf: Transform = spawnTransform
      ? { pos: [...spawnTransform.pos], rot: [...spawnTransform.rot] }
      : computeSeatTransform(ROOM_LAYOUT_ROUND, seat);

    this.assignedSeatIndex = seat;
    this.assignedSpawnTransform = tf;
    this.posture = "stand";
    this.isSprinting = false;
    this.wasGrounded = true;
    this.currentCameraHeightFactor = 1.0;
    this.currentThirdTargetY = 1.35;
    this.currentFirstForwardOffset = 0.12;
    this.applyCameraLayers();
    this.localPos.set(tf.pos[0], tf.pos[1], tf.pos[2]);
    this.localVelY = 0;
    this.localQuat.set(tf.rot[0], tf.rot[1], tf.rot[2], tf.rot[3]).normalize();
    this.camYaw = computeCameraYawForSeat(tf);
    this.camPitch = this.cameraMode === "first" ? 0.0 : 0.22;

    if (this.localRoot) {
      this.localRoot.position.copy(this.localPos);
      this.localRoot.quaternion.copy(this.localQuat);
    }
    this.activeLocalAvatar?.resetSpringBones();
    this.updateCamera();
    this.onCoordsUpdate?.(this.localPos);

    if (syncImmediately) {
      this.onLocalTransform?.({
        pos: [this.localPos.x, this.localPos.y, this.localPos.z],
        rot: [this.localQuat.x, this.localQuat.y, this.localQuat.z, this.localQuat.w],
      });
    }
  }

  public resetToAssignedSeat(): number {
    this.botController.stop();
    this.pendingBotJump = false;
    this.botLookPitch = 0;
    this.applySeatPose(this.assignedSeatIndex, this.assignedSpawnTransform, true);
    return this.assignedSeatIndex;
  }

  public snapRemoteToSeat(playerId: number, tf: Transform): void {
    const remote = this.remotes.get(playerId);
    if (!remote) return;
    remote.targetPos.set(tf.pos[0], tf.pos[1], tf.pos[2]);
    remote.targetQuat.set(tf.rot[0], tf.rot[1], tf.rot[2], tf.rot[3]).normalize();
    remote.root.position.copy(remote.targetPos);
    remote.root.quaternion.copy(remote.targetQuat);
    remote.vrmCtrl?.resetSpringBones();
  }

  private clearSeatGuides(): void {
    if (!this.seatGuideGroup) return;
    this.seatGuideGroup.traverse((obj) => {
      if (obj instanceof THREE.Mesh || obj instanceof THREE.Line) {
        obj.geometry.dispose();
        const mats = Array.isArray(obj.material) ? obj.material : [obj.material];
        for (const m of mats) {
          if (m instanceof THREE.MeshBasicMaterial && m.map) {
            m.map.dispose();
          }
          m.dispose();
        }
      } else if (obj instanceof THREE.Sprite) {
        disposeSprite(obj);
      }
    });
    this.scene.remove(this.seatGuideGroup);
    this.seatGuideGroup = null;
  }

  private createFloorDecalMesh(
    text: string,
    colorHex: string,
    width: number,
    height: number,
    fontSize = 56,
    canvasWidth = 192,
    canvasHeight = 192
  ): THREE.Mesh {
    const canvas = document.createElement("canvas");
    canvas.width = canvasWidth;
    canvas.height = canvasHeight;
    const ctx = canvas.getContext("2d")!;
    ctx.clearRect(0, 0, canvas.width, canvas.height);

    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    ctx.font = `700 ${fontSize}px -apple-system, BlinkMacSystemFont, "SF Pro Display", "PingFang SC", sans-serif`;
    ctx.shadowColor = "rgba(0, 0, 0, 0.72)";
    ctx.shadowBlur = 8;
    ctx.fillStyle = colorHex;
    ctx.fillText(text, canvasWidth / 2, canvasHeight / 2);

    const tex = new THREE.CanvasTexture(canvas);
    tex.colorSpace = THREE.SRGBColorSpace;
    tex.anisotropy = 4;

    const geo = new THREE.PlaneGeometry(width, height);
    geo.rotateX(-Math.PI / 2);

    const mat = new THREE.MeshBasicMaterial({
      map: tex,
      transparent: true,
      depthTest: true,
      depthWrite: false,
      polygonOffset: true,
      polygonOffsetFactor: -2,
    });
    return new THREE.Mesh(geo, mat);
  }

  public setRoomSeatingGuides(
    layoutType: number,
    maxSeats: number,
    localSeat: number,
    occupiedByOthers: Map<number, string>,
    roundRadius?: number
  ): void {
    this.clearSeatGuides();
    const normLayout = normalizeRoomLayout(layoutType);
    const radius = normalizeRoundRadius(roundRadius);
    const totalSeats = Math.max(1, Math.min(28, maxSeats || 7));
    const group = new THREE.Group();

    // Draw reference ring (Round) or shared Screen marker at 12 o'clock / -Z
    if (normLayout === ROOM_LAYOUT_ROUND) {
      const ringGeo = new THREE.RingGeometry(radius - 0.018, radius + 0.018, 64);
      ringGeo.rotateX(-Math.PI / 2);
      const ringMat = new THREE.MeshBasicMaterial({
        color: 0x3b63a8,
        transparent: true,
        opacity: 0.48,
      });
      const ringMesh = new THREE.Mesh(ringGeo, ringMat);
      ringMesh.position.y = 0.008;
      group.add(ringMesh);
    }

    // Screen ("屏占 / Screen") focal marker painted flat on the floor
    const screenMat = new THREE.MeshBasicMaterial({
      color: 0x5c7cfa,
      transparent: true,
      opacity: 0.72,
    });
    const screenBar = new THREE.Mesh(
      new THREE.BoxGeometry(normLayout === ROOM_LAYOUT_SIDE_BY_SIDE ? 2.8 : 0.9, 0.025, 0.07),
      screenMat
    );
    screenBar.position.set(0, 0.014, -radius);
    group.add(screenBar);

    const screenDecal = this.createFloorDecalMesh("屏占 Screen", "#9ec5ff", 1.1, 0.42, 42, 320, 128);
    screenDecal.position.set(0, 0.016, -radius - 0.24);
    group.add(screenDecal);

    for (let seat = 1; seat <= totalSeats; seat++) {
      const tf = computeSeatTransform(normLayout, seat, radius);
      const isMine = seat === localSeat;
      const isOther = occupiedByOthers.has(seat);
      const padColor = isMine ? 0x0a84ff : isOther ? 0x30d158 : 0x56647a;
      const labelHex = isMine ? "#dbeeff" : isOther ? "#b7f7c4" : "#9aa6ba";

      const padGroup = new THREE.Group();
      padGroup.position.set(tf.pos[0], 0.01, tf.pos[2]);
      padGroup.quaternion.set(tf.rot[0], tf.rot[1], tf.rot[2], tf.rot[3]);

      const discGeo = new THREE.CircleGeometry(0.26, 24);
      discGeo.rotateX(-Math.PI / 2);
      const discMat = new THREE.MeshBasicMaterial({
        color: padColor,
        transparent: true,
        opacity: isMine ? 0.55 : isOther ? 0.38 : 0.22,
      });
      padGroup.add(new THREE.Mesh(discGeo, discMat));

      const ringGeo = new THREE.RingGeometry(0.25, 0.285, 24);
      ringGeo.rotateX(-Math.PI / 2);
      const ringMat = new THREE.MeshBasicMaterial({
        color: padColor,
        transparent: true,
        opacity: isMine ? 0.95 : 0.65,
      });
      const rim = new THREE.Mesh(ringGeo, ringMat);
      rim.position.y = 0.002;
      padGroup.add(rim);

      // Forward facing chevron cone on local +Z edge of seat pad
      const arrowGeo = new THREE.ConeGeometry(0.065, 0.14, 3);
      arrowGeo.rotateX(Math.PI / 2);
      const arrowMat = new THREE.MeshBasicMaterial({
        color: padColor,
        transparent: true,
        opacity: isMine ? 0.95 : 0.65,
      });
      const arrow = new THREE.Mesh(arrowGeo, arrowMat);
      arrow.position.set(0, 0.015, 0.34);
      padGroup.add(arrow);

      // Flat floor decal oriented with padGroup (180deg flip so numbers face outward/radially as requested)
      const decal = this.createFloorDecalMesh(`#${seat}`, labelHex, 0.44, 0.44, 68, 160, 160);
      decal.position.set(0, 0.006, 0);
      padGroup.add(decal);

      group.add(padGroup);
    }

    this.seatGuideGroup = group;
    this.scene.add(group);
  }

  public get currentCameraMode(): CameraMode {
    return this.cameraMode;
  }

  public get pointerLocked(): boolean {
    return this.isPointerLocked || this.isNativePointerLocked;
  }

  public get isPointerLockSupported(): boolean {
    return this.webPointerLockSupported || this.nativePointerLockSupported;
  }

  public get isOperationActive(): boolean {
    return this.operationActive || this.isPointerLocked || this.isNativePointerLocked;
  }

  public setNativePointerLockSupported(supported: boolean): void {
    if (this.nativePointerLockSupported === supported) return;
    this.nativePointerLockSupported = supported;
    if (!supported && this.isNativePointerLocked) {
      this.isNativePointerLocked = false;
    }
    this.onPointerLockSupportChange?.(this.isPointerLockSupported);
    if (
      supported &&
      this.operationActive &&
      this.inputEnabled &&
      !this.webPointerLockSupported &&
      !this.isNativePointerLocked
    ) {
      void this.acquireNativePointerLock();
    }
  }

  public handleNativePointerDelta(dx: number, dy: number): void {
    if (!this.inputEnabled || !this.operationActive || !this.isNativePointerLocked) return;
    if (!Number.isFinite(dx) || !Number.isFinite(dy)) return;
    if (Math.abs(dx) > 400 || Math.abs(dy) > 400) return;
    this.applyLookDelta(dx, dy);
  }

  public handleNativePointerLockChange(locked: boolean): void {
    if (!locked && this.isNativePointerLocked) {
      this.isNativePointerLocked = false;
      this.lastPointerLockExitAt = performance.now();
      this.exitOperationMode();
    }
  }

  private setDragLooking(dragging: boolean): void {
    document.body.classList.toggle("drag-looking", dragging);
  }

  private markWebPointerLockUnsupported(): void {
    if (!this.webPointerLockSupported) return;
    this.webPointerLockSupported = false;
    this.cancelPendingPointerLock();
    this.onPointerLockSupportChange?.(this.isPointerLockSupported);
    if (this.operationActive && this.inputEnabled && this.nativePointerLockSupported && !this.isNativePointerLocked) {
      void this.acquireNativePointerLock();
    }
  }

  private async acquireNativePointerLock(): Promise<boolean> {
    if (
      !this.inputEnabled ||
      !this.operationActive ||
      !this.nativePointerLockSupported ||
      !this.nativePointerLock
    ) {
      return false;
    }
    if (this.isNativePointerLocked) {
      return true;
    }
    if (this.lockAttemptInFlight) {
      return false;
    }
    this.lockAttemptInFlight = true;
    try {
      const ok = await this.nativePointerLock.lock();
      if (ok) {
        if (!this.operationActive || !this.inputEnabled) {
          void this.nativePointerLock.unlock();
          return false;
        }
        this.isNativePointerLocked = true;
        this.isLeftDragging = false;
        this.isRightDragging = false;
        this.setDragLooking(false);
        return true;
      }
      this.nativePointerLockSupported = false;
      this.onPointerLockSupportChange?.(this.isPointerLockSupported);
      return false;
    } catch {
      this.nativePointerLockSupported = false;
      this.onPointerLockSupportChange?.(this.isPointerLockSupported);
      return false;
    } finally {
      this.lockAttemptInFlight = false;
    }
  }

  /**
   * Shared look delta entry point for Pointer Lock, drag-look fallback, and optional native bridges.
   */
  public applyLookDelta(dx: number, dy: number): void {
    const sensitivity = 0.0026;
    this.camYaw -= dx * sensitivity;
    const pitchMin = this.cameraMode === "first" ? -1.35 : -0.25;
    const pitchMax = this.cameraMode === "first" ? 1.35 : 1.25;
    this.camPitch = THREE.MathUtils.clamp(this.camPitch + dy * sensitivity, pitchMin, pitchMax);
  }

  public get lastUnlockTimestamp(): number {
    return this.lastPointerLockExitAt;
  }

  public get isPendingPointerLock(): boolean {
    return this.pendingAutoLock;
  }

  public cancelPendingPointerLock(): void {
    this.pendingAutoLock = false;
    this.waitingForEscapeLock = false;
    if (this.autoLockRetryTimer !== null) {
      window.clearTimeout(this.autoLockRetryTimer);
      this.autoLockRetryTimer = null;
    }
    if (this.escapeLockTimer !== null) {
      window.clearTimeout(this.escapeLockTimer);
      this.escapeLockTimer = null;
    }
  }

  public toggleCameraMode(): CameraMode {
    const next: CameraMode = this.cameraMode === "third" ? "first" : "third";
    this.setCameraMode(next);
    return next;
  }

  public setCameraMode(mode: CameraMode, notify = true): void {
    this.cameraMode = mode;
    if (mode === "third") {
      this.camPitch = THREE.MathUtils.clamp(this.camPitch, -0.25, 1.25);
    } else {
      this.camPitch = THREE.MathUtils.clamp(this.camPitch, -1.35, 1.35);
    }
    this.applyCameraLayers();
    if (notify) {
      this.onCameraModeChange?.(mode);
    }
  }

  private scheduleCooldownRetry(deferOnFailure: boolean): void {
    if (!deferOnFailure) return;
    this.pendingAutoLock = true;
    if (this.autoLockRetryTimer !== null) return;
    const sinceExit = performance.now() - this.lastPointerLockExitAt;
    // Chromium/WebView2 enforces a ~1.25s security cooldown after Escape unlocks pointer lock.
    if (sinceExit >= 0 && sinceExit < 1450) {
      const delay = sinceExit < 1270 ? Math.max(80, Math.ceil(1285 - sinceExit)) : 120;
      this.autoLockRetryTimer = window.setTimeout(() => {
        this.autoLockRetryTimer = null;
        if (this.inputEnabled && this.operationActive && this.pendingAutoLock && !this.isPointerLocked) {
          void this.requestPointerLock({ deferOnFailure: true });
        }
      }, delay);
    }
  }

  public setUserInputSuppressed(suppressed: boolean): void {
    this.userInputSuppressed = suppressed;
    if (suppressed) {
      this.keys.clear();
      this.isRightDragging = false;
      this.exitOperationMode();
    }
  }

  public setBotControlActive(active: boolean): void {
    this.botControlActive = active;
    this.botController.setPaused(!active);
    if (!active) {
      this.pendingBotJump = false;
    }
  }

  public setBotMoveCommand(cmd: BotMoveCommand): BotControllerState {
    if (!this.inputEnabled) {
      throw new Error("当前未连接到房间，请先连接服务器后再执行移动指令");
    }
    return this.botController.setCommand(cmd);
  }

  public pushBotJoystickInput(input: BotJoystickInput): void {
    if (!this.inputEnabled || !this.botControlActive) return;
    this.botController.pushJoystick(input);
  }

  public getBotMotionState(): BotControllerState {
    return this.botController.getState();
  }

  public setBotAction(opts: { posture?: CharacterPosture; jump?: boolean }): {
    posture: CharacterPosture;
    jumped: boolean;
    animState: string;
  } {
    if (!this.inputEnabled) {
      throw new Error("当前未连接到房间");
    }
    if (opts.posture && (opts.posture === "stand" || opts.posture === "crouch" || opts.posture === "prone")) {
      this.posture = opts.posture;
      this.applyCameraLayers();
    }
    let jumped = false;
    if (opts.jump) {
      this.pendingBotJump = true;
      jumped = true;
    }
    return {
      posture: this.posture,
      jumped,
      animState: this.activeLocalAvatar?.activeAnimState ?? this.posture,
    };
  }

  public setBotExpression(
    blends: Record<string, number>,
    durationMs = 0,
    fadeMs = 250
  ): Record<string, number> {
    if (!this.localVrm) {
      throw new Error("当前尚未加载 VRM 模型");
    }
    return this.localVrm.setBotExpressions(blends, durationMs, fadeMs);
  }

  public getBotWorldSnapshot() {
    const yaw = extractYawFromQuat([this.localQuat.x, this.localQuat.y, this.localQuat.z, this.localQuat.w]);
    const now = performance.now();
    const remotePlayers = Array.from(this.remotes.values()).map((r) => ({
      playerId: r.playerId,
      name: r.name,
      pos: [r.root.position.x, r.root.position.y, r.root.position.z] as [number, number, number],
      rot: [r.root.quaternion.x, r.root.quaternion.y, r.root.quaternion.z, r.root.quaternion.w] as [
        number,
        number,
        number,
        number,
      ],
      speaking: r.speakingUntil > now,
      hasVrm: r.vrmCtrl !== null,
    }));
    const exprs = this.getLocalExpressions();
    return {
      inWorld: this.inputEnabled,
      localTransform: {
        pos: [this.localPos.x, this.localPos.y, this.localPos.z] as [number, number, number],
        rot: [this.localQuat.x, this.localQuat.y, this.localQuat.z, this.localQuat.w] as [
          number,
          number,
          number,
          number,
        ],
      },
      yaw,
      pitch: this.botControlActive ? this.botLookPitch : this.cameraMode === "first" ? this.camPitch : 0,
      posture: this.posture,
      animState: this.activeLocalAvatar?.activeAnimState ?? (this.posture === "stand" ? "idle" : this.posture),
      motion: this.botController.getState(),
      hasLocalVrm: this.localVrm !== null,
      vrmaPlaying: this.activeLocalAvatar?.hasVrma ?? false,
      vrmaName: this.activeLocalAvatar?.activeVrmaName ?? "",
      activeExpressions: this.localVrm ? this.localVrm.getBotExpressions() : {},
      availableExpressions: [...exprs.presets, ...exprs.custom],
      remotePlayers,
    };
  }

  public async captureBotVision(req: VisionCaptureRequest): Promise<VisionCaptureResult> {
    if (!this.inputEnabled) {
      throw new Error("当前未连接到房间，请先连接服务器后再抓取视觉画面");
    }
    const mode: VisionMode =
      req.mode === "look_at" || req.mode === "overview" ? req.mode : "first_person";
    const yaw = extractYawFromQuat([
      this.localQuat.x,
      this.localQuat.y,
      this.localQuat.z,
      this.localQuat.w,
    ]);
    const eyeHeight =
      (this.activeLocalAvatar ? this.activeLocalAvatar.restEyeHeight : 1.52) *
      this.currentCameraHeightFactor;
    const lookPitch = this.botControlActive
      ? this.botLookPitch
      : this.cameraMode === "first"
        ? this.camPitch
        : 0;

    const now = performance.now();
    const candidates: VisionPlayerCandidate[] = Array.from(this.remotes.values()).map((r) => {
      const avatar = r.vrmCtrl ?? r.stickmanCtrl;
      return {
        playerId: r.playerId,
        name: r.name,
        pos: [r.root.position.x, r.root.position.y, r.root.position.z],
        rot: [r.root.quaternion.x, r.root.quaternion.y, r.root.quaternion.z, r.root.quaternion.w],
        headHeight: avatar.headHeight - 0.15,
        speaking: r.speakingUntil > now,
        hasVrm: r.vrmCtrl !== null,
      };
    });

    // Ensure first_person capture matches first-person body hiding without mutating normal HUD view state.
    const prevNameVisible = this.localNameTag?.sprite.visible ?? true;
    const prevChatVisible = this.localChatBubble?.sprite.visible ?? true;
    const prevVrmVisible = this.localVrm?.vrm.scene.visible ?? true;
    const prevStickmanVisible = this.localStickman?.vrm.scene.visible ?? true;

    if (mode === "first_person") {
      if (this.localNameTag) this.localNameTag.sprite.visible = false;
      if (this.localChatBubble) this.localChatBubble.sprite.visible = false;
      if (this.localVrm && !this.localVrm.supportsFirstPersonLayers) {
        this.localVrm.vrm.scene.visible = false;
      } else if (this.localStickman && !this.localVrm && !this.localStickman.supportsFirstPersonLayers) {
        this.localStickman.vrm.scene.visible = false;
      }
    }

    try {
      return await this.visionCapture.capture(this.renderer, this.scene, {
        request: req,
        localPos: this.localPos,
        localYaw: yaw,
        localEyeHeight: eyeHeight,
        localLookPitch: lookPitch,
        candidates,
      });
    } finally {
      if (mode === "first_person") {
        if (this.localNameTag) this.localNameTag.sprite.visible = prevNameVisible;
        if (this.localChatBubble) this.localChatBubble.sprite.visible = prevChatVisible;
        if (this.localVrm) this.localVrm.vrm.scene.visible = prevVrmVisible;
        if (this.localStickman) this.localStickman.vrm.scene.visible = prevStickmanVisible;
      }
    }
  }

  public setBotModeOptions(opts: { backgroundTick: boolean; lowPowerRender: boolean }): void {
    const pixelRatio = opts.lowPowerRender ? 1 : Math.min(window.devicePixelRatio, 2);
    this.renderer.setPixelRatio(pixelRatio);
    this.renderer.shadowMap.enabled = !opts.lowPowerRender;
    if (this.sunLight) {
      this.sunLight.castShadow = !opts.lowPowerRender;
    }

    if (opts.backgroundTick && this.bgTickTimer === null) {
      this.bgLastTickAt = performance.now();
      this.bgTickTimer = window.setInterval(() => {
        const now = performance.now();
        // Keep physics, animations & 25Hz network sync running if rAF is throttled when backgrounded.
        if (now - this.lastFrameAt > 65) {
          const dt = Math.min(Math.max((now - this.bgLastTickAt) / 1000, 0.001), 0.05);
          this.bgLastTickAt = now;
          this.clock.getDelta();
          this.stepFrame(dt, now, false);
        } else {
          this.bgLastTickAt = now;
        }
      }, 40);
    } else if (!opts.backgroundTick && this.bgTickTimer !== null) {
      window.clearInterval(this.bgTickTimer);
      this.bgTickTimer = null;
    }
  }

  public enterOperationMode(seedPos?: { x: number; y: number }, waitForEscapeRelease = false): Promise<boolean> {
    if (!this.inputEnabled || this.userInputSuppressed) {
      return Promise.resolve(false);
    }
    const wasActive = this.operationActive || this.isPointerLocked;
    this.operationActive = true;
    if (seedPos) {
      this.lastMouseX = seedPos.x;
      this.lastMouseY = seedPos.y;
      this.hasLastMouse = true;
    } else if (this.hasTrackedMouse) {
      this.lastMouseX = this.trackedMouseX;
      this.lastMouseY = this.trackedMouseY;
      this.hasLastMouse = true;
    } else {
      this.hasLastMouse = false;
    }
    if (!wasActive) {
      this.onPointerLockChange?.(true);
    }
    if (!this.webPointerLockSupported) {
      if (this.nativePointerLockSupported && this.nativePointerLock) {
        return this.acquireNativePointerLock();
      }
      return Promise.resolve(false);
    }
    if (waitForEscapeRelease) {
      this.waitingForEscapeLock = true;
      this.pendingAutoLock = true;
      if (this.escapeLockTimer !== null) {
        window.clearTimeout(this.escapeLockTimer);
      }
      // Fallback in case keyup("Escape") is missed while switching focus.
      this.escapeLockTimer = window.setTimeout(() => {
        this.escapeLockTimer = null;
        this.waitingForEscapeLock = false;
        if (this.inputEnabled && this.operationActive && this.webPointerLockSupported && !this.isPointerLocked) {
          void this.requestPointerLock({ deferOnFailure: true });
        }
      }, 260);
      return Promise.resolve(false);
    }
    return this.requestPointerLock({ deferOnFailure: true });
  }

  public exitOperationMode(): void {
    const wasActive = this.operationActive || this.isPointerLocked || this.isNativePointerLocked;
    const hadNativeLock = this.isNativePointerLocked || (this.nativePointerLockSupported && this.lockAttemptInFlight);
    this.operationActive = false;
    this.isNativePointerLocked = false;
    this.isLeftDragging = false;
    this.isRightDragging = false;
    this.setDragLooking(false);
    this.hasLastMouse = false;
    this.keys.clear();
    this.cancelPendingPointerLock();
    if (hadNativeLock) {
      void this.nativePointerLock?.unlock();
    }
    if (document.pointerLockElement === this.renderer.domElement) {
      document.exitPointerLock();
      return;
    }
    if (wasActive) {
      this.onPointerLockChange?.(false);
    }
  }

  public requestPointerLock(opts?: { deferOnFailure?: boolean }): Promise<boolean> {
    if (!this.inputEnabled) {
      return Promise.resolve(false);
    }
    if (!this.webPointerLockSupported) {
      if (this.nativePointerLockSupported && this.operationActive && this.nativePointerLock) {
        return this.acquireNativePointerLock();
      }
      return Promise.resolve(false);
    }
    const dom = this.renderer.domElement;
    if (document.pointerLockElement === dom) {
      this.cancelPendingPointerLock();
      this.isPointerLocked = true;
      this.pointerLockFailureCount = 0;
      this.lockAttemptInFlight = false;
      return Promise.resolve(true);
    }

    const deferOnFailure = opts?.deferOnFailure !== false;
    const ae = document.activeElement;
    if (ae instanceof HTMLElement && ae !== dom) {
      ae.blur();
    }
    try {
      dom.focus({ preventScroll: true });
    } catch {
      // Ignore focus errors if element is not yet focusable.
    }

    const reqFn = dom.requestPointerLock as (() => Promise<void> | void) | undefined;
    if (typeof reqFn !== "function") {
      this.markWebPointerLockUnsupported();
      return Promise.resolve(false);
    }

    const handleLockFailure = () => {
      this.pointerLockFailureCount += 1;
      if (shouldDisablePointerLockOnFailure(performance.now(), this.lastPointerLockExitAt, this.pointerLockFailureCount)) {
        this.markWebPointerLockUnsupported();
      } else {
        this.scheduleCooldownRetry(deferOnFailure);
      }
    };

    this.lockAttemptInFlight = true;
    try {
      const ret = reqFn.call(dom);
      if (ret && typeof (ret as Promise<void>).then === "function") {
        return (ret as Promise<void>).then(
          () => {
            this.lockAttemptInFlight = false;
            const locked = document.pointerLockElement === dom;
            if (locked) {
              this.pointerLockFailureCount = 0;
              if (!this.operationActive) {
                document.exitPointerLock?.();
              } else {
                this.cancelPendingPointerLock();
              }
            } else {
              handleLockFailure();
            }
            return locked;
          },
          () => {
            this.lockAttemptInFlight = false;
            handleLockFailure();
            return false;
          }
        );
      }

      return new Promise<boolean>((resolve) => {
        window.setTimeout(() => {
          this.lockAttemptInFlight = false;
          const locked = document.pointerLockElement === dom;
          if (locked) {
            this.pointerLockFailureCount = 0;
            this.cancelPendingPointerLock();
          } else {
            handleLockFailure();
          }
          resolve(locked);
        }, 0);
      });
    } catch {
      this.lockAttemptInFlight = false;
      handleLockFailure();
      return Promise.resolve(false);
    }
  }

  public exitPointerLock(): void {
    this.cancelPendingPointerLock();
    if (document.pointerLockElement === this.renderer.domElement) {
      document.exitPointerLock();
    }
  }

  private applyCameraLayers(): void {
    const isFirst = this.cameraMode === "first";
    const hideLocalBody = isFirst && (this.posture !== "stand" || this.currentCameraHeightFactor < 0.96);
    this.lastHideLocalBody = hideLocalBody;

    // Layer 0: world + remote players + shared local body
    this.camera.layers.enable(0);
    if (isFirst) {
      this.camera.layers.enable(VRMFirstPerson.DEFAULT_FIRSTPERSON_ONLY_LAYER);
      this.camera.layers.disable(VRMFirstPerson.DEFAULT_THIRDPERSON_ONLY_LAYER);
    } else {
      this.camera.layers.disable(VRMFirstPerson.DEFAULT_FIRSTPERSON_ONLY_LAYER);
      this.camera.layers.enable(VRMFirstPerson.DEFAULT_THIRDPERSON_ONLY_LAYER);
    }

    // Hide local name tag / chat bubble / head (and full body when crouching/prone) in first-person.
    if (this.localNameTag) {
      this.localNameTag.sprite.visible = !isFirst;
    }
    if (this.localChatBubble) {
      this.localChatBubble.sprite.visible = !isFirst;
    }
    if (this.localStickman) {
      if (this.localVrm) {
        this.localStickman.vrm.scene.visible = false;
      } else {
        this.localStickman.vrm.scene.visible = !hideLocalBody;
      }
    }
    if (this.localVrm) {
      if (!this.localVrm.supportsFirstPersonLayers) {
        this.localVrm.vrm.scene.visible = !isFirst;
      } else {
        this.localVrm.vrm.scene.visible = !hideLocalBody;
      }
    }
  }

  private clearLocalAvatar(): void {
    if (this.localChatBubble && this.localRoot) {
      this.localRoot.remove(this.localChatBubble.sprite);
      disposeSprite(this.localChatBubble.sprite);
      this.localChatBubble = null;
    }
    if (this.localPhotoBubble && this.localRoot) {
      this.localRoot.remove(this.localPhotoBubble.sprite);
      disposeSprite(this.localPhotoBubble.sprite);
      this.localPhotoBubble = null;
    }
    this.localPhotoToken += 1;
    if (this.localVrm) {
      this.localRoot?.remove(this.localVrm.vrm.scene);
      this.localVrm.dispose();
      this.localVrm = null;
    }
    if (this.localStickman) {
      this.localRoot?.remove(this.localStickman.vrm.scene);
      this.localStickman.dispose();
      this.localStickman = null;
    }
    if (this.localNameTag) {
      disposeSprite(this.localNameTag.sprite);
      this.localNameTag = null;
    }
    if (this.localRoot) {
      this.scene.remove(this.localRoot);
      this.localRoot = null;
    }
    this.pendingVrma = null;
  }

  public async setLocalVrm(buffer: ArrayBuffer): Promise<void> {
    if (!this.localRoot) {
      throw new Error("尚未进入房间");
    }
    const vrm = await loadVrmFromBuffer(buffer);

    if (this.localVrm) {
      this.localRoot.remove(this.localVrm.vrm.scene);
      this.localVrm.dispose();
      this.localVrm = null;
    }
    if (this.localStickman) {
      this.localStickman.stopVrma();
      this.localStickman.vrm.scene.visible = false;
    }

    const ctrl = new VrmAvatarController(vrm);
    ctrl.setupLocalFirstPerson();
    ctrl.setExternalVmcBlendMode(this.vmcBlendMode);
    this.localRoot.add(vrm.scene);
    ctrl.resetSpringBones();
    this.localVrm = ctrl;
    if (this.localNameTag) {
      this.localNameTag.sprite.position.y = ctrl.headHeight;
    }
    this.applyCameraLayers();

    if (this.pendingVrma) {
      ctrl.playVrma(this.pendingVrma.anim, this.pendingVrma.name, this.pendingVrma.loop);
    }
  }

  public async loadLocalVrma(buffer: ArrayBuffer, name: string, loop = true): Promise<void> {
    const anim = await loadVrmaFromBuffer(buffer);
    this.pendingVrma = { anim, name, loop };
    this.activeLocalAvatar?.playVrma(anim, name, loop);
  }

  public toggleLocalVrmaPause(): boolean {
    return this.activeLocalAvatar ? this.activeLocalAvatar.toggleVrmaPause() : false;
  }

  public stopLocalVrma(): void {
    this.pendingVrma = null;
    this.localVrm?.stopVrma();
    this.localStickman?.stopVrma();
  }

  public get hasLocalVrm(): boolean {
    return this.localVrm !== null;
  }

  public getLocalExpressions(): ExpressionListInfo {
    return this.localVrm ? this.localVrm.getExpressionList() : { presets: [], custom: [] };
  }

  public getLocalExpressionValue(name: string): number {
    return this.localVrm ? this.localVrm.getExpressionValue(name) : 0;
  }

  public getLocalExpressionBindCount(name: string): number {
    return this.localVrm ? this.localVrm.getExpressionBindCount(name) : 0;
  }

  public setLocalManualExpression(name: string, value: number): void {
    this.localVrm?.setManualExpression(name, value);
  }

  public resetLocalManualExpressions(): void {
    this.localVrm?.resetManualExpressions();
  }

  public setLocalLipSyncEnabled(enabled: boolean): void {
    this.localVrm?.setLipSyncEnabled(enabled);
  }

  public setLocalLipGain(gain: number): void {
    this.localVrm?.setLipGain(gain);
  }

  public setLocalAutoBlinkEnabled(enabled: boolean): void {
    this.localVrm?.setAutoBlinkEnabled(enabled);
  }

  public getLocalLipSyncDebug(): LipSyncDebugState | null {
    return this.localVrm ? this.localVrm.getLipSyncDebugState() : null;
  }

  public setLocalSpeaking(rms: number, speaking: boolean): void {
    if (this.localNameTag) {
      setNameTagSpeaking(this.localNameTag, speaking);
    }
    if (speaking && this.localVrm) {
      this.localVrm.setSpeechLevel(rms);
    }
  }

  public setRemoteSpeaking(playerId: number, rms: number): void {
    const remote = this.remotes.get(playerId);
    if (!remote) return;
    if (rms > 0.008) {
      remote.speakingUntil = performance.now() + 260;
      setNameTagSpeaking(remote.nameTag, true);
      remote.vrmCtrl?.setSpeechLevel(rms);
    }
  }

  public showChatBubble(target: "local" | number, text: string): void {
    const now = performance.now();
    const { sprite, durationMs } = createChatBubbleSprite(text);
    const expiresAt = now + durationMs;

    if (target === "local") {
      if (!this.localRoot) {
        disposeSprite(sprite);
        return;
      }
      if (this.localChatBubble) {
        this.localRoot.remove(this.localChatBubble.sprite);
        disposeSprite(this.localChatBubble.sprite);
      }
      const baseY = this.localNameTag ? this.localNameTag.sprite.position.y : 2.05;
      const photoOffset = this.localPhotoBubble ? this.localPhotoBubble.worldHeight + 0.06 : 0;
      sprite.position.set(0, baseY + 0.22 + photoOffset, 0);
      sprite.visible = this.cameraMode !== "first";
      this.localRoot.add(sprite);
      this.localChatBubble = { sprite, expiresAt };
      return;
    }

    const remote = this.remotes.get(target);
    if (!remote) {
      disposeSprite(sprite);
      return;
    }
    if (remote.chatBubble) {
      remote.root.remove(remote.chatBubble.sprite);
      disposeSprite(remote.chatBubble.sprite);
    }
    const photoOffset = remote.photoBubble ? remote.photoBubble.worldHeight + 0.06 : 0;
    sprite.position.set(0, remote.nameTag.sprite.position.y + 0.22 + photoOffset, 0);
    remote.root.add(sprite);
    remote.chatBubble = { sprite, expiresAt };
  }

  public setThinkingBubble(
    target: "local" | number,
    active: boolean,
    text = "思考中",
    ttlMs = 30000
  ): void {
    if (!active) {
      if (target === "local") {
        if (this.localChatBubble?.isThinking && this.localRoot) {
          this.localRoot.remove(this.localChatBubble.sprite);
          disposeSprite(this.localChatBubble.sprite);
          this.localChatBubble = null;
        }
        return;
      }
      const remote = this.remotes.get(target);
      if (remote?.chatBubble?.isThinking) {
        remote.root.remove(remote.chatBubble.sprite);
        disposeSprite(remote.chatBubble.sprite);
        remote.chatBubble = null;
      }
      return;
    }

    const now = performance.now();
    const clampedTtl = Math.min(120000, Math.max(1000, ttlMs || 30000));
    const { sprite, drawDots } = createThinkingBubbleSprite(text || "思考中");
    const expiresAt = now + clampedTtl;
    const handle: ChatBubbleHandle = {
      sprite,
      expiresAt,
      isThinking: true,
      drawThinkingDots: drawDots,
      thinkingDotPhase: 1,
      nextThinkingDotAtMs: now + 450,
    };

    if (target === "local") {
      if (!this.localRoot) {
        disposeSprite(sprite);
        return;
      }
      if (this.localChatBubble) {
        this.localRoot.remove(this.localChatBubble.sprite);
        disposeSprite(this.localChatBubble.sprite);
      }
      const baseY = this.localNameTag ? this.localNameTag.sprite.position.y : 2.05;
      const photoOffset = this.localPhotoBubble ? this.localPhotoBubble.worldHeight + 0.06 : 0;
      sprite.position.set(0, baseY + 0.22 + photoOffset, 0);
      sprite.visible = this.cameraMode !== "first";
      this.localRoot.add(sprite);
      this.localChatBubble = handle;
      return;
    }

    const remote = this.remotes.get(target);
    if (!remote) {
      disposeSprite(sprite);
      return;
    }
    if (remote.chatBubble) {
      remote.root.remove(remote.chatBubble.sprite);
      disposeSprite(remote.chatBubble.sprite);
    }
    const photoOffset = remote.photoBubble ? remote.photoBubble.worldHeight + 0.06 : 0;
    sprite.position.set(0, remote.nameTag.sprite.position.y + 0.22 + photoOffset, 0);
    remote.root.add(sprite);
    remote.chatBubble = handle;
  }

  public showPhotoBubble(
    target: "local" | number,
    dataUrl: string,
    senderName: string,
    durationMs = PHOTO_BUBBLE_DURATION_MS
  ): void {
    if (target === "local") {
      if (!this.localRoot) return;
      const token = ++this.localPhotoToken;
      void loadPhotoBubbleSprite(dataUrl, senderName, durationMs)
        .then(({ sprite, worldHeight, durationMs: dur }) => {
          if (!this.localRoot || this.localPhotoToken !== token) {
            disposeSprite(sprite);
            return;
          }
          if (this.localPhotoBubble) {
            this.localRoot.remove(this.localPhotoBubble.sprite);
            disposeSprite(this.localPhotoBubble.sprite);
          }
          const baseY = this.localNameTag ? this.localNameTag.sprite.position.y : 2.05;
          sprite.position.set(0, baseY + 0.22, 0);
          sprite.visible = this.cameraMode !== "first";
          this.localRoot.add(sprite);
          this.localPhotoBubble = {
            sprite,
            worldHeight,
            expiresAt: performance.now() + dur,
          };
          if (this.localChatBubble) {
            this.localChatBubble.sprite.position.y = baseY + 0.22 + worldHeight + 0.06;
          }
        })
        .catch(() => {});
      return;
    }

    const remote = this.remotes.get(target);
    if (!remote) return;
    const token = ++remote.photoToken;
    void loadPhotoBubbleSprite(dataUrl, senderName, durationMs)
      .then(({ sprite, worldHeight, durationMs: dur }) => {
        const current = this.remotes.get(target);
        if (!current || current.photoToken !== token) {
          disposeSprite(sprite);
          return;
        }
        if (current.photoBubble) {
          current.root.remove(current.photoBubble.sprite);
          disposeSprite(current.photoBubble.sprite);
        }
        const baseY = current.nameTag.sprite.position.y;
        sprite.position.set(0, baseY + 0.22, 0);
        current.root.add(sprite);
        current.photoBubble = {
          sprite,
          worldHeight,
          expiresAt: performance.now() + dur,
        };
        if (current.chatBubble) {
          current.chatBubble.sprite.position.y = baseY + 0.22 + worldHeight + 0.06;
        }
      })
      .catch(() => {});
  }

  public upsertRemotePlayer(p: PlayerState, avatarUrl?: string): void {
    let remote = this.remotes.get(p.playerId);
    if (!remote) {
      const root = new THREE.Group();
      const stickmanCtrl = new VrmAvatarController(createStickmanVrm());
      const nameTag = createNameTag(p.name);
      nameTag.sprite.position.y = stickmanCtrl.headHeight;
      root.add(stickmanCtrl.vrm.scene);
      root.add(nameTag.sprite);

      let audioNode: THREE.PositionalAudio | null = null;
      if (this.voiceManager) {
        audioNode = this.voiceManager.createRemoteChannel(p.playerId);
        audioNode.position.set(0, 1.55, 0);
        root.add(audioNode);
      }

      root.position.set(p.transform.pos[0], p.transform.pos[1], p.transform.pos[2]);
      root.quaternion.set(p.transform.rot[0], p.transform.rot[1], p.transform.rot[2], p.transform.rot[3]);
      this.scene.add(root);

      remote = {
        playerId: p.playerId,
        name: p.name,
        root,
        stickmanCtrl,
        nameTag,
        chatBubble: null,
        photoBubble: null,
        photoToken: 0,
        audioNode,
        vrmCtrl: null,
        avatarHash: "",
        loadToken: 0,
        speakingUntil: 0,
        targetPos: root.position.clone(),
        targetQuat: root.quaternion.clone(),
      };
      this.remotes.set(p.playerId, remote);
    }

    if (p.avatarHash && avatarUrl) {
      void this.loadRemoteAvatar(p.playerId, p.avatarHash, avatarUrl);
    }
  }

  public async loadRemoteAvatar(playerId: number, avatarHash: string, url: string): Promise<void> {
    const remote = this.remotes.get(playerId);
    if (!remote || !avatarHash || remote.avatarHash === avatarHash) {
      return;
    }
    remote.avatarHash = avatarHash;
    const token = ++remote.loadToken;

    try {
      const vrm = await loadVrmFromUrl(url);
      const current = this.remotes.get(playerId);
      if (!current || current.loadToken !== token) {
        new VrmAvatarController(vrm).dispose();
        return;
      }

      if (current.vrmCtrl) {
        current.root.remove(current.vrmCtrl.vrm.scene);
        current.vrmCtrl.dispose();
        current.vrmCtrl = null;
      }
      current.stickmanCtrl.vrm.scene.visible = false;
      const ctrl = new VrmAvatarController(vrm);
      current.root.add(vrm.scene);
      ctrl.resetSpringBones();
      current.vrmCtrl = ctrl;
      current.nameTag.sprite.position.y = ctrl.headHeight;
      if (current.audioNode) {
        current.audioNode.position.y = Math.max(1.0, ctrl.headHeight - 0.35);
      }
    } catch (err) {
      console.error(`Failed to load remote VRM for player ${playerId}:`, err);
    }
  }

  public removeRemotePlayer(playerId: number): void {
    const remote = this.remotes.get(playerId);
    if (remote) {
      if (remote.chatBubble) {
        remote.root.remove(remote.chatBubble.sprite);
        disposeSprite(remote.chatBubble.sprite);
      }
      if (remote.photoBubble) {
        remote.root.remove(remote.photoBubble.sprite);
        disposeSprite(remote.photoBubble.sprite);
      }
      remote.photoToken += 1;
      if (remote.vrmCtrl) {
        remote.root.remove(remote.vrmCtrl.vrm.scene);
        remote.vrmCtrl.dispose();
      }
      remote.root.remove(remote.stickmanCtrl.vrm.scene);
      remote.stickmanCtrl.dispose();
      disposeSprite(remote.nameTag.sprite);
      this.voiceManager?.removeRemoteChannel(playerId);
      this.scene.remove(remote.root);
      this.remotes.delete(playerId);
    }
  }

  public applyRemoteTransform(playerId: number, tf: Transform): void {
    const remote = this.remotes.get(playerId);
    if (!remote) return;
    remote.targetPos.set(tf.pos[0], tf.pos[1], tf.pos[2]);
    remote.targetQuat.set(tf.rot[0], tf.rot[1], tf.rot[2], tf.rot[3]).normalize();
  }

  public setBotVmcBlendMode(mode: VmcBlendMode): void {
    this.vmcBlendMode = mode === "full" ? "full" : "upper_body";
    this.localVrm?.setExternalVmcBlendMode(this.vmcBlendMode);
    this.localStickman?.setExternalVmcBlendMode(this.vmcBlendMode);
  }

  public applyLocalExternalVmc(oscBytes: Uint8Array): void {
    const avatar = this.activeLocalAvatar;
    if (!avatar) return;
    const frame = decodeVmcPacket(oscBytes);
    avatar.applyLocalExternalVmcFrame(frame);
  }

  public applyRemoteVmc(playerId: number, oscBytes: Uint8Array): void {
    const remote = this.remotes.get(playerId);
    if (!remote) return;
    const avatar = remote.vrmCtrl ?? remote.stickmanCtrl;
    const frame = decodeVmcPacket(oscBytes);
    avatar.applyVmcFrame(frame);
  }

  public clearRemotePlayers(): void {
    for (const id of Array.from(this.remotes.keys())) {
      this.removeRemotePlayer(id);
    }
  }

  public getRemoteCount(): number {
    return this.remotes.size;
  }

  private bindEvents(): void {
    const dom = this.renderer.domElement;
    this.webPointerLockSupported = detectPointerLockSupport(dom);
    if (!this.webPointerLockSupported) {
      this.onPointerLockSupportChange?.(this.isPointerLockSupported);
    }

    window.addEventListener("resize", () => {
      const w = this.container.clientWidth;
      const h = Math.max(1, this.container.clientHeight);
      this.camera.aspect = w / h;
      this.camera.updateProjectionMatrix();
      this.renderer.setSize(w, h);
    });

    window.addEventListener("keydown", (e) => {
      const typing = this.isTypingInInput();
      if (
        shouldPreventInWorldKeyDefault(e, {
          inWorld: this.inputEnabled && !this.userInputSuppressed,
          operationActive: this.operationActive,
          typingInInput: typing,
        })
      ) {
        e.preventDefault();
      }
      if (isCameraToggleKey(e, typing)) {
        if (this.inputEnabled && !this.userInputSuppressed) {
          this.toggleCameraMode();
        }
        return;
      }
      if (e.code === "Escape" || typing || this.userInputSuppressed) return;
      if (this.inputEnabled && !e.repeat && !e.ctrlKey && !e.metaKey && !e.altKey) {
        if (e.code === "KeyC") {
          this.posture = this.posture === "crouch" ? "stand" : "crouch";
          this.applyCameraLayers();
        } else if (e.code === "KeyZ") {
          this.posture = this.posture === "prone" ? "stand" : "prone";
          this.applyCameraLayers();
        }
      }
      this.keys.add(e.code);
      if (
        this.inputEnabled &&
        this.operationActive &&
        this.webPointerLockSupported &&
        this.pendingAutoLock &&
        !this.isPointerLocked &&
        !this.lockAttemptInFlight &&
        e.code !== "Tab" &&
        e.code !== "KeyT" &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey
      ) {
        void this.requestPointerLock({ deferOnFailure: true });
      }
    });
    window.addEventListener("keyup", (e) => {
      this.keys.delete(e.code);
      if (e.code === "Escape" && this.waitingForEscapeLock) {
        this.waitingForEscapeLock = false;
        if (this.escapeLockTimer !== null) {
          window.clearTimeout(this.escapeLockTimer);
        }
        // Wait 1 frame after Escape keyup so Chromium never treats the same Escape press as a lock-exit gesture.
        this.escapeLockTimer = window.setTimeout(() => {
          this.escapeLockTimer = null;
          if (this.inputEnabled && this.operationActive && this.webPointerLockSupported && !this.isPointerLocked) {
            void this.requestPointerLock({ deferOnFailure: true });
          }
        }, 20);
      }
    });
    window.addEventListener("blur", () => {
      this.keys.clear();
      this.isLeftDragging = false;
      this.isRightDragging = false;
      this.setDragLooking(false);
      this.exitOperationMode();
    });

    dom.tabIndex = -1;
    dom.addEventListener("contextmenu", (e) => e.preventDefault());

    // Game-style mouse look: Web Pointer Lock, macOS Native Pointer Lock, or drag-look fallback.
    dom.addEventListener("mousedown", (e) => {
      if (!this.inputEnabled || this.userInputSuppressed) return;
      void this.voiceManager?.resumeAudioContext();
      if (e.button === 0 && document.pointerLockElement !== dom && !this.isNativePointerLocked) {
        this.onCanvasInteract?.();
        if (!this.isPointerLockSupported) {
          this.isLeftDragging = true;
          this.lastMouseX = e.clientX;
          this.lastMouseY = e.clientY;
          this.hasLastMouse = true;
          this.setDragLooking(true);
          if (!this.operationActive) {
            void this.enterOperationMode({ x: e.clientX, y: e.clientY });
          }
        } else {
          void this.enterOperationMode({ x: e.clientX, y: e.clientY });
        }
      } else if (e.button === 2 && !this.isNativePointerLocked) {
        this.isRightDragging = true;
        this.lastMouseX = e.clientX;
        this.lastMouseY = e.clientY;
        this.hasLastMouse = true;
        this.setDragLooking(true);
      }
    });

    dom.addEventListener("click", (e) => {
      if (!this.inputEnabled || this.userInputSuppressed || e.button !== 0 || document.pointerLockElement === dom) return;
      if (!this.webPointerLockSupported) return;
      this.onCanvasInteract?.();
      if (!this.lockAttemptInFlight) {
        void this.enterOperationMode({ x: e.clientX, y: e.clientY });
      }
    });

    document.addEventListener("pointerlockchange", () => {
      const wasLocked = this.isPointerLocked;
      const wasOperating = this.operationActive || wasLocked;
      this.isPointerLocked = document.pointerLockElement === dom;
      this.lockAttemptInFlight = false;
      if (this.isPointerLocked) {
        this.pointerLockFailureCount = 0;
        this.lastPointerLockEnterAt = performance.now();
        this.cancelPendingPointerLock();
        this.operationActive = true;
        if (!wasOperating) {
          this.onPointerLockChange?.(true);
        }
      } else {
        this.keys.clear();
        if (wasLocked) {
          this.lastPointerLockExitAt = performance.now();
          this.operationActive = false;
          this.isLeftDragging = false;
          this.isRightDragging = false;
          this.setDragLooking(false);
          this.hasLastMouse = false;
          this.cancelPendingPointerLock();
          this.onPointerLockChange?.(false);
        }
      }
    });

    document.addEventListener("pointerlockerror", () => {
      this.lockAttemptInFlight = false;
      this.pointerLockFailureCount += 1;
      if (shouldDisablePointerLockOnFailure(performance.now(), this.lastPointerLockExitAt, this.pointerLockFailureCount)) {
        this.markWebPointerLockUnsupported();
      }
    });

    window.addEventListener("mouseup", () => {
      this.isLeftDragging = false;
      this.isRightDragging = false;
      this.setDragLooking(false);
    });

    window.addEventListener("mousemove", (e) => {
      if (this.isNativePointerLocked) {
        return;
      }
      this.trackedMouseX = e.clientX;
      this.trackedMouseY = e.clientY;
      this.hasTrackedMouse = true;

      if (!this.inputEnabled) return;
      let dx = 0;
      let dy = 0;
      if (this.isPointerLocked) {
        dx = e.movementX;
        dy = e.movementY;
        // Filter occasional Chromium/WebView2 pointer-lock jump spikes (tighter right on lock upgrade)
        const maxDelta = performance.now() - this.lastPointerLockEnterAt < 80 ? 150 : 300;
        if (Math.abs(dx) > maxDelta || Math.abs(dy) > maxDelta) return;
      } else if (this.isLeftDragging || this.isRightDragging) {
        if (this.hasLastMouse) {
          dx = e.clientX - this.lastMouseX;
          dy = e.clientY - this.lastMouseY;
        }
        this.lastMouseX = e.clientX;
        this.lastMouseY = e.clientY;
        this.hasLastMouse = true;
        if (Math.abs(dx) > 250 || Math.abs(dy) > 250) return;
      } else if (this.operationActive && this.webPointerLockSupported) {
        // Instant 0ms camera look while Chromium's post-Escape pointer-lock cooldown completes in background
        if (this.hasLastMouse) {
          dx = e.clientX - this.lastMouseX;
          dy = e.clientY - this.lastMouseY;
        }
        this.lastMouseX = e.clientX;
        this.lastMouseY = e.clientY;
        this.hasLastMouse = true;
        if (Math.abs(dx) > 250 || Math.abs(dy) > 250) return;
      } else {
        return;
      }

      this.applyLookDelta(dx, dy);
    });

    dom.addEventListener(
      "wheel",
      (e) => {
        if (e.ctrlKey) {
          // Prevent trackpad pinch gestures on the 3D canvas from zooming the entire WebView UI.
          e.preventDefault();
        }
        if (!this.inputEnabled || this.cameraMode === "first") return;
        this.camDist = THREE.MathUtils.clamp(this.camDist + normalizeWheelZoomDelta(e), 1.6, 12.0);
      },
      { passive: false }
    );
  }

  private isTypingInInput(): boolean {
    const el = document.activeElement;
    return (
      el instanceof HTMLInputElement ||
      el instanceof HTMLTextAreaElement ||
      el instanceof HTMLSelectElement ||
      (el instanceof HTMLElement && el.isContentEditable)
    );
  }

  private animate = (): void => {
    requestAnimationFrame(this.animate);
    const dt = Math.min(this.clock.getDelta(), 0.05);
    const now = performance.now();
    this.lastFrameAt = now;
    this.stepFrame(dt, now, true);
  };

  private stepFrame(dt: number, now: number, renderScene: boolean): void {
    if (this.inputEnabled && this.localRoot) {
      const locomotion = this.updateLocalPlayer(dt);
      const localAvatar = this.activeLocalAvatar;
      localAvatar?.setLookPitch(locomotion.lookPitch ?? 0);
      localAvatar?.updateLocal(dt, locomotion);
      this.updateCamera(dt);

      if (this.localChatBubble) {
        if (now > this.localChatBubble.expiresAt) {
          this.localRoot.remove(this.localChatBubble.sprite);
          disposeSprite(this.localChatBubble.sprite);
          this.localChatBubble = null;
        } else if (
          this.localChatBubble.isThinking &&
          this.localChatBubble.drawThinkingDots &&
          now >= (this.localChatBubble.nextThinkingDotAtMs ?? 0)
        ) {
          const nextPhase = ((this.localChatBubble.thinkingDotPhase ?? 1) % 3) + 1;
          this.localChatBubble.thinkingDotPhase = nextPhase;
          this.localChatBubble.nextThinkingDotAtMs = now + 450;
          this.localChatBubble.drawThinkingDots(nextPhase);
        }
      }
      if (this.localPhotoBubble && now > this.localPhotoBubble.expiresAt) {
        this.localRoot.remove(this.localPhotoBubble.sprite);
        disposeSprite(this.localPhotoBubble.sprite);
        this.localPhotoBubble = null;
        if (this.localChatBubble) {
          const baseY = this.localNameTag ? this.localNameTag.sprite.position.y : 2.05;
          this.localChatBubble.sprite.position.y = baseY + 0.22;
        }
      }

      // Stream Transform + VMC/OSC at 25Hz
      this.syncAccumulator += dt;
      if (this.syncAccumulator >= 0.04) {
        this.syncAccumulator = 0;
        this.onLocalTransform?.({
          pos: [this.localPos.x, this.localPos.y, this.localPos.z],
          rot: [this.localQuat.x, this.localQuat.y, this.localQuat.z, this.localQuat.w],
        });
        if (localAvatar && this.onLocalVmc) {
          const osc = localAvatar.sampleVmcBundle();
          if (osc.byteLength > 0) {
            this.onLocalVmc(osc);
          }
        }
      }
    } else {
      const t = this.clock.elapsedTime * 0.15;
      this.camera.position.set(Math.sin(t) * 10, 5.5, Math.cos(t) * 10);
      this.camera.lookAt(0, 1.2, 0);
    }

    // Smoothly interpolate remote players, VRM bones, speaking indicators & chat bubbles
    const alpha = 1 - Math.exp(-14 * dt);
    for (const remote of this.remotes.values()) {
      remote.root.position.lerp(remote.targetPos, alpha);
      remote.root.quaternion.slerp(remote.targetQuat, alpha);
      (remote.vrmCtrl ?? remote.stickmanCtrl).updateRemote(dt);

      if (remote.speakingUntil > 0 && now > remote.speakingUntil) {
        remote.speakingUntil = 0;
        setNameTagSpeaking(remote.nameTag, false);
      }
      if (remote.chatBubble) {
        if (now > remote.chatBubble.expiresAt) {
          remote.root.remove(remote.chatBubble.sprite);
          disposeSprite(remote.chatBubble.sprite);
          remote.chatBubble = null;
        } else if (
          remote.chatBubble.isThinking &&
          remote.chatBubble.drawThinkingDots &&
          now >= (remote.chatBubble.nextThinkingDotAtMs ?? 0)
        ) {
          const nextPhase = ((remote.chatBubble.thinkingDotPhase ?? 1) % 3) + 1;
          remote.chatBubble.thinkingDotPhase = nextPhase;
          remote.chatBubble.nextThinkingDotAtMs = now + 450;
          remote.chatBubble.drawThinkingDots(nextPhase);
        }
      }
      if (remote.photoBubble && now > remote.photoBubble.expiresAt) {
        remote.root.remove(remote.photoBubble.sprite);
        disposeSprite(remote.photoBubble.sprite);
        remote.photoBubble = null;
        if (remote.chatBubble) {
          remote.chatBubble.sprite.position.y = remote.nameTag.sprite.position.y + 0.22;
        }
      }
    }

    if (renderScene) {
      this.renderer.render(this.scene, this.camera);
    }
  }

  private updateLocalPlayer(dt: number): LocomotionInput {
    let isSprinting = false;
    let activeSpeed = 0;
    let desiredDx = 0;
    let desiredDz = 0;

    if (this.botControlActive) {
      const localYaw = extractYawFromQuat([
        this.localQuat.x,
        this.localQuat.y,
        this.localQuat.z,
        this.localQuat.w,
      ]);
      const eyeHeight =
        (this.activeLocalAvatar ? this.activeLocalAvatar.restEyeHeight : 1.52) *
        this.currentCameraHeightFactor;
      const botOut = this.botController.step(dt, {
        localPos: this.localPos,
        localYaw,
        eyeHeight,
        postureHeight: PLAYER_HEIGHT_BY_POSTURE[this.posture] ?? PLAYER_HEIGHT_BY_POSTURE.stand,
        navWorld: this.xrPhysics,
        getPlayerPos: (playerId) => {
          const r = this.remotes.get(playerId);
          return r ? r.root.position : null;
        },
      });

      if (botOut.teleportTo) {
        const tp = botOut.teleportTo;
        this.localPos.set(tp.x, tp.y, tp.z);
        this.localVelY = 0;
        this.wasGrounded = true;
        this.localQuat.setFromAxisAngle(new THREE.Vector3(0, 1, 0), tp.yaw);
        if (this.cameraMode === "first") {
          this.camYaw = tp.yaw + Math.PI;
          this.camPitch = botOut.targetLookPitch ?? 0;
        }
        this.botLookPitch = botOut.targetLookPitch ?? 0;
        this.isSprinting = false;
        this.pendingBotJump = false;
        this.localRoot!.position.copy(this.localPos);
        this.localRoot!.quaternion.copy(this.localQuat);
        this.activeLocalAvatar?.resetSpringBones();
        this.onCoordsUpdate?.(this.localPos);
        this.onLocalTransform?.({
          pos: [this.localPos.x, this.localPos.y, this.localPos.z],
          rot: [this.localQuat.x, this.localQuat.y, this.localQuat.z, this.localQuat.w],
        });
        return {
          moveSpeed: 0,
          isSprinting: false,
          isGrounded: true,
          verticalVelocity: 0,
          justJumped: false,
          justLanded: false,
          posture: this.posture,
          lookPitch: this.botLookPitch,
        };
      }

      const baseSpeed =
        this.posture === "prone"
          ? 1.0
          : this.posture === "crouch"
            ? 1.9
            : botOut.sprint
              ? 6.6
              : 3.6;
      const moveMag = Math.hypot(botOut.worldMoveX, botOut.worldMoveZ);
      if (moveMag > 1e-4 && botOut.speedMultiplier > 0) {
        const inv = 1 / moveMag;
        const speed = baseSpeed * botOut.speedMultiplier;
        activeSpeed = speed;
        isSprinting = this.posture === "stand" && botOut.sprint;
        desiredDx = botOut.worldMoveX * inv * speed * dt;
        desiredDz = botOut.worldMoveZ * inv * speed * dt;
      }

      if (botOut.targetBodyYaw !== null) {
        const targetQuat = new THREE.Quaternion().setFromAxisAngle(
          new THREE.Vector3(0, 1, 0),
          botOut.targetBodyYaw
        );
        this.localQuat.slerp(targetQuat, 1 - Math.exp(-12 * dt));
      }
      if (botOut.targetCamYaw !== null && this.cameraMode === "first") {
        this.camYaw = lerpAngle(this.camYaw, botOut.targetCamYaw, 1 - Math.exp(-12 * dt));
      }
      const nextPitch = botOut.targetLookPitch !== null ? botOut.targetLookPitch : 0;
      this.botLookPitch += (nextPitch - this.botLookPitch) * (1 - Math.exp(-12 * dt));
      if (this.cameraMode === "first") {
        this.camPitch = this.botLookPitch;
      }
      this.isSprinting = isSprinting;
    } else {
      let moveX = 0;
      let moveZ = 0;
      if (this.keys.has("KeyW") || this.keys.has("ArrowUp")) moveZ += 1;
      if (this.keys.has("KeyS") || this.keys.has("ArrowDown")) moveZ -= 1;
      if (this.keys.has("KeyA") || this.keys.has("ArrowLeft")) moveX -= 1;
      if (this.keys.has("KeyD") || this.keys.has("ArrowRight")) moveX += 1;

      const shiftHeld = this.keys.has("ShiftLeft") || this.keys.has("ShiftRight");
      const isMoving = moveX !== 0 || moveZ !== 0;
      let speed = 3.6;
      if (this.posture === "prone") {
        speed = 1.0;
      } else if (this.posture === "crouch") {
        speed = 1.9;
      } else if (shiftHeld && isMoving) {
        speed = 6.6;
        isSprinting = true;
      }
      this.isSprinting = isSprinting;

      if (isMoving) {
        activeSpeed = speed;
        const forward = new THREE.Vector3(-Math.sin(this.camYaw), 0, -Math.cos(this.camYaw));
        const right = new THREE.Vector3(Math.cos(this.camYaw), 0, -Math.sin(this.camYaw));
        const dir = new THREE.Vector3()
          .addScaledVector(forward, moveZ)
          .addScaledVector(right, moveX)
          .normalize();

        desiredDx = dir.x * speed * dt;
        desiredDz = dir.z * speed * dt;

        if (this.cameraMode === "third") {
          const targetYaw = Math.atan2(dir.x, dir.z);
          const targetQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 1, 0), targetYaw);
          this.localQuat.slerp(targetQuat, 1 - Math.exp(-14 * dt));
        }
      }

      // In first-person, body always aligns smoothly with the camera facing direction.
      if (this.cameraMode === "first") {
        const faceYaw = this.camYaw + Math.PI;
        const targetQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 1, 0), faceYaw);
        this.localQuat.slerp(targetQuat, 1 - Math.exp(-20 * dt));
      }
    }

    let justJumped = false;
    const wantsJump = this.keys.has("Space") || this.pendingBotJump;
    if (this.pendingBotJump) {
      this.pendingBotJump = false;
    }
    if (wantsJump && this.wasGrounded) {
      if (this.posture === "prone") {
        // Space stands up smoothly from prone before jumping
        this.posture = "stand";
        this.keys.delete("Space");
        this.applyCameraLayers();
      } else {
        if (this.posture === "crouch") {
          this.posture = "stand";
          this.applyCameraLayers();
        }
        this.localVelY = JUMP_VELOCITY;
        justJumped = true;
      }
    }

    const stepResult = this.xrPhysics.stepPlayer({
      pos: this.localPos,
      deltaX: desiredDx,
      deltaZ: desiredDz,
      velY: this.localVelY,
      dt,
      posture: this.posture,
      wasGrounded: this.wasGrounded,
      justJumped,
    });
    this.localPos.copy(stepResult.pos);
    this.localVelY = stepResult.velY;

    const isGrounded = stepResult.isGrounded;
    const justLanded = !this.wasGrounded && isGrounded;
    this.wasGrounded = isGrounded;

    this.localRoot!.position.copy(this.localPos);
    this.localRoot!.quaternion.copy(this.localQuat);
    this.onCoordsUpdate?.(this.localPos);

    return {
      moveSpeed: activeSpeed,
      isSprinting,
      isGrounded,
      verticalVelocity: this.localVelY,
      justJumped,
      justLanded,
      posture: this.posture,
      lookPitch: this.botControlActive ? this.botLookPitch : this.cameraMode === "first" ? this.camPitch : 0,
    };
  }

  private updateCamera(dt = 0.016): void {
    const targetFactor = this.posture === "prone" ? 0.24 : this.posture === "crouch" ? 0.64 : 1.0;
    const targetThirdY = this.posture === "prone" ? 0.42 : this.posture === "crouch" ? 0.92 : 1.35;
    const targetForwardOffset = this.isSprinting ? 0.28 : 0.12;
    const camBlend = 1 - Math.exp(-10 * Math.min(Math.max(dt, 0.001), 0.1));
    this.currentCameraHeightFactor += (targetFactor - this.currentCameraHeightFactor) * camBlend;
    this.currentThirdTargetY += (targetThirdY - this.currentThirdTargetY) * camBlend;
    this.currentFirstForwardOffset += (targetForwardOffset - this.currentFirstForwardOffset) * camBlend;

    const hideLocalBody =
      this.cameraMode === "first" && (this.posture !== "stand" || this.currentCameraHeightFactor < 0.96);
    if (hideLocalBody !== this.lastHideLocalBody) {
      this.applyCameraLayers();
    }

    if (this.cameraMode === "first") {
      const eyeHeight =
      (this.activeLocalAvatar ? this.activeLocalAvatar.restEyeHeight : 1.52) *
      this.currentCameraHeightFactor;
      this.tempEyePos.set(this.localPos.x, this.localPos.y + eyeHeight, this.localPos.z);

      const cosPitch = Math.cos(this.camPitch);
      const lookX = -Math.sin(this.camYaw) * cosPitch;
      const lookY = -Math.sin(this.camPitch);
      const lookZ = -Math.cos(this.camYaw) * cosPitch;

      // Forward offset clears head/hair during stand/walk (0.12m) and sprint forward lean (0.28m)
      this.camera.position.set(
        this.tempEyePos.x + -Math.sin(this.camYaw) * this.currentFirstForwardOffset,
        this.tempEyePos.y,
        this.tempEyePos.z + -Math.cos(this.camYaw) * this.currentFirstForwardOffset
      );
      this.tempLookAt.set(
        this.camera.position.x + lookX,
        this.camera.position.y + lookY,
        this.camera.position.z + lookZ
      );
      this.camera.lookAt(this.tempLookAt);
      return;
    }

    const target = new THREE.Vector3(
      this.localPos.x,
      this.localPos.y + this.currentThirdTargetY,
      this.localPos.z
    );
    const horiz = Math.cos(this.camPitch) * this.camDist;
    const vert = Math.sin(this.camPitch) * this.camDist;
    this.camera.position.set(
      target.x + Math.sin(this.camYaw) * horiz,
      target.y + vert,
      target.z + Math.cos(this.camYaw) * horiz
    );
    this.camera.lookAt(target);
  }
}
