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

const chatLog = document.getElementById("chat-log")!;
const chatForm = document.getElementById("chat-form") as HTMLFormElement;
const chatInput = document.getElementById("chat-input") as HTMLInputElement;

// Populate default random nickname
inputName.value = `Player-${Math.floor(100 + Math.random() * 900)}`;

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

function showLogin(errText?: string): void {
  world.setSessionActive(false);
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
    world.upsertRemotePlayer(p);
    updateOnlineCount();
    appendSystemMessage(`${p.name} (#${p.playerId}) 加入了大厅`);
  },
  onPlayerLeave(playerId, reason) {
    world.removeRemotePlayer(playerId);
    updateOnlineCount();
    appendSystemMessage(`玩家 #${playerId} 离开了大厅 (${reason})`);
  },
  onTransform(playerId, tf) {
    world.applyRemoteTransform(playerId, tf);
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
    chatLog.innerHTML = "";
    world.setSessionActive(true, name, welcome.playerId);
    for (const p of welcome.players) {
      world.upsertRemotePlayer(p);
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

chatForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const text = chatInput.value.trim();
  if (!text) return;
  chatInput.value = "";
  await bridge.sendChat(text);
  chatInput.blur();
});
