import {
  AvatarUpdatedData,
  BotAsrRmsEvent,
  BotConfig,
  BotRuntimeStatus,
  BotVoicePartial,
  BotVoiceTranscript,
  ChatBroadcastData,
  ClientProfileStore,
  decodeBinaryFrame,
  decodeTransformPayload,
  DiscoveryServer,
  EmbeddedServerConfig,
  EmbeddedServerStatus,
  encodeTransformFrame,
  encodeVmcFrame,
  encodeVoiceFrame,
  FLAG_VMC_EXTERNAL_LOCAL,
  MSG_TRANSFORM,
  MSG_VMC_OSC,
  MSG_VOICE,
  PlayerRoleUpdatedData,
  PlayerPhotoBroadcastData,
  PlayerStatusBroadcastData,
  PlayerState,
  RoomInfo,
  RoomLayoutUpdatedData,
  RoomSwitchedData,
  RoomWorldType,
  RoomWorldUpdatedData,
  SeatUpdatedData,
  ServerErrorData,
  ServerPingResult,
  ServerPingTarget,
  Transform,
  UploadAvatarResult,
  WelcomeData,
  XRWorldSyncData,
} from "./protocol";

export interface BridgeHandlers {
  onPlayerJoin: (player: PlayerState) => void;
  onPlayerLeave: (playerId: number, reason: string) => void;
  onAvatarUpdated: (ev: AvatarUpdatedData) => void;
  onRoomSwitched: (ev: RoomSwitchedData) => void;
  onSeatUpdated: (ev: SeatUpdatedData) => void;
  onRoomLayoutUpdated: (ev: RoomLayoutUpdatedData) => void;
  onRoomWorldUpdated: (ev: RoomWorldUpdatedData) => void;
  onXRWorldSync: (ev: XRWorldSyncData) => void;
  onPlayerRoleUpdated: (ev: PlayerRoleUpdatedData) => void;
  onBridgeSocketOpen?: () => void;
  onServerError: (ev: ServerErrorData) => void;
  onTransform: (playerId: number, tf: Transform) => void;
  onVmc: (playerId: number, oscBytes: Uint8Array) => void;
  onVoice: (playerId: number, flags: number, audioBytes: Uint8Array) => void;
  onChat: (msg: ChatBroadcastData) => void;
  onPlayerPhoto?: (photo: PlayerPhotoBroadcastData) => void;
  onPlayerStatus?: (ev: PlayerStatusBroadcastData) => void;
  onPong: (rttMs: number) => void;
  onDisconnected: (reason: string) => void;
  onBotStateChanged?: (status: BotRuntimeStatus) => void;
  onBotMoveInput?: (input: Record<string, unknown>) => void;
  onBotVoiceRms?: (rms: number, speaking: boolean) => void;
  onBotExternalVmc?: (oscBytes: Uint8Array) => void;
  onBotAsrTranscript?: (tr: BotVoiceTranscript) => void;
  onBotAsrPartial?: (p: BotVoicePartial) => void;
  onBotAsrRms?: (ev: BotAsrRmsEvent) => void;
  onNativePointerDelta?: (dx: number, dy: number) => void;
  onNativePointerLock?: (locked: boolean) => void;
}

export type BridgeRpcHandler = (method: string, params: Record<string, unknown>) => Promise<unknown>;

/**
 * BridgeClient connects the Three.js WebView to the local Go client/core
 * loopback bridge started by MyGo desktop shell.
 */
export class BridgeClient {
  private bridgeAddr: string | null;
  private ws: WebSocket | null = null;
  private wsConnecting: Promise<void> | null = null;
  private controlChannelActive = false;
  private reconnectTimer: number | null = null;
  private rpcHandler: BridgeRpcHandler | null = null;
  private directServerAddr: string | null = null;
  private handlers: BridgeHandlers;
  private playerId = 0;
  private seqTransform = 0;
  private seqVmc = 0;
  private seqVoice = 0;
  private seqText = 0;
  private pingTimer: number | null = null;

  constructor(handlers: BridgeHandlers) {
    this.handlers = handlers;
    const params = new URLSearchParams(window.location.search);
    this.bridgeAddr = params.get("bridge");
  }

  public get isLoopbackMode(): boolean {
    return Boolean(this.bridgeAddr);
  }

  public setRpcHandler(handler: BridgeRpcHandler | null): void {
    this.rpcHandler = handler;
  }

  public startControlChannel(): void {
    if (!this.bridgeAddr) return;
    this.controlChannelActive = true;
    void this.ensureGoBridgeSocket().catch(() => {});
  }

  private async ensureGoBridgeSocket(): Promise<void> {
    if (!this.bridgeAddr) return;
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      return;
    }
    if (this.wsConnecting) {
      return this.wsConnecting;
    }
    const addr = this.bridgeAddr;
    this.wsConnecting = new Promise<void>((resolve, reject) => {
      const ws = new WebSocket(`ws://${addr}/bridge/ws`);
      ws.binaryType = "arraybuffer";
      let settled = false;

      ws.onopen = () => {
        settled = true;
        this.ws = ws;
        this.wsConnecting = null;
        if (this.reconnectTimer !== null) {
          window.clearTimeout(this.reconnectTimer);
          this.reconnectTimer = null;
        }
        this.handlers.onBridgeSocketOpen?.();
        resolve();
      };
      ws.onerror = () => {
        if (!settled) {
          settled = true;
          this.wsConnecting = null;
          reject(new Error("无法连接到本地 Go Bridge WebSocket"));
        }
      };
      ws.onmessage = (ev) => this.handleMessage(ev.data);
      ws.onclose = () => {
        if (this.ws === ws) {
          this.ws = null;
        }
        if (this.wsConnecting) {
          this.wsConnecting = null;
        }
        if (this.controlChannelActive && this.reconnectTimer === null) {
          this.reconnectTimer = window.setTimeout(() => {
            this.reconnectTimer = null;
            if (this.controlChannelActive) {
              void this.ensureGoBridgeSocket().catch(() => {});
            }
          }, 1000);
        }
      };
    });
    return this.wsConnecting;
  }

  public async getBotStatus(): Promise<BotRuntimeStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/bot/status`);
    if (!res.ok) return null;
    return (await res.json()) as BotRuntimeStatus;
  }

  public async saveBotConfig(
    patch: Partial<BotConfig> & { regenerateToken?: boolean }
  ): Promise<BotRuntimeStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/bot/config`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(patch),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(body.error || `保存 Bot 配置失败 (${res.status})`);
    }
    return body as BotRuntimeStatus;
  }

  public async setBotActive(active: boolean): Promise<BotRuntimeStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/bot/toggle`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ active }),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(body.error || `切换 Bot 模式失败 (${res.status})`);
    }
    return body as BotRuntimeStatus;
  }

  public async setBotManualTakeover(manualTakeover: boolean): Promise<BotRuntimeStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/bot/takeover`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ manualTakeover }),
    });
    if (!res.ok) return null;
    return (await res.json()) as BotRuntimeStatus;
  }

  public async getProfiles(): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/profiles`);
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async selectProfile(uuid: string): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/profiles/select`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ uuid }),
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async createProfile(name = ""): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/profiles/create`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name }),
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async updateProfile(
    uuid: string,
    patch: { name?: string; lastServerAddr?: string }
  ): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/profiles/${encodeURIComponent(uuid)}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(patch),
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async saveCameraMode(cameraMode: "third" | "first"): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/preferences`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ cameraMode }),
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async getNativePointerLockStatus(): Promise<{ supported: boolean; locked: boolean }> {
    if (!this.bridgeAddr) return { supported: false, locked: false };
    try {
      const res = await fetch(`http://${this.bridgeAddr}/bridge/pointer-lock`);
      if (!res.ok) return { supported: false, locked: false };
      const body = (await res.json()) as { supported?: unknown; locked?: unknown };
      return {
        supported: Boolean(body.supported),
        locked: Boolean(body.locked),
      };
    } catch {
      return { supported: false, locked: false };
    }
  }

  public async setNativePointerLock(locked: boolean): Promise<{ supported: boolean; locked: boolean }> {
    if (!this.bridgeAddr) return { supported: false, locked: false };
    try {
      const res = await fetch(`http://${this.bridgeAddr}/bridge/pointer-lock`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ locked }),
      });
      if (!res.ok) return { supported: false, locked: false };
      const body = (await res.json()) as { supported?: unknown; locked?: unknown };
      return {
        supported: Boolean(body.supported),
        locked: Boolean(body.locked),
      };
    } catch {
      return { supported: false, locked: false };
    }
  }

  public async deleteProfile(uuid: string): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/profiles/${encodeURIComponent(uuid)}`, {
      method: "DELETE",
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async saveProfileAvatar(
    uuid: string,
    buffer: ArrayBuffer,
    fileName: string
  ): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(
      `http://${this.bridgeAddr}/bridge/profiles/${encodeURIComponent(uuid)}/avatar?name=${encodeURIComponent(fileName)}`,
      {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream" },
        body: buffer,
      }
    );
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new Error(body.error || `保存模型失败 (${res.status})`);
    }
    return (await res.json()) as ClientProfileStore;
  }

  public async clearProfileAvatar(uuid: string): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/profiles/${encodeURIComponent(uuid)}/avatar`, {
      method: "DELETE",
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async getEmbeddedServerStatus(): Promise<EmbeddedServerStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/embedded-server/status`);
    if (!res.ok) return null;
    return (await res.json()) as EmbeddedServerStatus;
  }

  public async startEmbeddedServer(cfg: EmbeddedServerConfig): Promise<EmbeddedServerStatus> {
    const res = await fetch(`http://${this.bridgeAddr}/bridge/embedded-server/start`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(cfg),
    });
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body.error || `启动内置服务端失败 (${res.status})`);
    }
    return body as EmbeddedServerStatus;
  }

  public async stopEmbeddedServer(): Promise<EmbeddedServerStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/embedded-server/stop`, { method: "POST" });
    if (!res.ok) return null;
    return (await res.json()) as EmbeddedServerStatus;
  }

  public async saveEmbeddedServerConfig(cfg: EmbeddedServerConfig): Promise<EmbeddedServerStatus | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/embedded-server/config`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(cfg),
    });
    if (!res.ok) return null;
    return (await res.json()) as EmbeddedServerStatus;
  }

  public async addServer(srv: { name: string; host: string; port: number }): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/servers`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(srv),
    });
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body.error || `添加服务器失败 (${res.status})`);
    }
    return body as ClientProfileStore;
  }

  public async updateServer(
    id: string,
    srv: { name: string; host: string; port: number }
  ): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/servers/${encodeURIComponent(id)}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(srv),
    });
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body.error || `更新服务器失败 (${res.status})`);
    }
    return body as ClientProfileStore;
  }

  public async deleteServer(id: string): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/servers/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async pingServers(targets: ServerPingTarget[]): Promise<ServerPingResult[]> {
    if (!this.bridgeAddr || targets.length === 0) return [];
    const res = await fetch(`http://${this.bridgeAddr}/bridge/servers/ping`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ targets }),
    });
    if (!res.ok) return [];
    const body = await res.json();
    return (body.results || []) as ServerPingResult[];
  }

  public async pickModels(): Promise<
    (ClientProfileStore & { canceled?: boolean; addedCount?: number; skipped?: string[] }) | null
  > {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/models/pick`, { method: "POST" });
    if (!res.ok) return null;
    return await res.json();
  }

  public async renameModel(id: string, alias: string): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/models/${encodeURIComponent(id)}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ alias }),
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async relocateModel(id: string): Promise<(ClientProfileStore & { canceled?: boolean }) | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/models/${encodeURIComponent(id)}/relocate`, {
      method: "POST",
    });
    if (!res.ok) return null;
    return await res.json();
  }

  public async removeModel(id: string): Promise<ClientProfileStore | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/models/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
    if (!res.ok) return null;
    return (await res.json()) as ClientProfileStore;
  }

  public async selectModel(
    id: string,
    wearNow = false
  ): Promise<
    | (ClientProfileStore & {
        plainHash?: string;
        modelId?: string;
        alias?: string;
        fileName?: string;
        hash?: string;
        uploaded?: boolean;
      })
    | null
  > {
    if (!this.bridgeAddr) return null;
    const res = await fetch(
      `http://${this.bridgeAddr}/bridge/models/${encodeURIComponent(id)}/select${wearNow ? "?wear=1" : ""}`,
      { method: "POST" }
    );
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body.error || `切换模型失败 (${res.status})`);
    }
    return body;
  }

  public async connect(
    serverAddr: string,
    name: string,
    password = "",
    uuid = "",
    roomId?: number
  ): Promise<WelcomeData> {
    this.disconnect();
    if (this.bridgeAddr) {
      return this.connectViaGoBridge(serverAddr, name, password, uuid, roomId);
    }
    return this.connectDirectWS(serverAddr, name);
  }

  private async connectViaGoBridge(
    serverAddr: string,
    name: string,
    password: string,
    uuid: string,
    roomId?: number
  ): Promise<WelcomeData> {
    const base = `http://${this.bridgeAddr}`;
    const payload: Record<string, unknown> = { serverAddr, name, password, uuid };
    if (roomId !== undefined) {
      payload.roomId = roomId;
    }
    const res = await fetch(`${base}/bridge/connect`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const body = await res.json();
    if (!res.ok) {
      throw new Error(body.error || `连接失败 (${res.status})`);
    }
    const welcome = body as WelcomeData;
    this.playerId = welcome.playerId;

    await this.ensureGoBridgeSocket();

    return welcome;
  }

  private async connectDirectWS(serverAddr: string, name: string): Promise<WelcomeData> {
    this.directServerAddr = serverAddr.trim();
    const cleaned = this.directServerAddr.replace(/^https?:\/\//, "").replace(/^wss?:\/\//, "");
    const wsURL = `ws://${cleaned}/ws`;

    return new Promise<WelcomeData>((resolve, reject) => {
      const ws = new WebSocket(wsURL);
      ws.binaryType = "arraybuffer";
      let settled = false;

      ws.onopen = () => {
        ws.send(
          JSON.stringify({
            type: "hello",
            seq: ++this.seqText,
            data: {
              protocolVersion: 1,
              name,
              clientType: 2,
              roomId: 0,
              avatarHash: "",
            },
          })
        );
      };

      ws.onerror = () => {
        if (!settled) {
          settled = true;
          reject(new Error(`无法连接到 ${wsURL}`));
        }
      };

      ws.onmessage = (ev) => {
        if (!settled && typeof ev.data === "string") {
          const env = JSON.parse(ev.data);
          if (env.type === "welcome") {
            settled = true;
            this.ws = ws;
            this.playerId = env.data.playerId;
            this.startDirectPing();
            resolve(env.data as WelcomeData);
            return;
          }
          if (env.type === "error") {
            settled = true;
            ws.close();
            reject(new Error(env.data?.message || "加入房间被拒绝"));
            return;
          }
        }
        this.handleMessage(ev.data);
      };

      ws.onclose = () => {
        this.stopDirectPing();
        if (this.ws === ws) {
          this.ws = null;
          this.handlers.onDisconnected("connection_closed");
        }
      };
    });
  }

  private startDirectPing(): void {
    this.stopDirectPing();
    this.pingTimer = window.setInterval(() => {
      if (this.ws && this.ws.readyState === WebSocket.OPEN) {
        this.ws.send(JSON.stringify({ type: "ping", seq: ++this.seqText, data: { t: Date.now() } }));
      }
    }, 5000);
  }

  private stopDirectPing(): void {
    if (this.pingTimer !== null) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
  }

  public async sendChat(text: string): Promise<void> {
    if (!text.trim()) return;
    if (this.bridgeAddr) {
      await fetch(`http://${this.bridgeAddr}/bridge/chat`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text }),
      });
      return;
    }
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify({ type: "chat", seq: ++this.seqText, data: { text } }));
    }
  }

  public sendTransform(tf: Transform): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    const frame = encodeTransformFrame(this.playerId, ++this.seqTransform, tf);
    this.ws.send(frame);
  }

  public sendVmc(oscPayload: Uint8Array): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    const frame = encodeVmcFrame(this.playerId, ++this.seqVmc, oscPayload);
    this.ws.send(frame);
  }

  public sendVoice(codecFlag: number, audioPayload: Uint8Array): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    const frame = encodeVoiceFrame(this.playerId, ++this.seqVoice, codecFlag, audioPayload);
    this.ws.send(frame);
  }

  public async discoverLanServers(port = 25545): Promise<DiscoveryServer[]> {
    if (!this.bridgeAddr) return [];
    const res = await fetch(`http://${this.bridgeAddr}/bridge/discover?port=${port}`);
    if (!res.ok) return [];
    const body = await res.json();
    return (body.servers || []) as DiscoveryServer[];
  }

  public async fetchRooms(): Promise<RoomInfo[]> {
    if (this.bridgeAddr) {
      const res = await fetch(`http://${this.bridgeAddr}/bridge/rooms`);
      if (!res.ok) return [];
      const body = await res.json();
      return (body.rooms || []) as RoomInfo[];
    }
    return [];
  }

  public async createRoom(name: string, layoutType?: number, roundRadius?: number): Promise<void> {
    if (this.bridgeAddr) {
      const payload: Record<string, unknown> = { name };
      if (layoutType !== undefined) payload.layoutType = layoutType;
      if (typeof roundRadius === "number" && Number.isFinite(roundRadius) && roundRadius > 0) {
        payload.roundRadius = roundRadius;
      }
      await fetch(`http://${this.bridgeAddr}/bridge/rooms/create`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
    }
  }

  public async switchRoom(roomId: number): Promise<void> {
    if (this.bridgeAddr) {
      await fetch(`http://${this.bridgeAddr}/bridge/rooms/switch`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ roomId }),
      });
    }
  }

  public async selectSeat(seatIndex: number): Promise<void> {
    if (this.bridgeAddr) {
      await fetch(`http://${this.bridgeAddr}/bridge/seat/select`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ seatIndex }),
      });
    }
  }

  public async updateRoomLayout(layoutType: number, roundRadius?: number): Promise<void> {
    if (this.bridgeAddr) {
      const payload: Record<string, unknown> = { layoutType };
      if (typeof roundRadius === "number" && Number.isFinite(roundRadius) && roundRadius > 0) {
        payload.roundRadius = roundRadius;
      }
      await fetch(`http://${this.bridgeAddr}/bridge/rooms/layout`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
    }
  }

  public async updateRoomWorld(
    action: "set_type" | "takeover" | "release" | "reset_origin",
    worldType: RoomWorldType,
    worldAssetHash = ""
  ): Promise<void> {
    if (this.bridgeAddr) {
      const payload: Record<string, unknown> = { action, worldType, worldAssetHash };
      await fetch(`http://${this.bridgeAddr}/bridge/rooms/world`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
    }
  }

  public async setWorldSubscribed(subscribed: boolean): Promise<void> {
    if (this.bridgeAddr) {
      await fetch(`http://${this.bridgeAddr}/bridge/world/subscribe`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ subscribed }),
      });
    }
  }

  public async updatePlayerRole(playerId: number, uuid: string, isAdmin: boolean): Promise<void> {
    if (this.bridgeAddr) {
      await fetch(`http://${this.bridgeAddr}/bridge/players/role`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ playerId, uuid, isAdmin }),
      });
    }
  }

  public getLocalPlainAvatarUrl(plainHash: string): string {
    return `http://${this.bridgeAddr}/bridge/avatar/local/${encodeURIComponent(plainHash)}`;
  }

  public getTempVrmaUrl(token: string): string {
    return `http://${this.bridgeAddr}/bridge/bot/vrma/${encodeURIComponent(token)}`;
  }

  public async restoreSavedAvatar(): Promise<UploadAvatarResult | null> {
    if (!this.bridgeAddr) return null;
    const res = await fetch(`http://${this.bridgeAddr}/bridge/avatar/restore`, { method: "POST" });
    if (!res.ok) return null;
    return (await res.json()) as UploadAvatarResult;
  }

  public getAvatarUrl(hash: string, encrypted = false, iv = ""): string {
    if (this.bridgeAddr) {
      const qs = new URLSearchParams();
      if (encrypted) qs.set("encrypted", "1");
      if (iv) qs.set("iv", iv);
      const q = qs.toString();
      return `http://${this.bridgeAddr}/bridge/avatar/${encodeURIComponent(hash)}${q ? `?${q}` : ""}`;
    }
    const cleaned = (this.directServerAddr ?? "").replace(/^https?:\/\//, "").replace(/^wss?:\/\//, "");
    return `http://${cleaned}/api/v1/avatars/${encodeURIComponent(hash)}`;
  }

  public async uploadAvatar(buffer: ArrayBuffer, fileName: string): Promise<UploadAvatarResult> {
    if (this.bridgeAddr) {
      const url = `http://${this.bridgeAddr}/bridge/avatar/upload?name=${encodeURIComponent(fileName)}`;
      const res = await fetch(url, {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream" },
        body: buffer,
      });
      const body = await res.json();
      if (!res.ok) {
        throw new Error(body.error || `上传模型失败 (${res.status})`);
      }
      return body as UploadAvatarResult;
    }

    // Direct browser fallback: compute SHA-256 -> HEAD -> PUT -> WS avatar_update
    const digest = await crypto.subtle.digest("SHA-256", buffer);
    const hash = Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, "0"))
      .join("");
    const cleaned = (this.directServerAddr ?? "").replace(/^https?:\/\//, "").replace(/^wss?:\/\//, "");
    const avatarUrl = `http://${cleaned}/api/v1/avatars/${hash}`;

    let uploaded = false;
    const head = await fetch(avatarUrl, { method: "HEAD" });
    if (head.status !== 200) {
      const put = await fetch(avatarUrl, {
        method: "PUT",
        headers: { "Content-Type": "application/octet-stream" },
        body: buffer,
      });
      if (!put.ok) {
        throw new Error(`上传 VRM 失败 (${put.status})`);
      }
      uploaded = put.status === 201;
    }
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(
        JSON.stringify({
          type: "avatar_update",
          seq: ++this.seqText,
          data: { avatarHash: hash, fileName, fileSize: buffer.byteLength },
        })
      );
    }
    return { hash, fileName, size: buffer.byteLength, uploaded };
  }

  public disconnect(): void {
    this.stopDirectPing();
    if (this.bridgeAddr) {
      void fetch(`http://${this.bridgeAddr}/bridge/disconnect`, { method: "POST" }).catch(() => {});
    } else if (this.ws) {
      const prev = this.ws;
      this.ws = null;
      prev.close();
    }
    this.playerId = 0;
  }

  private handleMessage(data: string | ArrayBuffer): void {
    if (typeof data === "string") {
      try {
        const env = JSON.parse(data);
        if (env.type === "rpc_req" && typeof env.requestId === "string" && typeof env.method === "string") {
          void this.dispatchRpcRequest(env.requestId, env.method, (env.params ?? {}) as Record<string, unknown>);
          return;
        }
        switch (env.type) {
          case "player_join":
            this.handlers.onPlayerJoin(env.data as PlayerState);
            break;
          case "player_leave":
            this.handlers.onPlayerLeave(env.data.playerId, env.data.reason || "disconnect");
            break;
          case "avatar_updated":
            this.handlers.onAvatarUpdated(env.data as AvatarUpdatedData);
            break;
          case "room_switched":
            this.handlers.onRoomSwitched(env.data as RoomSwitchedData);
            break;
          case "seat_updated":
            this.handlers.onSeatUpdated(env.data as SeatUpdatedData);
            break;
          case "room_layout_updated":
            this.handlers.onRoomLayoutUpdated(env.data as RoomLayoutUpdatedData);
            break;
          case "room_world_updated":
            this.handlers.onRoomWorldUpdated(env.data as RoomWorldUpdatedData);
            break;
          case "xr_world_sync":
            this.handlers.onXRWorldSync(env.data as XRWorldSyncData);
            break;
          case "player_role_updated":
            this.handlers.onPlayerRoleUpdated(env.data as PlayerRoleUpdatedData);
            break;
          case "server_error":
            this.handlers.onServerError(env.data as ServerErrorData);
            break;
          case "chat":
            this.handlers.onChat(env.data as ChatBroadcastData);
            break;
          case "player_photo":
            this.handlers.onPlayerPhoto?.(env.data as PlayerPhotoBroadcastData);
            break;
          case "player_status":
            this.handlers.onPlayerStatus?.(env.data as PlayerStatusBroadcastData);
            break;
          case "pong":
            if (typeof env.data?.rttMs === "number") {
              this.handlers.onPong(env.data.rttMs);
            } else if (typeof env.data?.t === "number") {
              this.handlers.onPong(Math.max(0, Date.now() - env.data.t));
            }
            break;
          case "disconnected":
            this.handlers.onDisconnected(env.data?.reason || "disconnected");
            break;
          case "bot_state_changed":
            this.handlers.onBotStateChanged?.(env.data as BotRuntimeStatus);
            break;
          case "bot_move_input":
            this.handlers.onBotMoveInput?.((env.data ?? {}) as Record<string, unknown>);
            break;
          case "bot_voice_rms": {
            const rms = typeof env.data?.rms === "number" ? env.data.rms : 0;
            const speaking = Boolean(env.data?.speaking);
            this.handlers.onBotVoiceRms?.(rms, speaking);
            break;
          }
          case "bot_asr_transcript":
            this.handlers.onBotAsrTranscript?.(env.data as BotVoiceTranscript);
            break;
          case "bot_asr_partial":
            this.handlers.onBotAsrPartial?.(env.data as BotVoicePartial);
            break;
          case "bot_asr_rms":
            this.handlers.onBotAsrRms?.(env.data as BotAsrRmsEvent);
            break;
          case "native_pointer_delta":
            if (typeof env.data?.dx === "number" && typeof env.data?.dy === "number") {
              this.handlers.onNativePointerDelta?.(env.data.dx, env.data.dy);
            }
            break;
          case "native_pointer_lock":
            this.handlers.onNativePointerLock?.(Boolean(env.data?.locked));
            break;
        }
      } catch {
        // Ignore malformed text frames.
      }
      return;
    }

    if (data instanceof ArrayBuffer) {
      const decoded = decodeBinaryFrame(data);
      if (!decoded) return;
      if (decoded.header.msgType === MSG_TRANSFORM) {
        const tf = decodeTransformPayload(decoded.payload);
        if (tf) {
          this.handlers.onTransform(decoded.header.playerId, tf);
        }
      } else if (decoded.header.msgType === MSG_VMC_OSC) {
        const oscBytes = new Uint8Array(
          decoded.payload.buffer,
          decoded.payload.byteOffset,
          decoded.payload.byteLength
        );
        if ((decoded.header.flags & FLAG_VMC_EXTERNAL_LOCAL) !== 0 || decoded.header.playerId === 0) {
          this.handlers.onBotExternalVmc?.(oscBytes);
        } else {
          this.handlers.onVmc(decoded.header.playerId, oscBytes);
        }
      } else if (decoded.header.msgType === MSG_VOICE) {
        const audioBytes = new Uint8Array(
          decoded.payload.buffer,
          decoded.payload.byteOffset,
          decoded.payload.byteLength
        );
        this.handlers.onVoice(decoded.header.playerId, decoded.header.flags, audioBytes);
      }
    }
  }

  private async dispatchRpcRequest(
    requestId: string,
    method: string,
    params: Record<string, unknown>
  ): Promise<void> {
    let ok = true;
    let data: unknown = null;
    let errorMsg = "";
    try {
      if (!this.rpcHandler) {
        throw new Error("frontend RPC handler not registered");
      }
      data = await this.rpcHandler(method, params);
    } catch (err) {
      ok = false;
      errorMsg = err instanceof Error ? err.message : String(err);
    }
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(
        JSON.stringify({
          type: "rpc_resp",
          requestId,
          ok,
          data,
          error: errorMsg || undefined,
        })
      );
    }
  }
}
