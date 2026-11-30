import { Transform } from "../bridge/protocol";

export const ROOM_LAYOUT_ROUND = 0 as const;
export const ROOM_LAYOUT_SIDE_BY_SIDE = 1 as const;
export type RoomLayoutType = 0 | 1;

export const DEFAULT_ROUND_RADIUS = 1.125;
export const MIN_ROUND_RADIUS = 0.6;
export const MAX_ROUND_RADIUS = 5.0;
export const ROUND_BASE_RADIUS = DEFAULT_ROUND_RADIUS;
export const ROUND_RING_STEP = 1.5;
export const SIDE_BY_SIDE_SPACING = 0.96;
export const SIDE_BY_SIDE_BASE_Z = 1.25;
export const SIDE_BY_SIDE_ROW_STEP = 1.2;
export const SEATS_PER_GROUP = 7;

export function normalizeRoundRadius(radius?: number): number {
  if (typeof radius !== "number" || !Number.isFinite(radius) || radius <= 0) {
    return DEFAULT_ROUND_RADIUS;
  }
  if (radius < MIN_ROUND_RADIUS) return MIN_ROUND_RADIUS;
  if (radius > MAX_ROUND_RADIUS) return MAX_ROUND_RADIUS;
  return radius;
}

export function normalizeRoomLayout(layout?: number): RoomLayoutType {
  return layout === ROOM_LAYOUT_SIDE_BY_SIDE ? ROOM_LAYOUT_SIDE_BY_SIDE : ROOM_LAYOUT_ROUND;
}

export function getRoomLayoutLabel(layout?: number): string {
  return normalizeRoomLayout(layout) === ROOM_LAYOUT_SIDE_BY_SIDE ? "Side by side" : "Round";
}

export function computeSeatTransform(layout: number, seatIndex: number, roundRadius?: number): Transform {
  const seat = Math.max(1, Math.floor(seatIndex));
  const normLayout = normalizeRoomLayout(layout);
  const baseRadius = normalizeRoundRadius(roundRadius);

  let x = 0;
  let z = 0;
  let faceYaw = Math.PI;

  if (normLayout === ROOM_LAYOUT_SIDE_BY_SIDE) {
    const row = Math.floor((seat - 1) / SEATS_PER_GROUP);
    const slot = (seat - 1) % SEATS_PER_GROUP;
    const offsets = [0, -1, 1, -2, 2, -3, 3];
    x = offsets[slot] * SIDE_BY_SIDE_SPACING;
    z = SIDE_BY_SIDE_BASE_Z + row * SIDE_BY_SIDE_ROW_STEP;
    faceYaw = Math.PI;
  } else {
    const ring = Math.floor((seat - 1) / SEATS_PER_GROUP);
    const slot = (seat - 1) % SEATS_PER_GROUP;
    const r = baseRadius + ring * ROUND_RING_STEP;
    const d = Math.SQRT1_2;
    const unitDirs: [number, number][] = [
      [-1, 0], // #1: 9 o'clock left
      [1, 0],  // #2: 3 o'clock right
      [0, 1],  // #3: 6 o'clock bottom
      [-d, d], // #4: 7:30 bottom-left
      [d, d],  // #5: 4:30 bottom-right
      [-d, -d], // #6: 10:30 top-left
      [d, -d],  // #7: 1:30 top-right
    ];
    const [ux, uz] = unitDirs[slot];
    x = ux * r;
    z = uz * r;
    faceYaw = Math.atan2(-x, -z);
  }

  const halfYaw = faceYaw * 0.5;
  return {
    pos: [x, 0, z],
    rot: [0, Math.sin(halfYaw), 0, Math.cos(halfYaw)],
  };
}

export function extractYawFromQuat(rot: [number, number, number, number]): number {
  const [qx, qy, qz, qw] = rot;
  return Math.atan2(2 * (qw * qy + qx * qz), 1 - 2 * (qy * qy + qz * qz));
}

export function computeCameraYawForSeat(tf: Transform): number {
  return extractYawFromQuat(tf.rot) + Math.PI;
}
