import * as THREE from "three";
import { unzlibSync, zlibSync } from "three/examples/jsm/libs/fflate.module.js";
import { XRMeshChunkData } from "../bridge/protocol";

export const XR_MESH_MAX_VERTICES = 16384;
export const XR_MESH_MAX_INDICES = 98304;
export const XR_MESH_BINARY_HEADER_BYTES = 7;
export const XR_MESH_FLAG_HAS_SEMANTICS = 0x01;
export const XR_MESH_FLAG_ZLIB = 0x02;

export const XR_SEMANTIC_NAMES = [
  "UNKNOWN",
  "FLOOR",
  "CEILING",
  "WALL",
  "DOOR",
  "WINDOW",
  "OPENING",
  "TABLE",
  "SOFA",
  "CHAIR",
  "HUMAN",
  "BEAM",
  "COLUMN",
  "CURTAIN",
  "CABINET",
  "BED",
  "PLANT",
  "SCREEN",
  "VIRTUAL_WALL",
  "REFRIGERATOR",
  "WASHING_MACHINE",
  "AIR_CONDITIONER",
  "LAMP",
  "WALL_ART",
  "STAIRWAY",
] as const;

const SEMANTIC_NAME_TO_ID = new Map<string, number>(
  XR_SEMANTIC_NAMES.map((name, idx) => [name, idx])
);

export const XR_SEMANTIC_MESH_COLORS: Record<string, number> = {
  UNKNOWN: 0xc2cbd6,
  FLOOR: 0xb8c7b8,
  CEILING: 0xd4d4e0,
  WALL: 0xcbd5e1,
  DOOR: 0xfdba74,
  WINDOW: 0x93c5fd,
  OPENING: 0xa7d8d0,
  TABLE: 0xd9b8a8,
  SOFA: 0xd4b5c4,
  CHAIR: 0xdec4a4,
  HUMAN: 0xe6b8b8,
  BEAM: 0xbcc4dc,
  COLUMN: 0xb4bed8,
  CURTAIN: 0xdcc0cb,
  CABINET: 0xc9bdb0,
  BED: 0xc9bdd6,
  PLANT: 0xa8c8ae,
  SCREEN: 0x9ec5db,
  VIRTUAL_WALL: 0xd9bfb4,
  REFRIGERATOR: 0xb6dce2,
  WASHING_MACHINE: 0xb0d6de,
  AIR_CONDITIONER: 0xc2e2e8,
  LAMP: 0xe3d8a8,
  WALL_ART: 0xe0bcc9,
  STAIRWAY: 0xc2d4a8,
};

export const SEMANTIC_ID_DOOR = 4;
export const SEMANTIC_ID_WINDOW = 5;
export const SEMANTIC_ID_STAIRWAY = 24;

export interface DecodedXRMeshPayload {
  vertexCount: number;
  indexCount: number;
  positions: Float32Array;
  indices: Uint16Array;
  semantics: Uint8Array | null;
}

export interface MeshSemanticCluster {
  key: string;
  semanticId: number;
  semantics: string;
  area: number;
  centroid: THREE.Vector3;
  normal: THREE.Vector3;
  sizeW: number;
  sizeH: number;
}

export function xrSemanticCode(id: number): string {
  return id >= 0 && id < XR_SEMANTIC_NAMES.length ? XR_SEMANTIC_NAMES[id] : "UNKNOWN";
}

export function xrSemanticId(name: string): number {
  return SEMANTIC_NAME_TO_ID.get((name || "").trim().toUpperCase()) ?? 0;
}

export function getSemanticMeshColorHex(id: number): number {
  return XR_SEMANTIC_MESH_COLORS[xrSemanticCode(id)] ?? XR_SEMANTIC_MESH_COLORS.UNKNOWN;
}

function encodeBytesToBase64(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin);
}

function decodeBase64ToBytes(b64: string): Uint8Array | null {
  try {
    const bin = atob(b64);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) {
      out[i] = bin.charCodeAt(i);
    }
    return out;
  } catch {
    return null;
  }
}

export function encodeXRMeshPayload(
  verticesMm: Int16Array | number[],
  indices: Uint16Array | number[],
  semantics?: Uint8Array | number[] | null,
  compress = true
): string {
  if (verticesMm.length === 0 || verticesMm.length % 3 !== 0) {
    throw new Error("verticesMm length must be a non-zero multiple of 3");
  }
  const vertexCount = verticesMm.length / 3;
  if (vertexCount > XR_MESH_MAX_VERTICES) {
    throw new Error(`vertexCount ${vertexCount} exceeds limit ${XR_MESH_MAX_VERTICES}`);
  }
  const indexCount = indices.length;
  if (indexCount < 3 || indexCount % 3 !== 0 || indexCount > XR_MESH_MAX_INDICES) {
    throw new Error(`invalid indexCount ${indexCount}`);
  }
  const hasSem = Boolean(semantics && semantics.length > 0);
  if (hasSem && semantics!.length !== vertexCount) {
    throw new Error(`semantics length ${semantics!.length} != vertexCount ${vertexCount}`);
  }

  const rawBodyLen = vertexCount * 6 + indexCount * 2 + (hasSem ? vertexCount : 0);
  const rawBody = new Uint8Array(rawBodyLen);
  const bodyView = new DataView(rawBody.buffer, rawBody.byteOffset, rawBody.byteLength);

  let off = 0;
  for (let i = 0; i < verticesMm.length; i++) {
    bodyView.setInt16(off, verticesMm[i], true);
    off += 2;
  }
  for (let i = 0; i < indexCount; i++) {
    const idx = indices[i];
    if (idx < 0 || idx >= vertexCount) {
      throw new Error(`index ${idx} out of bounds for ${vertexCount} vertices`);
    }
    bodyView.setUint16(off, idx, true);
    off += 2;
  }
  if (hasSem) {
    for (let i = 0; i < vertexCount; i++) {
      rawBody[off + i] = semantics![i] & 0xff;
    }
  }

  let flags = hasSem ? XR_MESH_FLAG_HAS_SEMANTICS : 0;
  let body: Uint8Array = rawBody;
  if (compress) {
    const compressed = zlibSync(rawBody);
    if (compressed.byteLength < rawBody.byteLength) {
      flags |= XR_MESH_FLAG_ZLIB;
      body = compressed;
    }
  }

  const out = new Uint8Array(XR_MESH_BINARY_HEADER_BYTES + body.byteLength);
  const outView = new DataView(out.buffer, out.byteOffset, out.byteLength);
  outView.setUint16(0, vertexCount, true);
  outView.setUint32(2, indexCount, true);
  out[6] = flags;
  out.set(body, XR_MESH_BINARY_HEADER_BYTES);
  return encodeBytesToBase64(out);
}

export function decodeXRMeshPayload(payloadB64: string): DecodedXRMeshPayload | null {
  const trimmed = (payloadB64 || "").trim();
  if (!trimmed) return null;

  const bytes = decodeBase64ToBytes(trimmed);
  if (!bytes || bytes.byteLength < XR_MESH_BINARY_HEADER_BYTES) return null;

  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const vertexCount = view.getUint16(0, true);
  const indexCount = view.getUint32(2, true);
  const flags = bytes[6];

  if (vertexCount <= 0 || vertexCount > XR_MESH_MAX_VERTICES) return null;
  if (indexCount < 3 || indexCount % 3 !== 0 || indexCount > XR_MESH_MAX_INDICES) return null;

  const hasSemantics = (flags & XR_MESH_FLAG_HAS_SEMANTICS) !== 0;
  const isZlib = (flags & XR_MESH_FLAG_ZLIB) !== 0;
  const expectedBodyLen = vertexCount * 6 + indexCount * 2 + (hasSemantics ? vertexCount : 0);

  let body: Uint8Array;
  if (isZlib) {
    try {
      body = unzlibSync(bytes.subarray(XR_MESH_BINARY_HEADER_BYTES));
    } catch {
      return null;
    }
    if (body.byteLength !== expectedBodyLen) return null;
  } else {
    if (bytes.byteLength !== XR_MESH_BINARY_HEADER_BYTES + expectedBodyLen) return null;
    body = bytes.subarray(XR_MESH_BINARY_HEADER_BYTES);
  }

  const bodyView = new DataView(body.buffer, body.byteOffset, body.byteLength);
  const positions = new Float32Array(vertexCount * 3);
  let off = 0;
  for (let i = 0; i < positions.length; i++) {
    positions[i] = bodyView.getInt16(off, true) * 0.001;
    off += 2;
  }

  const indices = new Uint16Array(indexCount);
  for (let i = 0; i < indexCount; i++) {
    const idx = bodyView.getUint16(off, true);
    if (idx >= vertexCount) return null;
    indices[i] = idx;
    off += 2;
  }

  let semantics: Uint8Array | null = null;
  if (hasSemantics) {
    semantics = body.slice(off, off + vertexCount);
  }

  return { vertexCount, indexCount, positions, indices, semantics };
}

export function resolveTriangleSemanticId(s0: number, s1: number, s2: number): number {
  if (s0 === s1 || s0 === s2) return s0;
  if (s1 === s2) return s1;
  if (s0 !== 0) return s0;
  if (s1 !== 0) return s1;
  return s2;
}

interface TriSample {
  area: number;
  cx: number;
  cy: number;
  cz: number;
  nx: number;
  ny: number;
  nz: number;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  minZ: number;
  maxZ: number;
}

interface SemanticClusterRule {
  maxGap: number;
  cellSize: number;
  minNormalDot: number;
  minAreaM2: number;
}

interface CellClusterEntry {
  root: number;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  minZ: number;
  maxZ: number;
  nx: number;
  ny: number;
  nz: number;
}

const MAX_CELL_SPAN_PER_AXIS = 24;

function getSemanticClusterRule(semId: number, defaultMinAreaM2: number): SemanticClusterRule {
  switch (semId) {
    case 17: // SCREEN
      return {
        maxGap: 0.08,
        cellSize: 0.16,
        minNormalDot: -1,
        minAreaM2: Math.min(defaultMinAreaM2, 0.08),
      };
    case 23: // WALL_ART
      return {
        maxGap: 0.08,
        cellSize: 0.16,
        minNormalDot: -1,
        minAreaM2: Math.min(defaultMinAreaM2, 0.1),
      };
    case 9: // CHAIR
      return {
        maxGap: 0.1,
        cellSize: 0.2,
        minNormalDot: -1,
        minAreaM2: Math.min(defaultMinAreaM2, 0.15),
      };
    case 1: // FLOOR
    case 2: // CEILING
      return {
        maxGap: 0.25,
        cellSize: 0.5,
        minNormalDot: 0.5,
        minAreaM2: defaultMinAreaM2,
      };
    case 3: // WALL
    case 18: // VIRTUAL_WALL
      return {
        maxGap: 0.25,
        cellSize: 0.5,
        minNormalDot: 0.55,
        minAreaM2: defaultMinAreaM2,
      };
    default:
      return {
        maxGap: 0.12,
        cellSize: 0.24,
        minNormalDot: -1,
        minAreaM2: defaultMinAreaM2,
      };
  }
}

function aabbGapSq(
  aMinX: number,
  aMaxX: number,
  aMinY: number,
  aMaxY: number,
  aMinZ: number,
  aMaxZ: number,
  bMinX: number,
  bMaxX: number,
  bMinY: number,
  bMaxY: number,
  bMinZ: number,
  bMaxZ: number
): number {
  const gx = Math.max(0, aMinX - bMaxX, bMinX - aMaxX);
  const gy = Math.max(0, aMinY - bMaxY, bMinY - aMaxY);
  const gz = Math.max(0, aMinZ - bMaxZ, bMinZ - aMaxZ);
  return gx * gx + gy * gy + gz * gz;
}

export function clusterMeshSemanticLabels(
  chunks: Iterable<{ chunk: XRMeshChunkData; decoded: DecodedXRMeshPayload }>,
  minAreaM2 = 0.25
): MeshSemanticCluster[] {
  const bySem = new Map<number, TriSample[]>();
  const pos = new THREE.Vector3();
  const quat = new THREE.Quaternion();
  const scale = new THREE.Vector3(1, 1, 1);
  const mat = new THREE.Matrix4();
  const va = new THREE.Vector3();
  const vb = new THREE.Vector3();
  const vc = new THREE.Vector3();
  const e1 = new THREE.Vector3();
  const e2 = new THREE.Vector3();
  const cross = new THREE.Vector3();

  for (const { chunk, decoded } of chunks) {
    if (!decoded.semantics) continue;
    const p = chunk.transform?.pos ?? [0, 0, 0];
    const r = chunk.transform?.rot ?? [0, 0, 0, 1];
    pos.set(p[0] || 0, p[1] || 0, p[2] || 0);
    quat.set(r[0] || 0, r[1] || 0, r[2] || 0, r[3] ?? 1).normalize();
    mat.compose(pos, quat, scale);

    const { positions, indices, semantics } = decoded;
    for (let i = 0; i + 2 < indices.length; i += 3) {
      const ia = indices[i];
      const ib = indices[i + 1];
      const ic = indices[i + 2];
      const semId = resolveTriangleSemanticId(semantics[ia], semantics[ib], semantics[ic]);
      if (semId === 0) continue;

      va.set(positions[ia * 3], positions[ia * 3 + 1], positions[ia * 3 + 2]).applyMatrix4(mat);
      vb.set(positions[ib * 3], positions[ib * 3 + 1], positions[ib * 3 + 2]).applyMatrix4(mat);
      vc.set(positions[ic * 3], positions[ic * 3 + 1], positions[ic * 3 + 2]).applyMatrix4(mat);

      e1.subVectors(vb, va);
      e2.subVectors(vc, va);
      cross.crossVectors(e1, e2);
      const crossLen = cross.length();
      const area = crossLen * 0.5;
      if (area < 1e-6) continue;

      let group = bySem.get(semId);
      if (!group) {
        group = [];
        bySem.set(semId, group);
      }
      group.push({
        area,
        cx: (va.x + vb.x + vc.x) / 3,
        cy: (va.y + vb.y + vc.y) / 3,
        cz: (va.z + vb.z + vc.z) / 3,
        nx: cross.x / crossLen,
        ny: cross.y / crossLen,
        nz: cross.z / crossLen,
        minX: Math.min(va.x, vb.x, vc.x),
        maxX: Math.max(va.x, vb.x, vc.x),
        minY: Math.min(va.y, vb.y, vc.y),
        maxY: Math.max(va.y, vb.y, vc.y),
        minZ: Math.min(va.z, vb.z, vc.z),
        maxZ: Math.max(va.z, vb.z, vc.z),
      });
    }
  }

  const clusters: MeshSemanticCluster[] = [];

  for (const [semId, tris] of bySem) {
    const count = tris.length;
    if (count === 0) continue;

    const rule = getSemanticClusterRule(semId, minAreaM2);
    const maxGapSq = rule.maxGap * rule.maxGap;
    const halfGap = rule.maxGap * 0.5;

    const parent = new Int32Array(count);
    for (let i = 0; i < count; i++) parent[i] = i;

    const find = (x: number): number => {
      let cur = x;
      while (parent[cur] !== cur) {
        parent[cur] = parent[parent[cur]];
        cur = parent[cur];
      }
      return cur;
    };

    const cells = new Map<string, CellClusterEntry[]>();

    for (let idx = 0; idx < count; idx++) {
      const tri = tris[idx];
      let ix0 = Math.floor((tri.minX - halfGap) / rule.cellSize);
      let ix1 = Math.floor((tri.maxX + halfGap) / rule.cellSize);
      let iy0 = Math.floor((tri.minY - halfGap) / rule.cellSize);
      let iy1 = Math.floor((tri.maxY + halfGap) / rule.cellSize);
      let iz0 = Math.floor((tri.minZ - halfGap) / rule.cellSize);
      let iz1 = Math.floor((tri.maxZ + halfGap) / rule.cellSize);
      if (ix1 - ix0 >= MAX_CELL_SPAN_PER_AXIS) {
        const mid = Math.floor(tri.cx / rule.cellSize);
        ix0 = mid - 12;
        ix1 = mid + 11;
      }
      if (iy1 - iy0 >= MAX_CELL_SPAN_PER_AXIS) {
        const mid = Math.floor(tri.cy / rule.cellSize);
        iy0 = mid - 12;
        iy1 = mid + 11;
      }
      if (iz1 - iz0 >= MAX_CELL_SPAN_PER_AXIS) {
        const mid = Math.floor(tri.cz / rule.cellSize);
        iz0 = mid - 12;
        iz1 = mid + 11;
      }

      for (let ix = ix0; ix <= ix1; ix++) {
        for (let iy = iy0; iy <= iy1; iy++) {
          for (let iz = iz0; iz <= iz1; iz++) {
            const key = `${ix}:${iy}:${iz}`;
            let bucket = cells.get(key);
            if (!bucket) {
              bucket = [
                {
                  root: find(idx),
                  minX: tri.minX,
                  maxX: tri.maxX,
                  minY: tri.minY,
                  maxY: tri.maxY,
                  minZ: tri.minZ,
                  maxZ: tri.maxZ,
                  nx: tri.nx,
                  ny: tri.ny,
                  nz: tri.nz,
                },
              ];
              cells.set(key, bucket);
              continue;
            }

            let curRoot = find(idx);
            let mergedEntry: CellClusterEntry | null = null;
            for (let b = bucket.length - 1; b >= 0; b--) {
              const entry = bucket[b];
              const entryRoot = find(entry.root);
              entry.root = entryRoot;

              const gapSq = aabbGapSq(
                tri.minX,
                tri.maxX,
                tri.minY,
                tri.maxY,
                tri.minZ,
                tri.maxZ,
                entry.minX,
                entry.maxX,
                entry.minY,
                entry.maxY,
                entry.minZ,
                entry.maxZ
              );
              if (gapSq > maxGapSq) continue;
              if (rule.minNormalDot > -1) {
                const dot = tri.nx * entry.nx + tri.ny * entry.ny + tri.nz * entry.nz;
                if (dot < rule.minNormalDot) continue;
              }

              if (entryRoot !== curRoot) {
                const keep = Math.min(entryRoot, curRoot);
                const drop = Math.max(entryRoot, curRoot);
                parent[drop] = keep;
                curRoot = keep;
              }

              if (!mergedEntry) {
                entry.root = curRoot;
                entry.minX = Math.min(entry.minX, tri.minX);
                entry.maxX = Math.max(entry.maxX, tri.maxX);
                entry.minY = Math.min(entry.minY, tri.minY);
                entry.maxY = Math.max(entry.maxY, tri.maxY);
                entry.minZ = Math.min(entry.minZ, tri.minZ);
                entry.maxZ = Math.max(entry.maxZ, tri.maxZ);
                mergedEntry = entry;
              } else {
                mergedEntry.root = curRoot;
                mergedEntry.minX = Math.min(mergedEntry.minX, entry.minX);
                mergedEntry.maxX = Math.max(mergedEntry.maxX, entry.maxX);
                mergedEntry.minY = Math.min(mergedEntry.minY, entry.minY);
                mergedEntry.maxY = Math.max(mergedEntry.maxY, entry.maxY);
                mergedEntry.minZ = Math.min(mergedEntry.minZ, entry.minZ);
                mergedEntry.maxZ = Math.max(mergedEntry.maxZ, entry.maxZ);
                bucket.splice(b, 1);
              }
            }

            if (!mergedEntry) {
              bucket.push({
                root: curRoot,
                minX: tri.minX,
                maxX: tri.maxX,
                minY: tri.minY,
                maxY: tri.maxY,
                minZ: tri.minZ,
                maxZ: tri.maxZ,
                nx: tri.nx,
                ny: tri.ny,
                nz: tri.nz,
              });
            }
          }
        }
      }
    }

    interface ComponentAgg {
      area: number;
      cSumX: number;
      cSumY: number;
      cSumZ: number;
      nSumX: number;
      nSumY: number;
      nSumZ: number;
      minX: number;
      maxX: number;
      minY: number;
      maxY: number;
      minZ: number;
      maxZ: number;
    }

    const comps = new Map<number, ComponentAgg>();
    for (let i = 0; i < count; i++) {
      const root = find(i);
      const tri = tris[i];
      let agg = comps.get(root);
      if (!agg) {
        agg = {
          area: 0,
          cSumX: 0,
          cSumY: 0,
          cSumZ: 0,
          nSumX: 0,
          nSumY: 0,
          nSumZ: 0,
          minX: Infinity,
          maxX: -Infinity,
          minY: Infinity,
          maxY: -Infinity,
          minZ: Infinity,
          maxZ: -Infinity,
        };
        comps.set(root, agg);
      }
      agg.area += tri.area;
      agg.cSumX += tri.cx * tri.area;
      agg.cSumY += tri.cy * tri.area;
      agg.cSumZ += tri.cz * tri.area;
      agg.nSumX += tri.nx * tri.area;
      agg.nSumY += tri.ny * tri.area;
      agg.nSumZ += tri.nz * tri.area;
      if (tri.minX < agg.minX) agg.minX = tri.minX;
      if (tri.maxX > agg.maxX) agg.maxX = tri.maxX;
      if (tri.minY < agg.minY) agg.minY = tri.minY;
      if (tri.maxY > agg.maxY) agg.maxY = tri.maxY;
      if (tri.minZ < agg.minZ) agg.minZ = tri.minZ;
      if (tri.maxZ > agg.maxZ) agg.maxZ = tri.maxZ;
    }

    for (const agg of comps.values()) {
      if (agg.area < rule.minAreaM2) continue;

      const cx = agg.cSumX / agg.area;
      const cy = agg.cSumY / agg.area;
      const cz = agg.cSumZ / agg.area;

      const normal = new THREE.Vector3(agg.nSumX, agg.nSumY, agg.nSumZ);
      if (normal.lengthSq() < 1e-6) {
        normal.set(0, 1, 0);
      } else {
        normal.normalize();
      }

      const spanX = Math.max(0.1, agg.maxX - agg.minX);
      const spanY = Math.max(0.1, agg.maxY - agg.minY);
      const spanZ = Math.max(0.1, agg.maxZ - agg.minZ);
      let sizeW: number;
      let sizeH: number;
      if (Math.abs(normal.y) < 0.85) {
        sizeW = Math.max(0.2, Math.hypot(spanX, spanZ));
        sizeH = Math.max(0.2, spanY);
      } else {
        sizeW = Math.max(0.2, Math.max(spanX, spanZ));
        sizeH = Math.max(0.2, Math.min(spanX, spanZ));
      }

      const key = `${semId}:${Math.round(cx * 20)}:${Math.round(cy * 20)}:${Math.round(cz * 20)}`;
      clusters.push({
        key,
        semanticId: semId,
        semantics: xrSemanticCode(semId),
        area: agg.area,
        centroid: new THREE.Vector3(cx, cy, cz),
        normal,
        sizeW,
        sizeH,
      });
    }
  }

  clusters.sort((a, b) => b.area - a.area || a.key.localeCompare(b.key));
  return clusters;
}
