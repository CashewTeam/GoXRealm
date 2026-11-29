export const PROTOCOL_VERSION = 1;
export const BINARY_HEADER_SIZE = 12;
export const TRANSFORM_PAYLOAD_SIZE = 28;

export const MSG_TRANSFORM = 0x01;
export const MSG_VMC_OSC = 0x02;
export const MSG_VOICE = 0x03;

export const FLAG_VOICE_OPUS = 0x0001;
export const FLAG_VOICE_PCM16 = 0x0002;
export const FLAG_VMC_EXTERNAL_LOCAL = 0x0010;

export interface Transform {
  pos: [number, number, number];
  rot: [number, number, number, number];
}

export interface SavedModel {
  id: string;
  alias: string;
  fileName: string;
  sourcePath?: string;
  plainHash: string;
  fileSize?: number;
  addedAt?: number;
  available: boolean;
}

export interface ClientProfile {
  uuid: string;
  name: string;
  lastServerAddr: string;
  avatarModelId?: string;
  avatarAlias?: string;
  avatarPlainHash?: string;
  avatarFileName?: string;
  hasCachedAvatar: boolean;
  updatedAt?: number;
}

export interface SavedServer {
  id: string;
  name: string;
  host: string;
  port: number;
  lastSeen?: number;
  createdAt?: number;
}

export interface ServerPingTarget {
  id: string;
  host: string;
  port: number;
}

export interface ServerPingResult {
  id: string;
  online: boolean;
  rttMs: number;
  serverName?: string;
  version?: string;
  passwordEnabled: boolean;
  onlinePlayers: number;
  error?: string;
}

export interface ClientProfileStore {
  activeUuid: string;
  profiles: ClientProfile[];
  models?: SavedModel[];
  servers?: SavedServer[];
  embeddedServer?: EmbeddedServerConfig;
  cameraMode?: "third" | "first";
}

export interface EmbeddedServerConfig {
  serverName: string;
  port: number;
  maxPlayers: number;
  defaultRoomLayout?: number;
  roomPassword: string;
  voiceMaxDistance: number;
  enableLanDiscovery: boolean;
  avatarCacheTtlDays: number;
}

export interface EmbeddedServerStatus {
  running: boolean;
  boundAddr?: string;
  port: number;
  lanAddresses: string[];
  onlinePlayers: number;
  roomCount: number;
  diskCacheCount: number;
  diskCacheBytes: number;
  sharedPlainCount: number;
  config: EmbeddedServerConfig;
  lastError?: string;
}

export type VmcBlendMode = "upper_body" | "full";

export interface BotConfig {
  listenAddr: string;
  authToken: string;
  vmcUdpEnabled: boolean;
  vmcUdpAddr: string;
  vmcBlendMode: VmcBlendMode;
  muteOutputAudio: boolean;
  lowPowerRender: boolean;
  asrEnabled?: boolean;
  asrWsUrl?: string;
  asrBinPath?: string;
  asrModelDir?: string;
  asrNumThreads?: number;
  asrVadSilenceMs?: number;
  asrVadThreshold?: number;
  asrMinSpeechMs?: number;
}

export interface BotASRStatus {
  enabled: boolean;
  running: boolean;
  managed: boolean;
  endpoint?: string;
  modelFile?: string;
  lastError?: string;
  totalCount: number;
}

export interface BotVoiceTranscript {
  utteranceId: string;
  playerId: number;
  name: string;
  text: string;
  durationMs: number;
  roomId: number;
  seatIndex?: number;
  isSelf: boolean;
  startedAt: number;
  endedAt: number;
}

export interface BotVoicePartial {
  playerId: number;
  name: string;
  text: string;
  segment: number;
  roomId: number;
  seatIndex?: number;
  isSelf: boolean;
  timestamp: number;
}

export interface BotAsrRmsEvent {
  playerId: number;
  name: string;
  rms: number;
  threshold: number;
  voiced: boolean;
}

export interface BotAutoConnectConfig {
  serverAddr: string;
  password?: string;
  roomId: number;
}

export interface BotRuntimeStatus {
  edition?: "desktop" | "bot" | "";
  active: boolean;
  manualTakeover: boolean;
  config: BotConfig;
  effectiveListenAddr: string;
  mcpUrl: string;
  rpcConnected: boolean;
  autoConnect?: BotAutoConnectConfig;
  asr?: BotASRStatus;
}

export interface PlayerState {
  playerId: number;
  uuid?: string;
  name: string;
  clientType: number;
  isAdmin?: boolean;
  seatIndex?: number;
  avatarHash: string;
  avatarEncrypted?: boolean;
  avatarIv?: string;
  transform: Transform;
}

export type XRWorldMode = "plane" | "mesh";

export function normalizeXRWorldMode(v?: string): XRWorldMode {
  return typeof v === "string" && v.trim().toLowerCase() === "mesh" ? "mesh" : "plane";
}

export interface RoomInfo {
  roomId: number;
  name: string;
  layoutType?: number;
  worldType?: number;
  xrMode?: XRWorldMode;
  worldOwnerPlayerId?: number;
  worldOwnerName?: string;
  worldAssetHash?: string;
  playerCount?: number;
  maxPlayers?: number;
}

export type RoomWorldType = 0 | 1 | 2;
export const WORLD_TYPE_DEFAULT: RoomWorldType = 0;
export const WORLD_TYPE_XR: RoomWorldType = 1;
export const WORLD_TYPE_USD: RoomWorldType = 2;

export function normalizeRoomWorldType(v?: number): RoomWorldType {
  if (v === WORLD_TYPE_XR) return WORLD_TYPE_XR;
  if (v === WORLD_TYPE_USD) return WORLD_TYPE_USD;
  return WORLD_TYPE_DEFAULT;
}

export interface WelcomeData {
  playerId: number;
  uuid?: string;
  isAdmin?: boolean;
  room: RoomInfo;
  seatIndex?: number;
  spawnTransform?: Transform;
  players: PlayerState[];
  encrypted?: boolean;
}

export interface RoomSwitchedData {
  room: RoomInfo;
  seatIndex?: number;
  spawnTransform?: Transform;
  players: PlayerState[];
}

export interface SeatUpdatedData {
  playerId: number;
  seatIndex: number;
  transform: Transform;
}

export interface PlayerSeatAssignment {
  playerId: number;
  seatIndex: number;
  transform: Transform;
}

export interface RoomLayoutUpdatedData {
  roomId: number;
  layoutType: number;
  seats: PlayerSeatAssignment[];
}

export interface ServerErrorData {
  code: string;
  message: string;
}

export interface PlayerRoleUpdatedData {
  playerId: number;
  uuid?: string;
  isAdmin: boolean;
}

export interface XRPlaneData {
  id: string;
  semantics: string;
  orientation: number;
  transform: Transform;
  center?: [number, number, number];
  size: [number, number];
  vertices?: number[];
  indices?: number[];
}

export interface XRMeshChunkData {
  id: string;
  transform: Transform;
  bounds?: [number, number, number];
  payloadB64: string;
}

export interface RoomWorldUpdatedData {
  roomId: number;
  worldType: number;
  xrMode?: XRWorldMode;
  worldOwnerPlayerId?: number;
  worldOwnerName?: string;
  worldAssetHash?: string;
  seats?: PlayerSeatAssignment[];
}

export interface XRWorldSyncData {
  roomId: number;
  revision: number;
  xrMode?: XRWorldMode;
  reset: boolean;
  upserts?: XRPlaneData[];
  removed?: string[];
  meshUpserts?: XRMeshChunkData[];
  meshRemoved?: string[];
}

export interface DiscoveryServer {
  name: string;
  version: string;
  host: string;
  port: number;
  tls: boolean;
  passwordEnabled: boolean;
  players: number;
  maxPlayers: number;
}

export interface ChatBroadcastData {
  playerId: number;
  name: string;
  text: string;
  timestamp: number;
}

export interface AvatarUpdatedData {
  playerId: number;
  avatarHash: string;
  encrypted?: boolean;
  iv?: string;
}

export interface UploadAvatarResult {
  hash: string;
  plainHash?: string;
  fileName: string;
  size: number;
  uploaded: boolean;
}

export interface BinaryHeader {
  version: number;
  msgType: number;
  flags: number;
  playerId: number;
  seqNum: number;
}

export function encodeVmcFrame(playerId: number, seqNum: number, oscPayload: Uint8Array): ArrayBuffer {
  const buf = new ArrayBuffer(BINARY_HEADER_SIZE + oscPayload.byteLength);
  const view = new DataView(buf);
  view.setUint8(0, PROTOCOL_VERSION);
  view.setUint8(1, MSG_VMC_OSC);
  view.setUint16(2, 0, false);
  view.setUint32(4, playerId >>> 0, false);
  view.setUint32(8, seqNum >>> 0, false);
  new Uint8Array(buf, BINARY_HEADER_SIZE).set(oscPayload);
  return buf;
}

export function encodeVoiceFrame(
  playerId: number,
  seqNum: number,
  codecFlag: number,
  audioPayload: Uint8Array
): ArrayBuffer {
  const buf = new ArrayBuffer(BINARY_HEADER_SIZE + audioPayload.byteLength);
  const view = new DataView(buf);
  view.setUint8(0, PROTOCOL_VERSION);
  view.setUint8(1, MSG_VOICE);
  view.setUint16(2, codecFlag & 0xffff, false);
  view.setUint32(4, playerId >>> 0, false);
  view.setUint32(8, seqNum >>> 0, false);
  new Uint8Array(buf, BINARY_HEADER_SIZE).set(audioPayload);
  return buf;
}

export function encodeTransformFrame(playerId: number, seqNum: number, tf: Transform): ArrayBuffer {
  const buf = new ArrayBuffer(BINARY_HEADER_SIZE + TRANSFORM_PAYLOAD_SIZE);
  const view = new DataView(buf);
  view.setUint8(0, PROTOCOL_VERSION);
  view.setUint8(1, MSG_TRANSFORM);
  view.setUint16(2, 0, false);
  view.setUint32(4, playerId >>> 0, false);
  view.setUint32(8, seqNum >>> 0, false);

  view.setFloat32(12, tf.pos[0], false);
  view.setFloat32(16, tf.pos[1], false);
  view.setFloat32(20, tf.pos[2], false);
  view.setFloat32(24, tf.rot[0], false);
  view.setFloat32(28, tf.rot[1], false);
  view.setFloat32(32, tf.rot[2], false);
  view.setFloat32(36, tf.rot[3], false);
  return buf;
}

export function decodeBinaryFrame(buf: ArrayBuffer): { header: BinaryHeader; payload: DataView } | null {
  if (buf.byteLength < BINARY_HEADER_SIZE) {
    return null;
  }
  const view = new DataView(buf);
  const version = view.getUint8(0);
  if (version !== PROTOCOL_VERSION) {
    return null;
  }
  return {
    header: {
      version,
      msgType: view.getUint8(1),
      flags: view.getUint16(2, false),
      playerId: view.getUint32(4, false),
      seqNum: view.getUint32(8, false),
    },
    payload: new DataView(buf, BINARY_HEADER_SIZE),
  };
}

export function decodeTransformPayload(payload: DataView): Transform | null {
  if (payload.byteLength !== TRANSFORM_PAYLOAD_SIZE) {
    return null;
  }
  return {
    pos: [
      payload.getFloat32(0, false),
      payload.getFloat32(4, false),
      payload.getFloat32(8, false),
    ],
    rot: [
      payload.getFloat32(12, false),
      payload.getFloat32(16, false),
      payload.getFloat32(20, false),
      payload.getFloat32(24, false),
    ],
  };
}
