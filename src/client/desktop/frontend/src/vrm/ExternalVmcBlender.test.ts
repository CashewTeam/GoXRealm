import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { VRMHumanBoneName } from "@pixiv/three-vrm";
import { ExternalVmcBlender } from "./ExternalVmcBlender";

function makeNodeMap(bones: VRMHumanBoneName[]) {
  const map = new Map<VRMHumanBoneName, { quaternion: THREE.Quaternion; position: THREE.Vector3 }>();
  for (const b of bones) {
    map.set(b, {
      quaternion: new THREE.Quaternion(),
      position: new THREE.Vector3(0, 0.9, 0),
    });
  }
  return map;
}

describe("ExternalVmcBlender 3-layer blending & timeout fallback", () => {
  test("upper_body mode overrides upper body bones while preserving Layer 0 legs and hips", () => {
    const blender = new ExternalVmcBlender();
    blender.setBlendMode("upper_body");

    const armQ = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 0, 1), Math.PI / 2);
    const legQ = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), 0.7);
    const legLayer0 = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -0.25);

    const nodes = makeNodeMap([VRMHumanBoneName.Head, VRMHumanBoneName.RightUpperArm, VRMHumanBoneName.LeftUpperLeg, VRMHumanBoneName.Hips]);

    blender.applyFrame(
      {
        bones: [
          { bone: VRMHumanBoneName.RightUpperArm, pos: [0, 0, 0], rot: [armQ.x, armQ.y, armQ.z, armQ.w] },
          { bone: VRMHumanBoneName.LeftUpperLeg, pos: [0, 0, 0], rot: [legQ.x, legQ.y, legQ.z, legQ.w] },
          { bone: VRMHumanBoneName.Hips, pos: [0, 1.5, 0], rot: [0, 0, 0, 1] },
        ],
        blends: { happy: 0.75 },
        applyBlend: true,
      },
      false
    );

    // Pump enough frames so weight ramps up to 1.0 within 400ms active window
    let lastRes;
    for (let i = 0; i < 10; i++) {
      // Simulate Layer 0 setting leg rotation every frame
      nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.copy(legLayer0);
      nodes.get(VRMHumanBoneName.RightUpperArm)!.quaternion.identity();
      nodes.get(VRMHumanBoneName.Hips)!.position.set(0, 0.9, 0);
      lastRes = blender.blendNodes((b) => nodes.get(b) ?? null, 0.02);
    }

    expect(lastRes!.weight).toBeGreaterThan(0.95);
    expect(nodes.get(VRMHumanBoneName.RightUpperArm)!.quaternion.angleTo(armQ)).toBeLessThan(0.05);
    // Leg & Hips remain untouched by Layer 1 in upper_body mode
    expect(nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.angleTo(legLayer0)).toBeLessThan(1e-5);
    expect(nodes.get(VRMHumanBoneName.Hips)!.position.y).toBeCloseTo(0.9, 5);
    expect(lastRes!.blends.get("happy")).toBeGreaterThan(0.7);
  });

  test("full mode overrides lower body & hips and fades back smoothly to Layer 0 after 400ms timeout", () => {
    const blender = new ExternalVmcBlender();
    blender.setBlendMode("full");

    const legQ = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), 0.8);
    const layer0Leg = new THREE.Quaternion();
    const nodes = makeNodeMap([VRMHumanBoneName.LeftUpperLeg, VRMHumanBoneName.Hips]);

    blender.applyFrame(
      {
        bones: [
          { bone: VRMHumanBoneName.LeftUpperLeg, pos: [0, 0, 0], rot: [legQ.x, legQ.y, legQ.z, legQ.w] },
          { bone: VRMHumanBoneName.Hips, pos: [0, 1.4, 0], rot: [0, 0, 0, 1] },
        ],
        blends: { surprised: 1.0 },
        applyBlend: true,
      },
      false
    );

    // Ramp weight to 1.0 (~0.15s)
    for (let i = 0; i < 8; i++) {
      nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.copy(layer0Leg);
      blender.blendNodes((b) => nodes.get(b) ?? null, 0.02);
    }
    expect(nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.angleTo(legQ)).toBeLessThan(0.05);
    expect(nodes.get(VRMHumanBoneName.Hips)!.position.y).toBeCloseTo(1.4, 2);

    // Advance past 400ms timeout -> weight enters Smoothstep decay (0.25s)
    let midRes;
    for (let i = 0; i < 16; i++) {
      nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.copy(layer0Leg);
      midRes = blender.blendNodes((b) => nodes.get(b) ?? null, 0.02);
    }
    // Wait until timeout (0.40s) + half fade (~0.125s): ~0.52s total
    for (let i = 0; i < 3; i++) {
      nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.copy(layer0Leg);
      midRes = blender.blendNodes((b) => nodes.get(b) ?? null, 0.02);
    }
    expect(midRes!.weight).toBeGreaterThan(0);
    expect(midRes!.weight).toBeLessThan(1);

    // Finish remaining fade-out -> weight reaches 0 and blend shapes are cleared
    let endRes;
    let clearedAll: string[] = [];
    for (let i = 0; i < 15; i++) {
      nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.copy(layer0Leg);
      endRes = blender.blendNodes((b) => nodes.get(b) ?? null, 0.02);
      clearedAll.push(...endRes.clearedBlends);
    }
    expect(endRes!.weight).toBe(0);
    expect(blender.isActive).toBe(false);
    expect(nodes.get(VRMHumanBoneName.LeftUpperLeg)!.quaternion.angleTo(layer0Leg)).toBeLessThan(1e-5);
    expect(clearedAll).toContain("surprised");
  });
});
