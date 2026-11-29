import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { computePlaneLabelLocalPos, formatXRPlaneLabel, XRWorldRenderer } from "./XRWorldRenderer";

describe("XRWorldRenderer", () => {
  test("formats Chinese + English semantic labels with 1-decimal meters", () => {
    expect(formatXRPlaneLabel("floor", [3.24, 2.76])).toBe("地板 · FLOOR 3.2×2.8m");
    expect(formatXRPlaneLabel("TABLE", [1.2, 0.8])).toBe("桌子 · TABLE 1.2×0.8m");
    expect(formatXRPlaneLabel("CUSTOM_ITEM", [0.5, 0.4])).toBe("CUSTOM_ITEM · CUSTOM_ITEM 0.5×0.4m");
  });

  test("builds shared opaque light-gray mesh from polygon vertices and falls back cleanly", () => {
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
          vertices: [-1, 0, -1, 1, 0, -1, 1, 0, 1, -1, 0, 1],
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

    renderer.dispose();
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
    expect(p1LabelPos.distanceTo(new THREE.Vector3(0.5, 0.06, -0.5))).toBeLessThan(1e-5);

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
    expect(renderer.getEntry("p1")!.labelSprite.visible).toBe(false);

    renderer.clear();
    expect(renderer.planeCount).toBe(0);
    renderer.dispose();
  });
});
