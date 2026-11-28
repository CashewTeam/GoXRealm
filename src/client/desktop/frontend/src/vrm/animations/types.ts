import { VRMHumanBoneName } from "@pixiv/three-vrm";

export type CharacterPosture = "stand" | "crouch" | "prone";

export type CharacterAnimStateName =
  | "idle"
  | "walk"
  | "run"
  | "jumpStart"
  | "jumpAir"
  | "land"
  | "crouchIdle"
  | "crouchWalk"
  | "proneIdle"
  | "proneCrawl";

export type HandProfileName = "relaxed" | "fist" | "open" | "flat";

export interface LocomotionInput {
  moveSpeed: number;
  isSprinting: boolean;
  isGrounded: boolean;
  verticalVelocity: number;
  justJumped: boolean;
  justLanded: boolean;
  posture: CharacterPosture;
  lookPitch?: number;
}

export type WaveShape = "sin" | "cos" | "absSin" | "posSin" | "negSin";

export interface WaveSpec {
  axis: "x" | "y" | "z";
  amp: number;
  freqMul?: number;
  phaseOffset?: number;
  wave?: WaveShape;
}

export interface BoneTrackSpec {
  base?: [number, number, number];
  waves?: WaveSpec[];
}

export interface HipsPositionSpec {
  yScale: number;
  offset?: [number, number, number];
  waves?: WaveSpec[];
}

export interface AnimClipSpec {
  freq: number;
  speedFreqScale?: number;
  handProfile: HandProfileName;
  lookPitchWeight: number;
  syncPhaseGroup?: "gait";
  hipsPosition: HipsPositionSpec;
  bones: Partial<Record<VRMHumanBoneName, BoneTrackSpec>>;
}

export type HandPoseMap = Partial<Record<VRMHumanBoneName, [number, number, number]>>;

export interface CharacterAnimationSet {
  version: number;
  defaultTransitionSec: number;
  transitions: Record<string, number>;
  handProfiles: Record<HandProfileName, HandPoseMap>;
  states: Record<CharacterAnimStateName, AnimClipSpec>;
}
