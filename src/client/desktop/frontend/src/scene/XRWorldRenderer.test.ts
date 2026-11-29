import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import {
  computePlaneLabelLocalPos,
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

  test("builds shared opaque light-gray mesh and depth-tested dual-sided surface decals", () => {
    const renderer = new XRWorldRenderer();
    const count = renderer.applySync({
      roomId: 0,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "poly-floor",
          semantics: "FLOOR",
          orientation: 1,
          transform: { pos: [0, 0, 0], rot: [0, 0, 0, 1] },
          size: [2, 2],
          vertices: [-1, -1, 0, 1, -1, 0, 1, 1, 0, -1, 1, 0],
          indices: [0, 1, 2, 0, 2, 3],
        },
        {
          id: "fallback-wall",
          semantics: "WALL",
          orientation: 3,
          transform: { pos: [0, 1.2, -2], rot: [0, 0, 0, 1] },
          size: [3, 2.4],
        },
      ],
    });

    expect(count).toBe(2);
    expect(renderer.planeMaterial.transparent).toBe(false);
    expect(renderer.planeMaterial.color.getHex()).toBe(0xcbd5e1);

    const floor = renderer.getEntry("poly-floor")!;
    const wall = renderer.getEntry("fallback-wall")!;
    expect(floor.usedFallbackRect).toBe(false);
    expect(floor.mesh.material).toBe(renderer.planeMaterial);
    expect(floor.edges.material).toBe(renderer.edgeMaterial);
    expect(floor.mesh.geometry.getAttribute("position").count).toBe(4);
    expect(floor.mesh.geometry.getAttribute("normal").count).toBe(4);
    expect(wall.usedFallbackRect).toBe(true);

    // Surface decal properties (front + back faces with depthTest enabled).
    expect(wall.labelGroup).toBeDefined();
    expect(wall.labelFrontMesh.position.z).toBeCloseTo(SURFACE_LABEL_OFFSET, 5);
    expect(wall.labelFrontMesh.rotation.y).toBeCloseTo(0, 5);
    expect(wall.labelBackMesh.position.z).toBeCloseTo(-SURFACE_LABEL_OFFSET, 5);
    expect(wall.labelBackMesh.rotation.y).toBeCloseTo(Math.PI, 5);
    expect(wall.labelMaterial.depthTest).toBe(true);
    expect(wall.labelMaterial.depthWrite).toBe(false);
    expect(wall.labelMaterial.side).toBe(THREE.FrontSide);
    expect(wall.labelMaterial.polygonOffset).toBe(true);

    renderer.dispose();
  });

  test("computeSurfaceLabelLayout keeps vertical labels upright and scales proportionally to surface bounds", () => {
    // Wall rotated 90° and 180° around local Z: label +Y must still point along world +Y.
    for (const zAngle of [Math.PI * 0.5, Math.PI]) {
      const quat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 0, 1), zAngle);
      const layout = computeSurfaceLabelLayout(
        {
          id: "wall-rot",
          semantics: "WALL",
          orientation: 3,
          transform: { pos: [0, 1.4, -2], rot: [quat.x, quat.y, quat.z, quat.w] },
          size: [7.2, 2.9],
        },
        quat,
        4.8
      );
      const labelQuat = quat.clone().multiply(new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 0, 1), layout.rollZ));
      const worldUp = new THREE.Vector3(0, 1, 0).applyQuaternion(labelQuat);
      expect(worldUp.y).toBeGreaterThan(0.99);
      expect(layout.width).toBeLessThanOrEqual(0.86 + 1e-6);
      expect(layout.height).toBeLessThanOrEqual(0.17 + 1e-6);
    }

    // Horizontal table with Y longer than X aligns decal along longer axis.
    const flatQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -Math.PI * 0.5);
    const tallTableLayout = computeSurfaceLabelLayout(
      {
        id: "tall-table",
        semantics: "TABLE",
        orientation: 1,
        transform: { pos: [0, 0.75, 0], rot: [flatQuat.x, flatQuat.y, flatQuat.z, flatQuat.w] },
        size: [0.6, 1.8],
      },
      flatQuat,
      4.5
    );
    expect(Math.abs(Math.abs(tallTableLayout.rollZ) - Math.PI * 0.5)).toBeLessThan(1e-5);

    // Small surface shrinks decal strictly within its local span.
    const smallLayout = computeSurfaceLabelLayout(
      {
        id: "small-plane",
        semantics: "UNKNOWN",
        orientation: 3,
        transform: { pos: [0, 1, -1], rot: [0, 0, 0, 1] },
        size: [0.3, 0.3],
      },
      new THREE.Quaternion(),
      4.5
    );
    expect(smallLayout.width).toBeLessThanOrEqual(0.3 * 0.86 + 1e-6);
    expect(smallLayout.height).toBeLessThanOrEqual(0.3 * 0.68 + 1e-6);
  });

  test("handles multi-batch reset=true/false, delta removal, label dedup, and visibility", () => {
    const renderer = new XRWorldRenderer();

    // Batch 1 (reset: true)
    renderer.applySync({
      roomId: 1,
      revision: 5,
      reset: true,
      upserts: [
        {
          id: "p1",
          semantics: "FLOOR",
          orientation: 1,
          transform: { pos: [0, 0, 0], rot: [0, 0, 0, 1] },
          center: [0.5, 0, -0.5],
          size: [3.21, 2.81],
        },
      ],
    });

    // Batch 2 of same snapshot (reset: false) appends without clearing p1.
    renderer.applySync({
      roomId: 1,
      revision: 5,
      reset: false,
      upserts: [
        {
          id: "p2",
          semantics: "TABLE",
          orientation: 1,
          transform: { pos: [1, 0.75, 0], rot: [0, 0, 0, 1] },
          size: [1.0, 0.6],
        },
      ],
    });
    expect(renderer.planeCount).toBe(2);
    expect(renderer.labelRedrawCount).toBe(2);

    const p1LabelPos = computePlaneLabelLocalPos({
      id: "p1",
      semantics: "FLOOR",
      orientation: 1,
      transform: { pos: [0, 0, 0], rot: [0, 0, 0, 1] },
      center: [0.5, 0, -0.5],
      size: [3.21, 2.81],
    });
    expect(p1LabelPos.distanceTo(new THREE.Vector3(0.5, 0, -0.5))).toBeLessThan(1e-5);

    // Sub-rounding jitter should NOT trigger a label canvas redraw.
    renderer.applySync({
      roomId: 1,
      revision: 6,
      reset: false,
      upserts: [
        {
          id: "p1",
          semantics: "FLOOR",
          orientation: 1,
          transform: { pos: [0.02, 0, 0], rot: [0, 0, 0, 1] },
          size: [3.24, 2.79],
        },
      ],
      removed: ["p2"],
    });
    expect(renderer.planeCount).toBe(1);
    expect(renderer.labelRedrawCount).toBe(2);

    renderer.setLabelsVisible(false);
    expect(renderer.getEntry("p1")!.labelGroup.visible).toBe(false);

    renderer.clear();
    expect(renderer.planeCount).toBe(0);
    renderer.dispose();
  });

  test("renders WINDOW and DOOR planes semi-transparently and updates material on semantics change", () => {
    const renderer = new XRWorldRenderer();
    renderer.applySync({
      roomId: 2,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "win-1",
          semantics: "WINDOW",
          orientation: 3,
          transform: { pos: [0, 1.5, -2], rot: [0, 0, 0, 1] },
          size: [1.4, 1.2],
        },
        {
          id: "door-1",
          semantics: "DOOR",
          orientation: 3,
          transform: { pos: [2, 1.0, -2], rot: [0, 0, 0, 1] },
          size: [0.9, 2.0],
        },
        {
          id: "other-1",
          semantics: "UNKNOWN",
          orientation: 3,
          transform: { pos: [-2, 1.0, -2], rot: [0, 0, 0, 1] },
          size: [1.0, 1.0],
        },
      ],
    });

    const win = renderer.getEntry("win-1")!;
    const door = renderer.getEntry("door-1")!;
    const other = renderer.getEntry("other-1")!;

    expect(win.mesh.material).toBe(renderer.windowMaterial);
    expect(renderer.windowMaterial.transparent).toBe(true);
    expect(renderer.windowMaterial.depthWrite).toBe(false);
    expect(renderer.windowMaterial.opacity).toBeLessThan(1);
    expect(win.mesh.receiveShadow).toBe(false);

    expect(door.mesh.material).toBe(renderer.doorMaterial);
    expect(renderer.doorMaterial.transparent).toBe(true);
    expect(renderer.doorMaterial.depthWrite).toBe(false);
    expect(renderer.doorMaterial.opacity).toBeLessThan(1);
    expect(door.mesh.receiveShadow).toBe(false);

    expect(other.mesh.material).toBe(renderer.planeMaterial);
    expect(renderer.planeMaterial.transparent).toBe(false);
    expect(other.mesh.receiveShadow).toBe(true);

    // Re-syncing semantics from UNKNOWN -> WINDOW switches material dynamically.
    renderer.applySync({
      roomId: 2,
      revision: 2,
      reset: false,
      upserts: [
        {
          id: "other-1",
          semantics: "WINDOW",
          orientation: 3,
          transform: { pos: [-2, 1.0, -2], rot: [0, 0, 0, 1] },
          size: [1.0, 1.0],
        },
      ],
    });
    expect(other.mesh.material).toBe(renderer.windowMaterial);
    expect(other.mesh.receiveShadow).toBe(false);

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
      xrMode: "mesh",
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
    expect(renderer.activeMode).toBe("mesh");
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
