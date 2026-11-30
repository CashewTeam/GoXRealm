import "./style.css";
import { BridgeClient } from "./bridge/BridgeClient";
import {
  BotAsrRmsEvent,
  BotConfig,
  BotRuntimeStatus,
  BotVoicePartial,
  BotVoiceTranscript,
  ClientProfile,
  ClientProfileStore,
  DiscoveryServer,
  EmbeddedServerConfig,
  EmbeddedServerStatus,
  RoomInfo,
  SavedServer,
  ServerPingResult,
  normalizeRoomWorldType,
  WORLD_TYPE_DEFAULT,
  WORLD_TYPE_USD,
  WORLD_TYPE_XR,
} from "./bridge/protocol";
import {
  DEFAULT_ROUND_RADIUS,
  getRoomLayoutLabel,
  normalizeRoomLayout,
  normalizeRoundRadius,
} from "./scene/seating";
import { VoiceManager, VoiceMode } from "./audio/VoiceManager";
import { PHOTO_BUBBLE_DURATION_MS } from "./scene/photoBubble";
import { CameraMode, World } from "./scene/World";

const canvasRoot = document.getElementById("canvas-root")!;

// Home Hub Toolbar & Workspace
const homeOverlay = document.getElementById("home-overlay")!;
const homeBrandIcon = document.getElementById("home-brand-icon")!;
const homeBrandTitle = document.getElementById("home-brand-title")!;
const homeProfileSelect = document.getElementById("home-profile-select") as HTMLSelectElement;
const btnOpenProfileModal = document.getElementById("btn-open-profile-modal") as HTMLButtonElement;
const btnOpenModelsModal = document.getElementById("btn-open-models-modal") as HTMLButtonElement;
const homeEmbPill = document.getElementById("home-emb-pill")!;
const homeEmbDot = document.getElementById("home-emb-dot")!;
const homeEmbText = document.getElementById("home-emb-text")!;
const btnHomeEmbToggle = document.getElementById("btn-home-emb-toggle") as HTMLButtonElement;
const btnHomeEmbJoin = document.getElementById("btn-home-emb-join") as HTMLButtonElement;
const btnOpenEmbModal = document.getElementById("btn-open-emb-modal") as HTMLButtonElement;
const botToolbarDivider = document.getElementById("bot-toolbar-divider")!;
const homeBotPill = document.getElementById("home-bot-pill")!;
const homeBotPillText = document.getElementById("home-bot-pill-text")!;
const btnHomeBotToggle = document.getElementById("btn-home-bot-toggle") as HTMLButtonElement;
const btnOpenBotModal = document.getElementById("btn-open-bot-modal") as HTMLButtonElement;

const homeBanner = document.getElementById("home-banner")!;
const homeBannerText = document.getElementById("home-banner-text")!;
const btnHomeBannerClose = document.getElementById("btn-home-banner-close") as HTMLButtonElement;
const savedServerCount = document.getElementById("saved-server-count")!;
const btnServerAdd = document.getElementById("btn-server-add") as HTMLButtonElement;
const btnDirectConnect = document.getElementById("btn-direct-connect") as HTMLButtonElement;
const btnServersRefresh = document.getElementById("btn-servers-refresh") as HTMLButtonElement;
const savedServerList = document.getElementById("saved-server-list")!;
const lanScanStatus = document.getElementById("lan-scan-status")!;
const inputLanPort = document.getElementById("input-lan-port") as HTMLInputElement;
const btnLanRefresh = document.getElementById("btn-lan-refresh") as HTMLButtonElement;
const lanServerList = document.getElementById("lan-server-list")!;
const statusbarProfileInfo = document.getElementById("statusbar-profile-info")!;
const statusbarEmbAddr = document.getElementById("statusbar-emb-addr") as HTMLButtonElement;

// Profile Modal
const profileModal = document.getElementById("profile-modal")!;
const btnProfileClose = document.getElementById("btn-profile-close") as HTMLButtonElement;
const selectProfile = document.getElementById("select-profile") as HTMLSelectElement;
const btnProfileNew = document.getElementById("btn-profile-new") as HTMLButtonElement;
const btnProfileDel = document.getElementById("btn-profile-del") as HTMLButtonElement;
const profileSaveBadge = document.getElementById("profile-save-badge")!;
const deleteConfirmBox = document.getElementById("delete-confirm-box")!;
const deleteConfirmText = document.getElementById("delete-confirm-text")!;
const btnDelCancel = document.getElementById("btn-del-cancel") as HTMLButtonElement;
const btnDelConfirm = document.getElementById("btn-del-confirm") as HTMLButtonElement;
const inputName = document.getElementById("input-name") as HTMLInputElement;
const inputUuid = document.getElementById("input-uuid") as HTMLInputElement;
const btnCopyUuid = document.getElementById("btn-copy-uuid") as HTMLButtonElement;
const profileAvatarName = document.getElementById("profile-avatar-name")!;
const btnProfileOpenModels = document.getElementById("btn-profile-open-models") as HTMLButtonElement;
const btnProfileVrm = document.getElementById("btn-profile-vrm") as HTMLButtonElement;
const btnProfileVrmClear = document.getElementById("btn-profile-vrm-clear") as HTMLButtonElement;
const fileProfileVrm = document.getElementById("file-profile-vrm") as HTMLInputElement;

// Server Edit Modal
const serverEditModal = document.getElementById("server-edit-modal")!;
const serverEditTitle = document.getElementById("server-edit-title")!;
const serverEditForm = document.getElementById("server-edit-form") as HTMLFormElement;
const srvEditName = document.getElementById("srv-edit-name") as HTMLInputElement;
const srvEditHost = document.getElementById("srv-edit-host") as HTMLInputElement;
const srvEditPort = document.getElementById("srv-edit-port") as HTMLInputElement;
const srvEditError = document.getElementById("srv-edit-error")!;
const btnSrvEditCancel = document.getElementById("btn-srv-edit-cancel") as HTMLButtonElement;
const btnSrvEditCancel2 = document.getElementById("btn-srv-edit-cancel-2") as HTMLButtonElement;
const btnSrvEditSave = document.getElementById("btn-srv-edit-save") as HTMLButtonElement;

// Direct Connect Modal
const directConnectModal = document.getElementById("direct-connect-modal")!;
const directConnectForm = document.getElementById("direct-connect-form") as HTMLFormElement;
const directHost = document.getElementById("direct-host") as HTMLInputElement;
const directPort = document.getElementById("direct-port") as HTMLInputElement;
const directPassword = document.getElementById("direct-password") as HTMLInputElement;
const directError = document.getElementById("direct-error")!;
const btnDirectCancel = document.getElementById("btn-direct-cancel") as HTMLButtonElement;
const btnDirectCancel2 = document.getElementById("btn-direct-cancel-2") as HTMLButtonElement;
const btnDirectSubmit = document.getElementById("btn-direct-submit") as HTMLButtonElement;

// Embedded Server Modal
const embeddedServerModal = document.getElementById("embedded-server-modal")!;
const embModalStatusBox = document.getElementById("emb-modal-status-box")!;
const embModalStatus = document.getElementById("emb-modal-status")!;
const embModalCache = document.getElementById("emb-modal-cache")!;
const btnEmbModalJoin = document.getElementById("btn-emb-modal-join") as HTMLButtonElement;
const embName = document.getElementById("emb-name") as HTMLInputElement;
const embPort = document.getElementById("emb-port") as HTMLInputElement;
const embPassword = document.getElementById("emb-password") as HTMLInputElement;
const embMaxPlayers = document.getElementById("emb-max-players") as HTMLInputElement;
const embDefaultLayout = document.getElementById("emb-default-layout") as HTMLSelectElement;
const embVoiceDist = document.getElementById("emb-voice-dist") as HTMLInputElement;
const embLanDisc = document.getElementById("emb-lan-disc") as HTMLInputElement;
const embLanWrap = document.getElementById("emb-lan-wrap")!;
const embLanList = document.getElementById("emb-lan-list")!;
const embError = document.getElementById("emb-error")!;
const btnEmbSave = document.getElementById("btn-emb-save") as HTMLButtonElement;
const btnEmbModalToggle = document.getElementById("btn-emb-modal-toggle") as HTMLButtonElement;
const btnEmbClose = document.getElementById("btn-emb-close") as HTMLButtonElement;

// Password & Confirm Modals
const passwordModal = document.getElementById("password-modal")!;
const pwdTargetLabel = document.getElementById("pwd-target-label")!;
const passwordForm = document.getElementById("password-form") as HTMLFormElement;
const pwdInput = document.getElementById("pwd-input") as HTMLInputElement;
const pwdError = document.getElementById("pwd-error")!;
const btnPwdCancel = document.getElementById("btn-pwd-cancel") as HTMLButtonElement;
const btnPwdCancel2 = document.getElementById("btn-pwd-cancel-2") as HTMLButtonElement;
const btnPwdSubmit = document.getElementById("btn-pwd-submit") as HTMLButtonElement;

const confirmModal = document.getElementById("confirm-modal")!;
const confirmModalText = document.getElementById("confirm-modal-text")!;
const btnConfirmClose = document.getElementById("btn-confirm-close") as HTMLButtonElement;
const btnConfirmCancel = document.getElementById("btn-confirm-cancel") as HTMLButtonElement;
const btnConfirmOk = document.getElementById("btn-confirm-ok") as HTMLButtonElement;

// Model Library Modal
const modelLibraryModal = document.getElementById("model-library-modal")!;
const btnModelAdd = document.getElementById("btn-model-add") as HTMLButtonElement;
const btnModelClose = document.getElementById("btn-model-close") as HTMLButtonElement;
const modelLibraryFeedback = document.getElementById("model-library-feedback")!;
const modelLibraryList = document.getElementById("model-library-list")!;

// In-World HUD
const hud = document.getElementById("hud")!;
const hudTopCenter = document.getElementById("hud-top-center")!;
const hudRoom = document.getElementById("hud-room")!;
const hudCount = document.getElementById("hud-count")!;
const hudRtt = document.getElementById("hud-rtt")!;
const hudTopRight = document.getElementById("hud-top-right")!;
const hudBottomRight = document.getElementById("hud-bottom-right")!;
const playerListOverlay = document.getElementById("player-list-overlay")!;
const playerListTitle = document.getElementById("player-list-title")!;
const playerListSub = document.getElementById("player-list-sub")!;
const playerListBody = document.getElementById("player-list-body")!;
const hudCameraMode = document.getElementById("hud-camera-mode")!;
const hudCoords = document.getElementById("hud-coords")!;
const crosshair = document.getElementById("crosshair")!;
const pointerHint = document.getElementById("pointer-hint")!;
const selectRoom = document.getElementById("select-room") as HTMLSelectElement;
const btnRoomRefresh = document.getElementById("btn-room-refresh") as HTMLButtonElement;
const btnRoomCreate = document.getElementById("btn-room-create") as HTMLButtonElement;
const btnDisconnect = document.getElementById("btn-disconnect")!;

const btnLayoutRound = document.getElementById("btn-layout-round") as HTMLButtonElement;
const btnLayoutSide = document.getElementById("btn-layout-side") as HTMLButtonElement;
const seatRadiusRow = document.getElementById("seat-radius-row")!;
const seatRadiusRange = document.getElementById("seat-radius-range") as HTMLInputElement;
const seatRadiusValue = document.getElementById("seat-radius-value")!;
const btnSeatRadiusReset = document.getElementById("btn-seat-radius-reset") as HTMLButtonElement;
const seatGrid = document.getElementById("seat-grid")!;
const btnResetSeatPanel = document.getElementById("btn-reset-seat-panel") as HTMLButtonElement;

const worldTypeSegmented = document.getElementById("world-type-segmented")!;
const btnWorldDefault = document.getElementById("btn-world-default") as HTMLButtonElement;
const btnWorldXr = document.getElementById("btn-world-xr") as HTMLButtonElement;
const btnWorldUsd = document.getElementById("btn-world-usd") as HTMLButtonElement;
const worldStatusText = document.getElementById("world-status-text")!;
const chkWorldSubscribe = document.getElementById("chk-world-subscribe") as HTMLInputElement;
const chkXrLabels = document.getElementById("chk-xr-labels") as HTMLInputElement;
const chkXrWireframe = document.getElementById("chk-xr-wireframe") as HTMLInputElement;
const membersPanelCount = document.getElementById("members-panel-count")!;
const membersHudList = document.getElementById("members-hud-list")!;

const roomCreateModal = document.getElementById("room-create-modal")!;
const roomCreateForm = document.getElementById("room-create-form") as HTMLFormElement;
const roomCreateName = document.getElementById("room-create-name") as HTMLInputElement;
const roomCreateLayout = document.getElementById("room-create-layout") as HTMLSelectElement;
const roomCreateRadius = document.getElementById("room-create-radius") as HTMLInputElement;
const btnRoomCreateCancel = document.getElementById("btn-room-create-cancel") as HTMLButtonElement;
const btnRoomCreateCancel2 = document.getElementById("btn-room-create-cancel-2") as HTMLButtonElement;

// Bot Automation Modal & In-World Bar
const botModal = document.getElementById("bot-modal")!;
const btnBotModalClose = document.getElementById("btn-bot-modal-close") as HTMLButtonElement;
const btnBotModalCancel = document.getElementById("btn-bot-modal-cancel") as HTMLButtonElement;
const botStatusBanner = document.getElementById("bot-status-banner")!;
const botStatusTitle = document.getElementById("bot-status-title")!;
const botStatusSub = document.getElementById("bot-status-sub")!;
const btnBotCopyMcp = document.getElementById("btn-bot-copy-mcp") as HTMLButtonElement;
const botListenAddr = document.getElementById("bot-listen-addr") as HTMLInputElement;
const botVmcMode = document.getElementById("bot-vmc-mode") as HTMLSelectElement;
const botAuthToken = document.getElementById("bot-auth-token") as HTMLInputElement;
const btnBotCopyToken = document.getElementById("btn-bot-copy-token") as HTMLButtonElement;
const btnBotRegenToken = document.getElementById("btn-bot-regen-token") as HTMLButtonElement;
const botVmcUdp = document.getElementById("bot-vmc-udp") as HTMLInputElement;
const botVmcAddr = document.getElementById("bot-vmc-addr") as HTMLInputElement;
const botMuteOutput = document.getElementById("bot-mute-output") as HTMLInputElement;
const botLowPower = document.getElementById("bot-low-power") as HTMLInputElement;
const botAsrEnabled = document.getElementById("bot-asr-enabled") as HTMLInputElement;
const botAsrStatus = document.getElementById("bot-asr-status")!;
const botAsrBinPath = document.getElementById("bot-asr-bin-path") as HTMLInputElement;
const botAsrModelDir = document.getElementById("bot-asr-model-dir") as HTMLInputElement;
const botAsrVadThreshold = document.getElementById("bot-asr-vad-threshold") as HTMLInputElement;
const botAsrMinSpeechMs = document.getElementById("bot-asr-min-speech-ms") as HTMLInputElement;
const botAsrVadMs = document.getElementById("bot-asr-vad-ms") as HTMLInputElement;
const botAsrThreads = document.getElementById("bot-asr-threads") as HTMLInputElement;
const botAsrWsUrl = document.getElementById("bot-asr-ws-url") as HTMLInputElement;
const botModalError = document.getElementById("bot-modal-error")!;
const btnBotSave = document.getElementById("btn-bot-save") as HTMLButtonElement;
const btnBotModalToggle = document.getElementById("btn-bot-modal-toggle") as HTMLButtonElement;
const botHudBar = document.getElementById("bot-hud-bar")!;
const botHudDot = document.getElementById("bot-hud-dot")!;
const botHudText = document.getElementById("bot-hud-text")!;
const btnBotTakeover = document.getElementById("btn-bot-takeover") as HTMLButtonElement;
const btnBotDisconnect = document.getElementById("btn-bot-disconnect") as HTMLButtonElement;
const botAsrPanel = document.getElementById("bot-asr-panel")!;
const botAsrDot = document.getElementById("bot-asr-dot")!;
const botAsrBadge = document.getElementById("bot-asr-badge")!;
const btnBotAsrClear = document.getElementById("btn-bot-asr-clear") as HTMLButtonElement;
const btnBotAsrCollapse = document.getElementById("btn-bot-asr-collapse") as HTMLButtonElement;
const botAsrLogList = document.getElementById("bot-asr-log-list")!;
const botAsrEmpty = document.getElementById("bot-asr-empty")!;
const botAsrLiveList = document.getElementById("bot-asr-live-list")!;
const botAsrRmsLabel = document.getElementById("bot-asr-rms-label")!;
const botAsrRmsBar = document.getElementById("bot-asr-rms-bar")!;

const btnImportVrm = document.getElementById("btn-import-vrm") as HTMLButtonElement;
const btnHudModels = document.getElementById("btn-hud-models") as HTMLButtonElement;
const btnImportVrma = document.getElementById("btn-import-vrma") as HTMLButtonElement;
const fileVrm = document.getElementById("file-vrm") as HTMLInputElement;
const fileVrma = document.getElementById("file-vrma") as HTMLInputElement;
const vrmaControls = document.getElementById("vrma-controls")!;
const btnVrmaPause = document.getElementById("btn-vrma-pause") as HTMLButtonElement;
const btnVrmaStop = document.getElementById("btn-vrma-stop") as HTMLButtonElement;
const btnExprDebugToggle = document.getElementById("btn-expr-debug-toggle") as HTMLButtonElement;
const exprDebugPanel = document.getElementById("expr-debug-panel")!;
const btnExprReset = document.getElementById("btn-expr-reset") as HTMLButtonElement;
const btnExprClose = document.getElementById("btn-expr-close") as HTMLButtonElement;
const dbgMicState = document.getElementById("dbg-mic-state")!;
const dbgRawRms = document.getElementById("dbg-raw-rms")!;
const dbgVadHangover = document.getElementById("dbg-vad-hangover")!;
const dbgLipTarget = document.getElementById("dbg-lip-target")!;
const dbgLipCurrent = document.getElementById("dbg-lip-current")!;
const dbgLipBar = document.getElementById("dbg-lip-bar")!;
const chkLipSyncEnable = document.getElementById("chk-lipsync-enable") as HTMLInputElement;
const chkAutoBlinkEnable = document.getElementById("chk-autoblink-enable") as HTMLInputElement;
const sliderVadThreshold = document.getElementById("slider-vad-threshold") as HTMLInputElement;
const valVadThreshold = document.getElementById("val-vad-threshold")!;
const sliderLipGain = document.getElementById("slider-lip-gain") as HTMLInputElement;
const valLipGain = document.getElementById("val-lip-gain")!;
const exprSlidersContainer = document.getElementById("expr-sliders-container")!;
const avatarStatus = document.getElementById("avatar-status")!;
const vmcStatus = document.getElementById("vmc-status")!;

const btnMicToggle = document.getElementById("btn-mic-toggle") as HTMLButtonElement;
const btnMicMute = document.getElementById("btn-mic-mute") as HTMLButtonElement;
const selectMicDevice = document.getElementById("select-mic-device") as HTMLSelectElement;
const btnMicRefresh = document.getElementById("btn-mic-refresh") as HTMLButtonElement;
const selectVoiceMode = document.getElementById("select-voice-mode") as HTMLSelectElement;
const chkLoopback = document.getElementById("chk-loopback") as HTMLInputElement;
const micMeterFill = document.getElementById("mic-meter-fill")!;
const voiceStatus = document.getElementById("voice-status")!;

const chatLog = document.getElementById("chat-log")!;
const chatForm = document.getElementById("chat-form") as HTMLFormElement;
const chatInput = document.getElementById("chat-input") as HTMLInputElement;

const DEFAULT_SERVER_PORT = 25545;

let myPlayerId = 0;
let profileStore: ClientProfileStore | null = null;
let mySavedProfile: ClientProfile | null = null;
let autoSaveTimer: number | null = null;
let lastVmcUiUpdate = 0;
let lastLiveMicRms = 0;
let lastLiveMicTx = false;
const exprSliderEls = new Map<string, { input: HTMLInputElement; valSpan: HTMLSpanElement; dragging: boolean }>();

let selectedServerId: string | null = null;
const serverPingMap = new Map<string, ServerPingResult>();
let isPingingServers = false;
let lanServers: DiscoveryServer[] = [];
let editingServerId: string | null = null;
let editingModelId: string | null = null;
let lastEmbeddedStatus: EmbeddedServerStatus | null = null;
let botStatus: BotRuntimeStatus | null = null;
let autoConnectAttempted = false;
let pendingPasswordTarget: { addr: string; label: string } | null = null;
let pendingConfirmAction: (() => Promise<void>) | null = null;
let isConnecting = false;

interface RoomPlayerEntry {
  playerId: number;
  uuid: string;
  name: string;
  clientType: number;
  seatIndex: number;
  isAdmin: boolean;
}

const CAMERA_MODE_STORAGE_KEY = "vrm_camera_mode";
function readStoredCameraMode(): CameraMode {
  try {
    return window.localStorage.getItem(CAMERA_MODE_STORAGE_KEY) === "first" ? "first" : "third";
  } catch {
    return "third";
  }
}

let currentRoomInfo: RoomInfo = { roomId: 0, name: "Public Lobby", layoutType: 0, worldType: 0, maxPlayers: 7 };
let mySeatIndex = 1;
let myIsAdmin = false;
let worldSubscribed = true;
let xrLabelsVisible = true;
let xrMeshWireframe = false;
let xrPlaneCount = 0;
let myDisplayName = "";
let myFullUuid = "";
let hudMenuOpen = false;
let chatInputOpen = false;
let chatReturnToOperation = false;
let tabListOpen = false;
let pointerLockSupported = true;
let savedCameraMode: CameraMode = readStoredCameraMode();
const playerSeatMap = new Map<number, RoomPlayerEntry>();

function syncCameraModeUi(mode: CameraMode): void {
  hudCameraMode.textContent =
    mode === "first" ? "视角：第一人称 (按 F / F5 切换)" : "视角：第三人称 (按 F / F5 切换)";
}

function normalizePort(raw: string | number): number {
  const n = typeof raw === "number" ? raw : Number(String(raw).trim());
  if (Number.isInteger(n) && n >= 1 && n <= 65535) {
    return n;
  }
  return DEFAULT_SERVER_PORT;
}

function splitHostPortInput(raw: string, fallbackPort = DEFAULT_SERVER_PORT): { host: string; port: number } {
  const s = raw.trim();
  if (!s) return { host: "127.0.0.1", port: fallbackPort };
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(s)) {
    try {
      const u = new URL(s);
      return {
        host: `${u.protocol}//${u.hostname}`,
        port: normalizePort(u.port || fallbackPort),
      };
    } catch {
      return { host: s, port: fallbackPort };
    }
  }
  const bracketMatch = /^\[([^\]]+)\](?::(\d+))?$/.exec(s);
  if (bracketMatch) {
    return {
      host: `[${bracketMatch[1]}]`,
      port: normalizePort(bracketMatch[2] || fallbackPort),
    };
  }
  const colonIdx = s.lastIndexOf(":");
  if (colonIdx > 0 && s.indexOf(":") === colonIdx) {
    const maybePort = s.slice(colonIdx + 1).trim();
    if (/^\d+$/.test(maybePort)) {
      return {
        host: s.slice(0, colonIdx).trim() || "127.0.0.1",
        port: normalizePort(maybePort),
      };
    }
  }
  return { host: s, port: fallbackPort };
}

function composeHostPort(hostRaw: string, portRaw: number | string): string {
  const host = hostRaw.trim();
  const port = normalizePort(portRaw);
  if (!host) return "";
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(host)) {
    try {
      const u = new URL(host);
      u.port = String(port);
      return u.toString().replace(/\/$/, "");
    } catch {
      return `${host}:${port}`;
    }
  }
  if (host.startsWith("[") && host.endsWith("]")) {
    return `${host}:${port}`;
  }
  if (host.includes(":") && !host.startsWith("[")) {
    return `[${host}]:${port}`;
  }
  return `${host}:${port}`;
}

function wireAutoSplitHostPort(hostEl: HTMLInputElement, portEl: HTMLInputElement): void {
  hostEl.addEventListener("input", () => {
    const raw = hostEl.value.trim();
    const match = /^([^:\s\/]+):(\d{1,5})$/.exec(raw);
    if (match) {
      const p = Number(match[2]);
      if (p >= 1 && p <= 65535) {
        hostEl.value = match[1];
        portEl.value = String(p);
      }
    }
  });
}

function showHomeBanner(msg: string, isError = false): void {
  if (!msg) {
    homeBanner.classList.add("hidden");
    homeBanner.classList.remove("error");
    homeBannerText.textContent = "";
    return;
  }
  homeBannerText.textContent = msg;
  homeBanner.classList.toggle("error", isError);
  homeBanner.classList.remove("hidden");
}

function hideAllModals(): void {
  profileModal.classList.add("hidden");
  modelLibraryModal.classList.add("hidden");
  serverEditModal.classList.add("hidden");
  directConnectModal.classList.add("hidden");
  embeddedServerModal.classList.add("hidden");
  passwordModal.classList.add("hidden");
  confirmModal.classList.add("hidden");
  roomCreateModal.classList.add("hidden");
  botModal.classList.add("hidden");
  deleteConfirmBox.classList.add("hidden");
}

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

function flashSavedBadge(msg = "已自动保存"): void {
  profileSaveBadge.textContent = msg;
  window.setTimeout(() => {
    if (profileSaveBadge.textContent === msg) {
      profileSaveBadge.textContent = "自动保存已开启";
    }
  }, 1600);
}

function formatProfileModelLabel(p: ClientProfile): string {
  if (p.hasCachedAvatar && (p.avatarAlias || p.avatarFileName)) {
    return p.avatarAlias || p.avatarFileName || "已绑定模型";
  }
  return "默认占位体";
}

function renderProfileStore(store: ClientProfileStore, preserveTypingFocus = false): void {
  profileStore = store;
  if (store.cameraMode === "first" || store.cameraMode === "third") {
    savedCameraMode = store.cameraMode;
    try {
      window.localStorage.setItem(CAMERA_MODE_STORAGE_KEY, savedCameraMode);
    } catch {
      // Ignore storage errors.
    }
    syncCameraModeUi(savedCameraMode);
  }

  // Sync both quick-switcher and modal profile dropdown
  homeProfileSelect.innerHTML = "";
  selectProfile.innerHTML = "";
  for (const p of store.profiles) {
    const quickOpt = document.createElement("option");
    quickOpt.value = p.uuid;
    quickOpt.textContent = `${p.name} · ${formatProfileModelLabel(p)}`;
    homeProfileSelect.appendChild(quickOpt);

    const modalOpt = document.createElement("option");
    modalOpt.value = p.uuid;
    modalOpt.textContent = p.name;
    selectProfile.appendChild(modalOpt);
  }
  homeProfileSelect.value = store.activeUuid;
  selectProfile.value = store.activeUuid;

  const active = store.profiles.find((p) => p.uuid === store.activeUuid) ?? store.profiles[0] ?? null;
  mySavedProfile = active;
  if (active) {
    if (!preserveTypingFocus || document.activeElement !== inputName) {
      inputName.value = active.name;
    }
    inputUuid.value = active.uuid;

    if (active.hasCachedAvatar && (active.avatarAlias || active.avatarFileName)) {
      profileAvatarName.textContent =
        active.avatarAlias && active.avatarAlias !== active.avatarFileName
          ? `${active.avatarAlias} (${active.avatarFileName})`
          : active.avatarAlias || active.avatarFileName!;
      btnProfileVrmClear.classList.remove("hidden");
    } else {
      profileAvatarName.textContent = "默认占位体（未绑定 VRM）";
      btnProfileVrmClear.classList.add("hidden");
    }

    const modelText = formatProfileModelLabel(active);
    statusbarProfileInfo.textContent = `当前角色：${active.name} (${active.uuid.slice(0, 8)}) · 模型：${modelText} · X25519 + AES-256-GCM 零证书加密`;
  }

  renderSavedServers();
  if (!modelLibraryModal.classList.contains("hidden")) {
    renderModelLibrary();
  }
}

// =====================================================================
// Saved Servers List + Health Ping
// =====================================================================

function renderSavedServers(): void {
  const servers = profileStore?.servers ?? [];
  savedServerCount.textContent = String(servers.length);
  savedServerList.innerHTML = "";

  if (servers.length === 0) {
    const empty = document.createElement("div");
    empty.className = "list-empty";
    empty.textContent = "暂无收藏服务器，点击「+ 添加服务器」或从下方局域网世界收藏";
    savedServerList.appendChild(empty);
    return;
  }

  for (const s of servers) {
    const ping = serverPingMap.get(s.id);
    const row = document.createElement("div");
    row.className = `server-row${selectedServerId === s.id ? " selected" : ""}`;
    row.addEventListener("click", (e) => {
      if ((e.target as HTMLElement).closest("button")) return;
      selectedServerId = s.id;
      renderSavedServers();
    });
    row.addEventListener("dblclick", (e) => {
      if ((e.target as HTMLElement).closest("button")) return;
      triggerServerJoin(s, ping);
    });

    const left = document.createElement("div");
    left.className = "server-row-left";

    const iconBox = document.createElement("div");
    iconBox.className = `server-icon-box${ping?.online ? " online" : ""}`;
    iconBox.textContent = ping?.online ? `${ping.rttMs}ms` : isPingingServers && !ping ? "..." : "OFF";

    const info = document.createElement("div");
    info.className = "server-main-info";

    const nameLine = document.createElement("div");
    nameLine.className = "server-name-line";

    const dot = document.createElement("span");
    dot.className = `status-dot ${ping ? (ping.online ? "online" : "offline") : isPingingServers ? "pending" : ""}`;
    nameLine.appendChild(dot);

    const title = document.createElement("span");
    title.className = "server-title";
    title.textContent = s.name;
    nameLine.appendChild(title);

    if (ping?.online && ping.passwordEnabled) {
      const lock = document.createElement("span");
      lock.className = "mac-tag lock";
      lock.textContent = "🔒 密码";
      nameLine.appendChild(lock);
    }

    const subLine = document.createElement("div");
    subLine.className = "server-sub-line";
    const addr = composeHostPort(s.host, s.port);
    if (ping?.online) {
      const srvNamePart = ping.serverName && ping.serverName !== s.name ? ` · ${ping.serverName}` : "";
      const verPart = ping.version ? ` (${ping.version})` : "";
      subLine.textContent = `${addr}${srvNamePart}${verPart}`;
    } else if (ping && !ping.online) {
      subLine.textContent = `${addr} · 未响应（离线或端口未开放）`;
    } else {
      subLine.textContent = addr;
    }

    info.appendChild(nameLine);
    info.appendChild(subLine);
    left.appendChild(iconBox);
    left.appendChild(info);

    const badges = document.createElement("div");
    badges.className = "server-meta-badges";
    if (ping?.online) {
      const cnt = document.createElement("span");
      cnt.className = "mac-tag online";
      cnt.textContent = `${ping.onlinePlayers} 人在线`;
      badges.appendChild(cnt);
    } else if (ping && !ping.online) {
      const off = document.createElement("span");
      off.className = "mac-tag offline";
      off.textContent = "离线";
      badges.appendChild(off);
    } else if (isPingingServers) {
      const wait = document.createElement("span");
      wait.className = "mac-tag";
      wait.textContent = "探测中...";
      badges.appendChild(wait);
    }

    const actions = document.createElement("div");
    actions.className = "server-row-actions";

    const btnJoin = document.createElement("button");
    btnJoin.type = "button";
    btnJoin.className = "mac-btn-primary";
    btnJoin.textContent = "加入";
    btnJoin.disabled = isConnecting;
    btnJoin.addEventListener("click", () => triggerServerJoin(s, ping));

    const btnEdit = document.createElement("button");
    btnEdit.type = "button";
    btnEdit.className = "mac-btn";
    btnEdit.textContent = "编辑";
    btnEdit.addEventListener("click", () => openServerEditModal(s));

    const btnDel = document.createElement("button");
    btnDel.type = "button";
    btnDel.className = "mac-btn-danger";
    btnDel.textContent = "删除";
    btnDel.addEventListener("click", () => {
      openConfirmModal(`确定从收藏列表移除服务器「${s.name}」吗？`, async () => {
        const updated = await bridge.deleteServer(s.id);
        if (updated) {
          serverPingMap.delete(s.id);
          if (selectedServerId === s.id) selectedServerId = null;
          renderProfileStore(updated);
          showHomeBanner(`已移除收藏服务器「${s.name}」`);
        }
      });
    });

    actions.appendChild(btnJoin);
    actions.appendChild(btnEdit);
    actions.appendChild(btnDel);

    row.appendChild(left);
    row.appendChild(badges);
    row.appendChild(actions);
    savedServerList.appendChild(row);
  }
}

async function pingAllSavedServers(): Promise<void> {
  const servers = profileStore?.servers ?? [];
  if (servers.length === 0) {
    renderSavedServers();
    return;
  }
  isPingingServers = true;
  btnServersRefresh.disabled = true;
  renderSavedServers();
  try {
    const results = await bridge.pingServers(
      servers.map((s) => ({ id: s.id, host: s.host, port: s.port }))
    );
    for (const r of results) {
      serverPingMap.set(r.id, r);
    }
  } finally {
    isPingingServers = false;
    btnServersRefresh.disabled = false;
    renderSavedServers();
  }
}

function triggerServerJoin(srv: SavedServer, ping?: ServerPingResult): void {
  const addr = composeHostPort(srv.host, srv.port);
  if (ping?.online && ping.passwordEnabled) {
    openPasswordModal(addr, srv.name);
    return;
  }
  void connectToServer(addr, "", srv.name);
}

// =====================================================================
// LAN Worlds Discovery
// =====================================================================

function renderLanServers(): void {
  lanServerList.innerHTML = "";
  if (lanServers.length === 0) {
    const empty = document.createElement("div");
    empty.className = "list-empty";
    empty.textContent = "未扫描到局域网服务端（请确认在同一网段且服务端已开启 UDP 发现）";
    lanServerList.appendChild(empty);
    return;
  }

  const savedKeys = new Set(
    (profileStore?.servers ?? []).map((s) => composeHostPort(s.host, s.port).toLowerCase())
  );

  for (const s of lanServers) {
    const addr = composeHostPort(s.host, s.port);
    const alreadySaved = savedKeys.has(addr.toLowerCase());

    const row = document.createElement("div");
    row.className = "server-row";
    row.addEventListener("dblclick", (e) => {
      if ((e.target as HTMLElement).closest("button")) return;
      if (s.passwordEnabled) {
        openPasswordModal(addr, s.name);
      } else {
        void connectToServer(addr, "", s.name);
      }
    });

    const left = document.createElement("div");
    left.className = "server-row-left";

    const iconBox = document.createElement("div");
    iconBox.className = "server-icon-box online";
    iconBox.textContent = "LAN";

    const info = document.createElement("div");
    info.className = "server-main-info";

    const nameLine = document.createElement("div");
    nameLine.className = "server-name-line";

    const dot = document.createElement("span");
    dot.className = "status-dot online";
    nameLine.appendChild(dot);

    const title = document.createElement("span");
    title.className = "server-title";
    title.textContent = s.name;
    nameLine.appendChild(title);

    if (s.passwordEnabled) {
      const lock = document.createElement("span");
      lock.className = "mac-tag lock";
      lock.textContent = "🔒 密码";
      nameLine.appendChild(lock);
    }

    const sub = document.createElement("div");
    sub.className = "server-sub-line";
    sub.textContent = `${addr} · ${s.version || "VRM Server"}`;

    info.appendChild(nameLine);
    info.appendChild(sub);
    left.appendChild(iconBox);
    left.appendChild(info);

    const badges = document.createElement("div");
    badges.className = "server-meta-badges";
    const cnt = document.createElement("span");
    cnt.className = "mac-tag online";
    cnt.textContent = `${s.players}/${s.maxPlayers}`;
    badges.appendChild(cnt);

    const actions = document.createElement("div");
    actions.className = "server-row-actions";

    const btnJoin = document.createElement("button");
    btnJoin.type = "button";
    btnJoin.className = "mac-btn-primary";
    btnJoin.textContent = "加入";
    btnJoin.disabled = isConnecting;
    btnJoin.addEventListener("click", () => {
      if (s.passwordEnabled) {
        openPasswordModal(addr, s.name);
      } else {
        void connectToServer(addr, "", s.name);
      }
    });

    const btnFav = document.createElement("button");
    btnFav.type = "button";
    btnFav.className = "mac-btn";
    btnFav.textContent = alreadySaved ? "已收藏" : "收藏";
    btnFav.disabled = alreadySaved;
    btnFav.addEventListener("click", async () => {
      const updated = await bridge.addServer({ name: s.name, host: s.host, port: s.port });
      if (updated) {
        renderProfileStore(updated);
        renderLanServers();
        showHomeBanner(`已将「${s.name} (${addr})」添加到收藏服务器`);
        void pingAllSavedServers();
      }
    });

    actions.appendChild(btnJoin);
    actions.appendChild(btnFav);

    row.appendChild(left);
    row.appendChild(badges);
    row.appendChild(actions);
    lanServerList.appendChild(row);
  }
}

async function scanLanWorlds(): Promise<void> {
  const scanPort = normalizePort(inputLanPort.value);
  inputLanPort.value = String(scanPort);
  btnLanRefresh.disabled = true;
  lanScanStatus.textContent = `正在扫描 UDP :${scanPort}...`;

  try {
    const portsToScan = [scanPort];
    if (lastEmbeddedStatus?.running && lastEmbeddedStatus.port && lastEmbeddedStatus.port !== scanPort) {
      portsToScan.push(lastEmbeddedStatus.port);
    }
    const batches = await Promise.all(portsToScan.map((p) => bridge.discoverLanServers(p)));
    const dedup = new Map<string, DiscoveryServer>();
    for (const list of batches) {
      for (const s of list) {
        const key = composeHostPort(s.host, s.port).toLowerCase();
        if (!dedup.has(key)) {
          dedup.set(key, s);
        }
      }
    }
    lanServers = Array.from(dedup.values());
    lanScanStatus.textContent = `发现 ${lanServers.length} 个局域网服务端`;
    renderLanServers();
  } catch {
    lanScanStatus.textContent = "局域网扫描失败";
  } finally {
    btnLanRefresh.disabled = false;
  }
}

// =====================================================================
// Embedded Server Controls & Settings Modal
// =====================================================================

function readEmbeddedConfigFromInputs(): EmbeddedServerConfig {
  const base = lastEmbeddedStatus?.config;
  const maxP = Number(embMaxPlayers.value.trim());
  const voiceDist = Number(embVoiceDist.value.trim());
  return {
    serverName: embName.value.trim() || "VRMLan Embedded",
    port: normalizePort(embPort.value),
    maxPlayers: Number.isInteger(maxP) && maxP >= 2 ? maxP : base?.maxPlayers ?? 7,
    defaultRoomLayout: normalizeRoomLayout(Number(embDefaultLayout.value)),
    roomPassword: embPassword.value,
    voiceMaxDistance: !Number.isNaN(voiceDist) && voiceDist >= 0 ? voiceDist : base?.voiceMaxDistance ?? 0,
    enableLanDiscovery: embLanDisc.checked,
    avatarCacheTtlDays: base?.avatarCacheTtlDays ?? 7,
  };
}

function renderEmbeddedServerStatus(st: EmbeddedServerStatus | null, syncInputs = false): void {
  lastEmbeddedStatus = st;
  if (!st) return;

  if (syncInputs) {
    if (document.activeElement !== embName) embName.value = st.config.serverName;
    if (document.activeElement !== embPort) embPort.value = String(st.config.port);
    if (document.activeElement !== embMaxPlayers) embMaxPlayers.value = String(st.config.maxPlayers);
    embDefaultLayout.value = String(normalizeRoomLayout(st.config.defaultRoomLayout));
    if (document.activeElement !== embPassword) embPassword.value = st.config.roomPassword ?? "";
    if (document.activeElement !== embVoiceDist) embVoiceDist.value = String(st.config.voiceMaxDistance ?? 0);
    embLanDisc.checked = st.config.enableLanDiscovery;
  }

  embName.disabled = st.running;
  embPort.disabled = st.running;
  embMaxPlayers.disabled = st.running;
  embDefaultLayout.disabled = st.running;
  embPassword.disabled = st.running;
  embVoiceDist.disabled = st.running;
  embLanDisc.disabled = st.running;
  btnEmbSave.disabled = st.running;

  if (st.running) {
    homeEmbPill.classList.add("running");
    homeEmbDot.className = "status-dot online";
    homeEmbText.textContent = `内置服 :${st.port} · ${st.onlinePlayers} 人`;
    btnHomeEmbToggle.textContent = "停止内置服";
    btnHomeEmbToggle.classList.add("active");
    btnHomeEmbJoin.classList.remove("hidden");

    embModalStatusBox.classList.add("online");
    embModalStatus.textContent = `运行中（监听端口 ${st.port} · 当前在线 ${st.onlinePlayers} 人）`;
    embModalCache.textContent = `零重复缓存：共享本地明文 ${st.sharedPlainCount} 个 · 磁盘临时密文 ${st.diskCacheCount} 个`;
    btnEmbModalToggle.textContent = "停止内置服务端";
    btnEmbModalJoin.classList.remove("hidden");

    const addrs = st.lanAddresses.length > 0 ? st.lanAddresses : [`127.0.0.1:${st.port}`];
    statusbarEmbAddr.textContent = `内置服地址: ${addrs[0]}（点击复制）`;
    statusbarEmbAddr.title = addrs.join("\n");
    statusbarEmbAddr.classList.remove("hidden");

    embLanList.innerHTML = "";
    for (const addr of addrs) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "lan-chip-btn";
      chip.textContent = addr;
      chip.title = "点击复制联机地址";
      chip.addEventListener("click", async () => {
        if (await copyText(addr)) {
          showHomeBanner(`已复制局域网联机地址：${addr}`);
        }
      });
      embLanList.appendChild(chip);
    }
    embLanWrap.classList.remove("hidden");
  } else {
    homeEmbPill.classList.remove("running");
    homeEmbDot.className = "status-dot";
    homeEmbText.textContent = "内置服未运行";
    btnHomeEmbToggle.textContent = "启动内置服";
    btnHomeEmbToggle.classList.remove("active");
    btnHomeEmbJoin.classList.add("hidden");

    embModalStatusBox.classList.remove("online");
    embModalStatus.textContent = "内置服务端未运行";
    embModalCache.textContent = `已索引本地明文模型 ${st.sharedPlainCount} 个（启动后可直连共享，零重复落盘）`;
    btnEmbModalToggle.textContent = "启动内置服务端";
    btnEmbModalJoin.classList.add("hidden");
    statusbarEmbAddr.classList.add("hidden");
    embLanWrap.classList.add("hidden");
  }

  if (st.lastError) {
    embError.textContent = st.lastError;
    embError.classList.remove("hidden");
  } else {
    embError.classList.add("hidden");
  }
}

async function refreshEmbeddedServerStatus(syncInputs = false): Promise<void> {
  const st = await bridge.getEmbeddedServerStatus();
  renderEmbeddedServerStatus(st, syncInputs);
}

async function toggleEmbeddedServer(): Promise<void> {
  btnHomeEmbToggle.disabled = true;
  btnEmbModalToggle.disabled = true;
  embError.classList.add("hidden");
  try {
    if (lastEmbeddedStatus?.running) {
      const st = await bridge.stopEmbeddedServer();
      renderEmbeddedServerStatus(st, false);
      showHomeBanner("已停止内置服务端");
    } else {
      const cfg = readEmbeddedConfigFromInputs();
      const st = await bridge.startEmbeddedServer(cfg);
      renderEmbeddedServerStatus(st, true);
      showHomeBanner(`内置服务端已启动（端口 ${st.port}），局域网好友可自动扫描发现`);
    }
    void pingAllSavedServers();
    void scanLanWorlds();
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    embError.textContent = msg;
    embError.classList.remove("hidden");
    showHomeBanner(`内置服务端操作失败：${msg}`, true);
  } finally {
    btnHomeEmbToggle.disabled = false;
    btnEmbModalToggle.disabled = false;
  }
}

function joinEmbeddedServer(): void {
  if (!lastEmbeddedStatus?.running) return;
  const addr = `127.0.0.1:${lastEmbeddedStatus.port}`;
  const pwd = lastEmbeddedStatus.config.roomPassword ?? "";
  void connectToServer(addr, pwd, lastEmbeddedStatus.config.serverName);
}

// =====================================================================
// Modals: Profile / Server Edit / Direct Connect / Password / Confirm / Model Library
// =====================================================================

function openServerEditModal(existing?: SavedServer): void {
  editingServerId = existing?.id ?? null;
  serverEditTitle.textContent = existing ? "编辑服务器" : "添加服务器";
  srvEditName.value = existing?.name ?? "";
  srvEditHost.value = existing?.host ?? "127.0.0.1";
  srvEditPort.value = String(existing?.port ?? DEFAULT_SERVER_PORT);
  srvEditError.classList.add("hidden");
  serverEditModal.classList.remove("hidden");
  window.setTimeout(() => {
    srvEditName.focus();
    if (!existing) srvEditName.select();
  }, 0);
}

function openDirectConnectModal(): void {
  if (mySavedProfile?.lastServerAddr) {
    const parsed = splitHostPortInput(mySavedProfile.lastServerAddr);
    directHost.value = parsed.host;
    directPort.value = String(parsed.port);
  }
  directPassword.value = "";
  directError.classList.add("hidden");
  directConnectModal.classList.remove("hidden");
  window.setTimeout(() => directHost.focus(), 0);
}

function openPasswordModal(addr: string, label: string, initialErr = ""): void {
  pendingPasswordTarget = { addr, label };
  pwdTargetLabel.textContent = `连接到「${label}」(${addr}) 需要验证房间密码`;
  pwdInput.value = "";
  if (initialErr) {
    pwdError.textContent = initialErr;
    pwdError.classList.remove("hidden");
  } else {
    pwdError.classList.add("hidden");
  }
  passwordModal.classList.remove("hidden");
  window.setTimeout(() => pwdInput.focus(), 0);
}

function openConfirmModal(message: string, onConfirm: () => Promise<void>): void {
  confirmModalText.textContent = message;
  pendingConfirmAction = onConfirm;
  confirmModal.classList.remove("hidden");
}

function showModelFeedback(msg: string): void {
  if (!msg) {
    modelLibraryFeedback.classList.add("hidden");
    modelLibraryFeedback.textContent = "";
    return;
  }
  modelLibraryFeedback.textContent = msg;
  modelLibraryFeedback.classList.remove("hidden");
}

function renderModelLibrary(): void {
  const models = profileStore?.models ?? [];
  const activeModelId = mySavedProfile?.avatarModelId ?? "";
  const activeHash = mySavedProfile?.avatarPlainHash ?? "";
  const inWorld = homeOverlay.classList.contains("hidden");

  modelLibraryList.innerHTML = "";
  if (models.length === 0) {
    const empty = document.createElement("div");
    empty.className = "expr-empty";
    empty.textContent = "暂无已保存的模型，点击右上角「+ 添加模型」从本机选择 .vrm 文件";
    modelLibraryList.appendChild(empty);
    return;
  }

  for (const m of models) {
    const isBound = (activeModelId !== "" && m.id === activeModelId) || (activeHash !== "" && m.plainHash === activeHash);
    const card = document.createElement("div");
    card.className = `model-card${isBound ? " active" : ""}${m.available ? "" : " missing"}`;

    const info = document.createElement("div");
    info.className = "model-info";

    if (editingModelId === m.id) {
      const renameRow = document.createElement("div");
      renameRow.className = "model-rename-row";
      const inp = document.createElement("input");
      inp.type = "text";
      inp.value = m.alias;
      inp.maxLength = 40;
      const btnSave = document.createElement("button");
      btnSave.type = "button";
      btnSave.className = "btn-mini";
      btnSave.textContent = "保存";
      const btnCancel = document.createElement("button");
      btnCancel.type = "button";
      btnCancel.className = "btn-mini";
      btnCancel.textContent = "取消";

      const commitRename = async () => {
        const updated = await bridge.renameModel(m.id, inp.value.trim() || m.fileName);
        editingModelId = null;
        if (updated) {
          renderProfileStore(updated);
          showModelFeedback("模型别名已更新");
        }
      };
      btnSave.addEventListener("click", () => void commitRename());
      btnCancel.addEventListener("click", () => {
        editingModelId = null;
        renderModelLibrary();
      });
      inp.addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          void commitRename();
        } else if (e.key === "Escape") {
          editingModelId = null;
          renderModelLibrary();
        }
      });
      renameRow.appendChild(inp);
      renameRow.appendChild(btnSave);
      renameRow.appendChild(btnCancel);
      info.appendChild(renameRow);
      window.setTimeout(() => {
        inp.focus();
        inp.select();
      }, 0);
    } else {
      const titleRow = document.createElement("div");
      titleRow.className = "model-title-row";
      const aliasEl = document.createElement("span");
      aliasEl.className = "model-alias";
      aliasEl.textContent = m.alias;
      titleRow.appendChild(aliasEl);

      if (isBound) {
        const badge = document.createElement("span");
        badge.className = "model-badge";
        badge.textContent = "当前使用";
        titleRow.appendChild(badge);
      }
      if (!m.available) {
        const missBadge = document.createElement("span");
        missBadge.className = "model-badge warn";
        missBadge.textContent = "原文件缺失";
        titleRow.appendChild(missBadge);
      }
      info.appendChild(titleRow);
    }

    const sizeMb = m.fileSize ? `${(m.fileSize / (1024 * 1024)).toFixed(2)} MB · ` : "";
    const meta = document.createElement("div");
    meta.className = "model-meta";
    meta.textContent = `${m.fileName} · ${sizeMb}${m.plainHash.slice(0, 8)}${m.sourcePath ? ` · ${m.sourcePath}` : " · 缓存副本"}`;
    meta.title = m.sourcePath || m.fileName;
    info.appendChild(meta);

    const actions = document.createElement("div");
    actions.className = "model-actions";

    if (!m.available) {
      const btnReloc = document.createElement("button");
      btnReloc.type = "button";
      btnReloc.className = "btn-mini";
      btnReloc.textContent = "重新定位";
      btnReloc.addEventListener("click", async () => {
        const res = await bridge.relocateModel(m.id);
        if (res && !res.canceled) {
          renderProfileStore(res);
          showModelFeedback(`已重新定位「${m.alias}」`);
        }
      });
      actions.appendChild(btnReloc);
    } else {
      const btnUse = document.createElement("button");
      btnUse.type = "button";
      btnUse.className = "btn-mini";
      btnUse.textContent = inWorld ? "立即换装" : isBound ? "已选中" : "选用";
      btnUse.addEventListener("click", async () => {
        btnUse.disabled = true;
        try {
          const res = await bridge.selectModel(m.id, inWorld);
          if (!res) return;
          renderProfileStore(res);
          if (inWorld && res.plainHash) {
            const resp = await fetch(bridge.getLocalPlainAvatarUrl(res.plainHash));
            if (resp.ok) {
              const buf = await resp.arrayBuffer();
              await world.setLocalVrm(buf);
              rebuildExpressionDebugSliders();
              const cacheTag = res.uploaded ? "已上传" : "缓存秒传";
              avatarStatus.textContent = `模型：${res.alias || res.fileName} (${cacheTag})`;
              appendSystemMessage(`已切换模型：${res.alias || res.fileName} (${cacheTag})`);
            }
            modelLibraryModal.classList.add("hidden");
          } else {
            showModelFeedback(`已为当前角色绑定模型「${m.alias}」`);
          }
        } catch (err) {
          showModelFeedback(err instanceof Error ? err.message : String(err));
        } finally {
          btnUse.disabled = false;
        }
      });
      actions.appendChild(btnUse);
    }

    const btnRename = document.createElement("button");
    btnRename.type = "button";
    btnRename.className = "btn-mini";
    btnRename.textContent = "别名";
    btnRename.addEventListener("click", () => {
      editingModelId = m.id;
      renderModelLibrary();
    });
    actions.appendChild(btnRename);

    const btnRemove = document.createElement("button");
    btnRemove.type = "button";
    btnRemove.className = "btn-del";
    btnRemove.textContent = "移除";
    btnRemove.title = "仅从模型库列表移除，不删除硬盘上的原文件";
    btnRemove.addEventListener("click", async () => {
      const updated = await bridge.removeModel(m.id);
      if (updated) {
        if (editingModelId === m.id) editingModelId = null;
        renderProfileStore(updated);
        showModelFeedback(`已从列表移除「${m.alias}」（本地原文件已保留）`);
      }
    });
    actions.appendChild(btnRemove);

    card.appendChild(info);
    card.appendChild(actions);
    modelLibraryList.appendChild(card);
  }
}

function openModelLibraryModal(): void {
  world.exitOperationMode();
  editingModelId = null;
  showModelFeedback("");
  modelLibraryModal.classList.remove("hidden");
  renderModelLibrary();
}

// =====================================================================
// Seating & Room Layout HUD Helpers
// =====================================================================

function clientTypeLabel(t: number): string {
  switch (t) {
    case 1:
      return "XR";
    case 2:
      return "Desktop";
    default:
      return "Bot";
  }
}

function renderBotStatus(st: BotRuntimeStatus | null, syncInputs = false): void {
  botStatus = st;
  if (!st) {
    homeBrandIcon.textContent = "VRM";
    homeBrandTitle.textContent = "VRMLanClient";
    document.title = "VRMLanClient";
    homeBotPill.classList.add("hidden");
    btnHomeBotToggle.textContent = "Bot 模式：关";
    btnHomeBotToggle.classList.remove("active");
    botHudBar.classList.add("hidden");
    btnBotDisconnect.classList.add("hidden");
    return;
  }

  const edition = st.edition ?? "";
  const active = st.active;
  const takeover = st.manualTakeover;

  if (edition === "desktop") {
    homeBrandIcon.textContent = "VRM";
    homeBrandTitle.textContent = "VRMLanClient";
    document.title = "VRMLanClient";
    botToolbarDivider.classList.add("hidden");
    homeBotPill.classList.add("hidden");
    btnHomeBotToggle.classList.add("hidden");
    btnOpenBotModal.classList.add("hidden");
  } else if (edition === "bot") {
    homeBrandIcon.textContent = "BOT";
    homeBrandTitle.textContent = "VRMLanBot";
    document.title = "VRMLanBot";
    botToolbarDivider.classList.remove("hidden");
    homeBotPill.classList.remove("hidden");
    homeBotPillText.textContent = `AI Bot · ${st.effectiveListenAddr}`;
    btnHomeBotToggle.classList.add("hidden");
    btnOpenBotModal.classList.remove("hidden");
    btnBotModalToggle.classList.add("hidden");
  } else {
    homeBrandIcon.textContent = "VRM";
    homeBrandTitle.textContent = "VRMLanClient";
    document.title = "VRMLanClient";
    botToolbarDivider.classList.remove("hidden");
    homeBotPill.classList.add("hidden");
    btnHomeBotToggle.classList.remove("hidden");
    btnOpenBotModal.classList.remove("hidden");
    btnBotModalToggle.classList.remove("hidden");
  }

  btnHomeBotToggle.textContent = active ? "Bot 模式：开" : "Bot 模式：关";
  btnHomeBotToggle.classList.toggle("active", active);

  botStatusBanner.classList.toggle("online", active);
  botStatusTitle.textContent = active
    ? `当前端：独立 AI Bot 客户端 (${st.effectiveListenAddr})`
    : "当前窗口：普通玩家模式 (Desktop)";
  botStatusSub.textContent = active
    ? `握手类型 Headless (0) · MCP 端点 ${st.mcpUrl}`
    : "开启后独立读取 bot_config.json 并以 Headless 类型进房";
  btnBotModalToggle.textContent = active ? "关闭当前窗口 Bot 模式" : "开启当前窗口 Bot 模式";
  btnBotModalToggle.classList.toggle("active", active);

  if (syncInputs) {
    botListenAddr.value = st.config.listenAddr;
    botAuthToken.value = st.config.authToken;
    botVmcUdp.checked = st.config.vmcUdpEnabled;
    botVmcAddr.value = st.config.vmcUdpAddr;
    botVmcMode.value = st.config.vmcBlendMode === "full" ? "full" : "upper_body";
    botMuteOutput.checked = st.config.muteOutputAudio;
    botLowPower.checked = st.config.lowPowerRender;
    botAsrEnabled.checked = Boolean(st.config.asrEnabled);
    botAsrBinPath.value = st.config.asrBinPath ?? "";
    botAsrModelDir.value = st.config.asrModelDir ?? "assets/asr/streaming-zipformer-zh-en";
    botAsrVadThreshold.value = String(st.config.asrVadThreshold ?? 0.020);
    botAsrMinSpeechMs.value = String(st.config.asrMinSpeechMs ?? 200);
    botAsrVadMs.value = String(st.config.asrVadSilenceMs ?? 1000);
    botAsrThreads.value = String(st.config.asrNumThreads ?? 2);
    botAsrWsUrl.value = st.config.asrWsUrl ?? "";
  }

  if (st.asr) {
    if (!st.asr.enabled) {
      botAsrStatus.textContent = "未启用";
    } else if (st.asr.lastError) {
      botAsrStatus.textContent = `异常: ${st.asr.lastError}`;
    } else if (st.asr.running) {
      botAsrStatus.textContent = `运行中 [流式] (${st.asr.modelFile || "Zipformer"} · 已转写 ${st.asr.totalCount} 条)`;
    } else {
      botAsrStatus.textContent = "待机中（开启 Bot 后自动拉起）";
    }
  }

  if (active) {
    botHudBar.classList.remove("hidden");
    botHudBar.classList.toggle("takeover", takeover);
    botHudDot.className = takeover ? "status-dot pending" : "status-dot online";
    botHudText.textContent = takeover
      ? `人工接管中 · ${st.effectiveListenAddr}`
      : `AI 托管中 · ${st.effectiveListenAddr}`;
    btnBotTakeover.textContent = takeover ? "恢复 AI 托管" : "人工接管";
  } else {
    botHudBar.classList.add("hidden");
  }
  btnBotDisconnect.classList.toggle("hidden", !active);
  syncBotAsrPanelStatus(st);

  world.setBotModeOptions({
    backgroundTick: active,
    lowPowerRender: active && st.config.lowPowerRender,
  });
  world.setUserInputSuppressed(active && !takeover);
  world.setBotControlActive(active && !takeover);
  world.setBotVmcBlendMode(st.config.vmcBlendMode);
  voice.setOutputMuted(active && st.config.muteOutputAudio);
}

function readBotConfigFromInputs(): Partial<BotConfig> {
  const vadMs = Number.parseInt(botAsrVadMs.value, 10);
  const threads = Number.parseInt(botAsrThreads.value, 10);
  const vadThreshold = Number.parseFloat(botAsrVadThreshold.value);
  const minSpeechMs = Number.parseInt(botAsrMinSpeechMs.value, 10);
  return {
    listenAddr: botListenAddr.value.trim() || "127.0.0.1:25600",
    vmcUdpEnabled: botVmcUdp.checked,
    vmcUdpAddr: botVmcAddr.value.trim() || "127.0.0.1:39539",
    vmcBlendMode: botVmcMode.value === "full" ? "full" : "upper_body",
    muteOutputAudio: botMuteOutput.checked,
    lowPowerRender: botLowPower.checked,
    asrEnabled: botAsrEnabled.checked,
    asrBinPath: botAsrBinPath.value.trim(),
    asrModelDir: botAsrModelDir.value.trim() || "assets/asr/streaming-zipformer-zh-en",
    asrVadThreshold: Number.isFinite(vadThreshold) ? vadThreshold : 0.020,
    asrMinSpeechMs: Number.isFinite(minSpeechMs) ? minSpeechMs : 200,
    asrVadSilenceMs: Number.isFinite(vadMs) ? vadMs : 1000,
    asrNumThreads: Number.isFinite(threads) ? threads : 2,
    asrWsUrl: botAsrWsUrl.value.trim(),
  };
}

async function loadBotStatus(syncInputs = false): Promise<BotRuntimeStatus | null> {
  const st = await bridge.getBotStatus();
  renderBotStatus(st, syncInputs);
  return st;
}

function isNoInWorldModalOpen(): boolean {
  return (
    modelLibraryModal.classList.contains("hidden") &&
    roomCreateModal.classList.contains("hidden") &&
    profileModal.classList.contains("hidden") &&
    confirmModal.classList.contains("hidden") &&
    botModal.classList.contains("hidden")
  );
}

function defaultPointerHintText(menuOpen: boolean): string {
  if (menuOpen) {
    return "菜单已展开 · 按 T 聊天 · 按 ESC 或点击画面进入操作 · 按 Tab 查看玩家列表";
  }
  const lookHint = pointerLockSupported ? "点击画面锁定视角" : "按住鼠标拖拽旋转视角";
  return `按 T 聊天 · 按 ESC 打开菜单 · 按 Tab 查看玩家列表 · ${lookHint} · 按 F / F5 切换视角`;
}

function openQuickChat(): void {
  if (!homeOverlay.classList.contains("hidden") || !isNoInWorldModalOpen()) return;
  if (!hudMenuOpen && world.isOperationActive) {
    chatReturnToOperation = true;
  }
  chatInputOpen = true;
  chatForm.classList.add("hud-open");
  document.body.classList.remove("operation-mode");
  crosshair.classList.add("hidden");
  pointerHint.classList.remove("hint-hidden");
  pointerHint.textContent = "聊天输入中 · 按 Enter 发送 · 按 ESC 取消";
  world.exitOperationMode();
  chatInput.focus();
  window.requestAnimationFrame(() => {
    if (chatInputOpen && homeOverlay.classList.contains("hidden")) {
      chatInput.focus();
    }
  });
}

function closeQuickChat(restoreOperation: boolean, waitForEscapeRelease = false): void {
  const shouldRestore = restoreOperation && chatReturnToOperation;
  chatInputOpen = false;
  chatReturnToOperation = false;
  if (document.activeElement === chatInput) {
    chatInput.blur();
  }
  chatForm.classList.toggle("hud-open", hudMenuOpen);
  pointerHint.textContent = defaultPointerHintText(hudMenuOpen);
  if (
    shouldRestore &&
    !hudMenuOpen &&
    homeOverlay.classList.contains("hidden") &&
    (!botStatus?.active || botStatus.manualTakeover)
  ) {
    void world.enterOperationMode(undefined, waitForEscapeRelease);
  }
}

function setHudMenuOpen(open: boolean): void {
  hudMenuOpen = open;
  if (!open) {
    chatInputOpen = false;
    chatReturnToOperation = false;
  }
  hudTopCenter.classList.toggle("hud-open", open);
  hudTopRight.classList.toggle("hud-open", open);
  hudBottomRight.classList.toggle("hud-open", open);
  chatForm.classList.toggle("hud-open", open || chatInputOpen);
  botHudBar.classList.toggle("menu-offset", open);
  btnBotDisconnect.classList.toggle("menu-hidden", open);
  botAsrPanel.classList.toggle("menu-hidden", open);

  if (!open) {
    exprDebugPanel.classList.remove("hud-open");
    btnExprDebugToggle.classList.remove("active");
    if (document.activeElement === chatInput) {
      chatInput.blur();
    }
  }
  if (!chatInputOpen) {
    pointerHint.textContent = defaultPointerHintText(open);
  }
}

function renderPlayerListOverlay(): void {
  const layoutLabel = getRoomLayoutLabel(currentRoomInfo.layoutType);
  const maxPlayers = Math.max(1, currentRoomInfo.maxPlayers ?? 7);

  const list: Array<RoomPlayerEntry & { isSelf: boolean }> = [
    {
      playerId: myPlayerId,
      uuid: myFullUuid,
      name: myDisplayName || "Me",
      clientType: botStatus?.active ? 0 : 2,
      seatIndex: mySeatIndex,
      isAdmin: myIsAdmin,
      isSelf: true,
    },
    ...Array.from(playerSeatMap.values()).map((p) => ({ ...p, isSelf: false })),
  ];
  list.sort((a, b) => (a.seatIndex - b.seatIndex) || (a.playerId - b.playerId));

  playerListTitle.textContent = `${currentRoomInfo.name} #${currentRoomInfo.roomId} · ${layoutLabel}`;
  playerListSub.textContent = `在线 ${list.length} / ${maxPlayers} 人`;
  playerListBody.innerHTML = "";

  for (const p of list) {
    const row = document.createElement("div");
    row.className = `player-list-row${p.isSelf ? " me" : ""}`;

    const left = document.createElement("div");
    left.className = "player-list-left";

    const seatChip = document.createElement("span");
    seatChip.className = "player-seat-chip";
    seatChip.textContent = p.seatIndex > 0 ? `#${p.seatIndex}` : "-";
    left.appendChild(seatChip);

    const nameEl = document.createElement("span");
    nameEl.className = "player-list-name";
    nameEl.textContent = p.isSelf ? `${p.name} (我)` : p.name;
    left.appendChild(nameEl);

    if (p.isAdmin) {
      const admChip = document.createElement("span");
      admChip.className = "player-admin-chip";
      admChip.textContent = "管理员";
      left.appendChild(admChip);
    }

    const right = document.createElement("div");
    right.className = "player-list-right";
    const shortId = p.uuid ? p.uuid.slice(0, 8) : `#${p.playerId}`;
    right.textContent = `${shortId} · ${clientTypeLabel(p.clientType)}`;

    row.appendChild(left);
    row.appendChild(right);
    playerListBody.appendChild(row);
  }
}

function renderSeatingHUD(): void {
  const layout = normalizeRoomLayout(currentRoomInfo.layoutType);
  const roundRadius = normalizeRoundRadius(currentRoomInfo.roundRadius);
  const maxSeats = Math.max(1, currentRoomInfo.maxPlayers ?? 7);

  hudRoom.textContent = `${currentRoomInfo.name} #${currentRoomInfo.roomId}`;
  btnLayoutRound.classList.toggle("active", layout === 0);
  btnLayoutSide.classList.toggle("active", layout === 1);
  btnLayoutRound.disabled = !myIsAdmin;
  btnLayoutSide.disabled = !myIsAdmin;
  const segEl = btnLayoutRound.parentElement;
  if (segEl) {
    segEl.title = myIsAdmin ? "切换当前房间的全员座位排列布局" : "仅管理员可修改房间座位排布";
  }
  seatRadiusRow.classList.toggle("hidden", layout !== 0);
  seatRadiusRange.value = String(roundRadius);
  seatRadiusValue.textContent = `${roundRadius.toFixed(2)}m`;
  seatRadiusRange.disabled = !myIsAdmin;
  btnSeatRadiusReset.disabled = !myIsAdmin;
  seatRadiusRow.title = myIsAdmin
    ? "拖动调节环形座位半径 (0.6~5.0m)"
    : "仅管理员可修改房间环形座位半径";

  const occupiedByOthers = new Map<number, string>();
  for (const info of playerSeatMap.values()) {
    if (info.seatIndex > 0) {
      occupiedByOthers.set(info.seatIndex, info.name);
    }
  }

  seatGrid.innerHTML = "";
  const totalShown = Math.min(28, Math.max(maxSeats, mySeatIndex));
  for (let seat = 1; seat <= totalShown; seat++) {
    const btn = document.createElement("button");
    btn.type = "button";
    const otherName = occupiedByOthers.get(seat);
    if (seat === mySeatIndex) {
      btn.className = "seat-btn mine";
      btn.textContent = `#${seat} (我)`;
      btn.title = `当前座位 #${seat}`;
    } else if (otherName) {
      btn.className = "seat-btn occupied";
      btn.textContent = `#${seat} ${otherName}`;
      btn.title = `座位 #${seat} 已被「${otherName}」占用`;
      btn.disabled = true;
    } else {
      btn.className = "seat-btn empty";
      btn.textContent = `#${seat}`;
      btn.title = `点击移动到空座 #${seat}`;
      btn.addEventListener("click", () => {
        void bridge.selectSeat(seat);
      });
    }
    seatGrid.appendChild(btn);
  }

  world.setRoomSeatingGuides(layout, totalShown, mySeatIndex, occupiedByOthers, roundRadius);
  renderMembersHUD();
  if (tabListOpen) {
    renderPlayerListOverlay();
  }
}

function renderMembersHUD(): void {
  const list: Array<RoomPlayerEntry & { isSelf: boolean }> =
    myPlayerId > 0
      ? [
          {
            playerId: myPlayerId,
            uuid: myFullUuid,
            name: myDisplayName || "Me",
            clientType: botStatus?.active ? 0 : 2,
            seatIndex: mySeatIndex,
            isAdmin: myIsAdmin,
            isSelf: true,
          },
          ...Array.from(playerSeatMap.values()).map((p) => ({ ...p, isSelf: false })),
        ]
      : [];
  list.sort((a, b) => (a.seatIndex - b.seatIndex) || (a.playerId - b.playerId));

  membersPanelCount.textContent = `${list.length} 人`;
  membersHudList.innerHTML = "";

  for (const p of list) {
    const row = document.createElement("div");
    row.className = "members-hud-row";

    const meta = document.createElement("div");
    meta.className = "members-hud-meta";

    const nameEl = document.createElement("span");
    nameEl.className = "members-hud-name";
    nameEl.textContent = p.isSelf ? `${p.name} (我)` : p.name;
    meta.appendChild(nameEl);

    const kindEl = document.createElement("span");
    kindEl.className = "members-hud-kind";
    kindEl.textContent = `${p.seatIndex > 0 ? `#${p.seatIndex} ` : ""}${clientTypeLabel(p.clientType)}`;
    meta.appendChild(kindEl);

    if (p.isAdmin) {
      const admChip = document.createElement("span");
      admChip.className = "player-admin-chip";
      admChip.textContent = "管理";
      meta.appendChild(admChip);
    }
    row.appendChild(meta);

    if (myIsAdmin && !p.isSelf) {
      const actionBtn = document.createElement("button");
      actionBtn.type = "button";
      actionBtn.className = "btn-mini";
      actionBtn.textContent = p.isAdmin ? "取消管理" : "设为管理员";
      actionBtn.title = p.isAdmin ? `取消「${p.name}」的管理员权限` : `授予「${p.name}」管理员权限`;
      actionBtn.addEventListener("click", () => {
        void bridge.updatePlayerRole(p.playerId, p.uuid, !p.isAdmin);
      });
      row.appendChild(actionBtn);
    }

    membersHudList.appendChild(row);
  }
}

function renderWorldHUD(): void {
  const worldType = normalizeRoomWorldType(currentRoomInfo.worldType);
  btnWorldDefault.classList.toggle("active", worldType === WORLD_TYPE_DEFAULT);
  btnWorldXr.classList.toggle("active", worldType === WORLD_TYPE_XR);
  btnWorldUsd.classList.toggle("active", worldType === WORLD_TYPE_USD);

  btnWorldDefault.disabled = !myIsAdmin;
  btnWorldXr.disabled = !myIsAdmin;
  btnWorldUsd.disabled = !myIsAdmin;
  worldTypeSegmented.title = myIsAdmin ? "切换当前房间的世界类型" : "仅管理员可修改房间世界类型";

  chkWorldSubscribe.checked = worldSubscribed;
  chkXrLabels.checked = xrLabelsVisible;
  chkXrWireframe.checked = xrMeshWireframe;

  if (worldType === WORLD_TYPE_XR) {
    const ownerName = currentRoomInfo.worldOwnerPlayerId
      ? `接管者：${currentRoomInfo.worldOwnerName || `玩家 #${currentRoomInfo.worldOwnerPlayerId}`}`
      : "已保留快照 · 暂无接管者";
    worldStatusText.textContent = `XR 网格模式 · ${ownerName} · ${xrPlaneCount} 个网格块`;
  } else if (worldType === WORLD_TYPE_USD) {
    worldStatusText.textContent = currentRoomInfo.worldAssetHash
      ? `USD 预留模式 · 资产 ${currentRoomInfo.worldAssetHash.slice(0, 8)}`
      : "USD 预留模式（暂未加载资产）";
  } else {
    worldStatusText.textContent = "默认虚拟场景";
  }
}

function triggerResetToSeat(): void {
  if (!homeOverlay.classList.contains("hidden")) return;
  const seat = world.resetToAssignedSeat();
  appendSystemMessage(`已重置到座位 #${seat} 坐标与视角`);
}

// =====================================================================
// Connection & Session Lifecycle
// =====================================================================

async function connectToServer(
  addr: string,
  password: string,
  displayLabel?: string,
  errEl?: HTMLElement,
  roomId?: number
): Promise<boolean> {
  if (isConnecting) return false;
  const active = mySavedProfile;
  const name = (active?.name || inputName.value || "Player").trim();
  const uuid = (active?.uuid || inputUuid.value || "").trim();
  if (!name || !addr) {
    showHomeBanner("请先选择有效玩家角色与服务器地址", true);
    return false;
  }

  isConnecting = true;
  renderSavedServers();
  showHomeBanner(`正在连接到 ${displayLabel || addr}...`);
  try {
    await voice.resumeAudioContext();
    const welcome = await bridge.connect(addr, name, password, uuid, roomId);
    myPlayerId = welcome.playerId;
    chatLog.innerHTML = "";
    resetAvatarHud();
    resetVoiceHud();
    world.setSessionActive(true, name, welcome.playerId);
    world.setCameraMode(savedCameraMode, false);
    syncCameraModeUi(savedCameraMode);

    currentRoomInfo = welcome.room;
    mySeatIndex = welcome.seatIndex || 1;
    myIsAdmin = Boolean(welcome.isAdmin);
    playerSeatMap.clear();

    for (const p of welcome.players) {
      const url = p.avatarHash
        ? bridge.getAvatarUrl(p.avatarHash, p.avatarEncrypted, p.avatarIv)
        : undefined;
      world.upsertRemotePlayer(p, url);
      playerSeatMap.set(p.playerId, {
        playerId: p.playerId,
        uuid: p.uuid || "",
        name: p.name,
        clientType: p.clientType,
        seatIndex: p.seatIndex || 0,
        isAdmin: Boolean(p.isAdmin),
      });
    }

    myDisplayName = name;
    myFullUuid = welcome.uuid || uuid;
    hudRtt.textContent = "-- ms";
    updateOnlineCount();

    world.applySeatPose(mySeatIndex, welcome.spawnTransform, true);
    world.setWorldType(normalizeRoomWorldType(welcome.room.worldType));
    xrPlaneCount = world.getXRPlaneCount();
    renderSeatingHUD();
    renderWorldHUD();
    if (worldSubscribed) {
      void bridge.setWorldSubscribed(true);
    }

    appendSystemMessage(
      `已进入 ${welcome.room.name}（${getRoomLayoutLabel(welcome.room.layoutType)} · 座位 #${mySeatIndex}${myIsAdmin ? " · 管理员" : ""} · ${welcome.encrypted ? "X25519 + AES-256-GCM 加密中" : "明文模式"}）`
    );

    hideAllModals();
    showHomeBanner("");
    homeOverlay.classList.add("hidden");
    hud.classList.remove("hidden");
    if (document.activeElement instanceof HTMLElement) {
      document.activeElement.blur();
    }
    setHudMenuOpen(false);
    tabListOpen = false;
    playerListOverlay.classList.remove("hud-open");
    if (!botStatus?.active || botStatus.manualTakeover) {
      void world.enterOperationMode();
    }
    void refreshRoomsList(welcome.room.roomId);
    void refreshMicDevices(true);
    void autoRestoreSavedAvatar();
    return true;
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    if (errEl) {
      errEl.textContent = msg;
      errEl.classList.remove("hidden");
    } else if (/password|密码/i.test(msg)) {
      showHomeBanner("");
      openPasswordModal(addr, displayLabel || addr, msg);
    } else {
      showHomeBanner(`连接失败：${msg}`, true);
    }
    return false;
  } finally {
    isConnecting = false;
    renderSavedServers();
  }
}

async function loadHomeData(): Promise<void> {
  const store = await bridge.getProfiles();
  if (store) {
    renderProfileStore(store);
  }
  await Promise.all([refreshEmbeddedServerStatus(true), loadBotStatus(true)]);
  void pingAllSavedServers();
  void scanLanWorlds();

  if (!autoConnectAttempted && botStatus?.autoConnect?.serverAddr && homeOverlay.classList.contains("hidden") === false) {
    autoConnectAttempted = true;
    const ac = botStatus.autoConnect;
    void connectToServer(ac.serverAddr, ac.password ?? "", ac.serverAddr, undefined, ac.roomId);
  }
}

window.setInterval(() => {
  if (!homeOverlay.classList.contains("hidden") && lastEmbeddedStatus?.running) {
    void refreshEmbeddedServerStatus(false);
  }
}, 2000);

function scheduleProfileAutoSave(): void {
  if (!mySavedProfile) return;
  if (autoSaveTimer !== null) {
    clearTimeout(autoSaveTimer);
  }
  const targetUuid = mySavedProfile.uuid;
  autoSaveTimer = window.setTimeout(async () => {
    autoSaveTimer = null;
    const name = inputName.value.trim();
    if (!name) return;
    const updated = await bridge.updateProfile(targetUuid, { name });
    if (updated) {
      renderProfileStore(updated, true);
      flashSavedBadge("已自动保存");
    }
  }, 260);
}

function formatTime(ts?: number): string {
  const d = ts ? new Date(ts) : new Date();
  return d.toTimeString().slice(0, 8);
}

const MAX_ASR_LOG_LINES = 80;
const asrLivePartials = new Map<number, { name: string; text: string; updatedAt: number; timer: number }>();
let asrLocalCount = 0;
let asrRmsResetTimer: number | null = null;

function resetAsrRmsMeter(): void {
  if (asrRmsResetTimer !== null) {
    window.clearTimeout(asrRmsResetTimer);
    asrRmsResetTimer = null;
  }
  const thresh = botStatus?.config?.asrVadThreshold ?? 0.020;
  botAsrRmsLabel.textContent = `待机 · 阈值 ${thresh.toFixed(3)}`;
  botAsrRmsLabel.classList.remove("voiced");
  botAsrRmsBar.style.width = "0%";
  botAsrRmsBar.classList.remove("voiced");
}

function updateAsrRmsMeter(ev: BotAsrRmsEvent): void {
  const thresh = ev.threshold > 0 ? ev.threshold : (botStatus?.config?.asrVadThreshold ?? 0.020);
  const who = ev.name || `Player #${ev.playerId}`;
  botAsrRmsLabel.textContent = `${who} RMS ${ev.rms.toFixed(3)} / ${thresh.toFixed(3)}`;
  botAsrRmsLabel.classList.toggle("voiced", ev.voiced);
  const pct = Math.min(100, Math.round(ev.rms * 550));
  botAsrRmsBar.style.width = `${pct}%`;
  botAsrRmsBar.classList.toggle("voiced", ev.voiced);

  if (asrRmsResetTimer !== null) {
    window.clearTimeout(asrRmsResetTimer);
  }
  asrRmsResetTimer = window.setTimeout(() => {
    asrRmsResetTimer = null;
    resetAsrRmsMeter();
  }, 1500);
}

function syncBotAsrPanelStatus(st: BotRuntimeStatus | null): void {
  const active = Boolean(st?.active);
  botAsrPanel.classList.toggle("hidden", !active);
  if (!active) return;

  const asr = st?.asr;
  botAsrBadge.classList.remove("error");
  botAsrBadge.removeAttribute("title");
  if (asrRmsResetTimer === null) {
    resetAsrRmsMeter();
  }

  if (!asr?.enabled) {
    asrLocalCount = 0;
    botAsrDot.className = "status-dot offline";
    botAsrBadge.textContent = "未启用";
    botAsrEmpty.textContent = "请在主页「Bot 与 MCP 设置」开启本地流式 ASR";
    return;
  }
  asrLocalCount = Math.max(asrLocalCount, asr.totalCount ?? 0);
  if (asr.lastError) {
    botAsrDot.className = "status-dot offline";
    botAsrBadge.classList.add("error");
    botAsrBadge.textContent = "异常";
    botAsrBadge.title = asr.lastError;
    botAsrEmpty.textContent = `ASR 异常: ${asr.lastError}`;
    return;
  }
  if (asr.running) {
    botAsrDot.className = "status-dot online";
    botAsrBadge.textContent = `流式 · ${asrLocalCount} 条`;
    botAsrEmpty.textContent = "等待玩家语音转写...";
    return;
  }
  botAsrDot.className = "status-dot pending";
  botAsrBadge.textContent = "待机";
  botAsrEmpty.textContent = "ASR 正在准备中...";
}

function renderAsrLivePartials(): void {
  botAsrLiveList.innerHTML = "";
  if (asrLivePartials.size === 0) {
    botAsrLiveList.classList.add("hidden");
    return;
  }
  const entries = Array.from(asrLivePartials.entries()).sort((a, b) => a[1].updatedAt - b[1].updatedAt);
  for (const [, entry] of entries) {
    const line = document.createElement("div");
    line.className = "asr-live-line";
    const tag = document.createElement("span");
    tag.className = "asr-live-tag";
    tag.textContent = "识别中";
    const strong = document.createElement("strong");
    strong.textContent = `${entry.name}: `;
    line.appendChild(tag);
    line.appendChild(strong);
    line.appendChild(document.createTextNode(entry.text));
    botAsrLiveList.appendChild(line);
  }
  botAsrLiveList.classList.remove("hidden");
}

function clearAsrLivePartials(): void {
  for (const entry of asrLivePartials.values()) {
    window.clearTimeout(entry.timer);
  }
  asrLivePartials.clear();
  renderAsrLivePartials();
}

function upsertAsrPartial(p: BotVoicePartial): void {
  const text = (p.text || "").trim();
  if (!text) return;
  const prev = asrLivePartials.get(p.playerId);
  if (prev) {
    window.clearTimeout(prev.timer);
  }
  const timer = window.setTimeout(() => {
    asrLivePartials.delete(p.playerId);
    renderAsrLivePartials();
  }, 5000);
  asrLivePartials.set(p.playerId, {
    name: p.name || `Player #${p.playerId}`,
    text,
    updatedAt: p.timestamp || Date.now(),
    timer,
  });
  renderAsrLivePartials();
}

function appendAsrTranscript(tr: BotVoiceTranscript): void {
  const prev = asrLivePartials.get(tr.playerId);
  if (prev) {
    window.clearTimeout(prev.timer);
    asrLivePartials.delete(tr.playerId);
    renderAsrLivePartials();
  }
  const text = (tr.text || "").trim();
  if (!text) return;

  const nearBottom =
    botAsrLogList.scrollHeight - botAsrLogList.clientHeight - botAsrLogList.scrollTop < 24;

  botAsrEmpty.classList.add("hidden");
  const row = document.createElement("div");
  row.className = "asr-log-line";
  const timeSpan = document.createElement("span");
  timeSpan.className = "chat-time";
  timeSpan.textContent = formatTime(tr.endedAt || tr.startedAt);
  const strong = document.createElement("strong");
  strong.textContent = `${tr.name || `Player #${tr.playerId}`}: `;
  row.appendChild(timeSpan);
  row.appendChild(strong);
  row.appendChild(document.createTextNode(text));

  if (tr.durationMs > 0) {
    const dur = document.createElement("span");
    dur.className = "asr-log-dur";
    dur.textContent = `(${(tr.durationMs / 1000).toFixed(1)}s)`;
    row.appendChild(dur);
  }
  botAsrLogList.appendChild(row);

  while (botAsrLogList.children.length > MAX_ASR_LOG_LINES + 1) {
    const first = botAsrLogList.firstElementChild;
    if (!first || first === botAsrEmpty) {
      const next = botAsrEmpty.nextElementSibling;
      if (next) next.remove();
      else break;
    } else {
      first.remove();
    }
  }

  asrLocalCount += 1;
  if (botStatus?.asr?.running && !botStatus.asr.lastError) {
    botAsrBadge.textContent = `流式 · ${asrLocalCount} 条`;
  }
  if (nearBottom) {
    botAsrLogList.scrollTop = botAsrLogList.scrollHeight;
  }
}

function clearAsrLog(): void {
  clearAsrLivePartials();
  for (const child of Array.from(botAsrLogList.children)) {
    if (child !== botAsrEmpty) {
      child.remove();
    }
  }
  botAsrEmpty.classList.remove("hidden");
}

function appendSystemMessage(text: string): void {
  const div = document.createElement("div");
  div.className = "chat-line sys";
  div.textContent = `[系统] ${text}`;
  chatLog.appendChild(div);
  chatLog.scrollTop = chatLog.scrollHeight;
}

function appendChatMessage(name: string, text: string, timestamp?: number): void {
  const div = document.createElement("div");
  div.className = "chat-line";
  const timeSpan = document.createElement("span");
  timeSpan.className = "chat-time";
  timeSpan.textContent = formatTime(timestamp);
  const strong = document.createElement("strong");
  strong.textContent = `${name}: `;
  div.appendChild(timeSpan);
  div.appendChild(strong);
  div.appendChild(document.createTextNode(text));
  chatLog.appendChild(div);
  chatLog.scrollTop = chatLog.scrollHeight;
}

function updateOnlineCount(): void {
  hudCount.textContent = `在线 ${world.getRemoteCount() + 1}`;
}

function resetAvatarHud(): void {
  avatarStatus.textContent = "当前模型：默认占位体";
  vmcStatus.textContent = "VMC：等待导入 VRM";
  vrmaControls.classList.add("hidden");
  btnVrmaPause.textContent = "暂停动画";
  exprDebugPanel.classList.remove("hud-open");
  btnExprDebugToggle.classList.remove("active");
  rebuildExpressionDebugSliders();
}

function rebuildExpressionDebugSliders(): void {
  exprSlidersContainer.innerHTML = "";
  exprSliderEls.clear();

  if (!world.hasLocalVrm) {
    const empty = document.createElement("div");
    empty.className = "expr-empty";
    empty.textContent = "请先导入 VRM 模型以显示表情组";
    exprSlidersContainer.appendChild(empty);
    return;
  }

  const { presets, custom } = world.getLocalExpressions();
  if (presets.length === 0 && custom.length === 0) {
    const empty = document.createElement("div");
    empty.className = "expr-empty";
    empty.textContent = "当前 VRM 模型未定义任何表情组";
    exprSlidersContainer.appendChild(empty);
    return;
  }

  const addGroup = (title: string, names: string[]) => {
    if (names.length === 0) return;
    const label = document.createElement("div");
    label.className = "expr-group-label";
    label.textContent = title;
    exprSlidersContainer.appendChild(label);

    for (const name of names) {
      const bindCount = world.getLocalExpressionBindCount(name);
      const row = document.createElement("div");
      row.className = bindCount > 0 ? "expr-slider-row" : "expr-slider-row unbound";

      const nameSpan = document.createElement("span");
      nameSpan.className = "expr-name";
      nameSpan.textContent = name;
      nameSpan.title = bindCount > 0 ? `${name} (${bindCount} 个绑定)` : `${name} (模型未绑定形态键)`;

      const input = document.createElement("input");
      input.type = "range";
      input.min = "0";
      input.max = "1";
      input.step = "0.01";
      const curVal = world.getLocalExpressionValue(name);
      input.value = curVal.toFixed(2);

      const valSpan = document.createElement("span");
      valSpan.className = "expr-val";
      valSpan.textContent = curVal.toFixed(2);

      const entry = { input, valSpan, dragging: false };
      exprSliderEls.set(name, entry);

      input.addEventListener("pointerdown", () => {
        entry.dragging = true;
      });
      input.addEventListener("input", () => {
        const v = Number(input.value);
        valSpan.textContent = v.toFixed(2);
        world.setLocalManualExpression(name, v);
      });

      row.appendChild(nameSpan);
      row.appendChild(input);
      row.appendChild(valSpan);
      exprSlidersContainer.appendChild(row);
    }
  };

  addGroup(`预设表情 (${presets.length})`, presets);
  addGroup(`自定义表情 (${custom.length})`, custom);

  world.setLocalLipSyncEnabled(chkLipSyncEnable.checked);
  world.setLocalAutoBlinkEnabled(chkAutoBlinkEnable.checked);
  world.setLocalLipGain(Number(sliderLipGain.value));
}

function updateExpressionDebugTelemetry(): void {
  if (!exprDebugPanel.classList.contains("hud-open")) return;

  if (!voice.isMicActive) {
    dbgMicState.textContent = "未开麦";
  } else if (voice.isMuted) {
    dbgMicState.textContent = "已静音";
  } else if (lastLiveMicTx) {
    dbgMicState.textContent = "说话触发中";
  } else {
    dbgMicState.textContent = voice.voiceMode === "ptt" ? "等待按 V" : "VAD 待机";
  }

  dbgRawRms.textContent = lastLiveMicRms.toFixed(4);
  dbgVadHangover.textContent = String(voice.vadHangoverRemaining);

  const lip = world.getLocalLipSyncDebug();
  if (lip) {
    dbgLipTarget.textContent = lip.targetLevel.toFixed(2);
    dbgLipCurrent.textContent = lip.currentLevel.toFixed(2);
    dbgLipBar.style.width = `${Math.min(100, Math.round(lip.currentLevel * 100))}%`;
  } else {
    dbgLipTarget.textContent = "0.00";
    dbgLipCurrent.textContent = "0.00";
    dbgLipBar.style.width = "0%";
  }

  for (const [name, entry] of exprSliderEls.entries()) {
    if (entry.dragging) continue;
    const v = world.getLocalExpressionValue(name);
    entry.input.value = v.toFixed(2);
    entry.valSpan.textContent = v.toFixed(2);
  }
}

const clearExprSliderDragging = () => {
  for (const entry of exprSliderEls.values()) {
    entry.dragging = false;
  }
};
window.addEventListener("pointerup", clearExprSliderDragging);
window.addEventListener("pointercancel", clearExprSliderDragging);

window.setInterval(updateExpressionDebugTelemetry, 60);

function resetVoiceHud(): void {
  voice.stopMic();
  voice.setMuted(false);
  lastLiveMicRms = 0;
  lastLiveMicTx = false;
  btnMicToggle.textContent = "开启麦克风";
  btnMicToggle.classList.remove("active");
  btnMicMute.disabled = true;
  btnMicMute.textContent = "静音";
  btnMicMute.classList.remove("muted");
  micMeterFill.style.width = "0%";
  voiceStatus.textContent = "语音：未开启（3D 空间接收已就绪）";
  voiceStatus.classList.remove("tx");
}

function showHome(errText?: string): void {
  myPlayerId = 0;
  myIsAdmin = false;
  xrPlaneCount = 0;
  playerSeatMap.clear();
  currentRoomInfo = { roomId: 0, name: "Public Lobby", layoutType: 0, worldType: 0, maxPlayers: 7 };
  document.body.classList.remove("operation-mode");
  setHudMenuOpen(false);
  clearAsrLivePartials();
  resetAsrRmsMeter();
  tabListOpen = false;
  playerListOverlay.classList.remove("hud-open");
  resetVoiceHud();
  world.setSessionActive(false);
  renderWorldHUD();
  renderMembersHUD();
  resetAvatarHud();
  hideAllModals();
  hud.classList.add("hidden");
  homeOverlay.classList.remove("hidden");
  if (errText) {
    showHomeBanner(errText, true);
  } else {
    showHomeBanner("");
  }
  void loadHomeData();
}

const bridge = new BridgeClient({
  onPlayerJoin(p) {
    const url = p.avatarHash
      ? bridge.getAvatarUrl(p.avatarHash, p.avatarEncrypted, p.avatarIv)
      : undefined;
    world.upsertRemotePlayer(p, url);
    playerSeatMap.set(p.playerId, {
      playerId: p.playerId,
      uuid: p.uuid || "",
      name: p.name,
      clientType: p.clientType,
      seatIndex: p.seatIndex || 0,
      isAdmin: Boolean(p.isAdmin),
    });
    renderSeatingHUD();
    updateOnlineCount();
    appendSystemMessage(`${p.name} (#${p.playerId}) 加入了房间${p.seatIndex ? ` · 座位 #${p.seatIndex}` : ""}`);
  },
  onPlayerLeave(playerId, reason) {
    world.removeRemotePlayer(playerId);
    if (playerSeatMap.delete(playerId)) {
      renderSeatingHUD();
    }
    updateOnlineCount();
    appendSystemMessage(`玩家 #${playerId} 离开了房间 (${reason})`);
  },
  onAvatarUpdated(ev) {
    if (ev.playerId === myPlayerId || !ev.avatarHash) return;
    const url = bridge.getAvatarUrl(ev.avatarHash, ev.encrypted, ev.iv);
    void world.loadRemoteAvatar(ev.playerId, ev.avatarHash, url);
    appendSystemMessage(
      `玩家 #${ev.playerId} 切换了 VRM 模型 (${ev.avatarHash.slice(0, 8)}${ev.encrypted ? " 🔒" : ""})`
    );
  },
  onRoomSwitched(ev) {
    world.clearRemotePlayers();
    currentRoomInfo = ev.room;
    mySeatIndex = ev.seatIndex || 1;
    playerSeatMap.clear();
    for (const p of ev.players) {
      const url = p.avatarHash
        ? bridge.getAvatarUrl(p.avatarHash, p.avatarEncrypted, p.avatarIv)
        : undefined;
      world.upsertRemotePlayer(p, url);
      playerSeatMap.set(p.playerId, {
        playerId: p.playerId,
        uuid: p.uuid || "",
        name: p.name,
        clientType: p.clientType,
        seatIndex: p.seatIndex || 0,
        isAdmin: Boolean(p.isAdmin),
      });
    }
    updateOnlineCount();
    world.applySeatPose(mySeatIndex, ev.spawnTransform, true);
    world.setWorldType(normalizeRoomWorldType(ev.room.worldType));
    xrPlaneCount = world.getXRPlaneCount();
    renderSeatingHUD();
    renderWorldHUD();
    if (worldSubscribed) {
      void bridge.setWorldSubscribed(true);
    }
    void refreshRoomsList(ev.room.roomId);
    appendSystemMessage(
      `已切换至房间 #${ev.room.roomId} · ${ev.room.name}（${getRoomLayoutLabel(ev.room.layoutType)} · 座位 #${mySeatIndex}）`
    );
    if (world.hasLocalVrm) {
      void bridge.restoreSavedAvatar();
    }
  },
  onSeatUpdated(ev) {
    if (ev.playerId === myPlayerId) {
      mySeatIndex = ev.seatIndex;
      world.applySeatPose(ev.seatIndex, ev.transform, true);
      renderSeatingHUD();
      appendSystemMessage(`已调整到座位 #${ev.seatIndex}`);
      return;
    }
    const prev = playerSeatMap.get(ev.playerId);
    playerSeatMap.set(ev.playerId, {
      playerId: ev.playerId,
      uuid: prev?.uuid || "",
      name: prev?.name || `玩家 #${ev.playerId}`,
      clientType: prev?.clientType ?? 2,
      seatIndex: ev.seatIndex,
      isAdmin: prev?.isAdmin ?? false,
    });
    world.snapRemoteToSeat(ev.playerId, ev.transform);
    renderSeatingHUD();
    appendSystemMessage(`${prev?.name || `玩家 #${ev.playerId}`} 调整到了座位 #${ev.seatIndex}`);
  },
  onRoomLayoutUpdated(ev) {
    currentRoomInfo.layoutType = ev.layoutType;
    if (typeof ev.roundRadius === "number" && ev.roundRadius > 0) {
      currentRoomInfo.roundRadius = ev.roundRadius;
    }
    const label = getRoomLayoutLabel(ev.layoutType);
    const radiusSuffix =
      normalizeRoomLayout(ev.layoutType) === 0
        ? ` · 半径 ${normalizeRoundRadius(currentRoomInfo.roundRadius).toFixed(2)}m`
        : "";
    for (const s of ev.seats) {
      if (s.playerId === myPlayerId) {
        mySeatIndex = s.seatIndex;
        world.applySeatPose(s.seatIndex, s.transform, true);
      } else {
        const prev = playerSeatMap.get(s.playerId);
        playerSeatMap.set(s.playerId, {
          playerId: s.playerId,
          uuid: prev?.uuid || "",
          name: prev?.name || `玩家 #${s.playerId}`,
          clientType: prev?.clientType ?? 2,
          seatIndex: s.seatIndex,
          isAdmin: prev?.isAdmin ?? false,
        });
        world.snapRemoteToSeat(s.playerId, s.transform);
      }
    }
    renderSeatingHUD();
    appendSystemMessage(`房间座位布局已切换为「${label}${radiusSuffix}」，全员已按新布局归位`);
  },
  onRoomWorldUpdated(ev) {
    currentRoomInfo.worldType = ev.worldType;
    currentRoomInfo.worldOwnerPlayerId = ev.worldOwnerPlayerId;
    currentRoomInfo.worldOwnerName = ev.worldOwnerName;
    currentRoomInfo.worldAssetHash = ev.worldAssetHash;

    const wt = normalizeRoomWorldType(ev.worldType);
    world.setWorldType(wt);
    xrPlaneCount = world.getXRItemCount();

    if (ev.seats && ev.seats.length > 0) {
      for (const s of ev.seats) {
        if (s.playerId === myPlayerId) {
          mySeatIndex = s.seatIndex;
          world.applySeatPose(s.seatIndex, s.transform, true);
        } else {
          const prev = playerSeatMap.get(s.playerId);
          playerSeatMap.set(s.playerId, {
            playerId: s.playerId,
            uuid: prev?.uuid || "",
            name: prev?.name || `玩家 #${s.playerId}`,
            clientType: prev?.clientType ?? 2,
            seatIndex: s.seatIndex,
            isAdmin: prev?.isAdmin ?? false,
          });
          world.snapRemoteToSeat(s.playerId, s.transform);
        }
      }
      renderSeatingHUD();
      appendSystemMessage("XR 管理员已重置世界坐标，全员已按新原点归位");
    } else if (wt === WORLD_TYPE_XR) {
      const ownerMsg = ev.worldOwnerPlayerId
        ? `${ev.worldOwnerName || `玩家 #${ev.worldOwnerPlayerId}`} 正在接管扫描上传`
        : "接管者已释放，保留当前 XR 网格快照";
      appendSystemMessage(`房间已切换为 XR 扫描世界（${ownerMsg}）`);
    } else if (wt === WORLD_TYPE_USD) {
      appendSystemMessage("房间已切换为 USD（预留）模式");
    } else {
      appendSystemMessage("房间已切回默认虚拟场景");
    }

    renderWorldHUD();
  },
  onXRWorldSync(ev) {
    if (!worldSubscribed) return;
    xrPlaneCount = world.applyXRWorldSync(ev);
    renderWorldHUD();
  },
  onBridgeSocketOpen() {
    if (myPlayerId > 0) {
      void bridge.setWorldSubscribed(worldSubscribed);
    }
  },
  onPlayerRoleUpdated(ev) {
    if (ev.playerId === myPlayerId || (mySavedProfile?.uuid && ev.uuid === mySavedProfile.uuid)) {
      myIsAdmin = ev.isAdmin;
      renderSeatingHUD();
      renderWorldHUD();
      appendSystemMessage(ev.isAdmin ? "你已被设为房间管理员，可修改座位排布与世界场景" : "你的管理员权限已被取消");
      return;
    }
    const info = playerSeatMap.get(ev.playerId);
    if (info) {
      info.isAdmin = ev.isAdmin;
      playerSeatMap.set(ev.playerId, info);
      renderMembersHUD();
      if (tabListOpen) renderPlayerListOverlay();
    }
    const label = info?.name || `玩家 #${ev.playerId}`;
    appendSystemMessage(ev.isAdmin ? `${label} 已被设为管理员` : `${label} 已被取消管理员`);
  },
  onServerError(ev) {
    appendSystemMessage(`提示 (${ev.code})：${ev.message}`);
  },
  onTransform(playerId, tf) {
    world.applyRemoteTransform(playerId, tf);
  },
  onVmc(playerId, oscBytes) {
    world.applyRemoteVmc(playerId, oscBytes);
  },
  onVoice(playerId, flags, audioBytes) {
    const rms = voice.handleRemoteVoice(playerId, flags, audioBytes);
    if (rms > 0) {
      world.setRemoteSpeaking(playerId, rms);
    }
  },
  onChat(msg) {
    appendChatMessage(msg.name, msg.text, msg.timestamp);
    world.showChatBubble(msg.playerId === myPlayerId ? "local" : msg.playerId, msg.text);
  },
  onPlayerPhoto(photo) {
    if (!photo?.imageB64) return;
    const mime = photo.mimeType || "image/jpeg";
    const dataUrl = `data:${mime};base64,${photo.imageB64}`;
    const target = photo.playerId === myPlayerId ? "local" : photo.playerId;
    world.showPhotoBubble(target, dataUrl, photo.name || `Player #${photo.playerId}`, PHOTO_BUBBLE_DURATION_MS);
    appendSystemMessage(`📷 ${photo.name || `Player #${photo.playerId}`} 分享了一张现场照片`);
  },
  onPlayerStatus(ev) {
    const target = ev.playerId === myPlayerId ? "local" : ev.playerId;
    world.setThinkingBubble(target, ev.status === "thinking", ev.text || "思考中", ev.ttlMs ?? 30000);
  },
  onPong(rttMs) {
    hudRtt.textContent = `${rttMs} ms`;
  },
  onDisconnected(reason) {
    showHome(`已与服务器断开连接: ${reason}`);
  },
  onBotStateChanged(st) {
    renderBotStatus(st, !botModal.classList.contains("hidden"));
  },
  onBotMoveInput(input) {
    const moveX = typeof input.moveX === "number" ? input.moveX : 0;
    const moveZ = typeof input.moveZ === "number" ? input.moveZ : 0;
    world.pushBotJoystickInput({
      moveX,
      moveZ,
      yaw: typeof input.yaw === "number" ? input.yaw : undefined,
      pitch: typeof input.pitch === "number" ? input.pitch : undefined,
      sprint: Boolean(input.sprint),
      ttlMs: typeof input.ttlMs === "number" ? input.ttlMs : undefined,
    });
  },
  onBotVoiceRms(rms, speaking) {
    world.setLocalSpeaking(rms, speaking);
  },
  onBotExternalVmc(oscBytes) {
    world.applyLocalExternalVmc(oscBytes);
  },
  onBotAsrTranscript(tr) {
    appendAsrTranscript(tr);
  },
  onBotAsrPartial(p) {
    upsertAsrPartial(p);
  },
  onBotAsrRms(ev) {
    updateAsrRmsMeter(ev);
  },
  onNativePointerDelta(dx, dy) {
    world.handleNativePointerDelta(dx, dy);
  },
  onNativePointerLock(locked) {
    world.handleNativePointerLockChange(locked);
  },
});

bridge.setRpcHandler(async (method, params) => {
  switch (method) {
    case "ping":
      return {
        pong: true,
        inWorld: homeOverlay.classList.contains("hidden"),
        botActive: Boolean(botStatus?.active),
      };
    case "session.connect": {
      const serverAddr = typeof params.serverAddr === "string" ? params.serverAddr.trim() : "";
      if (!serverAddr) {
        throw new Error("serverAddr is required");
      }
      const password = typeof params.password === "string" ? params.password : "";
      const roomId = typeof params.roomId === "number" ? params.roomId : undefined;
      const ok = await connectToServer(serverAddr, password, serverAddr, undefined, roomId);
      if (!ok) {
        throw new Error("connect failed or rejected");
      }
      return {
        connected: true,
        playerId: myPlayerId,
        uuid: myFullUuid,
        clientType: botStatus?.active ? 0 : 2,
        room: currentRoomInfo,
        roomId: currentRoomInfo.roomId,
        seatIndex: mySeatIndex,
      };
    }
    case "session.disconnect":
      bridge.disconnect();
      showHome();
      return { disconnected: true };
    case "bot.get_state":
      return world.getBotWorldSnapshot();
    case "bot.seat.reset": {
      if (homeOverlay.classList.contains("hidden")) {
        throw new Error("当前未在房间内，请先连接服务器");
      }
      const seatIndex = world.resetToAssignedSeat();
      appendSystemMessage(`Bot 已复位到座位 #${seatIndex}`);
      return { seatIndex };
    }
    case "bot.avatar.load": {
      const plainHash = typeof params.plainHash === "string" ? params.plainHash : "";
      const fileName = typeof params.fileName === "string" ? params.fileName : "avatar.vrm";
      if (!plainHash) {
        throw new Error("plainHash is required");
      }
      const resp = await fetch(bridge.getLocalPlainAvatarUrl(plainHash));
      if (!resp.ok) {
        throw new Error(`加载本地缓存 VRM 失败 (${resp.status})`);
      }
      const buf = await resp.arrayBuffer();
      await world.setLocalVrm(buf);
      rebuildExpressionDebugSliders();
      if (typeof params.modelId === "string" && mySavedProfile) {
        mySavedProfile.avatarModelId = params.modelId;
        mySavedProfile.avatarPlainHash = plainHash;
        mySavedProfile.avatarFileName = fileName;
        mySavedProfile.hasCachedAvatar = true;
      }
      avatarStatus.textContent = `模型：${fileName} (Bot)`;
      return {
        loaded: true,
        plainHash,
        fileName,
        expressions: world.getLocalExpressions(),
      };
    }
    case "bot.motion.move": {
      const mode = typeof params.mode === "string" ? params.mode : "stop";
      if (mode !== "move_to" && mode !== "follow" && mode !== "look_at" && mode !== "stop") {
        throw new Error(`invalid move mode: ${mode}`);
      }
      if (botStatus?.active && botStatus.manualTakeover) {
        throw new Error("当前处于人工接管模式，请先恢复 AI 托管后再执行移动指令");
      }
      return world.setBotMoveCommand({
        mode,
        x: typeof params.x === "number" ? params.x : undefined,
        z: typeof params.z === "number" ? params.z : undefined,
        playerId: typeof params.playerId === "number" ? params.playerId : undefined,
        distance: typeof params.distance === "number" ? params.distance : undefined,
        teleportDistance:
          typeof params.teleportDistance === "number" ? params.teleportDistance : undefined,
        yaw: typeof params.yaw === "number" ? params.yaw : undefined,
        pitch: typeof params.pitch === "number" ? params.pitch : undefined,
        sprint: typeof params.sprint === "boolean" ? params.sprint : undefined,
      });
    }
    case "bot.motion.action": {
      if (botStatus?.active && botStatus.manualTakeover) {
        throw new Error("当前处于人工接管模式，请先恢复 AI 托管后再执行动作指令");
      }
      const postureRaw = typeof params.posture === "string" ? params.posture : undefined;
      let posture: "stand" | "crouch" | "prone" | undefined;
      if (postureRaw === "stand" || postureRaw === "crouch" || postureRaw === "prone") {
        posture = postureRaw;
      } else if (postureRaw) {
        throw new Error(`invalid posture: ${postureRaw}`);
      }
      return world.setBotAction({
        posture,
        jump: Boolean(params.jump),
      });
    }
    case "bot.expression.set": {
      const rawBlends =
        params.blends && typeof params.blends === "object"
          ? (params.blends as Record<string, unknown>)
          : {};
      const blends: Record<string, number> = {};
      for (const [k, v] of Object.entries(rawBlends)) {
        if (typeof v === "number" && Number.isFinite(v)) {
          blends[k] = v;
        }
      }
      const durationMs = typeof params.durationMs === "number" ? params.durationMs : 0;
      const fadeMs = typeof params.fadeMs === "number" ? params.fadeMs : 250;
      const active = world.setBotExpression(blends, durationMs, fadeMs);
      return { active };
    }
    case "bot.vrma": {
      const action = typeof params.action === "string" ? params.action : "play";
      if (action === "stop") {
        world.stopLocalVrma();
        vrmaControls.classList.add("hidden");
        btnVrmaPause.textContent = "暂停动画";
        return { playing: false };
      }
      const token = typeof params.token === "string" ? params.token : "";
      const name = typeof params.name === "string" ? params.name : "bot_anim.vrma";
      const loop = params.loop !== false;
      if (!token) {
        throw new Error("vrma token is required");
      }
      const resp = await fetch(bridge.getTempVrmaUrl(token));
      if (!resp.ok) {
        throw new Error(`读取 VRMA 文件失败 (${resp.status})`);
      }
      const buf = await resp.arrayBuffer();
      await world.loadLocalVrma(buf, name, loop);
      vrmaControls.classList.remove("hidden");
      btnVrmaPause.textContent = "暂停动画";
      return { playing: true, name, loop };
    }
    case "bot.vision.capture": {
      const modeRaw = typeof params.mode === "string" ? params.mode : "first_person";
      const mode =
        modeRaw === "look_at" || modeRaw === "overview" ? modeRaw : ("first_person" as const);
      return await world.captureBotVision({
        mode,
        playerId: typeof params.playerId === "number" ? params.playerId : undefined,
        width: typeof params.width === "number" ? params.width : undefined,
        height: typeof params.height === "number" ? params.height : undefined,
        quality: typeof params.quality === "number" ? params.quality : undefined,
        fov: typeof params.fov === "number" ? params.fov : undefined,
      });
    }
    default:
      throw new Error(`unknown RPC method: ${method}`);
  }
});
bridge.startControlChannel();

const voice = new VoiceManager({
  onSendVoiceFrame(codecFlag, payload) {
    bridge.sendVoice(codecFlag, payload);
  },
  onLocalActivity(rms, transmitting) {
    lastLiveMicRms = rms;
    lastLiveMicTx = transmitting;
    const pct = Math.min(100, Math.round(rms * 550));
    micMeterFill.style.width = `${pct}%`;
    world.setLocalSpeaking(rms, transmitting);

    if (!voice.isMicActive) return;
    if (voice.isMuted) {
      voiceStatus.textContent = "语音：已静音";
      voiceStatus.classList.remove("tx");
    } else if (transmitting) {
      voiceStatus.textContent = "语音：正在发送 (PCM16 16kHz · 3D)";
      voiceStatus.classList.add("tx");
    } else if (voice.voiceMode === "ptt") {
      voiceStatus.textContent = "语音：按住 V 键说话";
      voiceStatus.classList.remove("tx");
    } else {
      voiceStatus.textContent = "语音：VAD 监听待机中";
      voiceStatus.classList.remove("tx");
    }
  },
});

const world = new World(canvasRoot, {
  voiceManager: voice,
  onLocalTransform(tf) {
    bridge.sendTransform(tf);
  },
  onLocalVmc(oscBytes) {
    bridge.sendVmc(oscBytes);
    const now = performance.now();
    if (now - lastVmcUiUpdate > 350) {
      lastVmcUiUpdate = now;
      vmcStatus.textContent = `VMC 发送中 · 25Hz · ${(oscBytes.byteLength / 1024).toFixed(2)} KB/包`;
    }
  },
  onCoordsUpdate(pos) {
    hudCoords.textContent = `Pos: ${pos.x.toFixed(2)}, ${pos.y.toFixed(2)}, ${pos.z.toFixed(2)}`;
  },
  onCameraModeChange(mode) {
    syncCameraModeUi(mode);
    savedCameraMode = mode;
    try {
      window.localStorage.setItem(CAMERA_MODE_STORAGE_KEY, mode);
    } catch {
      // Ignore storage errors.
    }
    void bridge.saveCameraMode(mode);
  },
  onCanvasInteract() {
    if (homeOverlay.classList.contains("hidden") && (hudMenuOpen || chatInputOpen)) {
      setHudMenuOpen(false);
    }
  },
  onPointerLockChange(operating) {
    document.body.classList.toggle("operation-mode", operating);
    crosshair.classList.toggle("hidden", !operating || !pointerLockSupported);
    pointerHint.classList.toggle("hint-hidden", operating);
    if (homeOverlay.classList.contains("hidden")) {
      if (operating) {
        setHudMenuOpen(false);
      } else if (chatInputOpen) {
        chatForm.classList.add("hud-open");
        chatInput.focus();
      } else if (isNoInWorldModalOpen()) {
        setHudMenuOpen(true);
      }
    }
  },
  onPointerLockSupportChange(supported) {
    pointerLockSupported = supported;
    document.body.classList.toggle("drag-look-mode", !supported);
    if (!supported) {
      crosshair.classList.add("hidden");
    } else if (world.isOperationActive) {
      crosshair.classList.remove("hidden");
    }
    if (!chatInputOpen) {
      pointerHint.textContent = defaultPointerHintText(hudMenuOpen);
    }
  },
  nativePointerLock: {
    lock: async () => (await bridge.setNativePointerLock(true)).locked,
    unlock: async () => {
      await bridge.setNativePointerLock(false);
    },
  },
});

pointerLockSupported = world.isPointerLockSupported;
document.body.classList.toggle("drag-look-mode", !pointerLockSupported);
if (bridge.isLoopbackMode) {
  void bridge.getNativePointerLockStatus().then((st) => {
    world.setNativePointerLockSupported(st.supported);
  });
}

// Push-to-Talk (V), Quick Chat (T), R seat reset, Tab player list & global Escape HUD menu/modals
window.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    if (!confirmModal.classList.contains("hidden")) {
      e.preventDefault();
      confirmModal.classList.add("hidden");
      pendingConfirmAction = null;
      return;
    }
    if (!passwordModal.classList.contains("hidden")) {
      e.preventDefault();
      passwordModal.classList.add("hidden");
      return;
    }
    if (!serverEditModal.classList.contains("hidden")) {
      e.preventDefault();
      serverEditModal.classList.add("hidden");
      return;
    }
    if (!directConnectModal.classList.contains("hidden")) {
      e.preventDefault();
      directConnectModal.classList.add("hidden");
      return;
    }
    if (!embeddedServerModal.classList.contains("hidden")) {
      e.preventDefault();
      embeddedServerModal.classList.add("hidden");
      return;
    }
    if (!modelLibraryModal.classList.contains("hidden")) {
      e.preventDefault();
      modelLibraryModal.classList.add("hidden");
      return;
    }
    if (!profileModal.classList.contains("hidden")) {
      e.preventDefault();
      profileModal.classList.add("hidden");
      return;
    }
    if (!roomCreateModal.classList.contains("hidden")) {
      e.preventDefault();
      roomCreateModal.classList.add("hidden");
      return;
    }
    if (!botModal.classList.contains("hidden")) {
      e.preventDefault();
      botModal.classList.add("hidden");
      return;
    }
    if (homeOverlay.classList.contains("hidden")) {
      e.preventDefault();
      if (chatInputOpen) {
        closeQuickChat(true, true);
        return;
      }
      if (e.repeat || performance.now() - world.lastUnlockTimestamp < 200) {
        return;
      }
      const ae = document.activeElement;
      if (ae instanceof HTMLElement && ae !== document.body) {
        ae.blur();
      }
      if (world.isOperationActive) {
        world.exitOperationMode();
        return;
      }
      setHudMenuOpen(false);
      void world.enterOperationMode(undefined, true);
      return;
    }
  }

  const el = document.activeElement;
  if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement) {
    return;
  }

  const inWorld = homeOverlay.classList.contains("hidden");
  const noModal = isNoInWorldModalOpen();

  if (e.code === "Tab" && inWorld && noModal) {
    e.preventDefault();
    if (!tabListOpen) {
      tabListOpen = true;
      renderPlayerListOverlay();
      playerListOverlay.classList.add("hud-open");
    }
    return;
  }

  if (e.code === "KeyT" && !e.ctrlKey && !e.metaKey && !e.altKey) {
    if (inWorld && noModal) {
      e.preventDefault();
      if (!e.repeat) {
        openQuickChat();
      }
    }
    return;
  }

  if (e.code === "KeyR" && !e.ctrlKey && !e.metaKey && !e.altKey) {
    if (inWorld && noModal) {
      e.preventDefault();
      if (!e.repeat) {
        triggerResetToSeat();
      }
    }
    return;
  }
  if (e.code !== "KeyV") return;
  if (inWorld && noModal && !e.ctrlKey && !e.metaKey && !e.altKey) {
    e.preventDefault();
  }
  if (e.repeat) return;
  voice.setPttPressed(true);
});
window.addEventListener("keyup", (e) => {
  if (e.code === "Tab") {
    if (tabListOpen) {
      tabListOpen = false;
      playerListOverlay.classList.remove("hud-open");
    }
    return;
  }
  if (e.code === "KeyV") {
    voice.setPttPressed(false);
  }
});
window.addEventListener("blur", () => {
  voice.setPttPressed(false);
  if (tabListOpen) {
    tabListOpen = false;
    playerListOverlay.classList.remove("hud-open");
  }
});

async function refreshRoomsList(activeRoomId?: number): Promise<void> {
  const rooms = await bridge.fetchRooms();
  if (rooms.length === 0) return;
  const currentVal = activeRoomId !== undefined ? String(activeRoomId) : selectRoom.value;
  selectRoom.innerHTML = "";
  for (const r of rooms) {
    const opt = document.createElement("option");
    opt.value = String(r.roomId);
    opt.textContent = `#${r.roomId} ${r.name} (${r.playerCount ?? 0})`;
    selectRoom.appendChild(opt);
  }
  selectRoom.value = currentVal;
}

// =====================================================================
// Event Bindings: Home Hub & Modals
// =====================================================================

void loadHomeData();

btnHomeBannerClose.addEventListener("click", () => showHomeBanner(""));

homeProfileSelect.addEventListener("change", async () => {
  const updated = await bridge.selectProfile(homeProfileSelect.value);
  if (updated) {
    renderProfileStore(updated);
    showHomeBanner(`已切换当前角色为「${updated.profiles.find((p) => p.uuid === updated.activeUuid)?.name ?? ""}」`);
  }
});

btnOpenProfileModal.addEventListener("click", () => {
  deleteConfirmBox.classList.add("hidden");
  profileModal.classList.remove("hidden");
});
btnProfileClose.addEventListener("click", () => profileModal.classList.add("hidden"));
profileModal.addEventListener("click", (e) => {
  if (e.target === profileModal) profileModal.classList.add("hidden");
});

btnOpenModelsModal.addEventListener("click", openModelLibraryModal);
btnProfileOpenModels.addEventListener("click", openModelLibraryModal);
btnHudModels.addEventListener("click", openModelLibraryModal);
btnModelClose.addEventListener("click", () => modelLibraryModal.classList.add("hidden"));
modelLibraryModal.addEventListener("click", (e) => {
  if (e.target === modelLibraryModal) modelLibraryModal.classList.add("hidden");
});

btnModelAdd.addEventListener("click", async () => {
  btnModelAdd.disabled = true;
  showModelFeedback("");
  try {
    const res = await bridge.pickModels();
    if (!res) return;
    renderProfileStore(res);
    if (!res.canceled) {
      const warn = res.skipped?.length ? `（跳过：${res.skipped.join("；")}）` : "";
      showModelFeedback(`已添加 ${res.addedCount ?? 0} 个模型到列表${warn}`);
    }
  } finally {
    btnModelAdd.disabled = false;
  }
});

// Profile Modal Actions
selectProfile.addEventListener("change", async () => {
  deleteConfirmBox.classList.add("hidden");
  const updated = await bridge.selectProfile(selectProfile.value);
  if (updated) {
    renderProfileStore(updated);
    flashSavedBadge("已切换配置");
  }
});

btnProfileNew.addEventListener("click", async () => {
  deleteConfirmBox.classList.add("hidden");
  const updated = await bridge.createProfile();
  if (updated) {
    renderProfileStore(updated);
    inputName.focus();
    inputName.select();
    flashSavedBadge("已新建并保存");
  }
});

btnProfileDel.addEventListener("click", () => {
  if (!mySavedProfile) return;
  const count = profileStore?.profiles.length ?? 1;
  deleteConfirmText.textContent =
    count <= 1
      ? `确定删除角色「${mySavedProfile.name}」吗？这是最后一个角色，删除后将自动新建空白配置。`
      : `确定删除角色「${mySavedProfile.name}」吗？此操作不可撤销。`;
  deleteConfirmBox.classList.remove("hidden");
});

btnDelCancel.addEventListener("click", () => deleteConfirmBox.classList.add("hidden"));

btnDelConfirm.addEventListener("click", async () => {
  if (!mySavedProfile) return;
  deleteConfirmBox.classList.add("hidden");
  const updated = await bridge.deleteProfile(mySavedProfile.uuid);
  if (updated) {
    renderProfileStore(updated);
    flashSavedBadge("已删除配置");
  }
});

inputName.addEventListener("input", scheduleProfileAutoSave);

btnCopyUuid.addEventListener("click", async () => {
  if (await copyText(inputUuid.value)) {
    flashSavedBadge("UUID 已复制");
  }
});

btnProfileVrm.addEventListener("click", () => fileProfileVrm.click());
fileProfileVrm.addEventListener("change", async () => {
  const file = fileProfileVrm.files?.[0];
  fileProfileVrm.value = "";
  if (!file || !mySavedProfile) return;

  btnProfileVrm.disabled = true;
  profileAvatarName.textContent = `导入中：${file.name}...`;
  try {
    const buffer = await file.arrayBuffer();
    const updated = await bridge.saveProfileAvatar(mySavedProfile.uuid, buffer, file.name);
    if (updated) {
      renderProfileStore(updated);
      flashSavedBadge("模型已绑定并保存");
    }
  } catch (err) {
    showHomeBanner(err instanceof Error ? err.message : String(err), true);
    await loadHomeData();
  } finally {
    btnProfileVrm.disabled = false;
  }
});

btnProfileVrmClear.addEventListener("click", async () => {
  if (!mySavedProfile) return;
  const updated = await bridge.clearProfileAvatar(mySavedProfile.uuid);
  if (updated) {
    renderProfileStore(updated);
    flashSavedBadge("已解除绑定");
  }
});

// Server Add / Edit & Direct Connect
wireAutoSplitHostPort(srvEditHost, srvEditPort);
wireAutoSplitHostPort(directHost, directPort);

btnServerAdd.addEventListener("click", () => openServerEditModal());
btnSrvEditCancel.addEventListener("click", () => serverEditModal.classList.add("hidden"));
btnSrvEditCancel2.addEventListener("click", () => serverEditModal.classList.add("hidden"));
serverEditModal.addEventListener("click", (e) => {
  if (e.target === serverEditModal) serverEditModal.classList.add("hidden");
});

serverEditForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const parsed = splitHostPortInput(srvEditHost.value, normalizePort(srvEditPort.value));
  const payload = {
    name: srvEditName.value.trim() || composeHostPort(parsed.host, parsed.port),
    host: parsed.host,
    port: parsed.port,
  };
  btnSrvEditSave.disabled = true;
  srvEditError.classList.add("hidden");
  try {
    const updated = editingServerId
      ? await bridge.updateServer(editingServerId, payload)
      : await bridge.addServer(payload);
    if (updated) {
      renderProfileStore(updated);
      serverEditModal.classList.add("hidden");
      void pingAllSavedServers();
    }
  } catch (err) {
    srvEditError.textContent = err instanceof Error ? err.message : String(err);
    srvEditError.classList.remove("hidden");
  } finally {
    btnSrvEditSave.disabled = false;
  }
});

btnDirectConnect.addEventListener("click", openDirectConnectModal);
btnDirectCancel.addEventListener("click", () => directConnectModal.classList.add("hidden"));
btnDirectCancel2.addEventListener("click", () => directConnectModal.classList.add("hidden"));
directConnectModal.addEventListener("click", (e) => {
  if (e.target === directConnectModal) directConnectModal.classList.add("hidden");
});

directConnectForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const parsed = splitHostPortInput(directHost.value, normalizePort(directPort.value));
  const addr = composeHostPort(parsed.host, parsed.port);
  directError.classList.add("hidden");
  btnDirectSubmit.disabled = true;
  try {
    await connectToServer(addr, directPassword.value, addr, directError);
  } finally {
    btnDirectSubmit.disabled = false;
  }
});

btnServersRefresh.addEventListener("click", () => void pingAllSavedServers());
btnLanRefresh.addEventListener("click", () => void scanLanWorlds());

// Password Modal
btnPwdCancel.addEventListener("click", () => passwordModal.classList.add("hidden"));
btnPwdCancel2.addEventListener("click", () => passwordModal.classList.add("hidden"));
passwordModal.addEventListener("click", (e) => {
  if (e.target === passwordModal) passwordModal.classList.add("hidden");
});

passwordForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!pendingPasswordTarget) return;
  pwdError.classList.add("hidden");
  btnPwdSubmit.disabled = true;
  try {
    await connectToServer(pendingPasswordTarget.addr, pwdInput.value, pendingPasswordTarget.label, pwdError);
  } finally {
    btnPwdSubmit.disabled = false;
  }
});

// Confirm Delete Modal
const closeConfirm = () => {
  confirmModal.classList.add("hidden");
  pendingConfirmAction = null;
};
btnConfirmClose.addEventListener("click", closeConfirm);
btnConfirmCancel.addEventListener("click", closeConfirm);
confirmModal.addEventListener("click", (e) => {
  if (e.target === confirmModal) closeConfirm();
});
btnConfirmOk.addEventListener("click", async () => {
  const fn = pendingConfirmAction;
  closeConfirm();
  if (fn) await fn();
});

// Embedded Server Controls
btnOpenEmbModal.addEventListener("click", () => {
  void refreshEmbeddedServerStatus(true);
  embeddedServerModal.classList.remove("hidden");
});
btnEmbClose.addEventListener("click", () => embeddedServerModal.classList.add("hidden"));
embeddedServerModal.addEventListener("click", (e) => {
  if (e.target === embeddedServerModal) embeddedServerModal.classList.add("hidden");
});

btnHomeEmbToggle.addEventListener("click", () => void toggleEmbeddedServer());
btnEmbModalToggle.addEventListener("click", () => void toggleEmbeddedServer());
btnHomeEmbJoin.addEventListener("click", joinEmbeddedServer);
btnEmbModalJoin.addEventListener("click", joinEmbeddedServer);

statusbarEmbAddr.addEventListener("click", async () => {
  if (!lastEmbeddedStatus?.running) return;
  const addr = lastEmbeddedStatus.lanAddresses[0] ?? `127.0.0.1:${lastEmbeddedStatus.port}`;
  if (await copyText(addr)) {
    showHomeBanner(`已复制局域网联机地址：${addr}`);
  }
});

btnEmbSave.addEventListener("click", async () => {
  btnEmbSave.disabled = true;
  embError.classList.add("hidden");
  try {
    const st = await bridge.saveEmbeddedServerConfig(readEmbeddedConfigFromInputs());
    renderEmbeddedServerStatus(st, true);
    showHomeBanner("已保存内置服务端配置");
  } finally {
    btnEmbSave.disabled = Boolean(lastEmbeddedStatus?.running);
  }
});

// =====================================================================
// In-World HUD Event Bindings
// =====================================================================

async function autoRestoreSavedAvatar(): Promise<void> {
  if (!mySavedProfile?.hasCachedAvatar || !mySavedProfile.avatarPlainHash) {
    return;
  }
  const plainHash = mySavedProfile.avatarPlainHash;
  const fileName = mySavedProfile.avatarFileName || "已保存模型.vrm";
  avatarStatus.textContent = `正在恢复上次模型：${fileName}...`;
  try {
    const resp = await fetch(bridge.getLocalPlainAvatarUrl(plainHash));
    if (!resp.ok) return;
    const buf = await resp.arrayBuffer();
    await world.setLocalVrm(buf);
    rebuildExpressionDebugSliders();
    const res = await bridge.restoreSavedAvatar();
    if (res) {
      const cacheTag = res.uploaded ? "已同步" : "缓存秒传";
      avatarStatus.textContent = `模型：${res.fileName} (${cacheTag})`;
      appendSystemMessage(`已自动恢复上次 VRM：${res.fileName} (${cacheTag})`);
    }
  } catch (err) {
    console.warn("Auto restore saved VRM failed:", err);
  }
}

selectRoom.addEventListener("change", () => {
  const id = Number(selectRoom.value);
  if (!Number.isNaN(id)) {
    void bridge.switchRoom(id);
  }
});

btnRoomRefresh.addEventListener("click", () => void refreshRoomsList());

btnRoomCreate.addEventListener("click", () => {
  world.exitOperationMode();
  roomCreateName.value = `${mySavedProfile?.name || "Player"}的房间`;
  roomCreateLayout.value = String(normalizeRoomLayout(currentRoomInfo.layoutType));
  roomCreateRadius.value = String(normalizeRoundRadius(currentRoomInfo.roundRadius));
  roomCreateModal.classList.remove("hidden");
  window.setTimeout(() => {
    roomCreateName.focus();
    roomCreateName.select();
  }, 0);
});

btnRoomCreateCancel.addEventListener("click", () => roomCreateModal.classList.add("hidden"));
btnRoomCreateCancel2.addEventListener("click", () => roomCreateModal.classList.add("hidden"));
roomCreateModal.addEventListener("click", (e) => {
  if (e.target === roomCreateModal) roomCreateModal.classList.add("hidden");
});
roomCreateForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const roomName = roomCreateName.value.trim();
  if (!roomName) return;
  const layout = normalizeRoomLayout(Number(roomCreateLayout.value));
  const rawRadius = Number(roomCreateRadius.value);
  const roundRadius =
    Number.isFinite(rawRadius) && rawRadius > 0 ? normalizeRoundRadius(rawRadius) : DEFAULT_ROUND_RADIUS;
  roomCreateModal.classList.add("hidden");
  await bridge.createRoom(roomName, layout, roundRadius);
});

btnResetSeatPanel.addEventListener("click", triggerResetToSeat);
btnLayoutRound.addEventListener("click", () => {
  if (!myIsAdmin) return;
  void bridge.updateRoomLayout(0, normalizeRoundRadius(currentRoomInfo.roundRadius));
});
btnLayoutSide.addEventListener("click", () => {
  if (!myIsAdmin) return;
  void bridge.updateRoomLayout(1);
});
seatRadiusRange.addEventListener("input", () => {
  const val = normalizeRoundRadius(Number(seatRadiusRange.value));
  seatRadiusValue.textContent = `${val.toFixed(2)}m`;
});
seatRadiusRange.addEventListener("change", () => {
  if (!myIsAdmin) {
    renderSeatingHUD();
    return;
  }
  const val = normalizeRoundRadius(Number(seatRadiusRange.value));
  currentRoomInfo.roundRadius = val;
  void bridge.updateRoomLayout(0, val);
});
btnSeatRadiusReset.addEventListener("click", () => {
  if (!myIsAdmin) return;
  currentRoomInfo.roundRadius = DEFAULT_ROUND_RADIUS;
  seatRadiusRange.value = String(DEFAULT_ROUND_RADIUS);
  seatRadiusValue.textContent = `${DEFAULT_ROUND_RADIUS.toFixed(2)}m`;
  void bridge.updateRoomLayout(0, DEFAULT_ROUND_RADIUS);
});

btnWorldDefault.addEventListener("click", () => {
  if (!myIsAdmin) return;
  void bridge.updateRoomWorld("set_type", WORLD_TYPE_DEFAULT);
});
btnWorldXr.addEventListener("click", () => {
  if (!myIsAdmin) return;
  void bridge.updateRoomWorld("set_type", WORLD_TYPE_XR);
});
btnWorldUsd.addEventListener("click", () => {
  if (!myIsAdmin) return;
  void bridge.updateRoomWorld("set_type", WORLD_TYPE_USD);
});
chkWorldSubscribe.addEventListener("change", () => {
  worldSubscribed = chkWorldSubscribe.checked;
  void bridge.setWorldSubscribed(worldSubscribed);
  renderWorldHUD();
});
chkXrLabels.addEventListener("change", () => {
  xrLabelsVisible = chkXrLabels.checked;
  world.setXRLabelsVisible(xrLabelsVisible);
  renderWorldHUD();
});
chkXrWireframe.addEventListener("change", () => {
  xrMeshWireframe = chkXrWireframe.checked;
  world.setXRMeshWireframe(xrMeshWireframe);
  renderWorldHUD();
});

btnDisconnect.addEventListener("click", () => {
  bridge.disconnect();
  showHome();
});

btnBotDisconnect.addEventListener("click", () => {
  bridge.disconnect();
  showHome();
});

btnImportVrm.addEventListener("click", () => fileVrm.click());
fileVrm.addEventListener("change", async () => {
  const file = fileVrm.files?.[0];
  fileVrm.value = "";
  if (!file) return;

  btnImportVrm.disabled = true;
  avatarStatus.textContent = `加载中：${file.name}...`;
  try {
    const buffer = await file.arrayBuffer();
    await world.setLocalVrm(buffer.slice(0));
    rebuildExpressionDebugSliders();
    avatarStatus.textContent = `同步缓存中：${file.name}...`;

    const res = await bridge.uploadAvatar(buffer, file.name);
    if (res.plainHash && mySavedProfile) {
      mySavedProfile.avatarPlainHash = res.plainHash;
      mySavedProfile.avatarFileName = file.name;
      mySavedProfile.hasCachedAvatar = true;
    }
    const cacheTag = res.uploaded ? "已上传" : "缓存秒传";
    avatarStatus.textContent = `模型：${file.name} (${cacheTag})`;
    appendSystemMessage(`VRM 已就绪：${file.name} [${res.hash.slice(0, 8)}] (${cacheTag})`);
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    avatarStatus.textContent = `模型导入失败`;
    appendSystemMessage(`导入 VRM 失败：${msg}`);
  } finally {
    btnImportVrm.disabled = false;
  }
});

btnImportVrma.addEventListener("click", () => fileVrma.click());
fileVrma.addEventListener("change", async () => {
  const file = fileVrma.files?.[0];
  fileVrma.value = "";
  if (!file) return;

  btnImportVrma.disabled = true;
  try {
    const buffer = await file.arrayBuffer();
    await world.loadLocalVrma(buffer, file.name);
    vrmaControls.classList.remove("hidden");
    btnVrmaPause.textContent = "暂停动画";
    appendSystemMessage(
      world.hasLocalVrm
        ? `正在播放动画：${file.name}（实时 VMC 同步中）`
        : `正在火柴人上播放动画：${file.name}（实时 VMC 同步中）`
    );
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    appendSystemMessage(`导入 VRMA 失败：${msg}`);
  } finally {
    btnImportVrma.disabled = false;
  }
});

btnVrmaPause.addEventListener("click", () => {
  const paused = world.toggleLocalVrmaPause();
  btnVrmaPause.textContent = paused ? "继续动画" : "暂停动画";
});

btnVrmaStop.addEventListener("click", () => {
  world.stopLocalVrma();
  vrmaControls.classList.add("hidden");
  btnVrmaPause.textContent = "暂停动画";
  appendSystemMessage("已停止 VRMA 动画，切回默认待机/行走动作");
});

btnExprDebugToggle.addEventListener("click", () => {
  const willShow = !exprDebugPanel.classList.contains("hud-open");
  exprDebugPanel.classList.toggle("hud-open", willShow);
  btnExprDebugToggle.classList.toggle("active", willShow);
  if (willShow) {
    rebuildExpressionDebugSliders();
    updateExpressionDebugTelemetry();
  }
});

btnExprClose.addEventListener("click", () => {
  exprDebugPanel.classList.remove("hud-open");
  btnExprDebugToggle.classList.remove("active");
});

btnExprReset.addEventListener("click", () => {
  world.resetLocalManualExpressions();
  updateExpressionDebugTelemetry();
});

chkLipSyncEnable.addEventListener("change", () => {
  world.setLocalLipSyncEnabled(chkLipSyncEnable.checked);
});

chkAutoBlinkEnable.addEventListener("change", () => {
  world.setLocalAutoBlinkEnabled(chkAutoBlinkEnable.checked);
});

sliderVadThreshold.addEventListener("input", () => {
  const v = Number(sliderVadThreshold.value);
  valVadThreshold.textContent = v.toFixed(3);
  voice.setVadThreshold(v);
});

sliderLipGain.addEventListener("input", () => {
  const v = Number(sliderLipGain.value);
  valLipGain.textContent = `${v.toFixed(1)}x`;
  world.setLocalLipGain(v);
});

async function refreshMicDevices(requestPermission = false): Promise<void> {
  try {
    const devices = requestPermission
      ? await voice.listInputDevicesWithPermission()
      : await voice.listInputDevices();
    const prevValue = voice.inputDeviceId || selectMicDevice.value;
    selectMicDevice.innerHTML = "";

    const defaultOpt = document.createElement("option");
    defaultOpt.value = "";
    defaultOpt.textContent = "系统默认麦克风";
    selectMicDevice.appendChild(defaultOpt);

    let unnamedIdx = 1;
    let foundPrev = prevValue === "";
    for (const dev of devices) {
      if (!dev.deviceId || dev.deviceId === "default" || dev.deviceId === "communications") {
        continue;
      }
      const opt = document.createElement("option");
      opt.value = dev.deviceId;
      opt.textContent = dev.label || `麦克风设备 ${unnamedIdx++}`;
      selectMicDevice.appendChild(opt);
      if (dev.deviceId === prevValue) {
        foundPrev = true;
      }
    }
    selectMicDevice.value = foundPrev ? prevValue : "";
  } catch (err) {
    if (requestPermission) {
      const msg = err instanceof Error ? err.message : String(err);
      appendSystemMessage(`获取麦克风列表失败：${msg}`);
    }
  }
}

navigator.mediaDevices?.addEventListener?.("devicechange", () => {
  void refreshMicDevices(false);
});

btnMicToggle.addEventListener("click", async () => {
  if (voice.isMicActive) {
    resetVoiceHud();
    appendSystemMessage("已关闭麦克风");
    return;
  }
  btnMicToggle.disabled = true;
  try {
    await voice.startMic();
    await refreshMicDevices(false);
    btnMicToggle.textContent = "关闭麦克风";
    btnMicToggle.classList.add("active");
    btnMicMute.disabled = false;
    voiceStatus.textContent =
      voice.voiceMode === "ptt" ? "语音：按住 V 键说话" : "语音：VAD 监听待机中";
    appendSystemMessage("麦克风已开启（回声消除 & 降噪已启用）");
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    voiceStatus.textContent = `麦克风开启失败`;
    appendSystemMessage(`开启麦克风失败：${msg}`);
  } finally {
    btnMicToggle.disabled = false;
  }
});

selectMicDevice.addEventListener("change", async () => {
  const deviceId = selectMicDevice.value;
  const label = selectMicDevice.selectedOptions[0]?.textContent || "系统默认麦克风";
  try {
    await voice.setInputDevice(deviceId);
    appendSystemMessage(`已切换音频输入设备：${label}`);
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    appendSystemMessage(`切换麦克风失败：${msg}`);
    await refreshMicDevices(false);
  }
});

btnMicRefresh.addEventListener("click", () => void refreshMicDevices(true));

btnMicMute.addEventListener("click", () => {
  const nextMuted = !voice.isMuted;
  voice.setMuted(nextMuted);
  btnMicMute.textContent = nextMuted ? "取消静音" : "静音";
  btnMicMute.classList.toggle("muted", nextMuted);
});

selectVoiceMode.addEventListener("change", () => {
  voice.setMode(selectVoiceMode.value as VoiceMode);
});

chkLoopback.addEventListener("change", () => {
  voice.setLoopbackTest(chkLoopback.checked);
});

chatForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const text = chatInput.value.trim();
  if (!text) {
    if (chatInputOpen) {
      closeQuickChat(true);
    }
    return;
  }
  chatInput.value = "";
  await bridge.sendChat(text);
  if (chatInputOpen) {
    closeQuickChat(true);
  } else {
    chatInput.blur();
  }
});

// Bot Automation Modal & Window Toggle
async function toggleWindowBotMode(): Promise<void> {
  const nextActive = !(botStatus?.active ?? false);
  botModalError.classList.add("hidden");
  btnHomeBotToggle.disabled = true;
  btnBotModalToggle.disabled = true;
  try {
    const st = await bridge.setBotActive(nextActive);
    renderBotStatus(st, true);
    showHomeBanner(
      nextActive
        ? `当前窗口已开启 Bot 模式（独立配置 bot_config.json · 网关 ${st?.effectiveListenAddr ?? ""} · 进房显示为 Headless）`
        : "已恢复当前窗口为普通玩家模式 (Desktop)"
    );
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    botModalError.textContent = msg;
    botModalError.classList.remove("hidden");
    showHomeBanner(`Bot 模式切换失败：${msg}`, true);
  } finally {
    btnHomeBotToggle.disabled = false;
    btnBotModalToggle.disabled = false;
  }
}

btnHomeBotToggle.addEventListener("click", () => void toggleWindowBotMode());
btnBotModalToggle.addEventListener("click", () => void toggleWindowBotMode());

btnOpenBotModal.addEventListener("click", () => {
  botModalError.classList.add("hidden");
  void loadBotStatus(true);
  botModal.classList.remove("hidden");
});
btnBotModalClose.addEventListener("click", () => botModal.classList.add("hidden"));
btnBotModalCancel.addEventListener("click", () => botModal.classList.add("hidden"));
botModal.addEventListener("click", (e) => {
  if (e.target === botModal) botModal.classList.add("hidden");
});

btnBotSave.addEventListener("click", async () => {
  btnBotSave.disabled = true;
  botModalError.classList.add("hidden");
  try {
    const st = await bridge.saveBotConfig(readBotConfigFromInputs());
    renderBotStatus(st, true);
    showHomeBanner("已保存 Bot 配置到 bot_config.json");
  } catch (err) {
    botModalError.textContent = err instanceof Error ? err.message : String(err);
    botModalError.classList.remove("hidden");
  } finally {
    btnBotSave.disabled = false;
  }
});

btnBotCopyToken.addEventListener("click", async () => {
  if (botAuthToken.value && (await copyText(botAuthToken.value))) {
    showHomeBanner("已复制 Bot Bearer Token");
  }
});

btnBotRegenToken.addEventListener("click", async () => {
  btnBotRegenToken.disabled = true;
  try {
    const st = await bridge.saveBotConfig({ regenerateToken: true });
    renderBotStatus(st, true);
    showHomeBanner("已重新生成 Bearer Token 并写入 bot_config.json");
  } finally {
    btnBotRegenToken.disabled = false;
  }
});

btnBotCopyMcp.addEventListener("click", async () => {
  const mcpUrl = botStatus?.mcpUrl || `http://${botListenAddr.value.trim() || "127.0.0.1:25600"}/mcp`;
  const token = botAuthToken.value.trim();
  const snippet = JSON.stringify(
    {
      mcpServers: {
        "vrm-bot": {
          type: "http",
          url: mcpUrl,
          headers: token ? { Authorization: `Bearer ${token}` } : {},
        },
      },
    },
    null,
    2
  );
  if (await copyText(snippet)) {
    showHomeBanner("已复制 MCP 客户端配置 JSON");
  }
});

btnBotTakeover.addEventListener("click", async () => {
  if (!botStatus?.active) return;
  const nextTakeover = !botStatus.manualTakeover;
  const st = await bridge.setBotManualTakeover(nextTakeover);
  if (st) {
    renderBotStatus(st, false);
    if (!nextTakeover) {
      setHudMenuOpen(false);
    }
    appendSystemMessage(nextTakeover ? "已进入人工接管（可自由走动或按鼠标操作）" : "已恢复 AI Bot 托管控制");
  }
});

btnBotAsrClear.addEventListener("click", () => {
  clearAsrLog();
});

btnBotAsrCollapse.addEventListener("click", () => {
  const collapsed = botAsrPanel.classList.toggle("collapsed");
  btnBotAsrCollapse.textContent = collapsed ? "展开" : "收起";
});
