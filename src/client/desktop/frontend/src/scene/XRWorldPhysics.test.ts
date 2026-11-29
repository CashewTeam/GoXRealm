import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import {
  isPlaneCollidable,
  JUMP_VELOCITY,
  PLAYER_RADIUS,
  XRWorldPhysics,
} from "./XRWorldPhysics";
import { XRWorldSyncData } from "../bridge/protocol";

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
  test("blocks at vertical WALL and slides diagonally without tunneling", () => {
    const physics = new XRWorldPhysics();
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "wall-north",
          semantics: "WALL",
          orientation: 3,
          transform: { pos: [0, 1.5, -2.0], rot: [0, 0, 0, 1] },
          size: [6.0, 3.0],
        },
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

  test("disables collision on WINDOW and DOOR including portals coplanar with walls", () => {
    expect(isPlaneCollidable("WINDOW")).toBe(false);
    expect(isPlaneCollidable("door")).toBe(false);
    expect(isPlaneCollidable("WALL")).toBe(true);
    expect(isPlaneCollidable("STAIRWAY")).toBe(true);

    const physics = new XRWorldPhysics();
    const floorQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -Math.PI * 0.5);
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "wall-with-door",
          semantics: "WALL",
          orientation: 3,
          transform: { pos: [0, 1.5, -2.0], rot: [0, 0, 0, 1] },
          size: [8.0, 3.0],
        },
        {
          id: "door-opening",
          semantics: "DOOR",
          orientation: 3,
          transform: { pos: [0, 1.05, -2.0], rot: [0, 0, 0, 1] },
          size: [1.1, 2.1],
        },
        {
          id: "window-opening",
          semantics: "WINDOW",
          orientation: 3,
          transform: { pos: [2.5, 1.4, -2.0], rot: [0, 0, 0, 1] },
          size: [1.4, 1.4],
        },
        {
          id: "floor-under-door",
          semantics: "FLOOR",
          orientation: 1,
          transform: {
            pos: [0, 0, -2.0],
            rot: [floorQuat.x, floorQuat.y, floorQuat.z, floorQuat.w],
          },
          size: [8.0, 4.0],
        },
      ],
    });

    // Walking straight through DOOR at x = 0 passes cleanly through the wall plane
    const throughDoor = simulateFrames(physics, new THREE.Vector3(0, 0, -1.0), 0, -0.06, 40);
    expect(throughDoor.pos.z).toBeLessThan(-2.8);
    expect(throughDoor.pos.y).toBeCloseTo(0, 4);
    expect(throughDoor.isGrounded).toBe(true);

    // Jumping through WINDOW at x = 2.5 passes cleanly too
    const throughWindow = simulateFrames(physics, new THREE.Vector3(2.5, 0.5, -1.0), 0, -0.06, 40, {
      initialVelY: 2.0,
      wasGrounded: false,
    });
    expect(throughWindow.pos.z).toBeLessThan(-2.8);

    // Walking toward solid wall section at x = -2.5 (away from door/window) is blocked
    const hitWall = simulateFrames(physics, new THREE.Vector3(-2.5, 0, -1.0), 0, -0.06, 40);
    expect(hitWall.pos.z).toBeGreaterThanOrEqual(-2.0 + PLAYER_RADIUS - 0.02);
  });

  test("retains global floor at y = 0 in empty worlds and across XR gaps", () => {
    const physics = new XRWorldPhysics();
    expect(physics.getFallbackFloorY()).toBe(0);

    // Empty world catches falling player at y = 0
    const emptyFall = simulateFrames(physics, new THREE.Vector3(0, 2.0, 0), 0, 0, 60, {
      wasGrounded: false,
    });
    expect(emptyFall.pos.y).toBeCloseTo(0, 5);
    expect(emptyFall.isGrounded).toBe(true);

    // XR world with a floating table but no FLOOR still retains y = 0 ground elsewhere
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "table-only",
          semantics: "TABLE",
          orientation: 1,
          transform: { pos: [3, 0.75, 0], rot: [0, 0, 0, 1] },
          size: [1.0, 1.0],
        },
      ],
    });
    const xrGapFall = simulateFrames(physics, new THREE.Vector3(-4, 1.2, 0), 0.03, 0, 50, {
      wasGrounded: false,
    });
    expect(xrGapFall.pos.y).toBeCloseTo(0, 5);
    expect(xrGapFall.isGrounded).toBe(true);
  });

  test("supports STAIRWAY walking and headroom safe zone under overhanging ceilings and y=0 floor", () => {
    const physics = new XRWorldPhysics();
    const flatQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -Math.PI * 0.5);

    // Stairs going UP from (0, 0, 0) to (0, 2.4, -4.0), with low overhanging upper FLOOR at y = 2.0
    const sync: XRWorldSyncData = {
      roomId: 1,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "stairs-up",
          semantics: "STAIRWAY",
          orientation: 4,
          transform: { pos: [0, 0, 0], rot: [0, 0, 0, 1] },
          size: [1.6, 4.7],
          vertices: [-0.8, 0, 0, 0.8, 0, 0, 0.8, 2.4, -4.0, -0.8, 2.4, -4.0],
          indices: [0, 1, 2, 0, 2, 3],
        },
        {
          id: "overhanging-ceiling",
          semantics: "CEILING",
          orientation: 2,
          transform: {
            pos: [0, 2.0, -2.0],
            rot: [flatQuat.x, flatQuat.y, flatQuat.z, flatQuat.w],
          },
          size: [4.0, 3.0],
        },
      ],
    };
    physics.applySync(sync);

    // Walk up the staircase right through y = 2.0 overhang without getting blocked
    const climbed = simulateFrames(physics, new THREE.Vector3(0, 0, 0.2), 0, -0.05, 84);
    expect(climbed.pos.z).toBeCloseTo(-4.0, 2);
    expect(climbed.pos.y).toBeGreaterThan(2.2);
    expect(climbed.isGrounded).toBe(true);

    // Stairs descending BELOW y = 0 from (0, 0, 0) to (0, -2.4, -4.0) should open y = 0 floor
    physics.applySync({
      roomId: 1,
      revision: 2,
      reset: true,
      upserts: [
        {
          id: "stairs-down",
          semantics: "STAIRWAY",
          orientation: 4,
          transform: { pos: [0, 0, 0], rot: [0, 0, 0, 1] },
          size: [1.6, 4.7],
          vertices: [-0.8, 0, 0, 0.8, 0, 0, 0.8, -2.4, -4.0, -0.8, -2.4, -4.0],
          indices: [0, 1, 2, 0, 2, 3],
        },
      ],
    });
    const descended = simulateFrames(physics, new THREE.Vector3(0, 0, 0.2), 0, -0.05, 80);
    expect(descended.pos.y).toBeLessThan(-2.0);
    expect(descended.isGrounded).toBe(true);
  });

  test("sets below-zero fallback global floor from the lowest plane edge", () => {
    const physics = new XRWorldPhysics();
    const flatQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -Math.PI * 0.5);

    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "basement-floor",
          semantics: "FLOOR",
          orientation: 1,
          transform: {
            pos: [0, -2.6, 0],
            rot: [flatQuat.x, flatQuat.y, flatQuat.z, flatQuat.w],
          },
          size: [4.0, 4.0],
        },
        {
          id: "sloped-wall-below",
          semantics: "WALL",
          orientation: 3,
          transform: { pos: [0, 0, -5], rot: [0, 0, 0, 1] },
          size: [2.0, 2.0],
          vertices: [-1, -3.15, 0, 1, -3.15, 0, 1, 0, 0, -1, 0, 0],
          indices: [0, 1, 2, 0, 2, 3],
        },
      ],
    });

    expect(physics.getFallbackFloorY()).toBeCloseTo(-3.15, 5);

    // Falling from y = -1.0 off the edge of the -2.6 basement floor catches at -3.15
    const caught = simulateFrames(physics, new THREE.Vector3(5.0, -1.0, 0), 0, 0, 90, {
      wasGrounded: false,
    });
    expect(caught.pos.y).toBeCloseTo(-3.15, 5);
    expect(caught.isGrounded).toBe(true);

    // Resetting with only planes >= 0 restores fallback floor to 0
    physics.applySync({
      roomId: 1,
      revision: 2,
      reset: true,
      upserts: [
        {
          id: "upper-floor",
          semantics: "FLOOR",
          orientation: 1,
          transform: {
            pos: [0, 1.2, 0],
            rot: [flatQuat.x, flatQuat.y, flatQuat.z, flatQuat.w],
          },
          size: [4.0, 4.0],
        },
      ],
    });
    expect(physics.getFallbackFloorY()).toBe(0);
  });

  test("handles furniture blocking when standing, jumping onto table, and prone crawling underneath", () => {
    const physics = new XRWorldPhysics();
    const flatQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(1, 0, 0), -Math.PI * 0.5);

    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      upserts: [
        {
          id: "table-1",
          semantics: "TABLE",
          orientation: 1,
          transform: {
            pos: [0, 0.75, -2.0],
            rot: [flatQuat.x, flatQuat.y, flatQuat.z, flatQuat.w],
          },
          size: [1.6, 1.2],
        },
      ],
    });

    // Standing player walks into 0.75m table edge and gets stopped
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

  test("resolves mesh chunk collisions with door/window pass-through, stairway headroom, and negative floor fallback", async () => {
    const { encodeXRMeshPayload, xrSemanticId } = await import("./XRMeshCodec");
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
    // Mesh chunk: descending stairs from (3, 0, 0) down to (3, -2.4, -4) + overhanging ceiling at y=2.0 and lowest vertex y=-2.8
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
      xrMode: "mesh",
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
