import { describe, expect, test } from "bun:test";
import { BotController, BotExpressionMixer } from "./BotController";

describe("BotController navigation, follow, gaze and joystick", () => {
  test("move_to approaches target smoothly with deceleration and stops at arrival radius", () => {
    const ctrl = new BotController();
    ctrl.setCommand({ mode: "move_to", x: 0, z: 3, sprint: true });

    // Far away: full speed, sprinting
    const far = ctrl.step(0.04, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      getPlayerPos: () => null,
    });
    expect(far.arrived).toBe(false);
    expect(far.worldMoveZ).toBeCloseTo(1, 5);
    expect(far.speedMultiplier).toBe(1);
    expect(far.sprint).toBe(true);
    expect(far.targetBodyYaw).toBeCloseTo(0, 5);

    // Within 0.85m slow radius: smoothly decelerates and exits sprint
    const near = ctrl.step(0.04, {
      localPos: { x: 0, y: 0, z: 2.575 },
      localYaw: 0,
      getPlayerPos: () => null,
    });
    expect(near.arrived).toBe(false);
    expect(near.speedMultiplier).toBeCloseTo(0.5, 2);
    expect(near.sprint).toBe(false);

    // Within 0.12m arrival radius: stops and resets to idle
    const done = ctrl.step(0.04, {
      localPos: { x: 0, y: 0, z: 2.95 },
      localYaw: 0,
      getPlayerPos: () => null,
    });
    expect(done.arrived).toBe(true);
    expect(done.worldMoveX).toBe(0);
    expect(done.worldMoveZ).toBe(0);
    expect(ctrl.getState().mode).toBe("idle");
  });

  test("follow walks toward target player and stops facing them within keep distance", () => {
    const ctrl = new BotController();
    ctrl.setCommand({ mode: "follow", playerId: 7, distance: 1.5 });

    const playerPos = { x: 4, y: 0, z: 0 };
    const approach = ctrl.step(0.04, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      getPlayerPos: (id) => (id === 7 ? playerPos : null),
    });
    expect(approach.arrived).toBe(false);
    expect(approach.worldMoveX).toBeCloseTo(1, 5);
    expect(approach.targetBodyYaw).toBeCloseTo(Math.PI / 2, 4);

    // Inside distance + hysteresis: stops walking, continues facing player
    const reached = ctrl.step(0.04, {
      localPos: { x: 2.45, y: 0, z: 0 },
      localYaw: Math.PI / 2,
      getPlayerPos: (id) => (id === 7 ? playerPos : null),
    });
    expect(reached.arrived).toBe(true);
    expect(reached.worldMoveX).toBe(0);
    expect(reached.worldMoveZ).toBe(0);
    expect(reached.targetBodyYaw).toBeCloseTo(Math.PI / 2, 4);
    expect(ctrl.getState().mode).toBe("follow");
  });

  test("look_at tracks explicit angles and target player height", () => {
    const ctrl = new BotController();
    ctrl.setCommand({ mode: "look_at", playerId: 3 });

    const out = ctrl.step(0.04, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      eyeHeight: 1.5,
      getPlayerPos: (id) => (id === 3 ? { x: 0, y: 1.5, z: 2 } : null),
    });
    expect(out.worldMoveX).toBe(0);
    expect(out.targetBodyYaw).toBeCloseTo(0, 5);
    // Target head is above bot eye -> negative camPitch / head pitch looks upward
    expect(out.targetLookPitch).not.toBeNull();
    expect(out.targetLookPitch!).toBeLessThan(0);
  });

  test("joystick expires after TTL and manual takeover pauses controller", () => {
    const ctrl = new BotController();
    ctrl.pushJoystick({ moveX: 0, moveZ: 1, ttlMs: 120, sprint: true });

    const active = ctrl.step(0.05, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      getPlayerPos: () => null,
    });
    expect(active.worldMoveZ).toBeCloseTo(1, 5);
    expect(active.sprint).toBe(true);

    ctrl.setPaused(true);
    const pausedOut = ctrl.step(0.05, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      getPlayerPos: () => null,
    });
    expect(pausedOut.worldMoveX).toBe(0);
    expect(pausedOut.worldMoveZ).toBe(0);
    expect(pausedOut.targetBodyYaw).toBeNull();

    ctrl.setPaused(false);
    // Remaining 0.07s expires on 0.1s step
    const expired = ctrl.step(0.1, {
      localPos: { x: 0, y: 0, z: 0 },
      localYaw: 0,
      getPlayerPos: () => null,
    });
    expect(expired.worldMoveZ).toBe(0);
    expect(ctrl.getState().mode).toBe("idle");
  });
});

describe("BotExpressionMixer timed fade-in, hold and fade-out", () => {
  test("ramps expression up, holds for durationMs, then fades out cleanly", () => {
    const mixer = new BotExpressionMixer();
    mixer.setExpressions({ happy: 0.8 }, 300, 100);

    const frame1 = mixer.update(0.05);
    const val1 = frame1.values.get("happy") ?? 0;
    expect(val1).toBeGreaterThan(0);
    expect(val1).toBeLessThanOrEqual(0.8);

    // Advance enough for fade-in + hold to complete
    for (let i = 0; i < 12; i++) {
      mixer.update(0.05);
    }
    const finalFrame = mixer.update(0.2);
    expect(finalFrame.values.has("happy")).toBe(false);
    expect(mixer.getActiveSnapshot()).toEqual({});
  });

  test("empty blends resets active expressions immediately when fadeMs=0", () => {
    const mixer = new BotExpressionMixer();
    mixer.setExpressions({ surprised: 1.0 }, 5000, 0);
    expect(mixer.update(0.016).values.get("surprised")).toBeCloseTo(1.0, 3);

    mixer.setExpressions({}, 0, 0);
    const afterReset = mixer.update(0.016);
    expect(afterReset.values.size).toBe(0);
    expect(afterReset.cleared).toContain("surprised");
  });
});
