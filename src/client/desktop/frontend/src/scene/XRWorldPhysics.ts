import * as THREE from "three";
import { XRMeshChunkData, XRPlaneData, XRWorldMode, XRWorldSyncData } from "../bridge/protocol";
import { CharacterPosture } from "../vrm/animations/types";
import {
  decodeXRMeshPayload,
  resolveTriangleSemanticId,
  SEMANTIC_ID_DOOR,
  SEMANTIC_ID_STAIRWAY,
  SEMANTIC_ID_WINDOW,
} from "./XRMeshCodec";

export const PLAYER_RADIUS = 0.26;
export const PLAYER_STEP_HEIGHT = 0.38;
export const STAIR_HEADROOM_HEIGHT = 2.2;
export const PORTAL_DEPTH_TOLERANCE = 0.18;
export const WALKABLE_NORMAL_MIN_Y = 0.55;
export const STAIR_NORMAL_MIN_Y = 0.35;
export const GRAVITY = 18.0;
export const JUMP_VELOCITY = 6.2;

export const PLAYER_HEIGHT_BY_POSTURE: Record<CharacterPosture, number> = {
  stand: 1.65,
  crouch: 1.05,
  prone: 0.48,
};

export interface PlayerStepInput {
  pos: THREE.Vector3;
  deltaX: number;
  deltaZ: number;
  velY: number;
  dt: number;
  posture: CharacterPosture;
  wasGrounded: boolean;
  justJumped: boolean;
}

export interface PlayerStepResult {
  pos: THREE.Vector3;
  velY: number;
  isGrounded: boolean;
}

interface WorldTriangle {
  a: THREE.Vector3;
  b: THREE.Vector3;
  c: THREE.Vector3;
  normal: THREE.Vector3;
  collidable: boolean;
  isStairway: boolean;
  lastQueryId: number;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  minZ: number;
  maxZ: number;
}

interface Tri2D {
  ax: number;
  ay: number;
  bx: number;
  by: number;
  cx: number;
  cy: number;
}

interface CompiledPortal {
  invMatrix: THREE.Matrix4;
  planeNormal: THREE.Vector3;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  triangles2D: Tri2D[];
}

const GRID_CELL_SIZE = 0.5;
const GRID_THRESHOLD_TRIANGLES = 24;

function packXZCellKey(ix: number, iz: number): number {
  return (ix + 32768) * 65536 + (iz + 32768);
}

function buildTriangleGrid(triangles: WorldTriangle[]): Map<number, WorldTriangle[]> | null {
  if (triangles.length <= GRID_THRESHOLD_TRIANGLES) {
    return null;
  }
  const grid = new Map<number, WorldTriangle[]>();
  for (const tri of triangles) {
    const minIx = Math.floor(tri.minX / GRID_CELL_SIZE);
    const maxIx = Math.floor(tri.maxX / GRID_CELL_SIZE);
    const minIz = Math.floor(tri.minZ / GRID_CELL_SIZE);
    const maxIz = Math.floor(tri.maxZ / GRID_CELL_SIZE);
    for (let ix = minIx; ix <= maxIx; ix++) {
      for (let iz = minIz; iz <= maxIz; iz++) {
        const key = packXZCellKey(ix, iz);
        let bucket = grid.get(key);
        if (!bucket) {
          bucket = [];
          grid.set(key, bucket);
        }
        bucket.push(tri);
      }
    }
  }
  return grid;
}

interface CompiledPlane {
  id: string;
  semantics: string;
  collidable: boolean;
  isStairway: boolean;
  isPortal: boolean;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  minZ: number;
  maxZ: number;
  triangles: WorldTriangle[];
  grid: Map<number, WorldTriangle[]> | null;
  portal: CompiledPortal | null;
}

export function isPlaneCollidable(semantics: string): boolean {
  const code = (semantics || "").trim().toUpperCase();
  return code !== "WINDOW" && code !== "DOOR";
}

function extractPlaneLocalGeometry(plane: XRPlaneData): { verts: number[]; indices: number[] } {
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
      return { verts, indices };
    }
  }

  const hw = Math.max(0.05, Number(plane.size?.[0] ?? 0) || 0.5) * 0.5;
  const hh = Math.max(0.05, Number(plane.size?.[1] ?? 0) || 0.5) * 0.5;
  return {
    verts: [-hw, -hh, 0, hw, -hh, 0, hw, hh, 0, -hw, hh, 0],
    indices: [0, 1, 2, 0, 2, 3],
  };
}

function closestPointOnTriangle(
  p: THREE.Vector3,
  a: THREE.Vector3,
  b: THREE.Vector3,
  c: THREE.Vector3,
  out: THREE.Vector3
): THREE.Vector3 {
  const abx = b.x - a.x;
  const aby = b.y - a.y;
  const abz = b.z - a.z;
  const acx = c.x - a.x;
  const acy = c.y - a.y;
  const acz = c.z - a.z;
  const apx = p.x - a.x;
  const apy = p.y - a.y;
  const apz = p.z - a.z;

  const d1 = abx * apx + aby * apy + abz * apz;
  const d2 = acx * apx + acy * apy + acz * apz;
  if (d1 <= 0 && d2 <= 0) {
    return out.copy(a);
  }

  const bpx = p.x - b.x;
  const bpy = p.y - b.y;
  const bpz = p.z - b.z;
  const d3 = abx * bpx + aby * bpy + abz * bpz;
  const d4 = acx * bpx + acy * bpy + acz * bpz;
  if (d3 >= 0 && d4 <= d3) {
    return out.copy(b);
  }

  const vc = d1 * d4 - d3 * d2;
  if (vc <= 0 && d1 >= 0 && d3 <= 0) {
    const v = d1 / (d1 - d3);
    return out.set(a.x + v * abx, a.y + v * aby, a.z + v * abz);
  }

  const cpx = p.x - c.x;
  const cpy = p.y - c.y;
  const cpz = p.z - c.z;
  const d5 = abx * cpx + aby * cpy + abz * cpz;
  const d6 = acx * cpx + acy * cpy + acz * cpz;
  if (d6 >= 0 && d5 <= d6) {
    return out.copy(c);
  }

  const vb = d5 * d2 - d1 * d6;
  if (vb <= 0 && d2 >= 0 && d6 <= 0) {
    const w = d2 / (d2 - d6);
    return out.set(a.x + w * acx, a.y + w * acy, a.z + w * acz);
  }

  const va = d3 * d6 - d5 * d4;
  if (va <= 0 && d4 - d3 >= 0 && d5 - d6 >= 0) {
    const w = (d4 - d3) / (d4 - d3 + (d5 - d6));
    return out.set(b.x + w * (c.x - b.x), b.y + w * (c.y - b.y), b.z + w * (c.z - b.z));
  }

  const denom = 1 / (va + vb + vc);
  const v = vb * denom;
  const w = vc * denom;
  return out.set(a.x + abx * v + acx * w, a.y + aby * v + acy * w, a.z + abz * v + acz * w);
}

function closestVerticalSegmentToEdge(
  x: number,
  yLow: number,
  yHigh: number,
  z: number,
  p0: THREE.Vector3,
  p1: THREE.Vector3
): { segY: number; edgePt: THREE.Vector3; distSq: number } {
  const ux = p1.x - p0.x;
  const uy = p1.y - p0.y;
  const uz = p1.z - p0.z;
  const a = 1; // vertical segment direction (0, 1, 0) dot self = 1
  const b = uy;
  const c = ux * ux + uy * uy + uz * uz;
  const rx = 0 - p0.x + x;
  const ry = yLow - p0.y;
  const rz = 0 - p0.z + z;
  const d = ry;
  const e = ux * rx + uy * ry + uz * rz;
  const denom = a * c - b * b;
  const segLen = Math.max(0, yHigh - yLow);

  let s = 0;
  let t = 0;
  if (denom > 1e-8) {
    s = THREE.MathUtils.clamp((b * e - c * d) / denom, 0, segLen);
  }
  t = c > 1e-8 ? (b * s + e) / c : 0;
  if (t < 0) {
    t = 0;
    s = THREE.MathUtils.clamp(-d, 0, segLen);
  } else if (t > 1) {
    t = 1;
    s = THREE.MathUtils.clamp(b - d, 0, segLen);
  }

  const segY = yLow + s;
  const edgePt = new THREE.Vector3(p0.x + ux * t, p0.y + uy * t, p0.z + uz * t);
  const dx = x - edgePt.x;
  const dy = segY - edgePt.y;
  const dz = z - edgePt.z;
  return { segY, edgePt, distSq: dx * dx + dy * dy + dz * dz };
}

function closestVerticalSegmentToTriangle(
  x: number,
  yLow: number,
  yHigh: number,
  z: number,
  tri: WorldTriangle
): { segY: number; triPt: THREE.Vector3; distSq: number } {
  let bestDistSq = Infinity;
  let bestSegY = yLow;
  const bestTriPt = new THREE.Vector3();
  const tmpPt = new THREE.Vector3();
  const query = new THREE.Vector3();

  const trySegY = (sy: number): void => {
    const clampedY = THREE.MathUtils.clamp(sy, yLow, yHigh);
    query.set(x, clampedY, z);
    closestPointOnTriangle(query, tri.a, tri.b, tri.c, tmpPt);
    const dx = x - tmpPt.x;
    const dy = clampedY - tmpPt.y;
    const dz = z - tmpPt.z;
    const dSq = dx * dx + dy * dy + dz * dz;
    if (dSq < bestDistSq) {
      bestDistSq = dSq;
      bestSegY = clampedY;
      bestTriPt.copy(tmpPt);
    }
  };

  trySegY(yLow);
  trySegY(yHigh);

  const overlapMin = Math.max(yLow, tri.minY);
  const overlapMax = Math.min(yHigh, tri.maxY);
  if (overlapMin <= overlapMax) {
    trySegY((overlapMin + overlapMax) * 0.5);
  }

  // Exact vertical ray intersection with triangle plane when |normal.y| > eps.
  if (Math.abs(tri.normal.y) > 1e-4) {
    const rhs =
      tri.normal.x * (x - tri.a.x) + tri.normal.z * (z - tri.a.z) - tri.normal.y * tri.a.y;
    const planeY = -rhs / tri.normal.y;
    trySegY(planeY);
  } else {
    // Vertical wall: check ray/plane line intersection or any overlapped height.
    trySegY((yLow + yHigh) * 0.5);
  }

  // Also test the 3 triangle edges against the vertical segment so thin diagonal edges are exact.
  const edges: [THREE.Vector3, THREE.Vector3][] = [
    [tri.a, tri.b],
    [tri.b, tri.c],
    [tri.c, tri.a],
  ];
  for (const [p0, p1] of edges) {
    const res = closestVerticalSegmentToEdge(x, yLow, yHigh, z, p0, p1);
    if (res.distSq < bestDistSq) {
      bestDistSq = res.distSq;
      bestSegY = res.segY;
      bestTriPt.copy(res.edgePt);
    }
  }

  return { segY: bestSegY, triPt: bestTriPt, distSq: bestDistSq };
}

function closestPointOnTriXZ(
  px: number,
  pz: number,
  ax: number,
  az: number,
  bx: number,
  bz: number,
  cx: number,
  cz: number
): { u: number; v: number; w: number; distSq: number } {
  const abx = bx - ax;
  const abz = bz - az;
  const acx = cx - ax;
  const acz = cz - az;
  const apx = px - ax;
  const apz = pz - az;

  const d1 = abx * apx + abz * apz;
  const d2 = acx * apx + acz * apz;
  let v = 0;
  let w = 0;

  if (d1 <= 0 && d2 <= 0) {
    v = 0;
    w = 0;
  } else {
    const bpx = px - bx;
    const bpz = pz - bz;
    const d3 = abx * bpx + abz * bpz;
    const d4 = acx * bpx + acz * bpz;
    if (d3 >= 0 && d4 <= d3) {
      v = 1;
      w = 0;
    } else {
      const vc = d1 * d4 - d3 * d2;
      if (vc <= 0 && d1 >= 0 && d3 <= 0) {
        v = d1 / (d1 - d3);
        w = 0;
      } else {
        const cpx = px - cx;
        const cpz = pz - cz;
        const d5 = abx * cpx + abz * cpz;
        const d6 = acx * cpx + acz * cpz;
        if (d6 >= 0 && d5 <= d6) {
          v = 0;
          w = 1;
        } else {
          const vb = d5 * d2 - d1 * d6;
          if (vb <= 0 && d2 >= 0 && d6 <= 0) {
            v = 0;
            w = d2 / (d2 - d6);
          } else {
            const va = d3 * d6 - d5 * d4;
            if (va <= 0 && d4 - d3 >= 0 && d5 - d6 >= 0) {
              const t = (d4 - d3) / (d4 - d3 + (d5 - d6));
              v = 1 - t;
              w = t;
            } else {
              const denom = 1 / (va + vb + vc);
              v = vb * denom;
              w = vc * denom;
            }
          }
        }
      }
    }
  }

  const u = 1 - v - w;
  const qx = u * ax + v * bx + w * cx;
  const qz = u * az + v * bz + w * cz;
  const dx = px - qx;
  const dz = pz - qz;
  return { u, v, w, distSq: dx * dx + dz * dz };
}

function pointInOrNearTri2D(px: number, py: number, tri: Tri2D, margin: number): boolean {
  const { distSq } = closestPointOnTriXZ(px, py, tri.ax, tri.ay, tri.bx, tri.by, tri.cx, tri.cy);
  return distSq <= margin * margin;
}

function sampleTriangleYAtXZ(x: number, z: number, tri: WorldTriangle, maxEdgeDist: number): number | null {
  const res = closestPointOnTriXZ(x, z, tri.a.x, tri.a.z, tri.b.x, tri.b.z, tri.c.x, tri.c.z);
  if (res.distSq > maxEdgeDist * maxEdgeDist) {
    return null;
  }
  return res.u * tri.a.y + res.v * tri.b.y + res.w * tri.c.y;
}

export class XRWorldPhysics {
  private planes = new Map<string, CompiledPlane>();
  private portals: CompiledPortal[] = [];
  private stairways: CompiledPlane[] = [];
  private activeMode: XRWorldMode = "plane";
  private lastRevision = 0;
  private fallbackFloorY = 0;
  private querySeq = 0;

  public get planeCount(): number {
    return this.planes.size;
  }

  public getFallbackFloorY(): number {
    return this.fallbackFloorY;
  }

  public clear(): void {
    this.planes.clear();
    this.portals = [];
    this.stairways = [];
    this.lastRevision = 0;
    this.fallbackFloorY = 0;
  }

  public applySync(sync: XRWorldSyncData): number {
    const inferredMode: XRWorldMode =
      sync.xrMode === "mesh" ||
      (!sync.xrMode &&
        ((sync.meshUpserts?.length ?? 0) > 0 || (sync.meshRemoved?.length ?? 0) > 0))
        ? "mesh"
        : "plane";

    if (sync.reset || inferredMode !== this.activeMode) {
      this.clear();
      this.activeMode = inferredMode;
      this.lastRevision = sync.revision || 0;
    } else if (sync.revision > 0 && this.lastRevision > 0 && sync.revision < this.lastRevision) {
      return this.planes.size;
    } else if (sync.revision > 0) {
      this.lastRevision = sync.revision;
    }

    if (this.activeMode === "mesh") {
      if (sync.meshRemoved) {
        for (const id of sync.meshRemoved) {
          this.planes.delete(id);
        }
      }
      if (sync.meshUpserts) {
        for (const chunk of sync.meshUpserts) {
          if (!chunk?.id) continue;
          const compiled = this.compileMeshChunk(chunk);
          if (compiled) {
            this.planes.set(chunk.id, compiled);
          } else {
            this.planes.delete(chunk.id);
          }
        }
      }
      this.rebuildCaches();
      return this.planes.size;
    }

    if (sync.removed) {
      for (const id of sync.removed) {
        this.planes.delete(id);
      }
    }

    if (sync.upserts) {
      for (const plane of sync.upserts) {
        if (!plane?.id) continue;
        this.planes.set(plane.id, this.compilePlane(plane));
      }
    }

    this.rebuildCaches();
    return this.planes.size;
  }

  private compileMeshChunk(chunk: XRMeshChunkData): CompiledPlane | null {
    const decoded = decodeXRMeshPayload(chunk.payloadB64);
    if (!decoded) return null;

    const pos = chunk.transform?.pos ?? [0, 0, 0];
    const rot = chunk.transform?.rot ?? [0, 0, 0, 1];
    const pVec = new THREE.Vector3(pos[0] || 0, pos[1] || 0, pos[2] || 0);
    const qQuat = new THREE.Quaternion(rot[0] || 0, rot[1] || 0, rot[2] || 0, rot[3] ?? 1).normalize();
    const matrix = new THREE.Matrix4().compose(pVec, qQuat, new THREE.Vector3(1, 1, 1));

    const worldVerts: THREE.Vector3[] = new Array(decoded.vertexCount);
    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    let minZ = Infinity;
    let maxZ = -Infinity;

    const { positions, indices, semantics } = decoded;
    for (let v = 0; v < decoded.vertexCount; v++) {
      const base = v * 3;
      const wv = new THREE.Vector3(positions[base], positions[base + 1], positions[base + 2]).applyMatrix4(
        matrix
      );
      if (wv.x < minX) minX = wv.x;
      if (wv.x > maxX) maxX = wv.x;
      if (wv.y < minY) minY = wv.y;
      if (wv.y > maxY) maxY = wv.y;
      if (wv.z < minZ) minZ = wv.z;
      if (wv.z > maxZ) maxZ = wv.z;
      worldVerts[v] = wv;
    }

    const triangles: WorldTriangle[] = [];
    const e1 = new THREE.Vector3();
    const e2 = new THREE.Vector3();
    let hasCollidable = false;
    let hasStairway = false;

    for (let i = 0; i + 2 < indices.length; i += 3) {
      const ia = indices[i];
      const ib = indices[i + 1];
      const ic = indices[i + 2];
      const a = worldVerts[ia];
      const b = worldVerts[ib];
      const c = worldVerts[ic];
      e1.subVectors(b, a);
      e2.subVectors(c, a);
      const normal = new THREE.Vector3().crossVectors(e1, e2);
      if (normal.lengthSq() < 1e-10) continue;
      normal.normalize();

      const semId = semantics
        ? resolveTriangleSemanticId(semantics[ia], semantics[ib], semantics[ic])
        : 0;
      const triCollidable = semId !== SEMANTIC_ID_DOOR && semId !== SEMANTIC_ID_WINDOW;
      const triIsStairway = semId === SEMANTIC_ID_STAIRWAY;
      if (triCollidable) hasCollidable = true;
      if (triIsStairway) hasStairway = true;

      triangles.push({
        a,
        b,
        c,
        normal,
        collidable: triCollidable,
        isStairway: triIsStairway,
        lastQueryId: 0,
        minX: Math.min(a.x, b.x, c.x),
        maxX: Math.max(a.x, b.x, c.x),
        minY: Math.min(a.y, b.y, c.y),
        maxY: Math.max(a.y, b.y, c.y),
        minZ: Math.min(a.z, b.z, c.z),
        maxZ: Math.max(a.z, b.z, c.z),
      });
    }

    return {
      id: chunk.id,
      semantics: "MESH",
      collidable: hasCollidable,
      isStairway: hasStairway,
      isPortal: false,
      minX,
      maxX,
      minY,
      maxY,
      minZ,
      maxZ,
      triangles,
      grid: buildTriangleGrid(triangles),
      portal: null,
    };
  }

  private compilePlane(plane: XRPlaneData): CompiledPlane {
    const code = (plane.semantics || "").trim().toUpperCase();
    const collidable = isPlaneCollidable(code);
    const isStairway = code === "STAIRWAY";
    const isPortal = !collidable;

    const pos = plane.transform?.pos ?? [0, 0, 0];
    const rot = plane.transform?.rot ?? [0, 0, 0, 1];
    const pVec = new THREE.Vector3(pos[0] || 0, pos[1] || 0, pos[2] || 0);
    const qQuat = new THREE.Quaternion(rot[0] || 0, rot[1] || 0, rot[2] || 0, rot[3] ?? 1).normalize();
    const matrix = new THREE.Matrix4().compose(pVec, qQuat, new THREE.Vector3(1, 1, 1));

    const { verts, indices } = extractPlaneLocalGeometry(plane);
    const worldVerts: THREE.Vector3[] = [];
    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    let minZ = Infinity;
    let maxZ = -Infinity;
    let localMinX = Infinity;
    let localMaxX = -Infinity;
    let localMinY = Infinity;
    let localMaxY = -Infinity;

    for (let i = 0; i + 2 < verts.length; i += 3) {
      const lx = verts[i];
      const ly = verts[i + 1];
      const lz = verts[i + 2];
      if (lx < localMinX) localMinX = lx;
      if (lx > localMaxX) localMaxX = lx;
      if (ly < localMinY) localMinY = ly;
      if (ly > localMaxY) localMaxY = ly;

      const wv = new THREE.Vector3(lx, ly, lz).applyMatrix4(matrix);
      if (wv.x < minX) minX = wv.x;
      if (wv.x > maxX) maxX = wv.x;
      if (wv.y < minY) minY = wv.y;
      if (wv.y > maxY) maxY = wv.y;
      if (wv.z < minZ) minZ = wv.z;
      if (wv.z > maxZ) maxZ = wv.z;
      worldVerts.push(wv);
    }

    const triangles: WorldTriangle[] = [];
    const triangles2D: Tri2D[] = [];
    const e1 = new THREE.Vector3();
    const e2 = new THREE.Vector3();
    for (let i = 0; i + 2 < indices.length; i += 3) {
      const ia = indices[i];
      const ib = indices[i + 1];
      const ic = indices[i + 2];
      const a = worldVerts[ia];
      const b = worldVerts[ib];
      const c = worldVerts[ic];
      e1.subVectors(b, a);
      e2.subVectors(c, a);
      const normal = new THREE.Vector3().crossVectors(e1, e2);
      if (normal.lengthSq() < 1e-10) continue;
      normal.normalize();

      triangles.push({
        a,
        b,
        c,
        normal,
        collidable,
        isStairway,
        lastQueryId: 0,
        minX: Math.min(a.x, b.x, c.x),
        maxX: Math.max(a.x, b.x, c.x),
        minY: Math.min(a.y, b.y, c.y),
        maxY: Math.max(a.y, b.y, c.y),
        minZ: Math.min(a.z, b.z, c.z),
        maxZ: Math.max(a.z, b.z, c.z),
      });

      if (isPortal) {
        triangles2D.push({
          ax: verts[ia * 3],
          ay: verts[ia * 3 + 1],
          bx: verts[ib * 3],
          by: verts[ib * 3 + 1],
          cx: verts[ic * 3],
          cy: verts[ic * 3 + 1],
        });
      }
    }

    const portal: CompiledPortal | null = isPortal
      ? {
          invMatrix: matrix.clone().invert(),
          planeNormal: new THREE.Vector3(0, 0, 1).applyQuaternion(qQuat).normalize(),
          minX: localMinX,
          maxX: localMaxX,
          minY: localMinY,
          maxY: localMaxY,
          triangles2D,
        }
      : null;

    return {
      id: plane.id,
      semantics: code,
      collidable,
      isStairway,
      isPortal,
      minX,
      maxX,
      minY,
      maxY,
      minZ,
      maxZ,
      triangles,
      grid: buildTriangleGrid(triangles),
      portal,
    };
  }

  private rebuildCaches(): void {
    this.portals = [];
    this.stairways = [];
    let minWorldY = Infinity;

    for (const plane of this.planes.values()) {
      if (Number.isFinite(plane.minY) && plane.minY < minWorldY) {
        minWorldY = plane.minY;
      }
      if (plane.portal) {
        this.portals.push(plane.portal);
      }
      if (plane.isStairway) {
        this.stairways.push(plane);
      }
    }

    this.fallbackFloorY = minWorldY < 0 ? minWorldY : 0;
  }

  private isInsideAnyPortal(point: THREE.Vector3, triNormal: THREE.Vector3): boolean {
    if (this.portals.length === 0) return false;
    const localPt = new THREE.Vector3();
    for (const portal of this.portals) {
      if (Math.abs(triNormal.dot(portal.planeNormal)) < 0.7) continue;
      localPt.copy(point).applyMatrix4(portal.invMatrix);
      if (Math.abs(localPt.z) > PORTAL_DEPTH_TOLERANCE) continue;
      if (
        localPt.x < portal.minX - 0.02 ||
        localPt.x > portal.maxX + 0.02 ||
        localPt.y < portal.minY - 0.02 ||
        localPt.y > portal.maxY + 0.02
      ) {
        continue;
      }
      for (const tri2d of portal.triangles2D) {
        if (pointInOrNearTri2D(localPt.x, localPt.y, tri2d, 0.02)) {
          return true;
        }
      }
    }
    return false;
  }

  private forEachTriangleInXZ(
    surface: CompiledPlane,
    minX: number,
    maxX: number,
    minZ: number,
    maxZ: number,
    visitor: (tri: WorldTriangle) => boolean | void
  ): void {
    const grid = surface.grid;
    if (!grid) {
      for (const tri of surface.triangles) {
        if (visitor(tri) === false) return;
      }
      return;
    }

    const qid = ++this.querySeq;
    const minIx = Math.floor(minX / GRID_CELL_SIZE);
    const maxIx = Math.floor(maxX / GRID_CELL_SIZE);
    const minIz = Math.floor(minZ / GRID_CELL_SIZE);
    const maxIz = Math.floor(maxZ / GRID_CELL_SIZE);
    for (let ix = minIx; ix <= maxIx; ix++) {
      for (let iz = minIz; iz <= maxIz; iz++) {
        const bucket = grid.get(packXZCellKey(ix, iz));
        if (!bucket) continue;
        for (const tri of bucket) {
          if (tri.lastQueryId === qid) continue;
          tri.lastQueryId = qid;
          if (visitor(tri) === false) return;
        }
      }
    }
  }

  private isClearedByStairway(x: number, y: number, z: number, forGlobalZeroFloor: boolean): boolean {
    if (this.stairways.length === 0) return false;
    const edgeMargin = 0.14;
    let cleared = false;
    for (const stair of this.stairways) {
      if (
        x < stair.minX - edgeMargin ||
        x > stair.maxX + edgeMargin ||
        z < stair.minZ - edgeMargin ||
        z > stair.maxZ + edgeMargin
      ) {
        continue;
      }
      this.forEachTriangleInXZ(
        stair,
        x - edgeMargin,
        x + edgeMargin,
        z - edgeMargin,
        z + edgeMargin,
        (tri) => {
          if (!tri.isStairway || Math.abs(tri.normal.y) < 0.08) return;
          if (
            x < tri.minX - edgeMargin ||
            x > tri.maxX + edgeMargin ||
            z < tri.minZ - edgeMargin ||
            z > tri.maxZ + edgeMargin
          ) {
            return;
          }
          const stairY = sampleTriangleYAtXZ(x, z, tri, edgeMargin);
          if (stairY === null) return;
          if (forGlobalZeroFloor) {
            if (stairY < -0.01 && y > stairY + 0.01 && y < stairY + STAIR_HEADROOM_HEIGHT) {
              cleared = true;
              return false;
            }
          } else if (y > stairY + 0.05 && y < stairY + STAIR_HEADROOM_HEIGHT) {
            cleared = true;
            return false;
          }
        }
      );
      if (cleared) return true;
    }
    return false;
  }

  private resolveHorizontalSubstep(
    x: number,
    z: number,
    prevX: number,
    prevZ: number,
    baseY: number,
    playerHeight: number
  ): { x: number; z: number } {
    const stepClearance = Math.min(PLAYER_STEP_HEIGHT, playerHeight * 0.45);
    const yLow = baseY + stepClearance;
    const yHigh = baseY + playerHeight;
    const radius = PLAYER_RADIUS;
    const radiusSq = radius * radius;

    let cx = x;
    let cz = z;
    const probe = new THREE.Vector3();

    for (let iter = 0; iter < 4; iter++) {
      let moved = false;
      for (const plane of this.planes.values()) {
        if (!plane.collidable) continue;
        if (
          cx < plane.minX - radius ||
          cx > plane.maxX + radius ||
          cz < plane.minZ - radius ||
          cz > plane.maxZ + radius ||
          plane.maxY < yLow ||
          plane.minY > yHigh
        ) {
          continue;
        }

        this.forEachTriangleInXZ(
          plane,
          cx - radius,
          cx + radius,
          cz - radius,
          cz + radius,
          (tri) => {
            if (!tri.collidable) return;
            if (
              cx < tri.minX - radius ||
              cx > tri.maxX + radius ||
              cz < tri.minZ - radius ||
              cz > tri.maxZ + radius ||
              tri.maxY < yLow ||
              tri.minY > yHigh
            ) {
              return;
            }

            const { segY, triPt, distSq } = closestVerticalSegmentToTriangle(cx, yLow, yHigh, cz, tri);
            if (distSq >= radiusSq) return;

            const slopeMinY = tri.isStairway ? STAIR_NORMAL_MIN_Y : WALKABLE_NORMAL_MIN_Y;
            if (Math.abs(tri.normal.y) >= slopeMinY && triPt.y <= yLow + 0.02) {
              return;
            }

            probe.copy(triPt);
            if (this.isInsideAnyPortal(probe, tri.normal)) {
              return;
            }
            if (!tri.isStairway && this.isClearedByStairway(triPt.x, triPt.y, triPt.z, false)) {
              return;
            }

            const dx = cx - triPt.x;
            const dz = cz - triPt.z;
            const dy = segY - triPt.y;
            const dist = Math.sqrt(distSq);
            const horizLen = Math.hypot(dx, dz);

            let pushX = 0;
            let pushZ = 0;
            if (horizLen > 1e-4) {
              if (dist > 1e-4 && Math.abs(dy) / dist > 0.85 && Math.abs(tri.normal.y) >= slopeMinY) {
                return;
              }
              const pushMag = radius - dist;
              pushX = (dx / horizLen) * pushMag;
              pushZ = (dz / horizLen) * pushMag;
            } else {
              const sideSigned =
                (prevX - tri.a.x) * tri.normal.x +
                (segY - tri.a.y) * tri.normal.y +
                (prevZ - tri.a.z) * tri.normal.z;
              const side = sideSigned >= 0 ? 1 : -1;
              const nHoriz = Math.hypot(tri.normal.x, tri.normal.z);
              if (nHoriz > 1e-4) {
                pushX = ((tri.normal.x * side) / nHoriz) * radius;
                pushZ = ((tri.normal.z * side) / nHoriz) * radius;
              }
            }

            if (pushX !== 0 || pushZ !== 0) {
              cx += pushX;
              cz += pushZ;
              moved = true;
            }
          }
        );
      }
      if (!moved) break;
    }

    return { x: cx, z: cz };
  }

  private sampleCeilingHitY(x: number, prevY: number, tentativeY: number, z: number, playerHeight: number): number | null {
    const headRadius = PLAYER_RADIUS * 0.75;
    const headRadiusSq = headRadius * headRadius;
    const minBandY = prevY + playerHeight - 0.15;
    const maxBandY = tentativeY + playerHeight;
    let lowestCeilY: number | null = null;
    const query = new THREE.Vector3(x, maxBandY, z);
    const closest = new THREE.Vector3();

    for (const plane of this.planes.values()) {
      if (!plane.collidable) continue;
      if (
        x < plane.minX - headRadius ||
        x > plane.maxX + headRadius ||
        z < plane.minZ - headRadius ||
        z > plane.maxZ + headRadius ||
        plane.maxY < minBandY ||
        plane.minY > maxBandY
      ) {
        continue;
      }

      this.forEachTriangleInXZ(
        plane,
        x - headRadius,
        x + headRadius,
        z - headRadius,
        z + headRadius,
        (tri) => {
          if (!tri.collidable) return;
          if (
            x < tri.minX - headRadius ||
            x > tri.maxX + headRadius ||
            z < tri.minZ - headRadius ||
            z > tri.maxZ + headRadius ||
            tri.maxY < minBandY ||
            tri.minY > maxBandY
          ) {
            return;
          }
          if (Math.abs(tri.normal.y) < 0.35) return;

          closestPointOnTriangle(query, tri.a, tri.b, tri.c, closest);
          const horizDistSq = (x - closest.x) * (x - closest.x) + (z - closest.z) * (z - closest.z);
          if (horizDistSq > headRadiusSq) return;
          if (closest.y < minBandY || closest.y > maxBandY) return;
          if (this.isInsideAnyPortal(closest, tri.normal)) return;
          if (!tri.isStairway && this.isClearedByStairway(closest.x, closest.y, closest.z, false)) {
            return;
          }

          if (lowestCeilY === null || closest.y < lowestCeilY) {
            lowestCeilY = closest.y;
          }
        }
      );
    }

    return lowestCeilY;
  }

  private sampleBestGroundY(x: number, prevY: number, z: number, stepClearance: number): number {
    let bestGroundY = this.fallbackFloorY;

    // Default global ground layer at y = 0 (cleared over descending stairways).
    if (prevY >= -0.05 && !this.isClearedByStairway(x, 0, z, true)) {
      bestGroundY = Math.max(bestGroundY, 0);
    }

    const footOffsets: [number, number][] = [
      [0, 0],
      [0.14, 0],
      [-0.14, 0],
      [0, 0.14],
      [0, -0.14],
    ];
    const footMargin = 0.16;
    const probePt = new THREE.Vector3();

    for (const plane of this.planes.values()) {
      if (!plane.collidable) continue;
      if (
        x < plane.minX - footMargin ||
        x > plane.maxX + footMargin ||
        z < plane.minZ - footMargin ||
        z > plane.maxZ + footMargin ||
        plane.minY > prevY + stepClearance
      ) {
        continue;
      }

      this.forEachTriangleInXZ(
        plane,
        x - footMargin,
        x + footMargin,
        z - footMargin,
        z + footMargin,
        (tri) => {
          if (!tri.collidable) return;
          const slopeMinY = tri.isStairway ? STAIR_NORMAL_MIN_Y : WALKABLE_NORMAL_MIN_Y;
          if (Math.abs(tri.normal.y) < slopeMinY) return;
          if (
            x < tri.minX - footMargin ||
            x > tri.maxX + footMargin ||
            z < tri.minZ - footMargin ||
            z > tri.maxZ + footMargin ||
            tri.minY > prevY + stepClearance
          ) {
            return;
          }

          for (const [ox, oz] of footOffsets) {
            const sx = x + ox;
            const sz = z + oz;
            const hitY = sampleTriangleYAtXZ(sx, sz, tri, 0.02);
            if (hitY === null || hitY > prevY + stepClearance) continue;

            probePt.set(sx, hitY, sz);
            if (this.isInsideAnyPortal(probePt, tri.normal)) continue;
            if (hitY > bestGroundY) {
              bestGroundY = hitY;
            }
          }
        }
      );
    }

    return bestGroundY;
  }

  public stepPlayer(input: PlayerStepInput): PlayerStepResult {
    const dt = Math.min(Math.max(input.dt, 0), 0.1);
    const playerHeight = PLAYER_HEIGHT_BY_POSTURE[input.posture] ?? PLAYER_HEIGHT_BY_POSTURE.stand;
    const stepClearance = Math.min(PLAYER_STEP_HEIGHT, playerHeight * 0.45);
    const prevY = input.pos.y;

    let cx = input.pos.x;
    let cz = input.pos.z;
    const moveDist = Math.hypot(input.deltaX, input.deltaZ);
    if (moveDist > 1e-6) {
      const substeps = Math.max(1, Math.ceil(moveDist / (PLAYER_RADIUS * 0.5)));
      const stepDx = input.deltaX / substeps;
      const stepDz = input.deltaZ / substeps;
      for (let i = 0; i < substeps; i++) {
        const nextX = cx + stepDx;
        const nextZ = cz + stepDz;
        const resolved = this.resolveHorizontalSubstep(nextX, nextZ, cx, cz, prevY, playerHeight);
        cx = resolved.x;
        cz = resolved.z;
      }
    } else {
      const resolved = this.resolveHorizontalSubstep(cx, cz, cx, cz, prevY, playerHeight);
      cx = resolved.x;
      cz = resolved.z;
    }

    let nextVelY = input.velY - GRAVITY * dt;
    let nextY = prevY + nextVelY * dt;

    if (nextVelY > 0) {
      const ceilY = this.sampleCeilingHitY(cx, prevY, nextY, cz, playerHeight);
      if (ceilY !== null && nextY + playerHeight > ceilY) {
        nextY = Math.max(prevY, ceilY - playerHeight);
        nextVelY = 0;
      }
    }

    const bestGroundY = this.sampleBestGroundY(cx, prevY, cz, stepClearance);
    let isGrounded = false;
    if (nextY <= bestGroundY && nextVelY <= 0) {
      nextY = bestGroundY;
      nextVelY = 0;
      isGrounded = true;
    } else if (
      input.wasGrounded &&
      !input.justJumped &&
      nextVelY <= 0 &&
      bestGroundY < nextY &&
      prevY - bestGroundY <= PLAYER_STEP_HEIGHT
    ) {
      nextY = bestGroundY;
      nextVelY = 0;
      isGrounded = true;
    }

    if (nextY < this.fallbackFloorY) {
      nextY = this.fallbackFloorY;
      if (nextVelY < 0) nextVelY = 0;
      isGrounded = true;
    }

    return {
      pos: new THREE.Vector3(cx, nextY, cz),
      velY: nextVelY,
      isGrounded,
    };
  }
}
