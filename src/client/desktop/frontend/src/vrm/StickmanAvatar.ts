import * as THREE from "three";
import {
  VRM,
  VRMFirstPerson,
  VRMHumanBone,
  VRMHumanBoneName,
  VRMHumanBones,
  VRMHumanoid,
} from "@pixiv/three-vrm";

export interface StickmanBoneDef {
  name: VRMHumanBoneName;
  parent: VRMHumanBoneName | null;
  offset: readonly [number, number, number];
}

/**
 * Exact 22-bone right-handed VRM 1.0 humanoid hierarchy and rest offsets matching
 * PICO SpatialPlaneDemo's SimpleHumanoidFK.kt (+Y up, +Z forward, +X character left).
 */
export const STICKMAN_BONE_DEFS: readonly StickmanBoneDef[] = [
  { name: VRMHumanBoneName.Hips, parent: null, offset: [0, 0.92, 0] },
  { name: VRMHumanBoneName.Spine, parent: VRMHumanBoneName.Hips, offset: [0, 0.11, 0] },
  { name: VRMHumanBoneName.Chest, parent: VRMHumanBoneName.Spine, offset: [0, 0.14, 0] },
  { name: VRMHumanBoneName.UpperChest, parent: VRMHumanBoneName.Chest, offset: [0, 0.13, 0] },
  { name: VRMHumanBoneName.Neck, parent: VRMHumanBoneName.UpperChest, offset: [0, 0.12, 0] },
  { name: VRMHumanBoneName.Head, parent: VRMHumanBoneName.Neck, offset: [0, 0.12, 0] },

  // Left arm (+X)
  {
    name: VRMHumanBoneName.LeftShoulder,
    parent: VRMHumanBoneName.UpperChest,
    offset: [0.06, 0.08, 0],
  },
  {
    name: VRMHumanBoneName.LeftUpperArm,
    parent: VRMHumanBoneName.LeftShoulder,
    offset: [0.11, 0, 0],
  },
  {
    name: VRMHumanBoneName.LeftLowerArm,
    parent: VRMHumanBoneName.LeftUpperArm,
    offset: [0.25, 0, 0],
  },
  { name: VRMHumanBoneName.LeftHand, parent: VRMHumanBoneName.LeftLowerArm, offset: [0.23, 0, 0] },

  // Right arm (-X)
  {
    name: VRMHumanBoneName.RightShoulder,
    parent: VRMHumanBoneName.UpperChest,
    offset: [-0.06, 0.08, 0],
  },
  {
    name: VRMHumanBoneName.RightUpperArm,
    parent: VRMHumanBoneName.RightShoulder,
    offset: [-0.11, 0, 0],
  },
  {
    name: VRMHumanBoneName.RightLowerArm,
    parent: VRMHumanBoneName.RightUpperArm,
    offset: [-0.25, 0, 0],
  },
  {
    name: VRMHumanBoneName.RightHand,
    parent: VRMHumanBoneName.RightLowerArm,
    offset: [-0.23, 0, 0],
  },

  // Left leg (+X, -Y)
  {
    name: VRMHumanBoneName.LeftUpperLeg,
    parent: VRMHumanBoneName.Hips,
    offset: [0.1, -0.04, 0],
  },
  {
    name: VRMHumanBoneName.LeftLowerLeg,
    parent: VRMHumanBoneName.LeftUpperLeg,
    offset: [0, -0.43, 0],
  },
  {
    name: VRMHumanBoneName.LeftFoot,
    parent: VRMHumanBoneName.LeftLowerLeg,
    offset: [0, -0.42, 0],
  },
  { name: VRMHumanBoneName.LeftToes, parent: VRMHumanBoneName.LeftFoot, offset: [0, -0.03, 0.12] },

  // Right leg (-X, -Y)
  {
    name: VRMHumanBoneName.RightUpperLeg,
    parent: VRMHumanBoneName.Hips,
    offset: [-0.1, -0.04, 0],
  },
  {
    name: VRMHumanBoneName.RightLowerLeg,
    parent: VRMHumanBoneName.RightUpperLeg,
    offset: [0, -0.43, 0],
  },
  {
    name: VRMHumanBoneName.RightFoot,
    parent: VRMHumanBoneName.RightLowerLeg,
    offset: [0, -0.42, 0],
  },
  {
    name: VRMHumanBoneName.RightToes,
    parent: VRMHumanBoneName.RightFoot,
    offset: [0, -0.03, 0.12],
  },
];

function createStickmanMaterial(colorHex: number): THREE.MeshStandardMaterial {
  return new THREE.MeshStandardMaterial({
    color: colorHex,
    emissive: colorHex,
    emissiveIntensity: 0.25,
    roughness: 0.4,
    metalness: 0.05,
  });
}

function configureMesh(mesh: THREE.Mesh): THREE.Mesh {
  mesh.castShadow = true;
  mesh.receiveShadow = true;
  mesh.frustumCulled = false;
  return mesh;
}

/**
 * Builds a procedural VRM 1.0 stickman avatar matching PICO's DebugStickmanVisualizer +
 * SimpleHumanoidFK so placeholder avatars articulate with CharacterAnimator, VRMA, and VMC.
 */
export function createStickmanVrm(): VRM {
  const scene = new THREE.Group();
  scene.name = "StickmanVrmRoot";

  const materials: THREE.Material[] = [];
  const jointMat = createStickmanMaterial(0x38c7f5);
  const boneMat = createStickmanMaterial(0xf2f5fa);
  const baseMat = createStickmanMaterial(0x2ed985);
  const arrowMat = createStickmanMaterial(0xff9429);
  materials.push(jointMat, boneMat, baseMat, arrowMat);

  // Ground base capsule + forward (+Z) orientation indicator
  const baseGeo = new THREE.CapsuleGeometry(0.055, 0.03, 8, 16);
  const baseMarker = configureMesh(new THREE.Mesh(baseGeo, baseMat));
  baseMarker.name = "StickmanBase";
  baseMarker.position.set(0, 0.07, 0);
  scene.add(baseMarker);

  const arrowGeo = new THREE.BoxGeometry(0.024, 0.024, 0.16);
  const forwardArrow = configureMesh(new THREE.Mesh(arrowGeo, arrowMat));
  forwardArrow.name = "StickmanForward";
  forwardArrow.position.set(0, 0.08, 0.11);
  scene.add(forwardArrow);

  const jointGeo = new THREE.SphereGeometry(0.026, 14, 14);
  const boneNodes = new Map<VRMHumanBoneName, THREE.Object3D>();
  const humanBoneMap: Partial<Record<VRMHumanBoneName, VRMHumanBone>> = {};
  const headMeshes: THREE.Mesh[] = [];
  const upAxis = new THREE.Vector3(0, 1, 0);

  for (const def of STICKMAN_BONE_DEFS) {
    const node = new THREE.Object3D();
    node.name = `StickmanBone_${def.name}`;
    node.position.set(def.offset[0], def.offset[1], def.offset[2]);

    const parentNode = def.parent ? boneNodes.get(def.parent) : scene;
    (parentNode ?? scene).add(node);
    boneNodes.set(def.name, node);
    humanBoneMap[def.name] = { node };

    const jointMesh = configureMesh(new THREE.Mesh(jointGeo, jointMat));
    jointMesh.name = `StickmanJoint_${def.name}`;
    node.add(jointMesh);
    if (def.name === VRMHumanBoneName.Head) {
      headMeshes.push(jointMesh);
    }

    if (def.parent && parentNode) {
      const offsetVec = new THREE.Vector3(def.offset[0], def.offset[1], def.offset[2]);
      const len = offsetVec.length();
      if (len > 1e-4) {
        const segGeo = new THREE.BoxGeometry(0.018, len, 0.018);
        const segMesh = configureMesh(new THREE.Mesh(segGeo, boneMat));
        segMesh.name = `StickmanSeg_${def.parent}_${def.name}`;
        segMesh.position.copy(offsetVec).multiplyScalar(0.5);
        segMesh.quaternion.setFromUnitVectors(upAxis, offsetVec.clone().normalize());
        parentNode.add(segMesh);
        if (def.name === VRMHumanBoneName.Head) {
          headMeshes.push(segMesh);
        }
      }
    }
  }

  scene.updateMatrixWorld(true);
  scene.traverse((obj) => {
    obj.frustumCulled = false;
  });

  const humanoid = new VRMHumanoid(humanBoneMap as VRMHumanBones, {
    autoUpdateHumanBones: true,
  });
  scene.add(humanoid.normalizedHumanBonesRoot);

  const firstPerson = new VRMFirstPerson(humanoid, [
    {
      meshes: headMeshes,
      type: "thirdPersonOnly",
    },
  ]);

  return new VRM({
    scene,
    meta: {
      metaVersion: "1",
      name: "Stickman",
      authors: ["VRMLanServer"],
      licenseUrl: "",
    },
    humanoid,
    firstPerson,
    materials,
  });
}
