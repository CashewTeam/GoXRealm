import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import {
  computeSurfaceLabelLayout,
  formatXRPlaneLabel,
  SURFACE_LABEL_OFFSET,
  XRWorldRenderer,
} from "./XRWorldRenderer";

describe("XRWorldRenderer", () => {
  test("formats Chinese + English semantic labels with 1-decimal meters", () => {
    expect(formatXRPlaneLabel("floor", [3.24, 2.76])).toBe("地板 · FLOOR 3.2×2.8m");
    expect(formatXRPlaneLabel("TABLE", [1.2, 0.8])).toBe("桌子 · TABLE 1.2×0.8m");
    expect(formatXRPlaneLabel("CURTAIN", [1.8, 0.2])).toBe("窗帘 · CURTAIN 1.8×0.2m");
    expect(formatXRPlaneLabel("SOFA", [2.1, 0.9])).toBe("沙发 · SOFA 2.1×0.9m");
    expect(formatXRPlaneLabel("CUSTOM_ITEM", [0.5, 0.4])).toBe("CUSTOM_ITEM · CUSTOM_ITEM 0.5×0.4m");
  });

  test("computeSurfaceLabelLayout keeps vertical labels upright and scales proportionally to surface bounds", () => {
    // Wall rotated 90° and 180° around local Z: label +Y must still point along world +Y.
    for (const zAngle of [Math.PI * 0.5, Math.PI]) {
      const quat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 0, 1), zAngle);
      const layout = computeSurfaceLabelLayout([7.2, 2.9], quat, 4.8);
      const labelQuat = quat
        .clone()
        .multiply(new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 0, 1), layout.rollZ));
      const worldUp = new THREE.Vector3(0, 1, 0).applyQuaternion(labelQuat);
      expect(worldUp.y).toBeGreaterThan(0.99);
      expect(layout.width).toBeLessThanOrEqual(0.86 + 1e-6);
      expect(layout.height).toBeLessThanOrEqual(0.17 + 1e-6);
    }

    // Horizontal table with Y longer than X aligns decal along longer axis.
    const flatQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -Math.PI * 0.5);
    const tallTableLayout = computeSurfaceLabelLayout([0.6, 1.8], flatQuat, 4.5);
    expect(Math.abs(Math.abs(tallTableLayout.rollZ) - Math.PI * 0.5)).toBeLessThan(1e-5);

    // Small surface shrinks decal strictly within its local span.
    const smallLayout = computeSurfaceLabelLayout([0.3, 0.3], new THREE.Quaternion(), 4.5);
    expect(smallLayout.width).toBeLessThanOrEqual(0.3 * 0.86 + 1e-6);
    expect(smallLayout.height).toBeLessThanOrEqual(0.3 * 0.68 + 1e-6);
  });

  test("handles multi-batch reset=true/false, delta removal, and label visibility for mesh chunks", async () => {
    const { encodeXRMeshPayload, xrSemanticId } = await import("./XRMeshCodec");
    const floorId = xrSemanticId("FLOOR");
    const tableId = xrSemanticId("TABLE");

    const floorPayload = encodeXRMeshPayload(
      [-1500, 0, -1500, 1500, 0, -1500, 1500, 0, 1500, -1500, 0, 1500],
      [0, 1, 2, 0, 2, 3],
      [floorId, floorId, floorId, floorId]
    );
    const tablePayload = encodeXRMeshPayload(
      [-600, 0, -400, 600, 0, -400, 600, 0, 400, -600, 0, 400],
      [0, 1, 2, 0, 2, 3],
      [tableId, tableId, tableId, tableId]
    );

    const renderer = new XRWorldRenderer();
    renderer.applySync({
      roomId: 1,
      revision: 5,
      reset: true,
      meshUpserts: [
        { id: "m1", transform: { pos: [0, 0, 0], rot: [0, 0, 0, 1] }, payloadB64: floorPayload },
      ],
    });
    renderer.applySync({
      roomId: 1,
      revision: 5,
      reset: false,
      meshUpserts: [
        { id: "m2", transform: { pos: [1, 0.75, 0], rot: [0, 0, 0, 1] }, payloadB64: tablePayload },
      ],
    });
    expect(renderer.meshChunkCount).toBe(2);
    expect(renderer.itemCount).toBe(2);
    expect(renderer.getMeshClusterLabelCount()).toBe(2);

    renderer.applySync({
      roomId: 1,
      revision: 6,
      reset: false,
      meshRemoved: ["m2"],
    });
    expect(renderer.meshChunkCount).toBe(1);
    expect(renderer.getMeshClusterLabelCount()).toBe(1);

    renderer.setLabelsVisible(false);
    renderer.clear();
    expect(renderer.meshChunkCount).toBe(0);
    expect(renderer.getMeshClusterLabelCount()).toBe(0);
    renderer.dispose();
  });

  test("renders binary XR mesh chunks with semantic vertex colors, translucent windows/doors, wireframe, and clustered labels >= 0.25m2", async () => {
    const { encodeXRMeshPayload, xrSemanticId } = await import("./XRMeshCodec");
    const wallId = xrSemanticId("WALL");
    const winId = xrSemanticId("WINDOW");
    const doorId = xrSemanticId("DOOR");
    const lampId = xrSemanticId("LAMP");

    // Wall (2m x 2m = 4m2) + Window tri + Door tri + tiny Lamp tri (< 0.25m2)
    const payload = encodeXRMeshPayload(
      [
        -1000, 0, 0, 1000, 0, 0, 1000, 2000, 0, -1000, 2000, 0, // wall quad
        0, 500, 0, 800, 500, 0, 0, 1300, 0, // window tri
        -900, 0, 0, -200, 0, 0, -900, 1500, 0, // door tri
        0, 0, 500, 100, 0, 500, 0, 100, 500, // tiny lamp tri
      ],
      [0, 1, 2, 0, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12],
      [wallId, wallId, wallId, wallId, winId, winId, winId, doorId, doorId, doorId, lampId, lampId, lampId]
    );

    const renderer = new XRWorldRenderer();
    const count = renderer.applySync({
      roomId: 3,
      revision: 1,
      reset: true,
      meshUpserts: [
        {
          id: "chunk-1",
          transform: { pos: [0, 0, -2], rot: [0, 0, 0, 1] },
          bounds: [2, 2, 1],
          payloadB64: payload,
        },
      ],
    });

    expect(count).toBe(1);
    expect(renderer.itemCount).toBe(1);

    const entry = renderer.getMeshChunkEntry("chunk-1")!;
    expect(entry).toBeDefined();
    expect(entry.solidMesh).not.toBeNull();
    expect(entry.solidMesh!.material).toBe(renderer.meshSolidMaterial);
    expect(entry.solidMesh!.geometry.getAttribute("color")).toBeDefined();
    expect(entry.windowMesh).not.toBeNull();
    expect(entry.windowMesh!.material).toBe(renderer.windowMaterial);
    expect(entry.doorMesh).not.toBeNull();
    expect(entry.doorMesh!.material).toBe(renderer.doorMaterial);
    expect(entry.wireframeMesh!.visible).toBe(false);

    renderer.setMeshWireframe(true);
    expect(entry.wireframeMesh!.visible).toBe(true);

    // Clustered labels filter out small < 0.25m2 LAMP while preserving major WALL/WINDOW/DOOR clusters
    expect(renderer.getMeshClusterLabelCount()).toBeGreaterThanOrEqual(2);
    renderer.setLabelsVisible(false);
    expect(renderer.getMeshClusterLabelCount()).toBeGreaterThanOrEqual(2);

    renderer.dispose();
  });
});
