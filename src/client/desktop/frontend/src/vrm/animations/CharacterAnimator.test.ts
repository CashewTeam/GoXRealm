import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { VRMHumanBoneName } from "@pixiv/three-vrm";
import { CharacterAnimator } from "./CharacterAnimator";
import animData from "./characterAnimations.json";
import { CharacterAnimationSet, CharacterAnimStateName, LocomotionInput } from "./types";

const set = animData as unknown as CharacterAnimationSet;

function baseInput(overrides: Partial<LocomotionInput> = {}): LocomotionInput {
  return {
    moveSpeed: 0,
    isSprinting: false,
    isGrounded: true,
    verticalVelocity: 0,
    justJumped: false,
    justLanded: false,
    posture: "stand",
    lookPitch: 0,
    ...overrides,
  };
}

describe("CharacterAnimator data-driven poses & transitions", () => {
  test("evaluates valid normalized poses across all 10 states and posture heights", () => {
    const animator = new CharacterAnimator();
    const restHips = new THREE.Vector3(0, 0.9, 0);
    const outHips = new THREE.Vector3();
    const outQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();

    const states: CharacterAnimStateName[] = [
      "idle",
      "walk",
      "run",
      "jumpStart",
      "jumpAir",
      "land",
      "crouchIdle",
      "crouchWalk",
      "proneIdle",
      "proneCrawl",
    ];

    const hipsY: Record<string, number> = {};
    for (const s of states) {
      animator.evaluatePose(s, 0.75, restHips, 0.2, outHips, outQuats);
      expect(Number.isFinite(outHips.y)).toBe(true);
      expect(outHips.y).toBeGreaterThan(0.05);
      hipsY[s] = outHips.y;

      expect(outQuats.size).toBeGreaterThan(20);
      for (const q of outQuats.values()) {
        expect(Number.isFinite(q.x)).toBe(true);
        expect(Number.isFinite(q.y)).toBe(true);
        expect(Number.isFinite(q.z)).toBe(true);
        expect(Number.isFinite(q.w)).toBe(true);
        expect(Math.abs(q.length() - 1)).toBeLessThan(1e-4);
      }
    }

    expect(hipsY.idle).toBeGreaterThan(hipsY.crouchIdle);
    expect(hipsY.crouchIdle).toBeGreaterThan(hipsY.proneIdle);
  });

  test("applies natural inward finger curvature in relaxed and tighter curl in run fist", () => {
    const animator = new CharacterAnimator();
    const restHips = new THREE.Vector3(0, 0.9, 0);
    const outHips = new THREE.Vector3();
    const idleQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();
    const runQuats = new Map<VRMHumanBoneName, THREE.Quaternion>();

    animator.evaluatePose("idle", 0, restHips, 0, outHips, idleQuats);
    animator.evaluatePose("run", 0, restHips, 0, outHips, runQuats);

    const euler = new THREE.Euler();
    const leftIdxIdle = euler.setFromQuaternion(idleQuats.get(VRMHumanBoneName.LeftIndexIntermediate)!, "XYZ").z;
    const rightIdxIdle = euler.setFromQuaternion(idleQuats.get(VRMHumanBoneName.RightIndexIntermediate)!, "XYZ").z;
    const leftLittleIdle = euler.setFromQuaternion(idleQuats.get(VRMHumanBoneName.LeftLittleIntermediate)!, "XYZ").z;

    expect(leftIdxIdle).toBeLessThan(-0.1);
    expect(leftIdxIdle).toBeGreaterThan(-0.3);
    expect(rightIdxIdle).toBeGreaterThan(0.1);
    expect(rightIdxIdle).toBeLessThan(0.3);
    // Graduated curl: pinky bends slightly deeper than index
    expect(leftLittleIdle).toBeLessThan(leftIdxIdle);

    // Thumb adducts along the index side (+Y left, -Y right) instead of sticking straight out (+Z)
    const leftThumbY = euler.setFromQuaternion(idleQuats.get(VRMHumanBoneName.LeftThumbMetacarpal)!, "XYZ").y;
    const rightThumbY = euler.setFromQuaternion(idleQuats.get(VRMHumanBoneName.RightThumbMetacarpal)!, "XYZ").y;
    expect(leftThumbY).toBeGreaterThan(0.2);
    expect(rightThumbY).toBeLessThan(-0.2);

    const leftIdxRun = euler.setFromQuaternion(runQuats.get(VRMHumanBoneName.LeftIndexIntermediate)!, "XYZ").z;
    expect(leftIdxRun).toBeLessThan(leftIdxIdle);
  });

  test("resolves stand, walk, run, jump, land, crouch and prone locomotion states", () => {
    const animator = new CharacterAnimator();

    expect(animator.resolveState(baseInput(), 0.016)).toBe("idle");
    expect(animator.resolveState(baseInput({ moveSpeed: 3.6 }), 0.016)).toBe("walk");
    expect(animator.resolveState(baseInput({ moveSpeed: 6.6, isSprinting: true }), 0.016)).toBe("run");

    expect(
      animator.resolveState(
        baseInput({ isGrounded: false, justJumped: true, verticalVelocity: 6.0 }),
        0.016
      )
    ).toBe("jumpStart");
    expect(
      animator.resolveState(baseInput({ isGrounded: false, verticalVelocity: -1.5 }), 0.016)
    ).toBe("jumpAir");
    expect(animator.resolveState(baseInput({ isGrounded: true, justLanded: true }), 0.016)).toBe("land");

    expect(animator.resolveState(baseInput({ posture: "crouch" }), 0.016)).toBe("crouchIdle");
    expect(animator.resolveState(baseInput({ posture: "crouch", moveSpeed: 1.9 }), 0.016)).toBe("crouchWalk");
    expect(animator.resolveState(baseInput({ posture: "prone" }), 0.016)).toBe("proneIdle");
    expect(animator.resolveState(baseInput({ posture: "prone", moveSpeed: 1.0 }), 0.016)).toBe("proneCrawl");
  });

  test("smoothly cross-fades hips and bone orientations when switching states", () => {
    const animator = new CharacterAnimator();
    const restHips = new THREE.Vector3(0, 0.9, 0);
    const hipsNode = new THREE.Object3D();
    const spineNode = new THREE.Object3D();
    const fakeVrm = {
      humanoid: {
        getNormalizedBoneNode(bone: VRMHumanBoneName) {
          if (bone === VRMHumanBoneName.Hips) return hipsNode;
          if (bone === VRMHumanBoneName.Spine) return spineNode;
          return null;
        },
      },
    } as unknown as Parameters<CharacterAnimator["update"]>[0];

    // Establish idle baseline
    animator.update(fakeVrm, false, restHips, 0.016, baseInput());
    const idleY = hipsNode.position.y;

    // Trigger transition to proneIdle (0.32s configured duration)
    const transDur = animator.lookupTransitionDuration("idle", "proneIdle");
    expect(transDur).toBeCloseTo(set.transitions["*->proneIdle"], 5);

    animator.update(fakeVrm, false, restHips, 0.05, baseInput({ posture: "prone" }));
    expect(animator.activeState).toBe("proneIdle");
    expect(animator.isTransitioning).toBe(true);
    const midY = hipsNode.position.y;

    // Step past full transition duration
    for (let i = 0; i < 8; i++) {
      animator.update(fakeVrm, false, restHips, 0.05, baseInput({ posture: "prone" }));
    }
    expect(animator.isTransitioning).toBe(false);
    const finalProneY = hipsNode.position.y;

    // Smoothstep interpolation stays strictly between start and target mid-transition
    expect(midY).toBeLessThan(idleY);
    expect(midY).toBeGreaterThan(finalProneY);
  });
});
