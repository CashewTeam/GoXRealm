import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { JUMP_VELOCITY, PLAYER_RADIUS, XRWorldPhysics } from "./XRWorldPhysics";
import { encodeXRMeshPayload, xrSemanticId } from "./XRMeshCodec";

function simulateFrames(
  physics: XRWorldPhysics,
  start: THREE.Vector3,
  dxPerFrame: number,
  dzPerFrame: number,
  frames: number,
  opts?: {
    posture?: "stand" | "crouch" | "prone";
    initialVelY?: number;
    wasGrounded?: boolean;
    dt?: number;
  }
): { pos: THREE.Vector3; velY: number; isGrounded: boolean } {
  let pos = start.clone();
  let velY = opts?.initialVelY ?? 0;
  let wasGrounded = opts?.wasGrounded ?? true;
  const posture = opts?.posture ?? "stand";
  const dt = opts?.dt ?? 1 / 60;

  for (let i = 0; i < frames; i++) {
    const res = physics.stepPlayer({
      pos,
      deltaX: dxPerFrame,
      deltaZ: dzPerFrame,
      velY,
      dt,
      posture,
      wasGrounded,
      justJumped: i === 0 && (opts?.initialVelY ?? 0) > 0,
    });
    pos = res.pos;
    velY = res.velY;
    wasGrounded = res.isGrounded;
  }

  return { pos, velY, isGrounded: wasGrounded };
}

describe("XRWorldPhysics", () => {
  test("blocks at vertical WALL mesh and slides diagonally without tunneling", () => {
    const wallId = xrSemanticId("WALL");
    const wallPayload = encodeXRMeshPayload(
      [-3000, -1500, 0, 3000, -1500, 0, 3000, 1500, 0, -3000, 1500, 0],
      [0, 1, 2, 0, 2, 3],
      [wallId, wallId, wallId, wallId]
    );
    const physics = new XRWorldPhysics();
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      meshUpserts: [
        { id: "wall-north", transform: { pos: [0, 1.5, -2.0], rot: [0, 0, 0, 1] }, payloadB64: wallPayload },
      ],
    });

    // Fast straight run toward wall at z = -2.0 should stop before z = -2.0 + PLAYER_RADIUS
    const straight = simulateFrames(physics, new THREE.Vector3(0, 0, -1.0), 0, -0.35, 25);
    expect(straight.pos.z).toBeGreaterThanOrEqual(-2.0 + PLAYER_RADIUS - 0.02);

    // Diagonal approach (+X, -Z) stops in Z at wall and slides smoothly along +X
    const diag = simulateFrames(physics, new THREE.Vector3(0, 0, -1.2), 0.05, -0.05, 40);
    expect(diag.pos.z).toBeGreaterThanOrEqual(-2.0 + PLAYER_RADIUS - 0.02);
    expect(diag.pos.x).toBeGreaterThan(1.5);
  });

  test("retains global floor at y = 0 in empty worlds and across XR mesh gaps", () => {
    const physics = new XRWorldPhysics();
    const emptyFall = simulateFrames(physics, new THREE.Vector3(0, 1.5, 0), 0, 0, 60, {
      wasGrounded: false,
    });
    expect(emptyFall.pos.y).toBeCloseTo(0, 5);
    expect(emptyFall.isGrounded).toBe(true);

    const tableId = xrSemanticId("TABLE");
    const tablePayload = encodeXRMeshPayload(
      [-500, 0, -500, 500, 0, -500, 500, 0, 500, -500, 0, 500],
      [0, 1, 2, 0, 2, 3],
      [tableId, tableId, tableId, tableId]
    );
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      meshUpserts: [
        { id: "table-only", transform: { pos: [3, 0.75, 0], rot: [0, 0, 0, 1] }, payloadB64: tablePayload },
      ],
    });
    const xrGapFall = simulateFrames(physics, new THREE.Vector3(-4, 1.2, 0), 0.03, 0, 50, {
      wasGrounded: false,
    });
    expect(xrGapFall.pos.y).toBeCloseTo(0, 5);
    expect(xrGapFall.isGrounded).toBe(true);
  });

  test("handles table furniture blocking when standing, jumping onto table, and prone crawling underneath", () => {
    const tableId = xrSemanticId("TABLE");
    const tabletopPayload = encodeXRMeshPayload(
      [-1000, 0, -1000, 1000, 0, -1000, 1000, 0, 1000, -1000, 0, 1000],
      [0, 1, 2, 0, 2, 3],
      [tableId, tableId, tableId, tableId]
    );
    const physics = new XRWorldPhysics();
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      meshUpserts: [
        { id: "desk", transform: { pos: [0, 0.75, -2.0], rot: [0, 0, 0, 1] }, payloadB64: tabletopPayload },
      ],
    });

    const blocked = simulateFrames(physics, new THREE.Vector3(0, 0, -0.5), 0, -0.05, 35, {
      posture: "stand",
    });
    expect(blocked.pos.z).toBeGreaterThan(-1.4);

    // Prone player (0.48m tall) crawls freely underneath the 0.75m tabletop
    const crawled = simulateFrames(physics, new THREE.Vector3(0, 0, -0.5), 0, -0.05, 50, {
      posture: "prone",
    });
    expect(crawled.pos.z).toBeLessThan(-2.5);
    expect(crawled.pos.y).toBeCloseTo(0, 5);

    // Jumping onto the table lands cleanly on y = 0.75
    const jumpedOn = simulateFrames(physics, new THREE.Vector3(0, 0, -1.05), 0, -0.025, 45, {
      initialVelY: JUMP_VELOCITY,
      wasGrounded: true,
    });
    expect(jumpedOn.pos.z).toBeLessThan(-1.45);
    expect(jumpedOn.pos.y).toBeCloseTo(0.75, 4);
    expect(jumpedOn.isGrounded).toBe(true);
  });

  test("resolves mesh chunk collisions with door/window pass-through, stairway headroom, and negative floor fallback", () => {
    const wallId = xrSemanticId("WALL");
    const doorId = xrSemanticId("DOOR");
    const stairId = xrSemanticId("STAIRWAY");
    const ceilId = xrSemanticId("CEILING");

    const physics = new XRWorldPhysics();

    // Mesh chunk: wall at z=-2 with a DOOR cutout at x=[-0.6, 0.6], solid wall at x=[-3.0, -1.0]
    const wallDoorPayload = encodeXRMeshPayload(
      [
        -3000, 0, 0, -1000, 0, 0, -1000, 2400, 0, -3000, 2400, 0, // solid WALL
        -600, 0, 0, 600, 0, 0, 600, 2100, 0, -600, 2100, 0, // pass-through DOOR
      ],
      [0, 1, 2, 0, 2, 3, 4, 5, 6, 4, 6, 7],
      [wallId, wallId, wallId, wallId, doorId, doorId, doorId, doorId]
    );
    // Mesh chunk: descending stairs from (4, 0, 0) down to (4, -2.4, -4) + overhanging ceiling at y=2.0 and lowest vertex y=-2.8
    const stairPayload = encodeXRMeshPayload(
      [
        -800, 0, 0, 800, 0, 0, 800, -2400, -4000, -800, -2400, -4000, // STAIRWAY
        -1500, 2000, 0, 1500, 2000, 0, 1500, 2000, -3000, -1500, 2000, -3000, // CEILING overhang
        -500, -2800, -4500, 500, -2800, -4500, 0, -2800, -5000, // lowest basement lip at -2.8m
      ],
      [0, 1, 2, 0, 2, 3, 4, 5, 6, 4, 6, 7, 8, 9, 10],
      [stairId, stairId, stairId, stairId, ceilId, ceilId, ceilId, ceilId, wallId, wallId, wallId]
    );

    physics.applySync({
      roomId: 4,
      revision: 1,
      reset: true,
      meshUpserts: [
        { id: "m-wall", transform: { pos: [0, 0, -2], rot: [0, 0, 0, 1] }, payloadB64: wallDoorPayload },
        { id: "m-stair", transform: { pos: [4, 0, 0], rot: [0, 0, 0, 1] }, payloadB64: stairPayload },
      ],
    });

    expect(physics.getFallbackFloorY()).toBeCloseTo(-2.8, 4);

    // Pass cleanly through DOOR section of the mesh chunk
    const passDoor = simulateFrames(physics, new THREE.Vector3(0, 0, -1.0), 0, -0.06, 40);
    expect(passDoor.pos.z).toBeLessThan(-2.8);

    // Blocked by solid WALL section of the same mesh chunk
    const hitWall = simulateFrames(physics, new THREE.Vector3(-2.0, 0, -1.0), 0, -0.06, 40);
    expect(hitWall.pos.z).toBeGreaterThanOrEqual(-2.0 + PLAYER_RADIUS - 0.02);

    // Walk down descending stairway mesh cleanly past y = 0 global floor
    const downStairs = simulateFrames(physics, new THREE.Vector3(4.0, 0, 0.2), 0, -0.05, 80);
    expect(downStairs.pos.y).toBeLessThan(-2.0);
    expect(downStairs.isGrounded).toBe(true);
  });
});
