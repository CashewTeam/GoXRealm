import { VRMHumanBoneName } from "@pixiv/three-vrm";

export interface VmcBonePose {
  bone: VRMHumanBoneName;
  pos: [number, number, number];
  rot: [number, number, number, number];
}

export interface VmcFrame {
  bones: VmcBonePose[];
  blends: Record<string, number>;
  applyBlend: boolean;
}

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

// Core body bones always transmitted so returning to rest pose always clears cleanly.
export const CORE_BODY_BONES: readonly VRMHumanBoneName[] = [
  VRMHumanBoneName.Hips,
  VRMHumanBoneName.Spine,
  VRMHumanBoneName.Chest,
  VRMHumanBoneName.UpperChest,
  VRMHumanBoneName.Neck,
  VRMHumanBoneName.Head,
  VRMHumanBoneName.LeftShoulder,
  VRMHumanBoneName.LeftUpperArm,
  VRMHumanBoneName.LeftLowerArm,
  VRMHumanBoneName.LeftHand,
  VRMHumanBoneName.RightShoulder,
  VRMHumanBoneName.RightUpperArm,
  VRMHumanBoneName.RightLowerArm,
  VRMHumanBoneName.RightHand,
  VRMHumanBoneName.LeftUpperLeg,
  VRMHumanBoneName.LeftLowerLeg,
  VRMHumanBoneName.LeftFoot,
  VRMHumanBoneName.LeftToes,
  VRMHumanBoneName.RightUpperLeg,
  VRMHumanBoneName.RightLowerLeg,
  VRMHumanBoneName.RightFoot,
  VRMHumanBoneName.RightToes,
];

export const ALL_VRM_BONES: readonly VRMHumanBoneName[] = Object.values(VRMHumanBoneName);

const CORE_BONE_SET = new Set<VRMHumanBoneName>(CORE_BODY_BONES);

// Bidirectional mapping between VRMHumanBoneName (camelCase) and standard VMC/Unity HumanBodyBones (PascalCase).
const VRM_TO_VMC_BONE = new Map<VRMHumanBoneName, string>();
const VMC_TO_VRM_BONE = new Map<string, VRMHumanBoneName>();

for (const [pascal, camel] of Object.entries(VRMHumanBoneName)) {
  VRM_TO_VMC_BONE.set(camel, pascal);
  VMC_TO_VRM_BONE.set(pascal, camel);
  VMC_TO_VRM_BONE.set(camel, camel);
}
// Standard Unity HumanBodyBones thumb names:
// Unity has LeftThumbProximal -> LeftThumbIntermediate -> LeftThumbDistal,
// while VRM 1.0 / @pixiv/three-vrm uses LeftThumbMetacarpal -> LeftThumbProximal -> LeftThumbDistal.
VRM_TO_VMC_BONE.set(VRMHumanBoneName.LeftThumbMetacarpal, "LeftThumbProximal");
VRM_TO_VMC_BONE.set(VRMHumanBoneName.LeftThumbProximal, "LeftThumbIntermediate");
VRM_TO_VMC_BONE.set(VRMHumanBoneName.RightThumbMetacarpal, "RightThumbProximal");
VRM_TO_VMC_BONE.set(VRMHumanBoneName.RightThumbProximal, "RightThumbIntermediate");

VMC_TO_VRM_BONE.set("LeftThumbMetacarpal", VRMHumanBoneName.LeftThumbMetacarpal);
VMC_TO_VRM_BONE.set("LeftThumbProximal", VRMHumanBoneName.LeftThumbMetacarpal);
VMC_TO_VRM_BONE.set("LeftThumbIntermediate", VRMHumanBoneName.LeftThumbProximal);
VMC_TO_VRM_BONE.set("RightThumbMetacarpal", VRMHumanBoneName.RightThumbMetacarpal);
VMC_TO_VRM_BONE.set("RightThumbProximal", VRMHumanBoneName.RightThumbMetacarpal);
VMC_TO_VRM_BONE.set("RightThumbIntermediate", VRMHumanBoneName.RightThumbProximal);

// Standard VRM 1.0 expression preset <-> VMC BlendShape names
export const SYNC_EXPRESSION_PRESETS: readonly string[] = [
  "blink",
  "blinkLeft",
  "blinkRight",
  "happy",
  "angry",
  "sad",
  "relaxed",
  "surprised",
  "aa",
  "ih",
  "ou",
  "ee",
  "oh",
];

const VRM_TO_VMC_BLEND: Record<string, string> = {
  blink: "Blink",
  blinkLeft: "Blink_L",
  blinkRight: "Blink_R",
  happy: "Joy",
  angry: "Angry",
  sad: "Sorrow",
  relaxed: "Fun",
  surprised: "Surprised",
  aa: "A",
  ih: "I",
  ou: "U",
  ee: "E",
  oh: "O",
};

const VMC_TO_VRM_BLEND: Record<string, string> = {
  Blink: "blink",
  Blink_L: "blinkLeft",
  Blink_R: "blinkRight",
  Joy: "happy",
  Happy: "happy",
  Angry: "angry",
  Sorrow: "sad",
  Sad: "sad",
  Fun: "relaxed",
  Relaxed: "relaxed",
  Surprised: "surprised",
  Neutral: "neutral",
  LookUp: "lookUp",
  LookDown: "lookDown",
  LookLeft: "lookLeft",
  LookRight: "lookRight",
  A: "aa",
  I: "ih",
  U: "ou",
  E: "ee",
  O: "oh",
};

const VMC_TO_VRM_BLEND_LOWER: Record<string, string> = Object.fromEntries(
  Object.entries(VMC_TO_VRM_BLEND).map(([k, v]) => [k.toLowerCase(), v])
);

/**
 * Converts a Unity Left-Handed VMC/OSC normalized bone quaternion into Three.js VRM normalized bone space:
 * - VRM 1.0 (`isVrm0=false`, faces +Z): mirror X axis -> (qx, -qy, -qz, qw)
 * - VRM 0.x (`isVrm0=true`, internal skeleton faces -Z): mirror Z axis -> (-qx, -qy, qz, qw)
 */
export function vmcToVrmBoneRotation(
  rot: readonly [number, number, number, number],
  isVrm0: boolean
): [number, number, number, number] {
  return isVrm0 ? [-rot[0], -rot[1], rot[2], rot[3]] : [rot[0], -rot[1], -rot[2], rot[3]];
}

/**
 * Converts a Unity Left-Handed VMC/OSC bone position into Three.js VRM normalized bone space.
 */
export function vmcToVrmBonePosition(
  pos: readonly [number, number, number],
  isVrm0: boolean
): [number, number, number] {
  return isVrm0 ? [pos[0], pos[1], -pos[2]] : [-pos[0], pos[1], pos[2]];
}

/**
 * Converts a Three.js VRM normalized bone quaternion into Unity Left-Handed VMC/OSC wire space.
 */
export const vrmToVmcBoneRotation = vmcToVrmBoneRotation;

/**
 * Converts a Three.js VRM normalized bone position into Unity Left-Handed VMC/OSC wire space.
 */
export const vrmToVmcBonePosition = vmcToVrmBonePosition;

export function isCoreBone(bone: VRMHumanBoneName): boolean {
  return CORE_BONE_SET.has(bone);
}

function pad4(n: number): number {
  return (n + 3) & ~3;
}

function encodeOscString(str: string): Uint8Array {
  const raw = textEncoder.encode(str);
  const total = pad4(raw.length + 1);
  const out = new Uint8Array(total);
  out.set(raw, 0);
  return out;
}

function readOscString(bytes: Uint8Array, offset: number): { value: string; next: number } | null {
  let end = offset;
  while (end < bytes.length && bytes[end] !== 0) {
    end++;
  }
  if (end >= bytes.length) return null;
  const value = textDecoder.decode(bytes.subarray(offset, end));
  return { value, next: pad4(end + 1) };
}

function encodeBonePosMessage(pose: VmcBonePose): Uint8Array {
  const vmcName = VRM_TO_VMC_BONE.get(pose.bone) ?? pose.bone;
  const addr = encodeOscString("/VMC/Ext/Bone/Pos");
  const tags = encodeOscString(",sfffffff");
  const name = encodeOscString(vmcName);

  const out = new Uint8Array(addr.length + tags.length + name.length + 28);
  let off = 0;
  out.set(addr, off);
  off += addr.length;
  out.set(tags, off);
  off += tags.length;
  out.set(name, off);
  off += name.length;

  const view = new DataView(out.buffer, out.byteOffset + off, 28);
  view.setFloat32(0, pose.pos[0], false);
  view.setFloat32(4, pose.pos[1], false);
  view.setFloat32(8, pose.pos[2], false);
  view.setFloat32(12, pose.rot[0], false);
  view.setFloat32(16, pose.rot[1], false);
  view.setFloat32(20, pose.rot[2], false);
  view.setFloat32(24, pose.rot[3], false);
  return out;
}

function encodeBlendValMessage(preset: string, val: number): Uint8Array {
  const vmcBlend = VRM_TO_VMC_BLEND[preset] ?? preset;
  const addr = encodeOscString("/VMC/Ext/Blend/Val");
  const tags = encodeOscString(",sf");
  const name = encodeOscString(vmcBlend);

  const out = new Uint8Array(addr.length + tags.length + name.length + 4);
  let off = 0;
  out.set(addr, off);
  off += addr.length;
  out.set(tags, off);
  off += tags.length;
  out.set(name, off);
  off += name.length;

  const view = new DataView(out.buffer, out.byteOffset + off, 4);
  view.setFloat32(0, val, false);
  return out;
}

const BLEND_APPLY_MSG = (() => {
  const addr = encodeOscString("/VMC/Ext/Blend/Apply");
  const tags = encodeOscString(",");
  const out = new Uint8Array(addr.length + tags.length);
  out.set(addr, 0);
  out.set(tags, addr.length);
  return out;
})();

const BUNDLE_HEADER = encodeOscString("#bundle");

/**
 * Packs a list of bone poses and blend shapes into a standard OSC 1.0 #bundle
 * carrying /VMC/Ext/Bone/Pos, /VMC/Ext/Blend/Val, and /VMC/Ext/Blend/Apply.
 */
export function packVmcBundle(bones: VmcBonePose[], blends: Record<string, number>): Uint8Array {
  const messages: Uint8Array[] = [];
  for (const bone of bones) {
    messages.push(encodeBonePosMessage(bone));
  }
  const blendEntries = Object.entries(blends);
  for (const [k, v] of blendEntries) {
    messages.push(encodeBlendValMessage(k, v));
  }
  if (blendEntries.length > 0) {
    messages.push(BLEND_APPLY_MSG);
  }

  // #bundle (8B) + OSC timetag (8B, immediate = 0x0000000000000001) + [4B len + msg]...
  let totalSize = BUNDLE_HEADER.length + 8;
  for (const m of messages) {
    totalSize += 4 + m.length;
  }

  const out = new Uint8Array(totalSize);
  const view = new DataView(out.buffer);
  out.set(BUNDLE_HEADER, 0);
  view.setUint32(8, 0, false);
  view.setUint32(12, 1, false);

  let off = 16;
  for (const m of messages) {
    view.setInt32(off, m.length, false);
    off += 4;
    out.set(m, off);
    off += m.length;
  }
  return out;
}

function decodeOscMessage(bytes: Uint8Array, target: VmcFrame): void {
  const addrRes = readOscString(bytes, 0);
  if (!addrRes) return;
  const tagRes = readOscString(bytes, addrRes.next);
  if (!tagRes || !tagRes.value.startsWith(",")) return;

  const addr = addrRes.value;
  const tags = tagRes.value;
  const argStart = tagRes.next;

  if (addr === "/VMC/Ext/Bone/Pos" && tags === ",sfffffff") {
    const nameRes = readOscString(bytes, argStart);
    if (!nameRes || nameRes.next + 28 > bytes.length) return;
    const bone = VMC_TO_VRM_BONE.get(nameRes.value);
    if (!bone) return;
    const view = new DataView(bytes.buffer, bytes.byteOffset + nameRes.next, 28);
    target.bones.push({
      bone,
      pos: [view.getFloat32(0, false), view.getFloat32(4, false), view.getFloat32(8, false)],
      rot: [
        view.getFloat32(12, false),
        view.getFloat32(16, false),
        view.getFloat32(20, false),
        view.getFloat32(24, false),
      ],
    });
  } else if (addr === "/VMC/Ext/Blend/Val" && tags === ",sf") {
    const nameRes = readOscString(bytes, argStart);
    if (!nameRes || nameRes.next + 4 > bytes.length) return;
    const view = new DataView(bytes.buffer, bytes.byteOffset + nameRes.next, 4);
    const preset =
      VMC_TO_VRM_BLEND[nameRes.value] ??
      VMC_TO_VRM_BLEND_LOWER[nameRes.value.toLowerCase()] ??
      nameRes.value;
    target.blends[preset] = view.getFloat32(0, false);
  } else if (addr === "/VMC/Ext/Blend/Apply") {
    target.applyBlend = true;
  }
}

/**
 * Decodes either a single OSC Message or a standard OSC #bundle into a VmcFrame.
 */
export function decodeVmcPacket(bytes: Uint8Array): VmcFrame {
  const frame: VmcFrame = { bones: [], blends: {}, applyBlend: false };
  if (bytes.length < 4) return frame;

  // Check "#bundle\0"
  if (
    bytes.length >= 16 &&
    bytes[0] === 0x23 && // '#'
    bytes[1] === 0x62 && // 'b'
    bytes[2] === 0x75 && // 'u'
    bytes[3] === 0x6e && // 'n'
    bytes[4] === 0x64 && // 'd'
    bytes[5] === 0x6c && // 'l'
    bytes[6] === 0x65 && // 'e'
    bytes[7] === 0x00
  ) {
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    let off = 16;
    while (off + 4 <= bytes.length) {
      const len = view.getInt32(off, false);
      off += 4;
      if (len <= 0 || off + len > bytes.length) break;
      const elem = bytes.subarray(off, off + len);
      if (elem.length >= 8 && elem[0] === 0x23) {
        const nested = decodeVmcPacket(elem);
        frame.bones.push(...nested.bones);
        Object.assign(frame.blends, nested.blends);
        frame.applyBlend = frame.applyBlend || nested.applyBlend;
      } else {
        decodeOscMessage(elem, frame);
      }
      off += len;
    }
    return frame;
  }

  decodeOscMessage(bytes, frame);
  return frame;
}
