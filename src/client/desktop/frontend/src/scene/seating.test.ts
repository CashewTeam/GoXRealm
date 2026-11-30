import { describe, expect, it } from "bun:test";
import {
  computeCameraYawForSeat,
  computeSeatTransform,
  DEFAULT_ROUND_RADIUS,
  extractYawFromQuat,
  MAX_ROUND_RADIUS,
  MIN_ROUND_RADIUS,
  normalizeRoundRadius,
  ROOM_LAYOUT_ROUND,
  ROOM_LAYOUT_SIDE_BY_SIDE,
} from "./seating";

function distXZ(a: [number, number, number], b: [number, number, number]): number {
  return Math.hypot(a[0] - b[0], a[2] - b[2]);
}

describe("Seating geometry & camera alignment", () => {
  it("places Round seats #1~#7 on 2.25m default circle (0.6x) facing center with synced camYaw", () => {
    const s1 = computeSeatTransform(ROOM_LAYOUT_ROUND, 1);
    const s2 = computeSeatTransform(ROOM_LAYOUT_ROUND, 2);
    const s3 = computeSeatTransform(ROOM_LAYOUT_ROUND, 3);
    const s4 = computeSeatTransform(ROOM_LAYOUT_ROUND, 4);
    const s5 = computeSeatTransform(ROOM_LAYOUT_ROUND, 5);
    const s6 = computeSeatTransform(ROOM_LAYOUT_ROUND, 6);
    const s7 = computeSeatTransform(ROOM_LAYOUT_ROUND, 7);

    // Default radius 1.125m (0.6x of 1.875m) -> Diameter 2.25m across #1 and #2
    expect(DEFAULT_ROUND_RADIUS).toBeCloseTo(1.125, 4);
    expect(distXZ(s1.pos, s2.pos)).toBeCloseTo(2.25, 4);
    expect(s1.pos[0]).toBeCloseTo(-1.125, 4);
    expect(s2.pos[0]).toBeCloseTo(1.125, 4);

    // Adjacent 8-point chord 2 * 1.125 * sin(22.5°) ≈ 0.8610m
    for (const [a, b] of [
      [s1, s4],
      [s4, s3],
      [s3, s5],
      [s5, s2],
      [s1, s6],
      [s2, s7],
    ]) {
      expect(distXZ(a.pos, b.pos)).toBeCloseTo(0.861, 3);
    }

    // Custom radius normalization & placement
    expect(normalizeRoundRadius(undefined)).toBeCloseTo(DEFAULT_ROUND_RADIUS, 4);
    expect(normalizeRoundRadius(0.1)).toBeCloseTo(MIN_ROUND_RADIUS, 4);
    expect(normalizeRoundRadius(12)).toBeCloseTo(MAX_ROUND_RADIUS, 4);
    const custom = computeSeatTransform(ROOM_LAYOUT_ROUND, 1, 2.4);
    expect(custom.pos[0]).toBeCloseTo(-2.4, 4);

    // Every seat avatar faces (0,0,0) and camera forward aligns with avatar forward
    for (const s of [s1, s2, s3, s4, s5, s6, s7]) {
      const faceYaw = extractYawFromQuat(s.rot);
      const avatarFwd = [Math.sin(faceYaw), Math.cos(faceYaw)];
      const len = Math.hypot(s.pos[0], s.pos[2]);
      expect(avatarFwd[0]).toBeCloseTo(-s.pos[0] / len, 4);
      expect(avatarFwd[1]).toBeCloseTo(-s.pos[2] / len, 4);

      const camYaw = computeCameraYawForSeat(s);
      const camFwd = [-Math.sin(camYaw), -Math.cos(camYaw)];
      expect(camFwd[0]).toBeCloseTo(avatarFwd[0], 4);
      expect(camFwd[1]).toBeCloseTo(avatarFwd[1], 4);
    }
  });

  it("places Side by side seats 0.96m apart facing -Z", () => {
    const seats = [1, 2, 3, 4, 5, 6, 7].map((i) => computeSeatTransform(ROOM_LAYOUT_SIDE_BY_SIDE, i));
    expect(seats[0].pos[0]).toBeCloseTo(0, 4);
    expect(seats[1].pos[0]).toBeCloseTo(-0.96, 4);
    expect(seats[2].pos[0]).toBeCloseTo(0.96, 4);
    expect(seats[5].pos[0]).toBeCloseTo(-2.88, 4);
    expect(seats[6].pos[0]).toBeCloseTo(2.88, 4);

    for (const s of seats) {
      expect(s.pos[2]).toBeCloseTo(1.25, 4);
      const camYaw = computeCameraYawForSeat(s);
      expect(-Math.sin(camYaw)).toBeCloseTo(0, 4);
      expect(-Math.cos(camYaw)).toBeCloseTo(-1, 4);
    }
  });
});
