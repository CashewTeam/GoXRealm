import * as THREE from "three";
import { VRMFirstPerson } from "@pixiv/three-vrm";

export type VisionMode = "first_person" | "look_at" | "overview";

export interface VisionCaptureRequest {
  mode?: VisionMode;
  playerId?: number;
  width?: number;
  height?: number;
  quality?: number;
  fov?: number;
}

export interface VisionPlayerCandidate {
  playerId: number;
  name: string;
  pos: [number, number, number];
  rot: [number, number, number, number];
  headHeight: number;
  speaking: boolean;
  hasVrm: boolean;
}

export interface VisiblePlayerMeta {
  playerId: number;
  name: string;
  distance: number;
  bearingDeg: number;
  /** Normalized [xMin, yMin, xMax, yMax] in [0..1] screen coordinates (top-left origin). */
  screenBbox: [number, number, number, number];
  speaking: boolean;
  hasVrm: boolean;
}

export interface VisionCaptureResult {
  mimeType: "image/jpeg";
  width: number;
  height: number;
  mode: VisionMode;
  imageBase64: string;
  cameraPos: [number, number, number];
  cameraTarget: [number, number, number];
  visiblePlayers: VisiblePlayerMeta[];
  capturedAt: number;
}

function clamp(v: number, min: number, max: number): number {
  return v < min ? min : v > max ? max : v;
}

/**
 * Exact IEC 61966-2-1 Linear -> sRGB transfer LUT because Three.js WebGLRenderTarget
 * renders linear values into RGBA8 textures whereas Canvas/JPEG expects sRGB.
 */
export const LINEAR_TO_SRGB_LUT: Uint8Array = (() => {
  const lut = new Uint8Array(256);
  for (let i = 0; i < 256; i++) {
    const lin = i / 255;
    const srgb =
      lin <= 0.0031308
        ? lin * 12.92
        : 1.055 * Math.pow(lin, 1 / 2.4) - 0.055;
    lut[i] = Math.min(255, Math.max(0, Math.round(srgb * 255)));
  }
  return lut;
})();

/**
 * Flips WebGL bottom-up readRenderTargetPixels RGBA rows into top-down Canvas ImageData
 * while converting linear RGB channels to sRGB and forcing alpha = 255.
 */
export function flipAndEncodeLinearToSrgbRgba(
  srcBottomUp: Uint8Array,
  dstTopDown: Uint8ClampedArray,
  width: number,
  height: number
): void {
  const rowBytes = width * 4;
  for (let y = 0; y < height; y++) {
    const srcRow = (height - 1 - y) * rowBytes;
    const dstRow = y * rowBytes;
    for (let x = 0; x < rowBytes; x += 4) {
      dstTopDown[dstRow + x] = LINEAR_TO_SRGB_LUT[srcBottomUp[srcRow + x]];
      dstTopDown[dstRow + x + 1] = LINEAR_TO_SRGB_LUT[srcBottomUp[srcRow + x + 1]];
      dstTopDown[dstRow + x + 2] = LINEAR_TO_SRGB_LUT[srcBottomUp[srcRow + x + 2]];
      dstTopDown[dstRow + x + 3] = 255;
    }
  }
}

export function computeVisionCameraPose(
  mode: VisionMode,
  localPos: { x: number; y: number; z: number },
  localYaw: number,
  localEyeHeight: number,
  localLookPitch: number,
  candidates: readonly VisionPlayerCandidate[],
  targetPlayerId?: number
): { position: THREE.Vector3; target: THREE.Vector3 } {
  if (mode === "look_at") {
    const id = typeof targetPlayerId === "number" ? Math.floor(targetPlayerId) : 0;
    const candidate = candidates.find((c) => c.playerId === id);
    if (!candidate) {
      const availableIds = candidates.map((c) => c.playerId).join(", ") || "无";
      throw new Error(`目标玩家 #${id} 不在当前房间内（当前其他玩家 ID: ${availableIds}）`);
    }
    const tx = candidate.pos[0];
    const ty = candidate.pos[1];
    const tz = candidate.pos[2];

    let dx = localPos.x - tx;
    let dz = localPos.z - tz;
    const dist = Math.hypot(dx, dz);
    if (dist < 0.25) {
      // Fallback to target player's facing direction when standing too close
      const [qx, qy, qz, qw] = candidate.rot;
      const targetYaw = Math.atan2(2 * (qw * qy + qx * qz), 1 - 2 * (qy * qy + qz * qz));
      dx = Math.sin(targetYaw);
      dz = Math.cos(targetYaw);
    } else {
      dx /= dist;
      dz /= dist;
    }
    const camDist = 2.35;
    const focusY = ty + Math.min(1.15, Math.max(0.8, candidate.headHeight * 0.56));
    return {
      position: new THREE.Vector3(tx + dx * camDist, ty + 1.12, tz + dz * camDist),
      target: new THREE.Vector3(tx, focusY, tz),
    };
  }

  if (mode === "overview") {
    let minX = localPos.x;
    let maxX = localPos.x;
    let minZ = localPos.z;
    let maxZ = localPos.z;
    for (const c of candidates) {
      if (c.pos[0] < minX) minX = c.pos[0];
      if (c.pos[0] > maxX) maxX = c.pos[0];
      if (c.pos[2] < minZ) minZ = c.pos[2];
      if (c.pos[2] > maxZ) maxZ = c.pos[2];
    }
    const cx = (minX + maxX) * 0.5;
    const cz = (minZ + maxZ) * 0.5;
    const radius = Math.max(2.0, Math.hypot(maxX - minX, maxZ - minZ) * 0.5);
    return {
      position: new THREE.Vector3(cx, Math.max(6.5, radius * 1.45 + 4.0), cz + Math.max(5.5, radius * 1.2 + 3.5)),
      target: new THREE.Vector3(cx, 0.8, cz),
    };
  }

  // first_person: localYaw is VRM body forward (+Z in local avatar space -> sin(yaw), cos(yaw))
  const clampedPitch = clamp(localLookPitch, -1.25, 1.25);
  const cosPitch = Math.cos(clampedPitch);
  const dirX = Math.sin(localYaw) * cosPitch;
  const dirY = -Math.sin(clampedPitch);
  const dirZ = Math.cos(localYaw) * cosPitch;

  const eyeX = localPos.x + Math.sin(localYaw) * 0.16;
  const eyeY = localPos.y + localEyeHeight;
  const eyeZ = localPos.z + Math.cos(localYaw) * 0.16;

  return {
    position: new THREE.Vector3(eyeX, eyeY, eyeZ),
    target: new THREE.Vector3(eyeX + dirX, eyeY + dirY, eyeZ + dirZ),
  };
}

export function projectVisiblePlayers(
  camera: THREE.PerspectiveCamera,
  localPos: { x: number; y: number; z: number },
  localYaw: number,
  candidates: readonly VisionPlayerCandidate[]
): VisiblePlayerMeta[] {
  camera.updateMatrixWorld();
  const projScreenMatrix = new THREE.Matrix4().multiplyMatrices(
    camera.projectionMatrix,
    camera.matrixWorldInverse
  );
  const frustum = new THREE.Frustum().setFromProjectionMatrix(projScreenMatrix);

  const fwdX = Math.sin(localYaw);
  const fwdZ = Math.cos(localYaw);
  const rightX = -Math.cos(localYaw);
  const rightZ = Math.sin(localYaw);

  const box = new THREE.Box3();
  const corner = new THREE.Vector3();
  const viewVec = new THREE.Vector3();
  const visible: VisiblePlayerMeta[] = [];

  for (const c of candidates) {
    const [px, py, pz] = c.pos;
    const topY = py + Math.max(1.2, c.headHeight || 1.85);
    box.min.set(px - 0.35, py, pz - 0.35);
    box.max.set(px + 0.35, topY, pz + 0.35);

    if (!frustum.intersectsBox(box)) {
      continue;
    }

    let xMin = 1;
    let yMin = 1;
    let xMax = 0;
    let yMax = 0;
    let anyFrontPoint = false;

    for (const bx of [box.min.x, box.max.x]) {
      for (const by of [box.min.y, box.max.y]) {
        for (const bz of [box.min.z, box.max.z]) {
          viewVec.set(bx, by, bz).applyMatrix4(camera.matrixWorldInverse);
          if (viewVec.z >= -camera.near) {
            continue;
          }
          anyFrontPoint = true;
          corner.set(bx, by, bz).project(camera);
          const u = clamp((corner.x + 1) * 0.5, 0, 1);
          const v = clamp((1 - corner.y) * 0.5, 0, 1);
          if (u < xMin) xMin = u;
          if (u > xMax) xMax = u;
          if (v < yMin) yMin = v;
          if (v > yMax) yMax = v;
        }
      }
    }

    if (!anyFrontPoint || xMax <= xMin || yMax <= yMin) {
      continue;
    }

    const dx = px - localPos.x;
    const dz = pz - localPos.z;
    const dist = Math.hypot(dx, dz);
    const bearingDeg = Math.atan2(dx * rightX + dz * rightZ, dx * fwdX + dz * fwdZ) * (180 / Math.PI);

    visible.push({
      playerId: c.playerId,
      name: c.name,
      distance: Math.round(dist * 1000) / 1000,
      bearingDeg: Math.round(bearingDeg * 10) / 10,
      screenBbox: [
        Math.round(xMin * 1000) / 1000,
        Math.round(yMin * 1000) / 1000,
        Math.round(xMax * 1000) / 1000,
        Math.round(yMax * 1000) / 1000,
      ],
      speaking: c.speaking,
      hasVrm: c.hasVrm,
    });
  }

  visible.sort((a, b) => a.distance - b.distance);
  return visible;
}

function uint8ArrayToBase64(bytes: Uint8Array): string {
  let binary = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

/**
 * Pure offscreen 3D scene capture utility reusing a single WebGLRenderTarget and Canvas2D.
 * Captures the clean 3D room (zero HUD overlay) and computes visible player frustum metadata.
 */
export class VisionCapture {
  private target: THREE.WebGLRenderTarget | null = null;
  private pixelBuf: Uint8Array | null = null;
  private canvas: HTMLCanvasElement | null = null;
  private ctx2d: CanvasRenderingContext2D | null = null;
  private imageData: ImageData | null = null;
  private width = 0;
  private height = 0;
  private readonly captureCamera = new THREE.PerspectiveCamera(62, 16 / 9, 0.06, 200);

  private ensureBuffers(width: number, height: number): {
    target: THREE.WebGLRenderTarget;
    pixelBuf: Uint8Array;
    canvas: HTMLCanvasElement;
    ctx2d: CanvasRenderingContext2D;
    imageData: ImageData;
  } {
    if (!this.target || this.width !== width || this.height !== height) {
      this.target?.dispose();
      this.target = new THREE.WebGLRenderTarget(width, height, {
        format: THREE.RGBAFormat,
        type: THREE.UnsignedByteType,
        depthBuffer: true,
        stencilBuffer: false,
      });
      this.pixelBuf = new Uint8Array(width * height * 4);
      if (!this.canvas) {
        this.canvas = document.createElement("canvas");
      }
      this.canvas.width = width;
      this.canvas.height = height;
      this.ctx2d = this.canvas.getContext("2d");
      if (!this.ctx2d) {
        throw new Error("无法创建离屏 2D 画布上下文");
      }
      this.imageData = this.ctx2d.createImageData(width, height);
      this.width = width;
      this.height = height;
    }
    return {
      target: this.target,
      pixelBuf: this.pixelBuf!,
      canvas: this.canvas!,
      ctx2d: this.ctx2d!,
      imageData: this.imageData!,
    };
  }

  public async capture(
    renderer: THREE.WebGLRenderer,
    scene: THREE.Scene,
    opts: {
      request: VisionCaptureRequest;
      localPos: { x: number; y: number; z: number };
      localYaw: number;
      localEyeHeight: number;
      localLookPitch: number;
      candidates: readonly VisionPlayerCandidate[];
    }
  ): Promise<VisionCaptureResult> {
    const req = opts.request;
    const mode: VisionMode =
      req.mode === "look_at" || req.mode === "overview" ? req.mode : "first_person";
    const width = Math.round(clamp(req.width ?? 640, 160, 1280));
    const height = Math.round(clamp(req.height ?? 360, 120, 720));
    const quality = clamp(req.quality ?? 0.78, 0.3, 0.95);
    const fov = clamp(req.fov ?? 62, 30, 110);

    const { position, target } = computeVisionCameraPose(
      mode,
      opts.localPos,
      opts.localYaw,
      opts.localEyeHeight,
      opts.localLookPitch,
      opts.candidates,
      req.playerId
    );

    this.captureCamera.fov = fov;
    this.captureCamera.aspect = width / height;
    this.captureCamera.position.copy(position);
    this.captureCamera.lookAt(target);
    this.captureCamera.updateProjectionMatrix();
    this.captureCamera.layers.enable(0);
    if (mode === "first_person") {
      this.captureCamera.layers.enable(VRMFirstPerson.DEFAULT_FIRSTPERSON_ONLY_LAYER);
      this.captureCamera.layers.disable(VRMFirstPerson.DEFAULT_THIRDPERSON_ONLY_LAYER);
    } else {
      this.captureCamera.layers.disable(VRMFirstPerson.DEFAULT_FIRSTPERSON_ONLY_LAYER);
      this.captureCamera.layers.enable(VRMFirstPerson.DEFAULT_THIRDPERSON_ONLY_LAYER);
    }

    const visiblePlayers = projectVisiblePlayers(
      this.captureCamera,
      opts.localPos,
      opts.localYaw,
      opts.candidates
    );

    const bufs = this.ensureBuffers(width, height);
    const prevTarget = renderer.getRenderTarget();
    try {
      renderer.setRenderTarget(bufs.target);
      renderer.clear();
      renderer.render(scene, this.captureCamera);
      renderer.readRenderTargetPixels(bufs.target, 0, 0, width, height, bufs.pixelBuf);
    } finally {
      renderer.setRenderTarget(prevTarget);
    }

    flipAndEncodeLinearToSrgbRgba(bufs.pixelBuf, bufs.imageData.data, width, height);
    bufs.ctx2d.putImageData(bufs.imageData, 0, 0);

    const blob = await new Promise<Blob>((resolve, reject) => {
      bufs.canvas.toBlob(
        (b) => {
          if (b) resolve(b);
          else reject(new Error("Canvas toBlob 导出 JPEG 失败"));
        },
        "image/jpeg",
        quality
      );
    });
    const jpegBytes = new Uint8Array(await blob.arrayBuffer());

    return {
      mimeType: "image/jpeg",
      width,
      height,
      mode,
      imageBase64: uint8ArrayToBase64(jpegBytes),
      cameraPos: [
        Math.round(position.x * 1000) / 1000,
        Math.round(position.y * 1000) / 1000,
        Math.round(position.z * 1000) / 1000,
      ],
      cameraTarget: [
        Math.round(target.x * 1000) / 1000,
        Math.round(target.y * 1000) / 1000,
        Math.round(target.z * 1000) / 1000,
      ],
      visiblePlayers,
      capturedAt: Date.now(),
    };
  }

  public dispose(): void {
    this.target?.dispose();
    this.target = null;
    this.pixelBuf = null;
    this.canvas = null;
    this.ctx2d = null;
    this.imageData = null;
    this.width = 0;
    this.height = 0;
  }
}
