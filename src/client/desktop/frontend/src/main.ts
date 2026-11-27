import "./style.css";
import { BridgeClient } from "./bridge/BridgeClient";
import { World } from "./scene/World";

const canvasRoot = document.getElementById("canvas-root")!;
const loginOverlay = document.getElementById("login-overlay")!;
const loginForm = document.getElementById("login-form") as HTMLFormElement;
const inputName = document.getElementById("input-name") as HTMLInputElement;
const inputServer = document.getElementById("input-server") as HTMLInputElement;
const loginError = document.getElementById("login-error")!;
const btnConnect = document.getElementById("btn-connect") as HTMLButtonElement;

const hud = document.getElementById("hud")!;
const hudRoom = document.getElementById("hud-room")!;
const hudMe = document.getElementById("hud-me")!;
const hudCount = document.getElementById("hud-count")!;
const hudRtt = document.getElementById("hud-rtt")!;
const hudCoords = document.getElementById("hud-coords")!;
const btnDisconnect = document.getElementById("btn-disconnect")!;

const btnImportVrm = document.getElementById("btn-import-vrm") as HTMLButtonElement;
const btnImportVrma = document.getElementById("btn-import-vrma") as HTMLButtonElement;
const fileVrm = document.getElementById("file-vrm") as HTMLInputElement;
const fileVrma = document.getElementById("file-vrma") as HTMLInputElement;
const vrmaControls = document.getElementById("vrma-controls")!;
const btnVrmaPause = document.getElementById("btn-vrma-pause") as HTMLButtonElement;
const btnVrmaStop = document.getElementById("btn-vrma-stop") as HTMLButtonElement;
const avatarStatus = document.getElementById("avatar-status")!;
const vmcStatus = document.getElementById("vmc-status")!;

const chatLog = document.getElementById("chat-log")!;
const chatForm = document.getElementById("chat-form") as HTMLFormElement;
const chatInput = document.getElementById("chat-input") as HTMLInputElement;

inputName.value = `Player-${Math.floor(100 + Math.random() * 900)}`;

let myPlayerId = 0;
let lastVmcUiUpdate = 0;

function appendSystemMessage(text: string): void {
  const div = document.createElement("div");
  div.className = "chat-line sys";
  div.textContent = `[系统] ${text}`;
  chatLog.appendChild(div);
  chatLog.scrollTop = chatLog.scrollHeight;
}

function appendChatMessage(name: string, text: string): void {
  const div = document.createElement("div");
  div.className = "chat-line";
  const strong = document.createElement("strong");
  strong.textContent = `${name}: `;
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
}

function showLogin(errText?: string): void {
  myPlayerId = 0;
  world.setSessionActive(false);
  resetAvatarHud();
  hud.classList.add("hidden");
  loginOverlay.classList.remove("hidden");
  if (errText) {
    loginError.textContent = errText;
    loginError.classList.remove("hidden");
  } else {
    loginError.classList.add("hidden");
  }
}

const bridge = new BridgeClient({
  onPlayerJoin(p) {
    const url = p.avatarHash ? bridge.getAvatarUrl(p.avatarHash) : undefined;
    world.upsertRemotePlayer(p, url);
    updateOnlineCount();
    appendSystemMessage(`${p.name} (#${p.playerId}) 加入了大厅`);
  },
  onPlayerLeave(playerId, reason) {
    world.removeRemotePlayer(playerId);
    updateOnlineCount();
    appendSystemMessage(`玩家 #${playerId} 离开了大厅 (${reason})`);
  },
  onAvatarUpdated(ev) {
    if (ev.playerId === myPlayerId || !ev.avatarHash) return;
    const url = bridge.getAvatarUrl(ev.avatarHash);
    void world.loadRemoteAvatar(ev.playerId, ev.avatarHash, url);
    appendSystemMessage(`玩家 #${ev.playerId} 切换了 VRM 模型 (${ev.avatarHash.slice(0, 8)})`);
  },
  onTransform(playerId, tf) {
    world.applyRemoteTransform(playerId, tf);
  },
  onVmc(playerId, oscBytes) {
    world.applyRemoteVmc(playerId, oscBytes);
  },
  onChat(msg) {
    appendChatMessage(msg.name, msg.text);
  },
  onPong(rttMs) {
    hudRtt.textContent = `${rttMs} ms`;
  },
  onDisconnected(reason) {
    showLogin(`已与服务器断开连接: ${reason}`);
  },
});

const world = new World(canvasRoot, {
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
});

loginForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const name = inputName.value.trim();
  const serverAddr = inputServer.value.trim();
  if (!name || !serverAddr) return;

  btnConnect.disabled = true;
  loginError.classList.add("hidden");
  try {
    const welcome = await bridge.connect(serverAddr, name);
    myPlayerId = welcome.playerId;
    chatLog.innerHTML = "";
    resetAvatarHud();
    world.setSessionActive(true, name, welcome.playerId);

    for (const p of welcome.players) {
      const url = p.avatarHash ? bridge.getAvatarUrl(p.avatarHash) : undefined;
      world.upsertRemotePlayer(p, url);
    }

    hudRoom.textContent = `${welcome.room.name} #${welcome.room.roomId}`;
    hudMe.textContent = `${name} (#${welcome.playerId})`;
    hudRtt.textContent = "-- ms";
    updateOnlineCount();
    appendSystemMessage(
      `已进入 ${welcome.room.name} (${bridge.isLoopbackMode ? "MyGo Go Core" : "Direct WS"})`
    );

    loginOverlay.classList.add("hidden");
    hud.classList.remove("hidden");
  } catch (err) {
    loginError.textContent = err instanceof Error ? err.message : String(err);
    loginError.classList.remove("hidden");
  } finally {
    btnConnect.disabled = false;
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
    // Parse locally first so the user sees their VRM immediately.
    await world.setLocalVrm(buffer.slice(0));
    avatarStatus.textContent = `同步缓存中：${file.name}...`;

    const res = await bridge.uploadAvatar(buffer, file.name);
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

chatForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const text = chatInput.value.trim();
  if (!text) return;
  chatInput.value = "";
  await bridge.sendChat(text);
  chatInput.blur();
});
