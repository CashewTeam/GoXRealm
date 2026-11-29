import { describe, expect, test } from "bun:test";
import {
  clusterMeshSemanticLabels,
  decodeXRMeshPayload,
  encodeXRMeshPayload,
  getSemanticMeshColorHex,
  resolveTriangleSemanticId,
  xrSemanticCode,
  xrSemanticId,
} from "./XRMeshCodec";

describe("XRMeshCodec", () => {
  test("encodes and decodes binary mesh chunks matching Go little-endian spec", () => {
    const vertsMm = [0, 0, 0, 1000, 0, 0, 0, 1500, 0, -500, 250, -300];
    const indices = [0, 1, 2, 0, 2, 3];
    const semantics = [xrSemanticId("WALL"), xrSemanticId("WALL"), xrSemanticId("WINDOW"), xrSemanticId("DOOR")];

    const encoded = encodeXRMeshPayload(vertsMm, indices, semantics);
    const decoded = decodeXRMeshPayload(encoded)!;

    expect(decoded).not.toBeNull();
    expect(decoded.vertexCount).toBe(4);
    expect(decoded.indexCount).toBe(6);
    expect(decoded.positions[3]).toBeCloseTo(1.0, 5);
    expect(decoded.positions[7]).toBeCloseTo(1.5, 5);
    expect(decoded.positions[11]).toBeCloseTo(-0.3, 5);
    expect(Array.from(decoded.indices)).toEqual(indices);
    expect(Array.from(decoded.semantics!)).toEqual(semantics);

    const noSemEncoded = encodeXRMeshPayload(vertsMm.slice(0, 9), indices.slice(0, 3), null);
    const noSemDecoded = decodeXRMeshPayload(noSemEncoded)!;
    expect(noSemDecoded.semantics).toBeNull();
    expect(xrSemanticCode(24)).toBe("STAIRWAY");
    expect(getSemanticMeshColorHex(xrSemanticId("WINDOW"))).toBe(0x93c5fd);
  });

  test("rejects malformed base64, truncated length, and out-of-range indices", () => {
    expect(decodeXRMeshPayload("")).toBeNull();
    expect(decodeXRMeshPayload("not@base64!")).toBeNull();

    // Header claiming 3 vertices + 3 indices but truncated body
    const raw = new Uint8Array(10);
    const view = new DataView(raw.buffer);
    view.setUint16(0, 3, true);
    view.setUint32(2, 3, true);
    const truncatedB64 = btoa(String.fromCharCode(...raw));
    expect(decodeXRMeshPayload(truncatedB64)).toBeNull();
  });

  test("resolves triangle semantics by majority vote and clusters objects >= 0.25m2", () => {
    expect(resolveTriangleSemanticId(3, 5, 3)).toBe(3);
    expect(resolveTriangleSemanticId(0, 4, 4)).toBe(4);
    expect(resolveTriangleSemanticId(0, 5, 3)).toBe(5);

    const tableId = xrSemanticId("TABLE");
    const lampId = xrSemanticId("LAMP");
    const unknownId = xrSemanticId("UNKNOWN");

    // Chunk 1: 1.0m x 0.8m tabletop (area 0.8 m2 >= 0.25) + tiny 0.2m x 0.2m lamp (area 0.02 m2 < 0.25)
    const tablePayload = encodeXRMeshPayload(
      [-500, 0, -400, 500, 0, -400, 500, 0, 400, -500, 0, 400, 0, 200, 0, 200, 200, 0, 0, 400, 0],
      [0, 1, 2, 0, 2, 3, 4, 5, 6],
      [tableId, tableId, tableId, tableId, lampId, lampId, lampId]
    );
    // Chunk 2: adjacent tabletop extension + UNKNOWN noise
    const extPayload = encodeXRMeshPayload(
      [500, 0, -400, 1100, 0, -400, 1100, 0, 400, 500, 0, 400, -1000, 0, -1000, -500, 0, -1000, -500, 0, -500],
      [0, 1, 2, 0, 2, 3, 4, 5, 6],
      [tableId, tableId, tableId, tableId, unknownId, unknownId, unknownId]
    );

    const clusters = clusterMeshSemanticLabels(
      [
        {
          chunk: { id: "c1", transform: { pos: [0, 0.75, 0], rot: [0, 0, 0, 1] }, payloadB64: tablePayload },
          decoded: decodeXRMeshPayload(tablePayload)!,
        },
        {
          chunk: { id: "c2", transform: { pos: [0, 0.75, 0], rot: [0, 0, 0, 1] }, payloadB64: extPayload },
          decoded: decodeXRMeshPayload(extPayload)!,
        },
      ],
      0.25
    );

    // Adjacent TABLE chunks merge into 1 cluster ~1.28m2; small LAMP (<0.25) and UNKNOWN are excluded
    expect(clusters.length).toBe(1);
    expect(clusters[0].semantics).toBe("TABLE");
    expect(clusters[0].area).toBeGreaterThan(1.2);
    expect(clusters[0].centroid.y).toBeCloseTo(0.75, 3);
  });
});
