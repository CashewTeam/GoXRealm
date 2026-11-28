import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { VRMHumanBoneName } from "@pixiv/three-vrm";
import {
  decodeVmcPacket,
  packVmcBundle,
  vmcToVrmBonePosition,
  vmcToVrmBoneRotation,
  vrmToVmcBonePosition,
  vrmToVmcBoneRotation,
} from "./oscVmc";

function expectQuatClose(
  actual: readonly [number, number, number, number],
  expected: readonly [number, number, number, number]
): void {
  expect(actual[0]).toBeCloseTo(expected[0], 5);
  expect(actual[1]).toBeCloseTo(expected[1], 5);
  expect(actual[2]).toBeCloseTo(expected[2], 5);
  expect(actual[3]).toBeCloseTo(expected[3], 5);
}

describe("OSC 1.0 / VMC codec & Unity<->VRM coordinate conversion", () => {
  test("round-trips bone poses, Unity thumb aliases, and case-insensitive blend shapes inside an OSC #bundle", () => {
    const bundle = packVmcBundle(
      [
        {
          bone: VRMHumanBoneName.Hips,
          pos: [0.125, 0.95, -0.25],
          rot: [0.0, 0.5, 0.0, 0.8660254],
        },
        {
          bone: VRMHumanBoneName.LeftUpperArm,
          pos: [0, 0, 0],
          rot: [0.1, 0.2, 0.3, 0.92736185],
        },
        {
          bone: VRMHumanBoneName.LeftThumbMetacarpal,
          pos: [0, 0, 0],
          rot: [0, 0.1, 0, 0.9949874],
        },
        {
          bone: VRMHumanBoneName.LeftThumbProximal,
          pos: [0, 0, 0],
          rot: [0, 0.2, 0, 0.9797959],
        },
      ],
      {
        blink: 0.75,
        happy: 0.5,
      }
    );

    // Must begin with standard "#bundle\0"
    expect(new TextDecoder().decode(bundle.subarray(0, 7))).toBe("#bundle");
    expect(bundle[7]).toBe(0);

    // Verify Unity HumanBodyBones thumb names were emitted cleanly on the wire
    const ascii = new TextDecoder().decode(bundle);
    expect(ascii).toContain("LeftThumbProximal");
    expect(ascii).toContain("LeftThumbIntermediate");

    const decoded = decodeVmcPacket(bundle);
    expect(decoded.bones.length).toBe(4);
    expect(decoded.bones[0].bone).toBe(VRMHumanBoneName.Hips);
    expect(decoded.bones[0].pos[1]).toBeCloseTo(0.95, 5);
    expect(decoded.bones[0].rot[3]).toBeCloseTo(0.8660254, 5);
    expect(decoded.bones[1].bone).toBe(VRMHumanBoneName.LeftUpperArm);
    expect(decoded.bones[1].rot[2]).toBeCloseTo(0.3, 5);
    expect(decoded.bones[2].bone).toBe(VRMHumanBoneName.LeftThumbMetacarpal);
    expect(decoded.bones[3].bone).toBe(VRMHumanBoneName.LeftThumbProximal);
    expect(decoded.blends.blink).toBeCloseTo(0.75, 5);
    expect(decoded.blends.happy).toBeCloseTo(0.5, 5);
    expect(decoded.applyBlend).toBe(true);
  });

  test("maps case-insensitive VMC blend names and preserves custom expressions", () => {
    const bundle = packVmcBundle([], { JOY: 0.8, BLINK_L: 0.4, CustomSmile: 0.65 });
    const decoded = decodeVmcPacket(bundle);
    expect(decoded.blends.happy).toBeCloseTo(0.8, 5);
    expect(decoded.blends.blinkLeft).toBeCloseTo(0.4, 5);
    expect(decoded.blends.CustomSmile).toBeCloseTo(0.65, 5);
  });

  test("converts Unity Left-Handed arm-down, elbow-bend, head-yaw, and leg-kick cleanly for VRM 1.0 and VRM 0.x", () => {
    // 1. Standard Unity VMC LeftUpperArm arm-down: qz > 0 (left arm -X lowered toward -Y)
    const vmcLeftArmDown: [number, number, number, number] = [0, 0, 0.574, 0.819];
    // VRM 1.0 (+Z forward, +X left): lowering +X arm requires negative Z rotation (qz < 0)
    expectQuatClose(vmcToVrmBoneRotation(vmcLeftArmDown, false), [0, 0, -0.574, 0.819]);
    // VRM 0.x (internal -Z forward, -X left): lowering -X arm requires positive Z rotation (qz > 0)
    expectQuatClose(vmcToVrmBoneRotation(vmcLeftArmDown, true), [0, 0, 0.574, 0.819]);

    // 2. Standard Unity VMC LeftLowerArm bend-forward: +Y yaw in Unity -> negative Y yaw in both VRM 1.0 & 0.x
    const vmcElbowBend: [number, number, number, number] = [0, 0.3, 0, 0.954];
    expectQuatClose(vmcToVrmBoneRotation(vmcElbowBend, false), [0, -0.3, 0, 0.954]);
    expectQuatClose(vmcToVrmBoneRotation(vmcElbowBend, true), [0, -0.3, 0, 0.954]);

    // 3. Standard Unity VMC LeftUpperLeg kick-forward: qx < 0 in Unity
    const vmcLegForward: [number, number, number, number] = [-0.25, 0, 0, 0.968];
    expectQuatClose(vmcToVrmBoneRotation(vmcLegForward, false), [-0.25, 0, 0, 0.968]);
    expectQuatClose(vmcToVrmBoneRotation(vmcLegForward, true), [0.25, 0, 0, 0.968]);

    // 4. Cross-version round-trips preserve anatomical pose across VRM 1.0 <-> VRM 0.x
    const qVrm1 = new THREE.Quaternion().setFromEuler(new THREE.Euler(0.15, -0.4, -1.2, "XYZ")).normalize();
    const vrm1Arr: [number, number, number, number] = [qVrm1.x, qVrm1.y, qVrm1.z, qVrm1.w];
    const wire = vrmToVmcBoneRotation(vrm1Arr, false);
    // VRM1 -> VMC -> VRM1
    expectQuatClose(vmcToVrmBoneRotation(wire, false), vrm1Arr);
    // VRM1 -> VMC -> VRM0 -> VMC -> VRM1 (VRM0 must match CharacterAnimator signXZ=-1 on X/Z!)
    const vrm0Arr = vmcToVrmBoneRotation(wire, true);
    expectQuatClose(vrm0Arr, [-vrm1Arr[0], vrm1Arr[1], -vrm1Arr[2], vrm1Arr[3]]);
    const wireFromVrm0 = vrmToVmcBoneRotation(vrm0Arr, true);
    expectQuatClose(wireFromVrm0, wire);
    expectQuatClose(vmcToVrmBoneRotation(wireFromVrm0, false), vrm1Arr);

    // 5. Hips position mirror round-trip
    const vrm1Pos: [number, number, number] = [0.2, 0.95, 0.3];
    const wirePos = vrmToVmcBonePosition(vrm1Pos, false);
    expect(wirePos).toEqual([-0.2, 0.95, 0.3]);
    expect(vmcToVrmBonePosition(wirePos, true)).toEqual([-0.2, 0.95, -0.3]);
    expect(vmcToVrmBonePosition(wirePos, false)).toEqual(vrm1Pos);
  });
});
