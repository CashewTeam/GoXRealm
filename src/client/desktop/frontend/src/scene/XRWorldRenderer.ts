import * as THREE from "three";
import { XRPlaneData, XRWorldSyncData } from "../bridge/protocol";

export interface XRPlaneRenderEntry {
  id: string;
  group: THREE.Group;
  mesh: THREE.Mesh;
  edges: THREE.LineSegments;
  labelSprite: THREE.Sprite;
  labelCanvas: HTMLCanvasElement | null;
  labelTexture: THREE.CanvasTexture | null;
  lastLabelText: string;
  usedFallbackRect: boolean;
}

const SEMANTIC_ZH_MAP: Record<string, string> = {
  FLOOR: "地板",
  CEILING: "天花板",
  WALL: "墙体",
  DOOR: "门",
  WINDOW: "窗",
  OPENING: "开口",
  TABLE: "桌子",
  COUCH: "沙发",
  SEAT: "座椅",
  CHAIR: "座椅",
  BED: "床",
  SCREEN: "屏幕",
  LAMP: "灯具",
  PLANT: "绿植",
  STORAGE: "储物柜",
  CABINET: "柜子",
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

  // Orientation matches PICO PlaneOrientation enum:
  // 1 = HORIZONTAL_UPWARD, 2 = HORIZONTAL_DOWNWARD.
  const yOffset = plane.orientation === 1 ? 0.06 : plane.orientation === 2 ? -0.06 : 0;
  return new THREE.Vector3(cx, cy + yOffset, cz);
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
  if (plane.orientation !== 3) {
    geo.rotateX(-Math.PI / 2);
  }
  geo.computeVertexNormals();
  return { geo, usedFallbackRect: true };
}

function drawSemanticBadgeCanvas(canvas: HTMLCanvasElement, text: string): boolean {
  const ctx = canvas.getContext("2d");
  if (!ctx) return false;
  ctx.clearRect(0, 0, canvas.width, canvas.height);

  ctx.fillStyle = "rgba(15, 23, 42, 0.86)";
  ctx.beginPath();
  if (typeof ctx.roundRect === "function") {
    ctx.roundRect(6, 6, canvas.width - 12, canvas.height - 12, 14);
  } else {
    ctx.rect(6, 6, canvas.width - 12, canvas.height - 12);
  }
  ctx.fill();

  ctx.strokeStyle = "rgba(148, 163, 184, 0.65)";
  ctx.lineWidth = 2;
  ctx.stroke();

  ctx.fillStyle = "#f1f5f9";
  ctx.font = "bold 24px 'Segoe UI', 'Microsoft YaHei', sans-serif";
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillText(text.slice(0, 28), canvas.width * 0.5, canvas.height * 0.5 + 1);
  return true;
}

export class XRWorldRenderer {
  public readonly root = new THREE.Group();

  // Single shared opaque light-gray material + outline material across all planes.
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

  public readonly edgeMaterial = new THREE.LineBasicMaterial({
    color: 0x475569,
  });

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
      entry.labelSprite.visible = visible;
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
    this.edgeMaterial.dispose();
  }

  private removePlane(id: string): void {
    const entry = this.planes.get(id);
    if (!entry) return;
    this.root.remove(entry.group);
    this.disposeEntry(entry);
    this.planes.delete(id);
  }

  private upsertPlane(plane: XRPlaneData): void {
    const existing = this.planes.get(plane.id);
    const { geo, usedFallbackRect } = buildPlaneGeometry(plane);
    const edgeGeo = new THREE.EdgesGeometry(geo, 15);
    const labelText = formatXRPlaneLabel(plane.semantics, plane.size);
    const labelPos = computePlaneLabelLocalPos(plane);

    if (existing) {
      existing.mesh.geometry.dispose();
      existing.mesh.geometry = geo;
      existing.edges.geometry.dispose();
      existing.edges.geometry = edgeGeo;
      existing.usedFallbackRect = usedFallbackRect;

      this.applyEntryTransform(existing.group, plane);
      existing.labelSprite.position.copy(labelPos);
      existing.labelSprite.visible = this.labelsVisible;
      this.updateLabelSpriteText(existing, labelText);
      return;
    }

    const group = new THREE.Group();
    group.name = `XRPlane_${plane.id}`;
    this.applyEntryTransform(group, plane);

    const mesh = new THREE.Mesh(geo, this.planeMaterial);
    mesh.receiveShadow = true;
    mesh.castShadow = false;

    const edges = new THREE.LineSegments(edgeGeo, this.edgeMaterial);
    edges.renderOrder = 1;

    const { sprite, canvas, texture } = this.createLabelSprite(labelText);
    sprite.position.copy(labelPos);
    sprite.visible = this.labelsVisible;

    group.add(mesh, edges, sprite);
    this.root.add(group);

    this.planes.set(plane.id, {
      id: plane.id,
      group,
      mesh,
      edges,
      labelSprite: sprite,
      labelCanvas: canvas,
      labelTexture: texture,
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

  private createLabelSprite(text: string): {
    sprite: THREE.Sprite;
    canvas: HTMLCanvasElement | null;
    texture: THREE.CanvasTexture | null;
  } {
    let canvas: HTMLCanvasElement | null = null;
    let texture: THREE.CanvasTexture | null = null;
    if (typeof document !== "undefined") {
      canvas = document.createElement("canvas");
      canvas.width = 512;
      canvas.height = 84;
      if (drawSemanticBadgeCanvas(canvas, text)) {
        texture = new THREE.CanvasTexture(canvas);
        texture.colorSpace = THREE.SRGBColorSpace;
      }
    }
    this.labelRedrawCount += 1;

    const mat = new THREE.SpriteMaterial({
      map: texture,
      transparent: true,
      depthTest: false,
    });
    const sprite = new THREE.Sprite(mat);
    sprite.renderOrder = 2;
    sprite.scale.set(1.15, 0.19, 1);
    return { sprite, canvas, texture };
  }

  private updateLabelSpriteText(entry: XRPlaneRenderEntry, nextText: string): void {
    if (entry.lastLabelText === nextText) {
      return;
    }
    entry.lastLabelText = nextText;
    this.labelRedrawCount += 1;
    if (entry.labelCanvas && entry.labelTexture) {
      if (drawSemanticBadgeCanvas(entry.labelCanvas, nextText)) {
        entry.labelTexture.needsUpdate = true;
      }
    }
  }

  private disposeEntry(entry: XRPlaneRenderEntry): void {
    entry.mesh.geometry.dispose();
    entry.edges.geometry.dispose();
    const spriteMat = entry.labelSprite.material as THREE.SpriteMaterial;
    spriteMat.map?.dispose();
    spriteMat.dispose();
  }
}
