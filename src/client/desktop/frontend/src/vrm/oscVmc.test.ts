import { describe, expect, test } from "bun:test";
import { VRMHumanBoneName } from "@pixiv/three-vrm";
import { decodeVmcPacket, packVmcBundle } from "./oscVmc";

describe("OSC 1.0 / VMC codec", () => {
  test("round-trips bone poses and blend shapes inside an OSC #bundle", () => {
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
      ],
      {
        blink: 0.75,
        happy: 0.5,
      }
    );

    // Must begin with standard "#bundle\0"
    expect(new TextDecoder().decode(bundle.subarray(0, 7))).toBe("#bundle");
    expect(bundle[7]).toBe(0);

    const decoded = decodeVmcPacket(bundle);
    expect(decoded.bones.length).toBe(2);
    expect(decoded.bones[0].bone).toBe(VRMHumanBoneName.Hips);
    expect(decoded.bones[0].pos[1]).toBeCloseTo(0.95, 5);
    expect(decoded.bones[0].rot[3]).toBeCloseTo(0.8660254, 5);
    expect(decoded.bones[1].bone).toBe(VRMHumanBoneName.LeftUpperArm);
    expect(decoded.bones[1].rot[2]).toBeCloseTo(0.3, 5);
    expect(decoded.blends.blink).toBeCloseTo(0.75, 5);
    expect(decoded.blends.happy).toBeCloseTo(0.5, 5);
    expect(decoded.applyBlend).toBe(true);
  });
});
