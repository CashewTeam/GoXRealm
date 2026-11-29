import * as THREE from "three";
import { XRPlaneData, XRWorldSyncData } from "../bridge/protocol";

export interface XRPlaneRenderEntry {
  id: string;
  group: THREE.Group;
  mesh: THREE.Mesh;
  edges: THREE.LineSegments;
  labelGroup: THREE.Group;
  labelFrontMesh: THREE.Mesh;
  labelBackMesh: THREE.Mesh;
  labelMaterial: THREE.MeshBasicMaterial;
  labelAspect: number;
  labelCanvas: HTMLCanvasElement | null;
  labelTexture: THREE.CanvasTexture | null;
  lastLabelText: string;
  usedFallbackRect: boolean;
}

export interface SurfaceLabelLayout {
  position: THREE.Vector3;
  rollZ: number;
  width: number;
  height: number;
}

export const SURFACE_LABEL_OFFSET = 0.008;

const SEMANTIC_ZH_MAP: Record<string, string> = {
  FLOOR: "地板",
  CEILING: "天花板",
  WALL: "墙体",
  DOOR: "门",
  WINDOW: "窗",
  OPENING: "开口",
  TABLE: "桌子",
  COUCH: "沙发",
  SOFA: "沙发",
  SEAT: "座椅",
  CHAIR: "座椅",
  BED: "床",
  SCREEN: "屏幕",
  LAMP: "灯具",
  PLANT: "绿植",
  STORAGE: "储物柜",
  CABINET: "柜子",
  HUMAN: "人类",
  BEAM: "房梁",
  COLUMN: "柱子",
  CURTAIN: "窗帘",
  VIRTUAL_WALL: "虚拟墙",
  REFRIGERATOR: "冰箱",
  WASHING_MACHINE: "洗衣机",
  AIR_CONDITIONER: "空调",
  WALL_ART: "墙面装饰",
  STAIRWAY: "楼梯",
  OTHER: "其他",
  UNKNOWN: "平面",
};

export function formatXRPlaneLabel(semantics: string, size: [number, number]): string {
  const code = (semantics || "UNKNOWN").trim().toUpperCase() || "UNKNOWN";
  const zh = SEMANTIC_ZH_MAP[code] ?? code;
  const w = Math.max(0, Number(size?.[0] ?? 0)).toFixed(1);
  const h = Math.max(0, Number(size?.[1] ?? 0)).toFixed(1);
  return `${zh} · ${code} ${w}×${h}m`;
}

export function computePlaneLabelLocalPos(plane: XRPlaneData): THREE.Vector3 {
  let cx = 0;
  let cy = 0;
  let cz = 0;

  if (plane.center && plane.center.length === 3) {
    cx = plane.center[0] || 0;
    cy = plane.center[1] || 0;
    cz = plane.center[2] || 0;
  } else if (plane.vertices && plane.vertices.length >= 3) {
    let minX = Infinity;
    let minY = Infinity;
    let minZ = Infinity;
    let maxX = -Infinity;
    let maxY = -Infinity;
    let maxZ = -Infinity;
    for (let i = 0; i + 2 < plane.vertices.length; i += 3) {
      const x = plane.vertices[i];
      const y = plane.vertices[i + 1];
      const z = plane.vertices[i + 2];
      if (x < minX) minX = x;
      if (y < minY) minY = y;
      if (z < minZ) minZ = z;
      if (x > maxX) maxX = x;
      if (y > maxY) maxY = y;
      if (z > maxZ) maxZ = z;
    }
    cx = (minX + maxX) * 0.5;
    cy = (minY + maxY) * 0.5;
    cz = (minZ + maxZ) * 0.5;
  }

  return new THREE.Vector3(cx, cy, cz);
}

function computePlaneLocalExtents(plane: XRPlaneData): { extentX: number; extentY: number } {
  if (plane.vertices && plane.vertices.length >= 6) {
    let minX = Infinity;
    let minY = Infinity;
    let maxX = -Infinity;
    let maxY = -Infinity;
    for (let i = 0; i + 2 < plane.vertices.length; i += 3) {
      const x = plane.vertices[i];
      const y = plane.vertices[i + 1];
      if (x < minX) minX = x;
      if (y < minY) minY = y;
      if (x > maxX) maxX = x;
      if (y > maxY) maxY = y;
    }
    const spanX = maxX - minX;
    const spanY = maxY - minY;
    if (Number.isFinite(spanX) && Number.isFinite(spanY) && (spanX > 0.01 || spanY > 0.01)) {
      return {
        extentX: Math.max(0.05, spanX),
        extentY: Math.max(0.05, spanY),
      };
    }
  }
  return {
    extentX: Math.max(0.05, Number(plane.size?.[0] ?? 0) || 0.5),
    extentY: Math.max(0.05, Number(plane.size?.[1] ?? 0) || 0.5),
  };
}

export function computeSurfaceLabelLayout(
  plane: XRPlaneData,
  groupQuat: THREE.Quaternion,
  labelAspect: number
): SurfaceLabelLayout {
  const position = computePlaneLabelLocalPos(plane);
  const { extentX, extentY } = computePlaneLocalExtents(plane);

  const normalW = new THREE.Vector3(0, 0, 1).applyQuaternion(groupQuat).normalize();
  const invQuat = groupQuat.clone().invert();

  let rollZ = 0;
  if (Math.abs(normalW.y) < 0.85) {
    const upLocal = new THREE.Vector3(0, 1, 0).applyQuaternion(invQuat);
    rollZ = Math.atan2(-upLocal.x, upLocal.y);
  } else {
    const refUpW = normalW.y >= 0 ? new THREE.Vector3(0, 0, -1) : new THREE.Vector3(0, 0, 1);
    const refUpLocal = refUpW.applyQuaternion(invQuat);
    const candidates = extentY > extentX * 1.15 ? [Math.PI * 0.5, -Math.PI * 0.5] : [0, Math.PI];
    let bestScore = -Infinity;
    for (const theta of candidates) {
      const score = -Math.sin(theta) * refUpLocal.x + Math.cos(theta) * refUpLocal.y;
      if (score > bestScore) {
        bestScore = score;
        rollZ = theta;
      }
    }
  }

  const c = Math.cos(rollZ);
  const s = Math.sin(rollZ);
  const availW = 1 / Math.hypot(c / extentX, s / extentY);
  const availH = 1 / Math.hypot(s / extentX, c / extentY);

  const aspect = Math.max(1.2, labelAspect || 4.8);
  const maxW = Math.min(0.86, Math.max(0.08, availW * 0.86));
  const maxH = Math.min(0.17, Math.max(0.03, availH * 0.68));
  const width = Math.min(maxW, maxH * aspect);
  const height = width / aspect;

  return { position, rollZ, width, height };
}

function buildPlaneGeometry(plane: XRPlaneData): { geo: THREE.BufferGeometry; usedFallbackRect: boolean } {
  const verts = plane.vertices;
  const indices = plane.indices;
  if (
    verts &&
    verts.length >= 9 &&
    verts.length % 3 === 0 &&
    indices &&
    indices.length >= 3 &&
    indices.length % 3 === 0
  ) {
    const vertCount = verts.length / 3;
    let validIndices = true;
    for (let i = 0; i < indices.length; i++) {
      if (indices[i] < 0 || indices[i] >= vertCount) {
        validIndices = false;
        break;
      }
    }
    if (validIndices) {
      const geo = new THREE.BufferGeometry();
      geo.setAttribute("position", new THREE.Float32BufferAttribute(verts, 3));
      geo.setIndex(indices);
      geo.computeVertexNormals();
      geo.computeBoundingSphere();
      return { geo, usedFallbackRect: false };
    }
  }

  const w = Math.max(0.05, Number(plane.size?.[0] ?? 0) || 0.5);
  const h = Math.max(0.05, Number(plane.size?.[1] ?? 0) || 0.5);
  const geo = new THREE.PlaneGeometry(w, h);
  geo.computeVertexNormals();
  return { geo, usedFallbackRect: true };
}

const LABEL_CANVAS_HEIGHT = 112;
const LABEL_FONT = "600 40px 'Segoe UI', 'Microsoft YaHei', sans-serif";

function estimateFallbackLabelAspect(text: string): number {
  return Math.min(6.5, Math.max(2.6, text.length * 0.28));
}

function drawSemanticBadgeCanvas(
  canvas: HTMLCanvasElement,
  text: string
): { ok: boolean; aspect: number; resized: boolean } {
  const ctx = canvas.getContext("2d");
  if (!ctx) {
    return { ok: false, aspect: estimateFallbackLabelAspect(text), resized: false };
  }

  const display = text.slice(0, 32);
  ctx.font = LABEL_FONT;
  const measuredWidth = ctx.measureText(display).width;
  const nextWidth = Math.min(896, Math.max(280, Math.ceil(measuredWidth + 72)));
  const resized = canvas.width !== nextWidth || canvas.height !== LABEL_CANVAS_HEIGHT;
  if (canvas.width !== nextWidth) {
    canvas.width = nextWidth;
  }
  if (canvas.height !== LABEL_CANVAS_HEIGHT) {
    canvas.height = LABEL_CANVAS_HEIGHT;
  }

  ctx.clearRect(0, 0, canvas.width, canvas.height);

  ctx.fillStyle = "rgba(15, 23, 42, 0.80)";
  ctx.beginPath();
  if (typeof ctx.roundRect === "function") {
    ctx.roundRect(4, 4, canvas.width - 8, canvas.height - 8, 18);
  } else {
    ctx.rect(4, 4, canvas.width - 8, canvas.height - 8);
  }
  ctx.fill();

  ctx.strokeStyle = "rgba(226, 232, 240, 0.55)";
  ctx.lineWidth = 2.5;
  ctx.stroke();

  ctx.fillStyle = "#f8fafc";
  ctx.font = LABEL_FONT;
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillText(display, canvas.width * 0.5, canvas.height * 0.5 + 1);

  return { ok: true, aspect: canvas.width / canvas.height, resized };
}

export class XRWorldRenderer {
  public readonly root = new THREE.Group();

  // Shared opaque material for structural/solid planes, plus translucent variants for windows/doors.
  public readonly planeMaterial = new THREE.MeshStandardMaterial({
    color: 0xcbd5e1,
    roughness: 0.85,
    metalness: 0.05,
    side: THREE.DoubleSide,
    transparent: false,
    polygonOffset: true,
    polygonOffsetFactor: 1,
    polygonOffsetUnits: 1,
  });

  public readonly windowMaterial = new THREE.MeshStandardMaterial({
    color: 0x93c5fd,
    roughness: 0.25,
    metalness: 0.1,
    side: THREE.DoubleSide,
    transparent: true,
    opacity: 0.32,
    depthWrite: false,
    polygonOffset: true,
    polygonOffsetFactor: -1,
    polygonOffsetUnits: -1,
  });

  public readonly doorMaterial = new THREE.MeshStandardMaterial({
    color: 0xfdba74,
    roughness: 0.65,
    metalness: 0.05,
    side: THREE.DoubleSide,
    transparent: true,
    opacity: 0.42,
    depthWrite: false,
    polygonOffset: true,
    polygonOffsetFactor: -1,
    polygonOffsetUnits: -1,
  });

  public readonly edgeMaterial = new THREE.LineBasicMaterial({
    color: 0x475569,
  });

  public readonly unitLabelGeometry = new THREE.PlaneGeometry(1, 1);

  private planes = new Map<string, XRPlaneRenderEntry>();
  private labelsVisible = true;
  private lastRevision = 0;
  public labelRedrawCount = 0;

  constructor() {
    this.root.name = "XRWorldGroup";
    this.root.visible = false;
  }

  public get planeCount(): number {
    return this.planes.size;
  }

  public getEntry(id: string): XRPlaneRenderEntry | undefined {
    return this.planes.get(id);
  }

  public setLabelsVisible(visible: boolean): void {
    this.labelsVisible = visible;
    for (const entry of this.planes.values()) {
      entry.labelGroup.visible = visible;
    }
  }

  public applySync(sync: XRWorldSyncData): number {
    if (sync.reset) {
      this.clear();
      this.lastRevision = sync.revision || 0;
    } else if (sync.revision > 0 && this.lastRevision > 0 && sync.revision < this.lastRevision) {
      return this.planes.size;
    } else if (sync.revision > 0) {
      this.lastRevision = sync.revision;
    }

    if (sync.removed) {
      for (const id of sync.removed) {
        this.removePlane(id);
      }
    }

    if (sync.upserts) {
      for (const plane of sync.upserts) {
        if (!plane?.id) continue;
        this.upsertPlane(plane);
      }
    }
    return this.planes.size;
  }

  public clear(): void {
    for (const entry of this.planes.values()) {
      this.disposeEntry(entry);
      this.root.remove(entry.group);
    }
    this.planes.clear();
    this.lastRevision = 0;
  }

  public dispose(): void {
    this.clear();
    this.planeMaterial.dispose();
    this.windowMaterial.dispose();
    this.doorMaterial.dispose();
    this.edgeMaterial.dispose();
    this.unitLabelGeometry.dispose();
  }

  private removePlane(id: string): void {
    const entry = this.planes.get(id);
    if (!entry) return;
    this.root.remove(entry.group);
    this.disposeEntry(entry);
    this.planes.delete(id);
  }

  private resolvePlaneMaterial(semantics: string): { material: THREE.MeshStandardMaterial; translucent: boolean } {
    const code = (semantics || "").trim().toUpperCase();
    if (code === "WINDOW") {
      return { material: this.windowMaterial, translucent: true };
    }
    if (code === "DOOR") {
      return { material: this.doorMaterial, translucent: true };
    }
    return { material: this.planeMaterial, translucent: false };
  }

  private upsertPlane(plane: XRPlaneData): void {
    const existing = this.planes.get(plane.id);
    const { geo, usedFallbackRect } = buildPlaneGeometry(plane);
    const edgeGeo = new THREE.EdgesGeometry(geo, 15);
    const labelText = formatXRPlaneLabel(plane.semantics, plane.size);
    const { material, translucent } = this.resolvePlaneMaterial(plane.semantics);

    if (existing) {
      existing.mesh.geometry.dispose();
      existing.mesh.geometry = geo;
      existing.mesh.material = material;
      existing.mesh.receiveShadow = !translucent;
      existing.mesh.renderOrder = translucent ? 1 : 0;
      existing.edges.geometry.dispose();
      existing.edges.geometry = edgeGeo;
      existing.usedFallbackRect = usedFallbackRect;

      this.applyEntryTransform(existing.group, plane);
      this.updateLabelText(existing, labelText);
      const layout = computeSurfaceLabelLayout(plane, existing.group.quaternion, existing.labelAspect);
      this.applyLabelLayout(existing.labelGroup, existing.labelFrontMesh, existing.labelBackMesh, layout);
      existing.labelGroup.visible = this.labelsVisible;
      return;
    }

    const group = new THREE.Group();
    group.name = `XRPlane_${plane.id}`;
    this.applyEntryTransform(group, plane);

    const mesh = new THREE.Mesh(geo, material);
    mesh.receiveShadow = !translucent;
    mesh.castShadow = false;
    mesh.renderOrder = translucent ? 1 : 0;

    const edges = new THREE.LineSegments(edgeGeo, this.edgeMaterial);
    edges.renderOrder = 2;

    const decal = this.createLabelDecal(labelText);
    const layout = computeSurfaceLabelLayout(plane, group.quaternion, decal.aspect);
    this.applyLabelLayout(decal.group, decal.frontMesh, decal.backMesh, layout);
    decal.group.visible = this.labelsVisible;

    group.add(mesh, edges, decal.group);
    this.root.add(group);

    this.planes.set(plane.id, {
      id: plane.id,
      group,
      mesh,
      edges,
      labelGroup: decal.group,
      labelFrontMesh: decal.frontMesh,
      labelBackMesh: decal.backMesh,
      labelMaterial: decal.material,
      labelAspect: decal.aspect,
      labelCanvas: decal.canvas,
      labelTexture: decal.texture,
      lastLabelText: labelText,
      usedFallbackRect,
    });
  }

  private applyEntryTransform(group: THREE.Group, plane: XRPlaneData): void {
    const pos = plane.transform?.pos ?? [0, 0, 0];
    const rot = plane.transform?.rot ?? [0, 0, 0, 1];
    group.position.set(pos[0] || 0, pos[1] || 0, pos[2] || 0);
    group.quaternion.set(rot[0] || 0, rot[1] || 0, rot[2] || 0, rot[3] ?? 1).normalize();
  }

  private applyLabelLayout(
    labelGroup: THREE.Group,
    frontMesh: THREE.Mesh,
    backMesh: THREE.Mesh,
    layout: SurfaceLabelLayout
  ): void {
    labelGroup.position.copy(layout.position);
    labelGroup.rotation.set(0, 0, layout.rollZ);
    frontMesh.scale.set(layout.width, layout.height, 1);
    backMesh.scale.set(layout.width, layout.height, 1);
  }

  private buildLabelTexture(canvas: HTMLCanvasElement): THREE.CanvasTexture {
    const texture = new THREE.CanvasTexture(canvas);
    texture.colorSpace = THREE.SRGBColorSpace;
    texture.anisotropy = 8;
    return texture;
  }

  private createLabelDecal(text: string): {
    group: THREE.Group;
    frontMesh: THREE.Mesh;
    backMesh: THREE.Mesh;
    material: THREE.MeshBasicMaterial;
    aspect: number;
    canvas: HTMLCanvasElement | null;
    texture: THREE.CanvasTexture | null;
  } {
    let canvas: HTMLCanvasElement | null = null;
    let texture: THREE.CanvasTexture | null = null;
    let aspect = estimateFallbackLabelAspect(text);
    if (typeof document !== "undefined") {
      canvas = document.createElement("canvas");
      canvas.width = 512;
      canvas.height = LABEL_CANVAS_HEIGHT;
      const drawn = drawSemanticBadgeCanvas(canvas, text);
      aspect = drawn.aspect;
      if (drawn.ok) {
        texture = this.buildLabelTexture(canvas);
      }
    }
    this.labelRedrawCount += 1;

    const material = new THREE.MeshBasicMaterial({
      map: texture,
      transparent: true,
      depthTest: true,
      depthWrite: false,
      side: THREE.FrontSide,
      polygonOffset: true,
      polygonOffsetFactor: -3,
      polygonOffsetUnits: -3,
    });

    const frontMesh = new THREE.Mesh(this.unitLabelGeometry, material);
    frontMesh.position.set(0, 0, SURFACE_LABEL_OFFSET);
    frontMesh.rotation.set(0, 0, 0);
    frontMesh.renderOrder = 3;

    const backMesh = new THREE.Mesh(this.unitLabelGeometry, material);
    backMesh.position.set(0, 0, -SURFACE_LABEL_OFFSET);
    backMesh.rotation.set(0, Math.PI, 0);
    backMesh.renderOrder = 3;

    const group = new THREE.Group();
    group.add(frontMesh, backMesh);

    return { group, frontMesh, backMesh, material, aspect, canvas, texture };
  }

  private updateLabelText(entry: XRPlaneRenderEntry, nextText: string): void {
    if (entry.lastLabelText === nextText) {
      return;
    }
    entry.lastLabelText = nextText;
    this.labelRedrawCount += 1;

    if (entry.labelCanvas) {
      const drawn = drawSemanticBadgeCanvas(entry.labelCanvas, nextText);
      entry.labelAspect = drawn.aspect;
      if (drawn.ok) {
        if (drawn.resized || !entry.labelTexture) {
          entry.labelTexture?.dispose();
          const nextTexture = this.buildLabelTexture(entry.labelCanvas);
          entry.labelTexture = nextTexture;
          entry.labelMaterial.map = nextTexture;
          entry.labelMaterial.needsUpdate = true;
        } else {
          entry.labelTexture.needsUpdate = true;
        }
      }
      return;
    }

    entry.labelAspect = estimateFallbackLabelAspect(nextText);
  }

  private disposeEntry(entry: XRPlaneRenderEntry): void {
    entry.mesh.geometry.dispose();
    entry.edges.geometry.dispose();
    entry.labelMaterial.map?.dispose();
    entry.labelMaterial.dispose();
  }
}
