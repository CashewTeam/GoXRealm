import * as THREE from "three";
import { XRMeshChunkData } from "../bridge/protocol";

export const XR_MESH_MAX_VERTICES = 8192;
export const XR_MESH_MAX_INDICES = 49152;
export const XR_MESH_BINARY_HEADER_BYTES = 7;
export const XR_MESH_FLAG_HAS_SEMANTICS = 0x01;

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
  semantics?: Uint8Array | number[] | null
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

  const totalLen =
    XR_MESH_BINARY_HEADER_BYTES + vertexCount * 6 + indexCount * 2 + (hasSem ? vertexCount : 0);
  const buf = new Uint8Array(totalLen);
  const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);

  view.setUint16(0, vertexCount, true);
  view.setUint32(2, indexCount, true);
  buf[6] = hasSem ? XR_MESH_FLAG_HAS_SEMANTICS : 0;

  let off = XR_MESH_BINARY_HEADER_BYTES;
  for (let i = 0; i < verticesMm.length; i++) {
    view.setInt16(off, verticesMm[i], true);
    off += 2;
  }
  for (let i = 0; i < indexCount; i++) {
    const idx = indices[i];
    if (idx < 0 || idx >= vertexCount) {
      throw new Error(`index ${idx} out of bounds for ${vertexCount} vertices`);
    }
    view.setUint16(off, idx, true);
    off += 2;
  }
  if (hasSem) {
    for (let i = 0; i < vertexCount; i++) {
      buf[off + i] = semantics![i] & 0xff;
    }
  }
  return encodeBytesToBase64(buf);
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
  const expectedLen =
    XR_MESH_BINARY_HEADER_BYTES + vertexCount * 6 + indexCount * 2 + (hasSemantics ? vertexCount : 0);
  if (bytes.byteLength !== expectedLen) return null;

  const positions = new Float32Array(vertexCount * 3);
  let off = XR_MESH_BINARY_HEADER_BYTES;
  for (let i = 0; i < positions.length; i++) {
    positions[i] = view.getInt16(off, true) * 0.001;
    off += 2;
  }

  const indices = new Uint16Array(indexCount);
  for (let i = 0; i < indexCount; i++) {
    const idx = view.getUint16(off, true);
    if (idx >= vertexCount) return null;
    indices[i] = idx;
    off += 2;
  }

  let semantics: Uint8Array | null = null;
  if (hasSemantics) {
    semantics = bytes.slice(off, off + vertexCount);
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

interface VoxelAccumulator {
  semId: number;
  ix: number;
  iy: number;
  iz: number;
  area: number;
  centroidSumX: number;
  centroidSumY: number;
  centroidSumZ: number;
  normalSumX: number;
  normalSumY: number;
  normalSumZ: number;
  minX: number;
  maxX: number;
  minY: number;
  maxY: number;
  minZ: number;
  maxZ: number;
}

const CLUSTER_VOXEL_SIZE = 0.8;

export function clusterMeshSemanticLabels(
  chunks: Iterable<{ chunk: XRMeshChunkData; decoded: DecodedXRMeshPayload }>,
  minAreaM2 = 0.25
): MeshSemanticCluster[] {
  const voxels = new Map<string, VoxelAccumulator>();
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

      const nx = cross.x / crossLen;
      const ny = cross.y / crossLen;
      const nz = cross.z / crossLen;
      const cx = (va.x + vb.x + vc.x) / 3;
      const cy = (va.y + vb.y + vc.y) / 3;
      const cz = (va.z + vb.z + vc.z) / 3;

      const ix = Math.floor(cx / CLUSTER_VOXEL_SIZE);
      const iy = Math.floor(cy / CLUSTER_VOXEL_SIZE);
      const iz = Math.floor(cz / CLUSTER_VOXEL_SIZE);
      const key = `${semId}:${ix}:${iy}:${iz}`;

      let acc = voxels.get(key);
      if (!acc) {
        acc = {
          semId,
          ix,
          iy,
          iz,
          area: 0,
          centroidSumX: 0,
          centroidSumY: 0,
          centroidSumZ: 0,
          normalSumX: 0,
          normalSumY: 0,
          normalSumZ: 0,
          minX: Infinity,
          maxX: -Infinity,
          minY: Infinity,
          maxY: -Infinity,
          minZ: Infinity,
          maxZ: -Infinity,
        };
        voxels.set(key, acc);
      }
      acc.area += area;
      acc.centroidSumX += cx * area;
      acc.centroidSumY += cy * area;
      acc.centroidSumZ += cz * area;
      acc.normalSumX += nx * area;
      acc.normalSumY += ny * area;
      acc.normalSumZ += nz * area;
      acc.minX = Math.min(acc.minX, va.x, vb.x, vc.x);
      acc.maxX = Math.max(acc.maxX, va.x, vb.x, vc.x);
      acc.minY = Math.min(acc.minY, va.y, vb.y, vc.y);
      acc.maxY = Math.max(acc.maxY, va.y, vb.y, vc.y);
      acc.minZ = Math.min(acc.minZ, va.z, vb.z, vc.z);
      acc.maxZ = Math.max(acc.maxZ, va.z, vb.z, vc.z);
    }
  }

  const visited = new Set<string>();
  const clusters: MeshSemanticCluster[] = [];

  for (const [startKey, startVoxel] of voxels) {
    if (visited.has(startKey)) continue;
    visited.add(startKey);
    const queue: VoxelAccumulator[] = [startVoxel];

    let totalArea = 0;
    let cSumX = 0;
    let cSumY = 0;
    let cSumZ = 0;
    let nSumX = 0;
    let nSumY = 0;
    let nSumZ = 0;
    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    let minZ = Infinity;
    let maxZ = -Infinity;
    let bestKey = startKey;

    for (let head = 0; head < queue.length; head++) {
      const cur = queue[head];
      if (cur.ix + ":" + cur.iy + ":" + cur.iz < bestKey) {
        bestKey = `${cur.semId}:${cur.ix}:${cur.iy}:${cur.iz}`;
      }
      totalArea += cur.area;
      cSumX += cur.centroidSumX;
      cSumY += cur.centroidSumY;
      cSumZ += cur.centroidSumZ;
      nSumX += cur.normalSumX;
      nSumY += cur.normalSumY;
      nSumZ += cur.normalSumZ;
      if (cur.minX < minX) minX = cur.minX;
      if (cur.maxX > maxX) maxX = cur.maxX;
      if (cur.minY < minY) minY = cur.minY;
      if (cur.maxY > maxY) maxY = cur.maxY;
      if (cur.minZ < minZ) minZ = cur.minZ;
      if (cur.maxZ > maxZ) maxZ = cur.maxZ;

      for (let dx = -1; dx <= 1; dx++) {
        for (let dy = -1; dy <= 1; dy++) {
          for (let dz = -1; dz <= 1; dz++) {
            if (dx === 0 && dy === 0 && dz === 0) continue;
            const nKey = `${cur.semId}:${cur.ix + dx}:${cur.iy + dy}:${cur.iz + dz}`;
            if (visited.has(nKey)) continue;
            const neighbor = voxels.get(nKey);
            if (neighbor) {
              visited.add(nKey);
              queue.push(neighbor);
            }
          }
        }
      }
    }

    if (totalArea < minAreaM2) continue;

    const normal = new THREE.Vector3(nSumX, nSumY, nSumZ);
    if (normal.lengthSq() < 1e-6) {
      normal.set(0, 1, 0);
    } else {
      normal.normalize();
    }

    const spanX = Math.max(0.1, maxX - minX);
    const spanY = Math.max(0.1, maxY - minY);
    const spanZ = Math.max(0.1, maxZ - minZ);
    let sizeW: number;
    let sizeH: number;
    if (Math.abs(normal.y) < 0.85) {
      sizeW = Math.max(0.2, Math.hypot(spanX, spanZ));
      sizeH = Math.max(0.2, spanY);
    } else {
      sizeW = Math.max(0.2, Math.max(spanX, spanZ));
      sizeH = Math.max(0.2, Math.min(spanX, spanZ));
    }

    clusters.push({
      key: bestKey,
      semanticId: startVoxel.semId,
      semantics: xrSemanticCode(startVoxel.semId),
      area: totalArea,
      centroid: new THREE.Vector3(cSumX / totalArea, cSumY / totalArea, cSumZ / totalArea),
      normal,
      sizeW,
      sizeH,
    });
  }

  clusters.sort((a, b) => b.area - a.area || a.key.localeCompare(b.key));
  return clusters;
}
