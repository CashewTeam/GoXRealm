import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { VRMHumanBoneName } from "@pixiv/three-vrm";
import {
  computeVisionCameraPose,
  flipAndEncodeLinearToSrgbRgba,
  LINEAR_TO_SRGB_LUT,
  projectVisiblePlayers,
  VisionPlayerCandidate,
} from "./VisionCapture";

describe("VisionCapture linear->sRGB LUT, camera poses and frustum projection", () => {
  test("flipAndEncodeLinearToSrgbRgba flips rows vertically and applies sRGB gamma", () => {
    // 2x2 image: bottom row (y=0 in GL) = mid-gray linear ~128, top row (y=1 in GL) = black
    const width = 2;
    const height = 2;
    const src = new Uint8Array([
      // GL row 0 (bottom)
      64, 128, 255, 0,
      64, 128, 255, 10,
      // GL row 1 (top)
      0, 0, 0, 0,
      255, 0, 0, 128,
    ]);
    const dst = new Uint8ClampedArray(width * height * 4);
    flipAndEncodeLinearToSrgbRgba(src, dst, width, height);

    // Canvas row 0 (top) comes from GL row 1
    expect(dst[0]).toBe(0);
    expect(dst[3]).toBe(255);
    expect(dst[4]).toBe(255);
    expect(dst[7]).toBe(255);

    // Canvas row 1 (bottom) comes from GL row 0 with gamma lift (64 -> >120, 128 -> >180)
    const base = 2 * 4;
    expect(dst[base]).toBe(LINEAR_TO_SRGB_LUT[64]);
    expect(dst[base]).toBeGreaterThan(120);
    expect(dst[base + 1]).toBe(LINEAR_TO_SRGB_LUT[128]);
    expect(dst[base + 1]).toBeGreaterThan(180);
    expect(dst[base + 2]).toBe(255);
    expect(dst[base + 3]).toBe(255);
  });

  test("computeVisionCameraPose computes first_person, look_at, and overview targets", () => {
    const alice: VisionPlayerCandidate = {
      playerId: 2,
      name: "Alice",
      pos: [0, 0, 4],
      rot: [0, 1, 0, 0],
      headHeight: 1.85,
      speaking: true,
      hasVrm: true,
    };

    // first_person looking straight toward +Z (yaw = 0, pitch = 0)
    const fp = computeVisionCameraPose("first_person", { x: 0, y: 0, z: 0 }, 0, 1.5, 0, [alice]);
    expect(fp.position.y).toBeCloseTo(1.5, 4);
    expect(fp.target.z).toBeGreaterThan(fp.position.z);

    // look_at frames Alice from 2.35m back toward bot
    const la = computeVisionCameraPose("look_at", { x: 0, y: 0, z: 0 }, 0, 1.5, 0, [alice], 2);
    expect(la.target.z).toBeCloseTo(4, 4);
    expect(la.position.z).toBeCloseTo(4 - 2.35, 2);

    // look_at missing player throws informative error
    expect(() =>
      computeVisionCameraPose("look_at", { x: 0, y: 0, z: 0 }, 0, 1.5, 0, [alice], 99)
    ).toThrow("#99");

    // overview elevates above room centroid
    const ov = computeVisionCameraPose("overview", { x: 0, y: 0, z: 0 }, 0, 1.5, 0, [alice]);
    expect(ov.position.y).toBeGreaterThan(5);
    expect(ov.target.z).toBeCloseTo(2, 4);
  });

  test("projectVisiblePlayers includes in-frustum players with normalized bbox and excludes players behind camera", () => {
    const cam = new THREE.PerspectiveCamera(62, 16 / 9, 0.06, 200);
    cam.position.set(0, 1.5, 0.16);
    cam.lookAt(0, 1.5, 1.16); // Looking straight +Z
    cam.updateProjectionMatrix();

    const front: VisionPlayerCandidate = {
      playerId: 2,
      name: "FrontPlayer",
      pos: [0, 0, 3],
      rot: [0, 0, 0, 1],
      headHeight: 1.8,
      speaking: true,
      hasVrm: true,
    };
    const rightSide: VisionPlayerCandidate = {
      playerId: 3,
      name: "RightFrontPlayer",
      pos: [-1.2, 0, 4], // -X is character right when facing +Z
      rot: [0, 0, 0, 1],
      headHeight: 1.8,
      speaking: false,
      hasVrm: false,
    };
    const behind: VisionPlayerCandidate = {
      playerId: 4,
      name: "BehindPlayer",
      pos: [0, 0, -4],
      rot: [0, 0, 0, 1],
      headHeight: 1.8,
      speaking: false,
      hasVrm: false,
    };
    void VRMHumanBoneName.Hips; // keep typecheck link explicit

    const visible = projectVisiblePlayers(cam, { x: 0, y: 0, z: 0 }, 0, [behind, rightSide, front]);
    expect(visible.length).toBe(2);
    // Sorted by distance ascending
    expect(visible[0].playerId).toBe(2);
    expect(visible[0].distance).toBeCloseTo(3, 3);
    expect(visible[0].bearingDeg).toBeCloseTo(0, 1);
    expect(visible[0].screenBbox[0]).toBeGreaterThanOrEqual(0);
    expect(visible[0].screenBbox[2]).toBeLessThanOrEqual(1);
    expect(visible[0].screenBbox[2]).toBeGreaterThan(visible[0].screenBbox[0]);
    expect(visible[0].screenBbox[3]).toBeGreaterThan(visible[0].screenBbox[1]);

    expect(visible[1].playerId).toBe(3);
    expect(visible[1].bearingDeg).toBeGreaterThan(0);
  });
});
