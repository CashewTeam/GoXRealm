import "./style.css";
import { BridgeClient } from "./bridge/BridgeClient";
import { ClientProfile, ClientProfileStore, EmbeddedServerStatus } from "./bridge/protocol";
import { VoiceManager, VoiceMode } from "./audio/VoiceManager";
import { World } from "./scene/World";

const canvasRoot = document.getElementById("canvas-root")!;
const loginOverlay = document.getElementById("login-overlay")!;
const loginForm = document.getElementById("login-form") as HTMLFormElement;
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
const loginAvatarName = document.getElementById("login-avatar-name")!;
const btnLoginModels = document.getElementById("btn-login-models") as HTMLButtonElement;
const btnLoginVrm = document.getElementById("btn-login-vrm") as HTMLButtonElement;
const btnLoginVrmClear = document.getElementById("btn-login-vrm-clear") as HTMLButtonElement;
const fileLoginVrm = document.getElementById("file-login-vrm") as HTMLInputElement;

const inputServer = document.getElementById("input-server") as HTMLInputElement;
const inputPort = document.getElementById("input-port") as HTMLInputElement;
const inputPassword = document.getElementById("input-password") as HTMLInputElement;
const btnDiscover = document.getElementById("btn-discover") as HTMLButtonElement;
const discoveredList = document.getElementById("discovered-list")!;
const loginError = document.getElementById("login-error")!;
const btnConnect = document.getElementById("btn-connect") as HTMLButtonElement;
const embStatusText = document.getElementById("emb-status-text")!;
const btnEmbToggle = document.getElementById("btn-emb-toggle") as HTMLButtonElement;
const embName = document.getElementById("emb-name") as HTMLInputElement;
const embPort = document.getElementById("emb-port") as HTMLInputElement;
const embPassword = document.getElementById("emb-password") as HTMLInputElement;
const embRunningRow = document.getElementById("emb-running-row")!;
const embAddrLabel = document.getElementById("emb-addr-label")!;
const btnEmbFill = document.getElementById("btn-emb-fill") as HTMLButtonElement;
const embError = document.getElementById("emb-error")!;

const hud = document.getElementById("hud")!;
const hudRoom = document.getElementById("hud-room")!;
const hudEnc = document.getElementById("hud-enc")!;
const hudMe = document.getElementById("hud-me")!;
const hudCount = document.getElementById("hud-count")!;
const hudRtt = document.getElementById("hud-rtt")!;
const hudCameraMode = document.getElementById("hud-camera-mode")!;
const hudCoords = document.getElementById("hud-coords")!;
const crosshair = document.getElementById("crosshair")!;
const pointerHint = document.getElementById("pointer-hint")!;
const selectRoom = document.getElementById("select-room") as HTMLSelectElement;
const btnRoomRefresh = document.getElementById("btn-room-refresh") as HTMLButtonElement;
const btnRoomCreate = document.getElementById("btn-room-create") as HTMLButtonElement;
const btnDisconnect = document.getElementById("btn-disconnect")!;

const btnImportVrm = document.getElementById("btn-import-vrm") as HTMLButtonElement;
const btnHudModels = document.getElementById("btn-hud-models") as HTMLButtonElement;
const btnImportVrma = document.getElementById("btn-import-vrma") as HTMLButtonElement;
const modelLibraryModal = document.getElementById("model-library-modal")!;
const btnModelAdd = document.getElementById("btn-model-add") as HTMLButtonElement;
const btnModelClose = document.getElementById("btn-model-close") as HTMLButtonElement;
const modelLibraryFeedback = document.getElementById("model-library-feedback")!;
const modelLibraryList = document.getElementById("model-library-list")!;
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

inputName.value = `Player-${Math.floor(100 + Math.random() * 900)}`;

let myPlayerId = 0;
let profileStore: ClientProfileStore | null = null;
let mySavedProfile: ClientProfile | null = null;
let autoSaveTimer: number | null = null;
let lastVmcUiUpdate = 0;
let lastLiveMicRms = 0;
let lastLiveMicTx = false;
const exprSliderEls = new Map<string, { input: HTMLInputElement; valSpan: HTMLSpanElement; dragging: boolean }>();

const DEFAULT_SERVER_PORT = 25545;

function splitServerHostPort(raw: string): { host: string; port: string } {
  const s = raw.trim();
  if (!s) return { host: "127.0.0.1", port: String(DEFAULT_SERVER_PORT) };
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(s)) {
    try {
      const u = new URL(s);
      const port = u.port || String(DEFAULT_SERVER_PORT);
      return { host: `${u.protocol}//${u.hostname}`, port };
    } catch {
      return { host: s, port: String(DEFAULT_SERVER_PORT) };
    }
  }
  const bracketMatch = /^\[([^\]]+)\](?::(\d+))?$/.exec(s);
  if (bracketMatch) {
    return { host: `[${bracketMatch[1]}]`, port: bracketMatch[2] || String(DEFAULT_SERVER_PORT) };
  }
  const colonIdx = s.lastIndexOf(":");
  if (colonIdx > 0 && s.indexOf(":") === colonIdx) {
    const maybePort = s.slice(colonIdx + 1).trim();
    if (/^\d+$/.test(maybePort)) {
      return { host: s.slice(0, colonIdx).trim() || "127.0.0.1", port: maybePort };
    }
  }
  return { host: s, port: String(DEFAULT_SERVER_PORT) };
}

function getNormalizedPort(): string {
  const n = Number(inputPort.value.trim());
  if (Number.isInteger(n) && n >= 1 && n <= 65535) {
    return String(n);
  }
  return String(DEFAULT_SERVER_PORT);
}

function composeServerAddr(): string {
  const host = inputServer.value.trim();
  if (!host) return "";
  const port = getNormalizedPort();
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(host)) {
    try {
      const u = new URL(host);
      u.port = port;
      return u.toString().replace(/\/$/, "");
    } catch {
      return `${host}:${port}`;
    }
  }
  if (host.startsWith("[") && host.endsWith("]")) {
    return `${host}:${port}`;
  }
  if (host.includes(":") && !host.startsWith("[")) {
    // Raw IPv6 address without brackets
    return `[${host}]:${port}`;
  }
  return `${host}:${port}`;
}

function flashSavedBadge(msg = "已自动保存"): void {
  profileSaveBadge.textContent = msg;
  window.setTimeout(() => {
    if (profileSaveBadge.textContent === msg) {
      profileSaveBadge.textContent = "自动保存已开启";
    }
  }, 1600);
}

function renderProfileStore(store: ClientProfileStore, preserveTypingFocus = false): void {
  profileStore = store;
  selectProfile.innerHTML = "";
  for (const p of store.profiles) {
    const opt = document.createElement("option");
    opt.value = p.uuid;
    opt.textContent = p.name;
    selectProfile.appendChild(opt);
  }
  selectProfile.value = store.activeUuid;

  const active = store.profiles.find((p) => p.uuid === store.activeUuid) ?? store.profiles[0] ?? null;
  mySavedProfile = active;
  if (!active) return;

  if (!preserveTypingFocus || document.activeElement !== inputName) {
    inputName.value = active.name;
  }
  const { host, port } = splitServerHostPort(active.lastServerAddr);
  if (!preserveTypingFocus || document.activeElement !== inputServer) {
    inputServer.value = host;
  }
  if (!preserveTypingFocus || document.activeElement !== inputPort) {
    inputPort.value = port;
  }
  inputUuid.value = active.uuid;

  if (active.hasCachedAvatar && (active.avatarAlias || active.avatarFileName)) {
    loginAvatarName.textContent =
      active.avatarAlias && active.avatarAlias !== active.avatarFileName
        ? `${active.avatarAlias} (${active.avatarFileName})`
        : active.avatarAlias || active.avatarFileName!;
    btnLoginVrm.textContent = "更换模型";
    btnLoginVrmClear.classList.remove("hidden");
  } else {
    loginAvatarName.textContent = "默认占位体（未选择 VRM）";
    btnLoginVrm.textContent = "选择模型";
    btnLoginVrmClear.classList.add("hidden");
  }
  if (!modelLibraryModal.classList.contains("hidden")) {
    renderModelLibrary();
  }
}

let editingModelId: string | null = null;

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
  const inWorld = loginOverlay.classList.contains("hidden");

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
    btnRemove.style.padding = "4px 8px";
    btnRemove.style.fontSize = "11px";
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
  world.exitPointerLock();
  editingModelId = null;
  showModelFeedback("");
  modelLibraryModal.classList.remove("hidden");
  renderModelLibrary();
}

let lastEmbeddedStatus: EmbeddedServerStatus | null = null;

function renderEmbeddedServerStatus(st: EmbeddedServerStatus | null, syncInputs = false): void {
  lastEmbeddedStatus = st;
  if (!st) return;

  if (syncInputs) {
    if (document.activeElement !== embName) embName.value = st.config.serverName;
    if (document.activeElement !== embPort) embPort.value = String(st.config.port);
    if (document.activeElement !== embPassword) embPassword.value = st.config.roomPassword ?? "";
  }

  embName.disabled = st.running;
  embPort.disabled = st.running;
  embPassword.disabled = st.running;

  if (st.running) {
    btnEmbToggle.textContent = "停止服务端";
    btnEmbToggle.classList.add("active");
    embStatusText.classList.add("online");
    embStatusText.textContent = `● 运行中 · 在线 ${st.onlinePlayers} 人 · 共享明文 ${st.sharedPlainCount} / 临时密文 ${st.diskCacheCount}`;
    const addrText = st.lanAddresses.length > 0 ? st.lanAddresses[0] : `127.0.0.1:${st.port}`;
    embAddrLabel.textContent = st.lanAddresses.length > 1 ? `${addrText} (+${st.lanAddresses.length - 1})` : addrText;
    embAddrLabel.title = st.lanAddresses.join("\n");
    embRunningRow.classList.remove("hidden");
  } else {
    btnEmbToggle.textContent = "启动服务端";
    btnEmbToggle.classList.remove("active");
    embStatusText.classList.remove("online");
    embStatusText.textContent = `未运行 · 共享明文 ${st.sharedPlainCount} 个（零重复落盘）`;
    embRunningRow.classList.add("hidden");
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

async function loadSavedProfile(): Promise<void> {
  const store = await bridge.getProfiles();
  if (store) {
    renderProfileStore(store);
  }
  await refreshEmbeddedServerStatus(true);
}

window.setInterval(() => {
  if (!loginOverlay.classList.contains("hidden") && lastEmbeddedStatus?.running) {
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
    const lastServerAddr = composeServerAddr();
    if (!name && !lastServerAddr) return;
    const updated = await bridge.updateProfile(targetUuid, {
      name: name || undefined,
      lastServerAddr: lastServerAddr || undefined,
    });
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
  exprDebugPanel.classList.add("hidden");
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

  // Sync current debug settings to the newly loaded VRM
  world.setLocalLipSyncEnabled(chkLipSyncEnable.checked);
  world.setLocalAutoBlinkEnabled(chkAutoBlinkEnable.checked);
  world.setLocalLipGain(Number(sliderLipGain.value));
}

function updateExpressionDebugTelemetry(): void {
  if (exprDebugPanel.classList.contains("hidden")) return;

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

  // Reflect live animated expression weights (e.g. blink / aa lip-sync / VRMA) on sliders not being dragged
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

function showLogin(errText?: string): void {
  myPlayerId = 0;
  resetVoiceHud();
  world.setSessionActive(false);
  resetAvatarHud();
  hud.classList.add("hidden");
  loginOverlay.classList.remove("hidden");
  void loadSavedProfile();
  if (errText) {
    loginError.textContent = errText;
    loginError.classList.remove("hidden");
  } else {
    loginError.classList.add("hidden");
  }
}

const bridge = new BridgeClient({
  onPlayerJoin(p) {
    const url = p.avatarHash
      ? bridge.getAvatarUrl(p.avatarHash, p.avatarEncrypted, p.avatarIv)
      : undefined;
    world.upsertRemotePlayer(p, url);
    updateOnlineCount();
    appendSystemMessage(`${p.name} (#${p.playerId}) 加入了房间`);
  },
  onPlayerLeave(playerId, reason) {
    world.removeRemotePlayer(playerId);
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
    for (const p of ev.players) {
      const url = p.avatarHash
        ? bridge.getAvatarUrl(p.avatarHash, p.avatarEncrypted, p.avatarIv)
        : undefined;
      world.upsertRemotePlayer(p, url);
    }
    hudRoom.textContent = `${ev.room.name} #${ev.room.roomId}`;
    updateOnlineCount();
    void refreshRoomsList(ev.room.roomId);
    appendSystemMessage(`已切换至房间 #${ev.room.roomId} · ${ev.room.name}`);
    if (world.hasLocalVrm) {
      void bridge.restoreSavedAvatar();
    }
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
  onPong(rttMs) {
    hudRtt.textContent = `${rttMs} ms`;
  },
  onDisconnected(reason) {
    showLogin(`已与服务器断开连接: ${reason}`);
  },
});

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
    hudCameraMode.textContent =
      mode === "first" ? "视角：第一人称 (按 F5 切换)" : "视角：第三人称 (按 F5 切换)";
  },
  onPointerLockChange(locked) {
    crosshair.classList.toggle("hidden", !locked);
    pointerHint.textContent = locked
      ? "视角已锁定 · 按 ESC 释放鼠标 · 按 F5 切换第一/第三人称"
      : "点击画面锁定鼠标自由转视角 · 按 ESC 释放鼠标 · 按 F5 切换第一/第三人称";
  },
});

// Push-to-Talk key (V)
window.addEventListener("keydown", (e) => {
  if (e.code !== "KeyV" || e.repeat) return;
  const el = document.activeElement;
  if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) return;
  voice.setPttPressed(true);
});
window.addEventListener("keyup", (e) => {
  if (e.code === "KeyV") {
    voice.setPttPressed(false);
  }
});
window.addEventListener("blur", () => voice.setPttPressed(false));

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

btnDiscover.addEventListener("click", async () => {
  btnDiscover.disabled = true;
  btnDiscover.textContent = "扫描中...";
  discoveredList.innerHTML = "";
  const scanPort = Number(getNormalizedPort());
  try {
    const servers = await bridge.discoverLanServers(scanPort);
    discoveredList.classList.remove("hidden");
    if (servers.length === 0) {
      const empty = document.createElement("div");
      empty.className = "discovered-item";
      empty.textContent = `未发现局域网服务端（扫描 UDP ${scanPort}）`;
      discoveredList.appendChild(empty);
    } else {
      for (const s of servers) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "discovered-item";
        const addr = `${s.host}:${s.port}`;
        const lock = s.passwordEnabled ? " 🔒" : "";
        btn.innerHTML = `<span>${s.name}${lock}</span><span>${addr} (${s.players}/${s.maxPlayers})</span>`;
        btn.addEventListener("click", () => {
          inputServer.value = s.host;
          inputPort.value = String(s.port);
          scheduleProfileAutoSave();
        });
        discoveredList.appendChild(btn);
      }
    }
  } finally {
    btnDiscover.disabled = false;
    btnDiscover.textContent = "扫描";
  }
});

void loadSavedProfile();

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
      ? `确定删除配置「${mySavedProfile.name}」吗？这是最后一个配置，删除后将自动新建一个空白配置。`
      : `确定删除配置「${mySavedProfile.name}」吗？此操作不可撤销。`;
  deleteConfirmBox.classList.remove("hidden");
});

btnDelCancel.addEventListener("click", () => {
  deleteConfirmBox.classList.add("hidden");
});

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
inputServer.addEventListener("input", () => {
  // If user pastes "host:port" into the host field, automatically split port into #input-port
  const raw = inputServer.value.trim();
  const match = /^([^:\s\/]+):(\d{1,5})$/.exec(raw);
  if (match) {
    const p = Number(match[2]);
    if (p >= 1 && p <= 65535) {
      inputServer.value = match[1];
      inputPort.value = String(p);
    }
  }
  scheduleProfileAutoSave();
});
inputPort.addEventListener("input", scheduleProfileAutoSave);

btnEmbToggle.addEventListener("click", async () => {
  btnEmbToggle.disabled = true;
  embError.classList.add("hidden");
  try {
    if (lastEmbeddedStatus?.running) {
      const st = await bridge.stopEmbeddedServer();
      renderEmbeddedServerStatus(st, false);
    } else {
      const rawPort = Number(embPort.value.trim());
      const port = Number.isInteger(rawPort) && rawPort >= 1 && rawPort <= 65535 ? rawPort : 25545;
      const baseCfg = lastEmbeddedStatus?.config ?? {
        serverName: "VRMLan Embedded",
        port: 25545,
        maxPlayers: 32,
        roomPassword: "",
        voiceMaxDistance: 0,
        enableLanDiscovery: true,
        avatarCacheTtlDays: 7,
      };
      const st = await bridge.startEmbeddedServer({
        ...baseCfg,
        serverName: embName.value.trim() || "VRMLan Embedded",
        port,
        roomPassword: embPassword.value,
      });
      renderEmbeddedServerStatus(st, true);
    }
  } catch (err) {
    embError.textContent = err instanceof Error ? err.message : String(err);
    embError.classList.remove("hidden");
  } finally {
    btnEmbToggle.disabled = false;
  }
});

btnEmbFill.addEventListener("click", () => {
  if (!lastEmbeddedStatus?.running) return;
  inputServer.value = "127.0.0.1";
  inputPort.value = String(lastEmbeddedStatus.port);
  inputPassword.value = embPassword.value;
  scheduleProfileAutoSave();
});

btnLoginVrm.addEventListener("click", () => fileLoginVrm.click());
btnLoginModels.addEventListener("click", openModelLibraryModal);
btnHudModels.addEventListener("click", openModelLibraryModal);
btnModelClose.addEventListener("click", () => modelLibraryModal.classList.add("hidden"));
modelLibraryModal.addEventListener("click", (e) => {
  if (e.target === modelLibraryModal) {
    modelLibraryModal.classList.add("hidden");
  }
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
fileLoginVrm.addEventListener("change", async () => {
  const file = fileLoginVrm.files?.[0];
  fileLoginVrm.value = "";
  if (!file || !mySavedProfile) return;

  btnLoginVrm.disabled = true;
  loginAvatarName.textContent = `保存中：${file.name}...`;
  loginError.classList.add("hidden");
  try {
    const buffer = await file.arrayBuffer();
    const updated = await bridge.saveProfileAvatar(mySavedProfile.uuid, buffer, file.name);
    if (updated) {
      renderProfileStore(updated);
      flashSavedBadge("模型已自动保存");
    }
  } catch (err) {
    loginError.textContent = err instanceof Error ? err.message : String(err);
    loginError.classList.remove("hidden");
    await loadSavedProfile();
  } finally {
    btnLoginVrm.disabled = false;
  }
});

btnLoginVrmClear.addEventListener("click", async () => {
  if (!mySavedProfile) return;
  const updated = await bridge.clearProfileAvatar(mySavedProfile.uuid);
  if (updated) {
    renderProfileStore(updated);
    flashSavedBadge("已清除模型");
  }
});

loginForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const name = inputName.value.trim();
  const serverAddr = composeServerAddr();
  const password = inputPassword.value;
  const uuid = inputUuid.value.trim();
  if (!name || !serverAddr) return;

  btnConnect.disabled = true;
  loginError.classList.add("hidden");
  try {
    await voice.resumeAudioContext();
    const welcome = await bridge.connect(serverAddr, name, password, uuid);
    myPlayerId = welcome.playerId;
    chatLog.innerHTML = "";
    resetAvatarHud();
    resetVoiceHud();
    world.setSessionActive(true, name, welcome.playerId);

    for (const p of welcome.players) {
      const url = p.avatarHash
        ? bridge.getAvatarUrl(p.avatarHash, p.avatarEncrypted, p.avatarIv)
        : undefined;
      world.upsertRemotePlayer(p, url);
    }

    const shortUuid = (welcome.uuid || uuid).slice(0, 8);
    hudRoom.textContent = `${welcome.room.name} #${welcome.room.roomId}`;
    hudEnc.classList.toggle("hidden", !welcome.encrypted);
    hudMe.textContent = shortUuid ? `${name} (${shortUuid})` : `${name} (#${welcome.playerId})`;
    hudRtt.textContent = "-- ms";
    updateOnlineCount();
    appendSystemMessage(
      `已进入 ${welcome.room.name} (${welcome.encrypted ? "X25519 + AES-256-GCM 加密中" : "明文模式"})`
    );

    loginOverlay.classList.add("hidden");
    hud.classList.remove("hidden");
    void refreshRoomsList(welcome.room.roomId);
    void refreshMicDevices(true);
    void autoRestoreSavedAvatar();
  } catch (err) {
    loginError.textContent = err instanceof Error ? err.message : String(err);
    loginError.classList.remove("hidden");
  } finally {
    btnConnect.disabled = false;
  }
});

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

btnRoomRefresh.addEventListener("click", () => {
  void refreshRoomsList();
});

btnRoomCreate.addEventListener("click", () => {
  const roomName = window.prompt("输入新房间名称：", `${inputName.value.trim()}的房间`);
  if (roomName && roomName.trim()) {
    void bridge.createRoom(roomName.trim());
  }
});

btnDisconnect.addEventListener("click", () => {
  bridge.disconnect();
  showLogin();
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
        : `已预加载动画：${file.name}（导入 VRM 后自动播放）`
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
  const willShow = exprDebugPanel.classList.contains("hidden");
  exprDebugPanel.classList.toggle("hidden", !willShow);
  btnExprDebugToggle.classList.toggle("active", willShow);
  if (willShow) {
    rebuildExpressionDebugSliders();
    updateExpressionDebugTelemetry();
  }
});

btnExprClose.addEventListener("click", () => {
  exprDebugPanel.classList.add("hidden");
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

btnMicRefresh.addEventListener("click", () => {
  void refreshMicDevices(true);
});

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
  if (!text) return;
  chatInput.value = "";
  await bridge.sendChat(text);
  chatInput.blur();
});
