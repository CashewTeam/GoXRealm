import { describe, expect, test } from "bun:test";
import * as THREE from "three";
import { VRMHumanBoneName } from "@pixiv/three-vrm";
import { createStickmanVrm, STICKMAN_BONE_DEFS } from "./StickmanAvatar";
import { VrmAvatarController } from "./VrmAvatar";
import { CORE_BODY_BONES, decodeVmcPacket } from "./oscVmc";

describe("createStickmanVrm", () => {
  test("constructs 22-bone humanoid matching PICO SimpleHumanoidFK rest positions", () => {
    const vrm = createStickmanVrm();
    vrm.scene.updateMatrixWorld(true);

    expect(STICKMAN_BONE_DEFS.length).toBe(22);

    const worldPos = new THREE.Vector3();
    const getPos = (bone: VRMHumanBoneName): THREE.Vector3 => {
      const node = vrm.humanoid.getRawBoneNode(bone);
      expect(node).toBeDefined();
      return node!.getWorldPosition(worldPos.clone());
    };

    const hips = getPos(VRMHumanBoneName.Hips);
    expect(hips.x).toBeCloseTo(0, 4);
    expect(hips.y).toBeCloseTo(0.92, 4);
    expect(hips.z).toBeCloseTo(0, 4);

    const head = getPos(VRMHumanBoneName.Head);
    expect(head.x).toBeCloseTo(0, 4);
    expect(head.y).toBeCloseTo(1.54, 4);
    expect(head.z).toBeCloseTo(0, 4);

    const leftHand = getPos(VRMHumanBoneName.LeftHand);
    expect(leftHand.x).toBeCloseTo(0.65, 4);
    expect(leftHand.y).toBeCloseTo(1.38, 4);

    const rightHand = getPos(VRMHumanBoneName.RightHand);
    expect(rightHand.x).toBeCloseTo(-0.65, 4);
    expect(rightHand.y).toBeCloseTo(1.38, 4);

    const leftToes = getPos(VRMHumanBoneName.LeftToes);
    expect(leftToes.y).toBeCloseTo(0.0, 4);
    expect(leftToes.z).toBeCloseTo(0.12, 4);

    const ctrl = new VrmAvatarController(vrm);
    ctrl.dispose();
  });

  test("supports local locomotion, VMC round-trip, remote bone articulation, and first-person layers", () => {
    const vrm = createStickmanVrm();
    const ctrl = new VrmAvatarController(vrm);

    ctrl.setupLocalFirstPerson();
    expect(ctrl.supportsFirstPersonLayers).toBe(true);
    expect(ctrl.restEyeHeight).toBeGreaterThan(1.45);
    expect(ctrl.headHeight).toBeGreaterThan(1.7);

    // Local procedural walk + VMC sampling
    ctrl.updateLocal(0.25, {
      moveSpeed: 3.2,
      isSprinting: false,
      isGrounded: true,
      verticalVelocity: 0,
      justJumped: false,
      justLanded: false,
      posture: "stand",
      lookPitch: 0,
    });

    const bundle = ctrl.sampleVmcBundle();
    const decoded = decodeVmcPacket(bundle);
    const decodedBones = new Set(decoded.bones.map((b) => b.bone));
    for (const coreBone of CORE_BODY_BONES) {
      expect(decodedBones.has(coreBone)).toBe(true);
    }

    // Remote VMC playback articulates child raw bones
    const remoteCtrl = new VrmAvatarController(createStickmanVrm());
    const initialHandPos = new THREE.Vector3();
    remoteCtrl.vrm.scene.updateMatrixWorld(true);
    remoteCtrl.vrm.humanoid
      .getRawBoneNode(VRMHumanBoneName.LeftHand)!
      .getWorldPosition(initialHandPos);

    const raiseArmQuat = new THREE.Quaternion().setFromAxisAngle(
      new THREE.Vector3(0, 0, 1),
      Math.PI / 2
    );
    remoteCtrl.applyVmcFrame({
      bones: [
        {
          bone: VRMHumanBoneName.LeftUpperArm,
          pos: [0, 0, 0],
          rot: [raiseArmQuat.x, raiseArmQuat.y, raiseArmQuat.z, raiseArmQuat.w],
        },
      ],
      blends: {},
      applyBlend: false,
    });
    for (let i = 0; i < 12; i++) {
      remoteCtrl.updateRemote(1 / 30);
    }
    remoteCtrl.vrm.scene.updateMatrixWorld(true);

    const movedHandPos = new THREE.Vector3();
    remoteCtrl.vrm.humanoid
      .getRawBoneNode(VRMHumanBoneName.LeftHand)!
      .getWorldPosition(movedHandPos);

    expect(movedHandPos.distanceTo(initialHandPos)).toBeGreaterThan(0.35);

    ctrl.dispose();
    remoteCtrl.dispose();
  });
});
