import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { encodeXRMeshPayload, xrSemanticId } from "../scene/XRMeshCodec";
import { PLAYER_RADIUS, XRWorldPhysics } from "../scene/XRWorldPhysics";
import { BotController } from "./BotController";
import { findNavPath } from "./BotPathfinder";

function makeWallMesh(id: string, pos: [number, number, number], halfW: number, halfH = 1.5) {
  const wallId = xrSemanticId("WALL");
  const wMm = Math.round(halfW * 1000);
  const hMm = Math.round(halfH * 1000);
  return {
    id,
    transform: { pos, rot: [0, 0, 0, 1] as [number, number, number, number] },
    payloadB64: encodeXRMeshPayload(
      [-wMm, -hMm, 0, wMm, -hMm, 0, wMm, hMm, 0, -wMm, hMm, 0],
      [0, 1, 2, 0, 2, 3],
      [wallId, wallId, wallId, wallId]
    ),
  };
}

describe("BotPathfinder & BotController obstacle avoidance / teleport", () => {
  test("detours around XR wall obstacle instead of walking straight into wall", () => {
    const physics = new XRWorldPhysics();
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      meshUpserts: [makeWallMesh("mid-wall", [0, 1.5, 0], 1.5)],
    });

    const res = findNavPath(
      physics,
      { x: 0, y: 0, z: 2.0 },
      { x: 0, y: 0, z: -2.0 }
    );
    expect(res.reachable).toBe(true);
    expect(res.waypoints.length).toBeGreaterThan(1);

    // Every segment along planned path must clear the wall at z=0 (|x| > 1.5)
    let cur = { x: 0, y: 0, z: 2.0 };
    for (const wp of res.waypoints) {
      const seg = physics.canTraverseSegment(cur.x, cur.y, cur.z, wp.x, wp.z);
      expect(seg.passable).toBe(true);
      cur = wp;
    }
    expect(cur.z).toBeLessThan(-1.8);
  });

  test("routes around static cylinder pillar in default world", () => {
    const physics = new XRWorldPhysics();
    physics.setStaticObstacles([{ x: 0, z: 0, radius: 0.75, minY: 0, maxY: 3.2 }]);

    const res = findNavPath(
      physics,
      { x: 0, y: 0, z: 2.2 },
      { x: 0, y: 0, z: -2.2 }
    );
    expect(res.reachable).toBe(true);
    expect(res.waypoints.length).toBeGreaterThan(1);
    const hasSideDetour = res.waypoints.some((w) => Math.abs(w.x) > 0.75 + PLAYER_RADIUS * 0.8);
    expect(hasSideDetour).toBe(true);
  });

  test("BotController follow detours around wall and arrives cleanly on other side", () => {
    const physics = new XRWorldPhysics();
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      meshUpserts: [makeWallMesh("divider", [0, 1.5, 0], 1.4)],
    });

    const ctrl = new BotController();
    ctrl.setCommand({ mode: "follow", playerId: 9, distance: 1.0, teleportDistance: 20 });

    let pos = new THREE.Vector3(0, 0, 1.8);
    let velY = 0;
    let wasGrounded = true;
    const playerPos = { x: 0, y: 0, z: -2.2 };

    let reached = false;
    for (let i = 0; i < 240; i++) {
      const out = ctrl.step(0.05, {
        localPos: pos,
        localYaw: 0,
        navWorld: physics,
        getPlayerPos: (id) => (id === 9 ? playerPos : null),
      });
      expect(out.teleportTo).toBeUndefined();
      if (out.arrived) {
        reached = true;
        break;
      }
      const speed = out.sprint ? 6.6 : 3.6;
      const stepRes = physics.stepPlayer({
        pos,
        deltaX: out.worldMoveX * speed * out.speedMultiplier * 0.05,
        deltaZ: out.worldMoveZ * speed * out.speedMultiplier * 0.05,
        velY,
        dt: 0.05,
        posture: "stand",
        wasGrounded,
        justJumped: false,
      });
      pos = stepRes.pos;
      velY = stepRes.velY;
      wasGrounded = stepRes.isGrounded;
    }

    expect(reached).toBe(true);
    expect(pos.z).toBeLessThan(-0.8);
  });

  test("BotController follow triggers safe teleportTo when distance is too far or path is sealed", () => {
    const physics = new XRWorldPhysics();
    // Place a wall behind target at z = -14.5 so safe teleport lands on clear side of player
    physics.applySync({
      roomId: 1,
      revision: 1,
      reset: true,
      meshUpserts: [makeWallMesh("back-wall", [0, 1.5, -14.5], 3.0)],
    });

    const ctrl = new BotController();
    ctrl.setCommand({ mode: "follow", playerId: 5, distance: 1.5, teleportDistance: 10 });

    const out = ctrl.step(0.04, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      navWorld: physics,
      getPlayerPos: (id) => (id === 5 ? { x: 0, y: 0, z: -13.5 } : null),
    });

    expect(out.arrived).toBe(true);
    expect(out.teleportTo).toBeTruthy();
    const tp = out.teleportTo!;
    expect(physics.isPositionBlocked(tp.x, tp.y, tp.z)).toBe(false);
    expect(Math.hypot(tp.x - 0, tp.z - -13.5)).toBeLessThanOrEqual(2.2);
    expect(tp.z).toBeGreaterThan(-14.5);

    // Sealed box around target within normal distance -> triggers blocked teleport after timeout
    const sealed = new XRWorldPhysics();
    const wallId = xrSemanticId("WALL");
    const boxWall = (id: string, pos: [number, number, number], rotY: number) => ({
      id,
      transform: {
        pos,
        rot: [0, Math.sin(rotY / 2), 0, Math.cos(rotY / 2)] as [number, number, number, number],
      },
      payloadB64: encodeXRMeshPayload(
        [-8000, -1500, 0, 8000, -1500, 0, 8000, 1500, 0, -8000, 1500, 0],
        [0, 1, 2, 0, 2, 3],
        [wallId, wallId, wallId, wallId]
      ),
    });
    sealed.applySync({
      roomId: 2,
      revision: 1,
      reset: true,
      meshUpserts: [
        boxWall("w1", [0, 1.5, -2.5], 0),
        boxWall("w2", [0, 1.5, -12.5], 0),
        boxWall("w3", [-7.5, 1.5, -7.5], Math.PI / 2),
        boxWall("w4", [7.5, 1.5, -7.5], Math.PI / 2),
      ],
    });

    const sealedCtrl = new BotController();
    sealedCtrl.setCommand({ mode: "follow", playerId: 8, distance: 1.4, teleportDistance: 25 });
    let teleported = null;
    for (let i = 0; i < 60; i++) {
      const stepOut = sealedCtrl.step(0.1, {
        localPos: { x: 0, y: 0, z: 0 },
        localYaw: 0,
        navWorld: sealed,
        getPlayerPos: (id) => (id === 8 ? { x: 0, y: 0, z: -5.0 } : null),
      });
      if (stepOut.teleportTo) {
        teleported = stepOut.teleportTo;
        break;
      }
    }
    expect(teleported).toBeTruthy();
    expect(Math.hypot(teleported!.x, teleported!.z - -5.0)).toBeLessThanOrEqual(2.2);
  });
});
