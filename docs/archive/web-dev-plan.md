# VRM 联机服务端与客户端 — 第五阶段开发计划（v5.0：Web 静态客户端与 WebXR 双模支持）

> 配合文档：[项目说明 (README)](../README.md) | [系统架构设计](architecture.md) | [通信协议规范 (v3.0)](protocol.md) | [第四阶段开发计划 (v4.0)](dev-plan.md)
> 状态图例：`[ ]` 待开始 · `[/]` 进行中 · `[x]` 已完成

---

## 1. 阶段总览与关键架构决策

本阶段面向 **纯浏览器静态部署（Web 桌面端 + WebXR 头显端）**，基于现有桌面客户端前端工程 [`src/client/desktop/frontend`](../src/client/desktop/frontend)（Vite + TypeScript + Three.js `0.175.0` + `@pixiv/three-vrm@3.6.0`），在不破坏现有 MyGo 桌面客户端（`vrm-client-desktop.exe`）与 AI Bot 客户端（`vrm-bot.exe`）的前提下，补齐纯浏览器直连网络与加密层、浏览器持久化缓存以及完整 WebXR 渲染/交互/IK 管线。

静态构建产物部署后，用户无需安装本地 Go 壳或原生 App，即可直接在浏览器中选择以 **Web 桌面模式（`clientType = 2`）** 或 **WebXR 模式（`clientType = 1`，支持 `immersive-vr` 虚拟世界与 `immersive-ar` MR 透视）** 加入任意 `VRMLanServer` 房间，并与原生桌面端、AI Bot 端及 PICO 原生客户端实现全协议互通（3D 空间语音、VMC/OSC 骨骼与表情同步、加密聊天、收敛加密 VRM 分发、多房间与座位管理、XR 空间网格同步）。

### 已核验的关键工程决策与防坑准则

1. **零重复维护，双宿主同源前端**：
   - 复用 [`BridgeClient`](../src/client/desktop/frontend/src/bridge/BridgeClient.ts) 的 `isLoopbackMode`（通过 URL `?bridge=<host:port>` 判定）区分 **MyGo 桌面壳模式** 与 **纯浏览器静态模式**。
   - 在前端抽离存储与资源适配器，将本地档案/模型库读取从硬编码 `bridge.*` 解耦：桌面壳仍走 `http://<bridgeAddr>/bridge/*`，纯浏览器静态模式走 `localStorage` + `IndexedDB`，保持 95% 以上渲染、动画、语音与场景逻辑代码完全同源。
2. **端到端加密字节级互通（严格对照 [`src/shared/crypto/crypto.go`](../src/shared/crypto/crypto.go)）**：
   - 现有 `VRMLanServer` 服务端及桌面/PICO 客户端默认启用 **X25519 ECDH + 可选房间密码 HMAC-SHA256 证明 + AES-256-GCM**，且聊天、语音帧（`FLAG_ENCRYPTED = 0x0100`）与 `v2:` 收敛加密 VRM 模型均依赖该加密体系。
   - 浏览器直连模式必须在前端完整复刻 Go 端密码学原语：
     - **房间密码证明与会话密钥派生**：`SHA256("vrmlan-pw:" + password)` + `HMAC-SHA256(..., "vrmlan-auth-v1:" + clientPubKey)`，`SHA256("vrmlan-psk:" + password)` + `HMAC-SHA256(..., "vrmlan-session-v1:" + ecdhShared)`；
     - **X25519 密钥交换**：优先使用浏览器原生 WebCrypto `X25519`，并在 Safari / 旧版 Chromium / 一体机浏览器不支持时自动回退至轻量纯 JS 实现（如 `@noble/curves`）；
     - **AES-256-GCM**：`SealBox` 格式为 `Base64(nonce[12B] || ciphertext || tag[16B])`；二进制帧确定性 Nonce 拼装为 `[MsgType(1B) | 0x00(3B) | PlayerID(4B BE) | SeqNum(4B BE)]`；
     - **`v2:` 收敛加密 VRM**：由明文 `plainSHA256` 分别以 `"vrmlan-avatar-key-v1:"` 与 `"vrmlan-avatar-iv-v1:"` 派生 `blobKey` 与 `12B blobNonce`，实现与服务端缓存完全一致的 `HEAD` 秒传与本地解密复用。
3. **Secure Context、HTTPS/WSS 与 Private Network Access（PNA）约束**：
   - 浏览器安全策略要求 `navigator.xr`、`navigator.mediaDevices.getUserMedia`、`AudioWorklet` 与 `window.crypto.subtle` 必须在 **安全上下文（`https://` 或 `localhost`）** 中运行。
   - 当静态页面部署在公网 HTTPS（如 GitHub Pages / Cloudflare Pages / 静态对象存储）时，浏览器会拦截页面向 `ws://` / `http://` 发起的混合内容请求，因此目标 `VRMLanServer` 必须启用 **TLS（`HTTPS + WSS`）** 或挂载在 TLS 反向代理之后；同时针对公网 HTTPS 访问局域网 IP 服务端的场景，服务端 `withCORS`（[`src/server/transport/server.go`](../src/server/transport/server.go)）必须响应 `Access-Control-Allow-Private-Network: true`。
   - 同步为服务端提供可选的 **同端口静态目录托管配置（`webStaticDir`）**，便于局域网或反向代理环境下同源部署，彻底规避跨域与 PNA 拦截。
4. **Three.js WebXR 渲染管线、`xrRig` 解耦与立体相机同步**：
   - [`World.ts`](../src/client/desktop/frontend/src/scene/World.ts) 必须启用 `WebGLRenderer({ antialias: true, alpha: true })` 与 `renderer.xr.enabled = true`，并将 `requestAnimationFrame(this.animate)` 迁移至 **`renderer.setAnimationLoop((time, xrFrame) => ...)`**，以确保进入 XR 会话后由 `XRSession` 驱动渲染并接收 `XRFrame`。
   - 新增 `xrRig = new THREE.Group()` 挂载 `camera` 与左右手控制器/手部节点；在 XR 会话中严禁直接覆写 `camera.position/quaternion`，所有入座（`applySeatPose`）、摇杆移动、瞬移与回座（`R`）均变换 `xrRig`（并扣除 HMD 相对 `xrRig` 的水平 XZ 偏移以精准落座）。
   - 进入 `immersive-ar`（MR 透视）时清空 `scene.background = null` / `scene.fog = null` 并隐藏 `defaultWorldGroup` 地面与立柱，退出 XR 时恢复。
   - 确保 [`VrmAvatarController.setupLocalFirstPerson()`](../src/client/desktop/frontend/src/vrm/VrmAvatar.ts) 的 `VRMFirstPerson` 相机层规则同步至 `renderer.xr.getCamera()` 下的左右眼 `ArrayCamera` 子相机，并在每帧将 `VoiceManager.listener` 同步至头显真实世界位姿以维持精确的 3D HRTF 空间语音方位。
5. **复用 25Hz 标准 VMC/OSC 协议实现 XR 姿态同步（零协议破坏）**：
   - 不修改二进制帧 `0x01 TRANSFORM` 与 `0x02 VMC_OSC` 协议格式；新增 WebXR 姿态驱动层将 **3 点追踪（HMD + 左右手柄 `gripSpace`）** 与 **WebXR `hand-tracking`（25 关节）** 实时求解到 VRM 归一化骨骼节点（`vrm.humanoid.getNormalizedBoneNode(...)`），随后直接由 [`VrmAvatarController.sampleVmcBundle()`](../src/client/desktop/frontend/src/vrm/VrmAvatar.ts) 以 25Hz 打包标准 OSC VMC 广播给桌面端、Bot 端与 PICO 原生端。
6. **分层 UI 策略（房外 2D 大厅 + 房内 3D 空间快捷菜单）**：
   - 进入 `immersive-vr` 后网页 HTML DOM 不会显示在头显画面内（`dom-overlay` 仅在部分 `immersive-ar` 设备可用）。因此入房前大厅沿用现有 HTML 2D 面板（头显浏览器中天然以 2D 浮窗展示），入房后直接复用场景内已有的 3D `NameTag` / `chatBubble` / `photoBubble` / 地面 `seatGuideGroup`，并新增手柄/手势唤出的 **3D 空间快捷菜单（`XrSpatialMenu`）** 承载闭麦、聊天、换座、切房、切换 VR/MR 与退房操作。

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 21** | 服务端 Web 兼容增强与动态身份切换协议 | 为 `transport/server.go` 补充 PNA CORS 头与可选静态产物同源托管；在协议与 `server/core` 新增 `client_type_update` 支持同连接动态切换 Desktop / XR 身份 | `[ ]` |
| **Phase 22** | 浏览器端到端加密模块与无 Bridge 直连通道 | 在前端实现与 Go 对齐的 `crypto.ts`（X25519 / HMAC / AES-GCM / v2 收敛加解密），补齐 `BridgeClient.ts` 纯浏览器直连握手、全量信令、聊天/语音加密与 VRM 收发 | `[ ]` |
| **Phase 23** | 浏览器持久化存储与静态大厅双模适配 | 新增 `WebProfileStore`（`localStorage`）与 `WebAvatarCache`（`IndexedDB`）；改造 `main.ts` / `index.html` 隔离桌面独占能力，增加 URL 直连与桌面/XR 双模入口 | `[ ]` |
| **Phase 24** | Three.js WebXR 渲染管线、`xrRig`、MR 透视与空间音频 | 将 `World.ts` 切换至 `setAnimationLoop` 与 `xrRig`；适配 `immersive-vr` / `immersive-ar` 透视、立体相机 `VRMFirstPerson` 层同步、一体机画质优化与 `VoiceManager` 头显跟踪 | `[ ]` |
| **Phase 25** | WebXR 输入操控、VRM 3 点/手追 IK 同步与 3D 空间菜单 | 实现手柄移动/转向/瞬移/射线点选座位（`XrLocomotion`）、HMD+手柄+手追 VRM 全身/半身 IK 驱动（`XrAvatarIK`）及 3D 空间控台（`XrSpatialMenu`） | `[ ]` |
| **Phase 26** | WebXR 空间网格扫描上报与静态构建发布流水线（进阶） | 在 `XRMeshCodec.ts` 补齐编码端并接入 `mesh-detection` 上传 `xr_world_sync`；新增 `build-web.ps1` 与多种静态/TLS 部署模板并完成多端联合验收 | `[ ]` |

---

## 2. 总体系统与交互架构

```mermaid
flowchart LR
    subgraph Browser["浏览器客户端 (Web 桌面端 / WebXR VR·MR)"]
        UI["2D HTML 大厅与 HUD\n(Desktop 键鼠 / XR 入房前大厅)"]
        XRUI["3D 空间菜单 & 地面座位射线\n(XrSpatialMenu + seatGuideGroup)"]
        STORE["浏览器存储适配层\nlocalStorage (档案/服务器) + IndexedDB (VRM/VRMA 缓存)"]
        BRIDGE["BridgeClient.ts (直连模式)\nWS Text/Binary + HTTP REST"]
        CRYPTO["WebCrypto 模块 (crypto.ts)\nX25519 + HMAC + AES-256-GCM + v2 收敛加密"]
        WORLD["World.ts (setAnimationLoop + xrRig)\nVrmAvatar + CharacterAnimator + XRWorldRenderer"]
        XRSYS["WebXR 子系统\nXrSessionManager + XrLocomotion + XrAvatarIK + XrMeshScanner"]
        VOICE["VoiceManager.ts\nAudioWorklet 16kHz + HRTF PositionalAudio"]
    end

    subgraph Server["VRMLanServer (单端口 :25545 · HTTPS/WSS)"]
        GW["transport/server.go\nwithCORS(PNA) + /ws + /api/v1/* + 可选静态托管"]
        CORE["server/core\nRoom / Seating / Auth / client_type_update / XRWorldSync"]
        AV["AvatarStore\nv2 密文去重缓存"]
    end

    UI --> BRIDGE
    UI --> STORE
    XRUI --> XRSYS
    STORE --> BRIDGE
    BRIDGE <--> CRYPTO
    BRIDGE <-->|"WSS + HTTPS (TLS)"| GW
    GW --> CORE
    GW --> AV
    WORLD <--> BRIDGE
    WORLD <--> XRSYS
    XRSYS -->|"写入 Normalized Bones -> sampleVmcBundle 25Hz"| WORLD
    VOICE <-->|"FLAG_ENCRYPTED PCM16"| BRIDGE
    WORLD --> VOICE
```

### 双模运行态切换结构（2D 大厅 -> 桌面 3D 态 <-> WebXR VR / MR 态）

```text
[静态页面加载（https://.../?server=...&room=...&mode=...）]
  ├─ 检测运行宿主：无 ?bridge= 参数 -> 激活纯浏览器直连模式 + IndexedDB/localStorage 存储
  ├─ 探测 WebXR 能力：navigator.xr?.isSessionSupported("immersive-vr" / "immersive-ar")
  └─ 展示精简大厅（隐藏内置服务端、Bot 自动化、UDP 局域网扫描）：
       ├─ 玩家档案快切 / 本地导入 .vrm 至 IndexedDB 模型库
       ├─ 收藏服务器（HTTPS/HTTP 并发 /api/v1/health 测速）+ 直接连接（支持 URL 自动带入）
       └─ 入房动作：
            ├─ 「进入世界（桌面模式）」 -> clientType=2 握手进房 -> 键鼠/PointerLock 3D 漫游
            │    └─ 房内 HUD 顶部/右侧提供「进入 VR」「进入 MR 透视」切换按钮
            └─ 「以 VR / MR 加入」 -> 用户手势触发 requestSession + resumeAudioContext()
                 ├─ clientType=1 握手（或房内发送 client_type_update 切换为 XR）
                 ├─ 启动 xrRig + setAnimationLoop + XrLocomotion + XrAvatarIK + XrSpatialMenu
                 └─ 退出 XR 会话 -> 平滑退回桌面 3D 态（自动切换回 clientType=2 并恢复 HTML HUD）
```

---

## 3. 分阶段详细设计与任务清单

### Phase 21：服务端 Web 兼容增强与动态身份切换协议

1. **Private Network Access（PNA）与 CORS 策略增强（[`src/server/transport/server.go`](../src/server/transport/server.go)）**：
   - 在 `withCORS` 中保留 `Access-Control-Allow-Origin: *`，补充 `DELETE` 至 `Access-Control-Allow-Methods`（如后续扩展），并在检测到请求包含 `Access-Control-Request-Private-Network: true` 或所有 `OPTIONS` / 常规响应中附带 **`Access-Control-Allow-Private-Network: true`**，确保 Chrome / Edge / Quest / PICO 浏览器从公网 HTTPS 静态页访问局域网 `VRMLanServer` 时预检通过。
2. **可选同源静态资源托管（[`src/server/core/config.go`](../src/server/core/config.go) + [`src/server/transport/server.go`](../src/server/transport/server.go)）**：
   - 在 `core.Config` 新增可选字段 `WebStaticDir string`（`json:"webStaticDir,omitempty"`，默认空字符串不开启）；
   - 当 `WebStaticDir` 非空且目录存在时，在 `transport.Server.Start` 的 `mux` 上挂载静态文件处理器（严格置于 `/api/` 与 `/ws` 路由之后，并对 SPA/静态资源设置合适的 MIME 与缓存头），使单端口服务端（搭配 TLS 证书或本地反代）可一键同源托管 Web 客户端。
3. **动态客户端身份切换信令（[`src/shared/protocol/constants.go`](../src/shared/protocol/constants.go)、[`signaling.go`](../src/shared/protocol/signaling.go)、[`src/server/core/player.go`](../src/server/core/player.go)、[`src/server/core/server.go`](../src/server/core/server.go)）**：
   - 新增信令常量 `TypeClientTypeUpdate = "client_type_update"` 与 `TypeClientTypeUpdated = "client_type_updated"`；
   - 新增请求/广播结构：
     - `ClientTypeUpdateRequest { ClientType protocol.ClientType }`
     - `ClientTypeUpdatedData { PlayerID uint32; UUID string; ClientType protocol.ClientType }`
   - 为 `Player` 增加并发安全访问器 `GetClientType()` / `SetClientType(ct)`（保持与 `roomID` / `isAdmin` 一致的 `mu` 锁保护，更新 `State()` 快照读取）；
   - `Server.HandleTextMessage` 仅允许在 `ClientTypeDesktop (2)` 与 `ClientTypeXR (1)` 之间切换（拒绝外部切换为 `Headless (0)`）；当玩家从 `XR` 切回 `Desktop` 且当前正是房间的 `WorldOwnerID()` 时，自动调用 `room.ReleaseXRWorld(player.ID, true)` 并广播 `room_world_updated`，再向房间全员广播 `client_type_updated`。

- **任务项**
  - [ ] 扩展 `src/server/transport/server.go` 的 `withCORS` 支持 `Access-Control-Allow-Private-Network: true`，并新增 `ws_session_test.go` / HTTP CORS 预检单测。
  - [ ] 在 `src/server/core/config.go` 与 `src/server/transport/server.go` 实现可选 `WebStaticDir` 静态文件服务与路由隔离测试。
  - [ ] 在 `src/shared/protocol/`、`src/server/core/player.go` 与 `src/server/core/server.go` 实现 `client_type_update` / `client_type_updated` 及 XR 世界接管自动释放联动，并补全 `src/server/core/server_test.go` 用例。
  - [ ] 同步更新 `docs/protocol.md` 补充 `client_type_update` 与 PNA 说明。

---

### Phase 22：浏览器端到端加密模块与无 Bridge 直连通道

1. **前端密码学模块（新增 `src/client/desktop/frontend/src/bridge/crypto.ts` + `crypto.test.ts`）**：
   - 对照 [`src/shared/crypto/crypto.go`](../src/shared/crypto/crypto.go) 实现全套加解密 API：
     - `generateKeyPair(): Promise<{ privateKey, publicKeyB64 }>`（X25519）；
     - `computeRoomAuth(roomPassword: string, clientPubB64: string): Promise<string>`；
     - `deriveSessionKey(privateKey, serverPubB64: string, roomPassword: string): Promise<Uint8Array>`；
     - `openBox(key: Uint8Array, boxB64: string): Promise<Uint8Array>` 与 `sealBox(key: Uint8Array, plaintext: Uint8Array): Promise<string>`；
     - `encryptChatText(roomKey: Uint8Array, text: string)` / `decryptChatText(roomKey: Uint8Array, textB64: string, ivB64: string)`；
     - `deriveBinaryFrameNonce(msgType: number, playerId: number, seqNum: number): Uint8Array`（12 字节 Big-Endian）及 `encryptBinaryPayload` / `decryptBinaryPayload`（供语音帧 `FLAG_ENCRYPTED = 0x0100` 使用）；
     - `encryptAvatarConvergent(plainBuf: ArrayBuffer, roomKey: Uint8Array)`、`unsealConvergentAvatarPlainHash(roomKey: Uint8Array, ivMeta: string)`、`decryptAvatarConvergent(plainSum: Uint8Array, cipherBuf: ArrayBuffer)`（完整对齐 `v2:` 前缀与旧版非 `v2:` AES-GCM 兼容回退）。
   - 使用固定测试向量（由 Go `src/shared/crypto` 导出）在 `crypto.test.ts` 验证 X25519 ECDH、HMAC、SealBox、BinaryFrameNonce 与 Convergent v2 的**字节级完全一致**。
2. **补齐 `BridgeClient` 直连模式协议栈（[`src/client/desktop/frontend/src/bridge/BridgeClient.ts`](../src/client/desktop/frontend/src/bridge/BridgeClient.ts) & [`protocol.ts`](../src/client/desktop/frontend/src/bridge/protocol.ts)）**：
   - **地址与协议解析**：新增 `resolveServerUrls(serverAddr: string)`，根据输入前缀（`https://` / `http://` / `wss://` / `ws://`）以及当前页面 `window.location.protocol === "https:"` 智能推导 `httpBase` 与 `wsUrl`（安全页面下默认升级为 `https://` 与 `wss://`）；支持 `http://<host>:<port>/api/v1/*` 探测与连接。
   - **完整握手与房间密钥维护**：改造 `connectDirectWS(serverAddr, name, password, uuid, roomId, clientType)`，生成临时 X25519 密钥对、计算 `roomAuth` 并发送完整 `hello`；收到 `welcome` 后用 `deriveSessionKey` + `openBox(sessionKey, welcome.roomKeyEnc)` 解封并保存 `roomKey`；收到 `room_switched` 时自动解封新房间的 `roomKeyEnc` 更新本地 `roomKey`。
   - **补齐全部直连控制信令与 HTTP 方法**：
     - `pingServers(targets)`：直接并发请求 `GET <httpBase>/api/v1/health`（带 `AbortSignal.timeout` 计算 RTT 与在线数/密码标识）；
     - `fetchRooms()`：请求 `GET <httpBase>/api/v1/rooms`；
     - `createRoom` / `switchRoom` / `selectSeat` / `updateRoomLayout` / `updateRoomWorld` / `setWorldSubscribed` / `updatePlayerRole` / `sendClientTypeUpdate`：直连态发送对应 WS JSON 信令；新增 `sendXRWorldSync(sync: XRWorldSyncData)` 供 WebXR 空间网格上报复用；
     - `sendChat` / `handleMessage("chat")`：直连态当持有 `roomKey` 时自动加密/解密聊天文本；
     - `sendVoice` / 下行 `MSG_VOICE`：直连态当持有 `roomKey` 时对 PCM16 帧按 `FLAG_VOICE_PCM16 | FLAG_ENCRYPTED` 异步加密发送与解密投递（注意保证单调 `seqNum` 与有序处理，避免异步加密乱序）。
   - **统一 VRM 模型上传与解密下载入口**：
     - `uploadAvatar(buffer, fileName, onLocalCacheSave?)`：在直连模式下先计算 `plainHash` 并执行 `encryptAvatarConvergent`，对 `blobHash` 执行 `HEAD` → 未命中则 `PUT` 密文 → 发送带 `encrypted: true, iv: "v2:..."` 的 `avatar_update`；
     - 新增 `fetchAvatarBuffer(hash, encrypted, iv, localLookup?)`: Promise<ArrayBuffer>`（同时服务 Bridge 模式与直连模式），在直连模式中先解封 `plainHash` 并查询浏览器本地缓存（命中即零网络秒加载），未命中时 `fetch` 密文 → 校验与解密 → 写入本地缓存并返回明文 `ArrayBuffer` 交由 [`World.ts`](../src/client/desktop/frontend/src/scene/World.ts) 调用 `loadVrmFromBuffer()`。

- **任务项**
  - [ ] 评估并引入轻量 X25519 兼容兜底依赖（如 `@noble/curves`）或原生 WebCrypto 封装，完成 `src/client/desktop/frontend/src/bridge/crypto.ts`。
  - [ ] 编写 `crypto.test.ts` 与 Go 端交叉测试向量，验证跨语言加解密 100% 一致。
  - [ ] 更新 `src/client/desktop/frontend/src/bridge/protocol.ts`，补充 `FLAG_ENCRYPTED`、`ClientType` 常量及 `ClientTypeUpdate*` / `WelcomeData.serverPubKey` / `roomKeyEnc` 类型定义。
  - [ ] 全面重构 `BridgeClient.ts` 无 Bridge 直连分支（URL 解析、密钥握手/轮换、全信令发送、聊天/语音帧加解密、收敛加密 VRM 上传与解密下载）。
  - [ ] 改造 `World.ts` 的 `loadRemoteAvatar` / `loadLocalAvatarFromBuffer` 统一走 `bridge.fetchAvatarBuffer` + `loadVrmFromBuffer`，验证桌面壳模式零退化。

---

### Phase 23：浏览器持久化存储与静态大厅双模适配

1. **浏览器本地存储层（新增 `src/client/desktop/frontend/src/storage/WebProfileStore.ts` & `WebAvatarCache.ts`）**：
   - **`WebProfileStore`（基于 `localStorage`）**：
     - 管理 `ClientProfileStore`（默认创建首个玩家档案并生成合法小写 UUIDv4、支持多档案新建/切换/重命名/删除、收藏服务器 CRUD、最近服务器记录及 `cameraMode` 持久化）。
   - **`WebAvatarCache`（基于 `IndexedDB`）**：
     - 维护 `models` 元数据表（`id`、`alias`、`fileName`、`plainHash`、`fileSize`、`addedAt`）与 `blobs` 二进制对象表（以 `plainHash` 为主键去重存储）；
     - 同时缓存用户主动导入的本地 VRM/VRMA 文件与从房间下载解密后的远端 VRM，内置总容量配额（如 512 MB）与最近访问时间（`lastUsedAt`）LRU 自动清理。
2. **纯浏览器模式 UI 与入口适配（[`index.html`](../src/client/desktop/frontend/index.html)、[`style.css`](../src/client/desktop/frontend/src/style.css)、[`main.ts`](../src/client/desktop/frontend/src/main.ts)）**：
   - **桌面专属 UI 隔离**：当 `!bridge.isLoopbackMode` 时自动隐藏工具栏「内置服务端」区（`home-emb-*`）、「AI Bot」区（`home-bot-*`）以及「局域网世界 UDP 扫描」面板，并在大厅提示可通过「添加服务器 / 直接连接 / URL 分享链接」入房；
   - **URL 查询参数直连**：解析 `?server=<host:port>&room=<id>&name=<nick>&mode=desktop|xr`（以及可选 `#password=`），支持一键分享房间直连链接（扫码或点击即可在头显/桌面浏览器直接填好并加入）；
   - **浏览器模型库交互**：在纯浏览器模式下点击模型库「+ 添加模型」触发 `<input type="file" multiple accept=".vrm">` 读取 `ArrayBuffer` 写入 `WebAvatarCache`，支持穿戴、改名、移除以及离线预览；
   - **Secure Context 与混合内容防护提示**：若页面在非安全上下文（非 `https://` 且非 `localhost`）打开，或用户试图在 `https://` 页面连接未启用 TLS 的远端端口，在界面顶部横幅展示清晰的原因与 HTTPS/WSS 配置指引；
   - **双模加入入口（桌面模式 / XR 模式）**：
     - 启动时异步探测 `navigator.xr?.isSessionSupported("immersive-vr")` 与 `"immersive-ar"`；
     - 大厅服务器卡片与「直接连接」面板在支持 WebXR 的浏览器上展示「进入世界（桌面）」与「以 VR / MR 加入」入口；在房内 HUD 同样提供切换为 VR / MR 的快捷按钮。

- **任务项**
  - [ ] 新增 `WebProfileStore.ts` 与 `WebAvatarCache.ts`（含 `IndexedDB` 容量管理与单元测试）。
  - [ ] 抽象 `main.ts` 中的档案/服务器/模型库/偏好读写调用，无缝路由至 `BridgeClient`（桌面壳）或 `WebProfileStore` + `WebAvatarCache`（浏览器）。
  - [ ] 更新 `index.html` 与 `style.css`：增加 Web 端桌面/XR 双模入口按钮、HTTPS/WebXR 状态提示条，并按 `!bridge.isLoopbackMode` 干净隐藏桌面独占功能区。
  - [ ] 实现 URL 参数直连与「复制房间分享链接」功能，确保纯浏览器桌面模式可完整完成建档、导入 VRM、连接、聊天、语音、换座与切房全流程。

---

### Phase 24：Three.js WebXR 渲染管线、`xrRig`、MR 透视与空间音频

1. **WebXR 渲染循环与 `xrRig` 重构（[`src/client/desktop/frontend/src/scene/World.ts`](../src/client/desktop/frontend/src/scene/World.ts)）**：
   - 初始化 `WebGLRenderer({ antialias: true, alpha: true })` 与 `this.renderer.xr.enabled = true`，在一体机设备上默认设置合适的 `framebufferScaleFactor` 与 `renderer.xr.setFoveation(1)`（可配置开关），并提供低功耗阴影关闭开关；
   - 将 `animate()` 的 `requestAnimationFrame` 替换为 **`this.renderer.setAnimationLoop((_time, xrFrame) => ...)`**，仅在非 XR 模式下由内部逻辑驱动相机，在 XR 模式下把 `xrFrame` 透传给 XR 子系统；
   - 新增 `private xrRig = new THREE.Group()` 挂载 `this.camera`（以及后续的左右手控制器/手部模型节点），`this.scene.add(this.xrRig)`：
     - 桌面模式下保持 `xrRig` 归零，原有第一/第三人称相机逻辑零变化；
     - WebXR 模式下：`applySeatPose()`、`resetToAssignedSeat()` 与移动/瞬移仅更新 `xrRig.position` 与 `xrRig.rotation.y`，并读取当前头显相对 `xrRig` 的局部 XZ 位置与偏航做补偿，保证切换座位或重置后玩家头部准确落在目标座位的朝向与坐标上。
2. **XR 会话状态切换、MR 透视与第一人称层同步（[`World.ts`](../src/client/desktop/frontend/src/scene/World.ts) + [`VrmAvatar.ts`](../src/client/desktop/frontend/src/vrm/VrmAvatar.ts)）**：
   - 监听 `renderer.xr` 的 `sessionstart` / `sessionend` 事件：
     - 进入 XR 时自动 `exitOperationMode()` 并抑制桌面鼠标 Pointer Lock / 键鼠 WASD 视角；强制隐藏 `localNameTag`（头顶名牌不挡自己）；
     - 若会话模式为 `immersive-ar`（MR 透视）：保存原 `scene.background` 与 `scene.fog` 后置为 `null`，隐藏 `defaultWorldGroup` 的地板/立柱（保留地面座位圈 `seatGuideGroup` 与其他玩家模型、气泡以及可选的 XR 空间网格）；
     - 退出 XR 时自动恢复 `scene.background`、`scene.fog`、`defaultWorldGroup.visible`、`camera.aspect` 与原有 `cameraMode`。
   - **立体相机层同步**：扩展 `World.applyCameraLayers()`，当 `renderer.xr.isPresenting` 为真时将 `VRMFirstPerson` 的隐藏头颅图层（`DEFAULT_FIRSTPERSON_ONLY_LAYER` 开启、`DEFAULT_THIRDPERSON_ONLY_LAYER` 关闭）同步应用到 `renderer.xr.getCamera()` 及其左右眼 `cameras[]`，确保头显内绝对看不到本地 VRM 头部遮挡物，低头仍可看见身体与双手。
3. **WebXR 空间音频适配（[`src/client/desktop/frontend/src/audio/VoiceManager.ts`](../src/client/desktop/frontend/src/audio/VoiceManager.ts) + [`World.ts`](../src/client/desktop/frontend/src/scene/World.ts)）**：
   - 将 `VoiceManager.listener`（`THREE.AudioListener`）与 WebXR 立体相机解耦或每帧同步：在 XR 渲染循环中，直接读取 `renderer.xr.getCamera()` 的真实世界位置与四元数（或在 `xrRig` 下创建一个仅用于音频的 `headAudioAnchor` 节点同步 HMD 世界矩阵），保证多玩家 3D HRTF 空间语音方位随真机转头精准变化；
   - 在所有「进入 VR / MR」点击事件的用户手势同步调用链内执行 `voiceManager.resumeAudioContext()`，避免 XR 浏览器自动静音策略阻断远端语音与麦克风采集。

- **任务项**
  - [ ] 在 `World.ts` 接入 `alpha: true`、`renderer.xr.enabled = true`、`setAnimationLoop` 与 `xrRig` 架构，验证桌面端 1P/3P 鼠标锁定视角零回归。
  - [ ] 实现 `applySeatPose` / `resetToAssignedSeat` 的 XR 空间坐标对齐补偿与 `immersive-ar` 背景/雾/默认地板切换逻辑。
  - [ ] 扩展 `applyCameraLayers()` 支持 `renderer.xr.getCamera()` 左右眼子相机同步隐藏本地头部网格。
  - [ ] 在 XR 帧循环同步 `VoiceManager.listener` 世界变换，并在 XR 启动手势中激活 `AudioContext`。

---

### Phase 25：WebXR 输入操控、VRM 3 点/手追 IK 同步与 3D 空间菜单

1. **WebXR 会话管理器（新增 `src/client/desktop/frontend/src/xr/XrSessionManager.ts`）**：
   - 封装 `checkCapabilities(): Promise<{ vr: boolean; ar: boolean }>`；
   - 封装 `enterSession(mode: "immersive-vr" | "immersive-ar")`:
     - 请求 `requiredFeatures: ["local-floor"]`；
     - 按需附加 `optionalFeatures: ["hand-tracking", "bounded-floor", "mesh-detection"]`（并在设备支持 `immersive-ar` 时按需配置，避免不支持某扩展导致整个会话请求被拒）；
     - 统一管理会话退出、`client_type_update` 状态通知以及 VR <-> MR 安全切换（先 `end()` 旧会话再启动新会话）。
2. **XR 移动、转向、瞬移与座位点选（新增 `src/client/desktop/frontend/src/xr/XrLocomotion.ts`）**：
   - 从 `xrFrame.session.inputSources` 解析左右手柄 `gamepad` axes / buttons：
     - **左摇杆**：基于当前头显水平朝向（HMD yaw）计算期望位移，传入现有 [`XRWorldPhysics.stepPlayer()`](../src/client/desktop/frontend/src/scene/XRWorldPhysics.ts) 实现与桌面端一致的碰撞体滑移、重力与爬阶；
     - **右摇杆**：支持 `Snap Turn`（默认 30°/45° 档位，防晕动）与可选平滑转向；上推摇杆可激活贝塞尔抛物线地面瞬移预览与落点瞬移；
     - **按键快捷绑定**：支持手柄按键触发闭麦/PTT、一键回座（等价于 `R` 键）以及切换 3D 空间菜单；
     - **激光射线换座**：将控制器发射的可见射线与场景中的地面座位圆盘（`seatGuideGroup`）求交，Trigger 点击空座直接触发 `bridge.selectSeat(seatIndex)`。
3. **WebXR 3 点/手追 VRM IK 驱动与 VMC 同步（新增 `src/client/desktop/frontend/src/xr/XrAvatarIK.ts` + `XrAvatarIK.test.ts`）**：
   - **3 点追踪模式（HMD + 左右手柄 `gripSpace`）**：
     - **身高标定与身位同步**：依据头显相对地面的高度与 VRM 模型的 `restEyeHeight` 计算站/蹲偏移与全身缩放适配；同步本地 `localRoot` 的水平坐标与躯干面向（头显偏航超阈值时平滑带动骨盆与肩部转向）；
     - **头颈跟随**：直接把头显世界旋转减去躯干旋转映射到 `Neck` / `Head` 归一化骨骼（带生理角度限幅）；
     - **双臂 2-Bone Analytical IK**：根据 `Shoulder` → `Hand` 距离与预设肘部 Pole 向量（外下方自然约束防止反折）精确求解 `UpperArm`、`LowerArm`、`Hand` 旋转四元数，写入 `vrm.humanoid.getNormalizedBoneNode(...)`；
     - **手柄手指映射**：读取手柄扳机/握把/摇杆电容触摸值平滑驱动拇指、食指与握拳指节弯曲；
     - **脚步跟随**：根据 `xrRig` 水平速度叠加轻量下肢摆动/跨步动画，静止站立时保持自然站姿。
   - **WebXR 手部追踪模式（`inputSource.hand` 25 关节）**：
     - 当用户放下手柄使用裸手追踪时，直接将 WebXR `XRHand` 腕部与各指节位姿转换为相对于手腕/父骨骼的局部四元数，写入 VRM 15 根标准手指骨骼（`thumbMetacarpal` ~ `littleDistal`），支持全端实时看见手指动作。
   - **接入 [`VrmAvatarController.updateLocal()`](../src/client/desktop/frontend/src/vrm/VrmAvatar.ts)**：
     - 当处于 XR 姿态接管态时，跳过桌面 `CharacterAnimator` 对上半身/头部的覆写，改由 `XrAvatarIK` 更新骨骼，保留表情、自动眨眼、`aa` 语音口型与 60Hz `SpringBone` 动态骨，最后照常由 `sampleVmcBundle()` 以 25Hz 发送标准 VMC/OSC 帧。
4. **XR 内 3D 空间快捷菜单（新增 `src/client/desktop/frontend/src/xr/XrSpatialMenu.ts`）**：
   - 按手柄菜单键（或左腕翻转/手势捏合）在左手前方或头前舒适距离生成一块带圆角深色磨砂纹理的 3D 面板（基于高精度 `CanvasTexture` + 热区碰撞或轻量化 3D UI 组件，无 DOM 依赖），由右手射线悬停高亮与 Trigger 点击交互；
   - 收敛核心高频功能：
     - 房间名 / RTT / 当前座号显示与「一键回座」；
     - 麦克风开闭麦、VAD / PTT 切换与输入电平指示；
     - 房间成员列表与座位快捷点选、切换房间；
     - 近期聊天记录流展示 + 快捷短语发送按钮；
     - 「切换 VR / MR 透视」与「退出 XR 返回桌面视图 / 断开回大厅」。

- **任务项**
  - [ ] 实现 `XrSessionManager.ts`（能力探测、`immersive-vr`/`immersive-ar` 会话管理与安全切换）。
  - [ ] 实现 `XrLocomotion.ts`（左右摇杆移动/Snap Turn、瞬移射线、按键映射与射线点击 `seatGuideGroup` 换座）。
  - [ ] 实现 `XrAvatarIK.ts`（HMD 躯干/蹲站映射、双臂 2-Bone Analytical IK、手柄指节姿态与 25 关节 `XRHand` 映射）并编写 `XrAvatarIK.test.ts` 纯数学单测。
  - [ ] 在 `VrmAvatar.ts` 增加 XR 骨骼写入通道，确保 `sampleVmcBundle()`、语音口型与 60Hz `SpringBone` 正常联动。
  - [ ] 实现 `XrSpatialMenu.ts` 3D 空间快捷面板并在 `World.ts` / `main.ts` 完成事件闭环绑定。

---

### Phase 26：WebXR 空间网格扫描上报与静态构建发布流水线（进阶）

1. **空间网格二进制编码与 `mesh-detection` 上报（[`src/client/desktop/frontend/src/scene/XRMeshCodec.ts`](../src/client/desktop/frontend/src/scene/XRMeshCodec.ts) + 新增 `src/xr/XrMeshScanner.ts`）**：
   - 在 `XRMeshCodec.ts` 对照 [`decodeXRMeshPayload`](../src/client/desktop/frontend/src/scene/XRMeshCodec.ts) 补齐 `encodeXRMeshPayload()`：将局部坐标按 `5 mm` 栅格量化为 `int16 LE`、打包 `uint16` 索引与逐顶点语义 ID、使用 `fflate` 的 `zlibSync` 压缩并生成 Base64 `payloadB64`，在 `XRMeshCodec.test.ts` 补齐编码→解码 round-trip 单测；
   - 新增 `XrMeshScanner.ts`：在开启 `mesh-detection` 的 WebXR 会话中节流读取 `xrFrame.detectedMeshes` 的 `vertices` / `indices` / `semanticLabel` / `meshSpace` 位姿，经去重与脏块比对后按 `<= 256 KB` 分批构造 `XRWorldSyncData`，在房间世界管理菜单提供「接管 XR 世界 / 重置原点 / 释放」按钮（仅 `clientType = 1` 管理员可用）。
2. **独立 Web 静态构建脚本与部署模板（新增 `scripts/build-web.ps1`）**：
   - 新增 `scripts/build-web.ps1`，执行前端依赖校验、`tsc --noEmit`、`bun test` 与 `vite build`，输出独立静态部署目录（如 `dist/web/`），同时验证 [`scripts/build.ps1`](../scripts/build.ps1) 的 Go 桌面端与 Bot 端构建产物完全不受影响。

- **任务项**
  - [ ] 在 `XRMeshCodec.ts` 补齐 `encodeXRMeshPayload()` 并在 `XRMeshCodec.test.ts` 完成编解码双向测试。
  - [ ] 新增 `XrMeshScanner.ts` 接入 `xrFrame.detectedMeshes`，并在 `XrSpatialMenu.ts` 增加 XR 世界接管/重置原点/释放入口。
  - [ ] 新增 `scripts/build-web.ps1`，产出自包含的静态发布目录 `dist/web/`，并补充部署与 TLS 配置文档。

---

## 4. 静态部署架构与安全矩阵

| 部署方案 | 静态页协议 | 服务端接入协议 | 适用场景 | 关键配置注意事项 |
| :--- | :--- | :--- | :--- | :--- |
| **方案 A：公网静态托管 + 服务端启用 TLS**（GitHub/Cloudflare Pages、Nginx、OSS） | `https://<domain>` | `wss://<host>:25545/ws` + `https://<host>:25545/api/v1/*` | 公网自托管开服、好友跨网通过浏览器/一体机直连 | 服务端 `config.json` 配置有效 `tlsCertFile`/`tlsKeyFile`；若连接内网 IP 需依赖 Phase 21 的 PNA 响应头 |
| **方案 B：反向代理统一入口**（Caddy / Nginx / Cloudflare Tunnel） | `https://<domain>` | 同域 `wss://<domain>/ws` + `https://<domain>/api/v1/*` | 家庭宽带穿透或公网 VPS，无需服务端直接管理证书 | 反代同时托管静态 `dist/` 并透传 `/ws`（开启 WebSocket Upgrade）与 `/api/` 到 `127.0.0.1:25545` |
| **方案 C：Go 服务端同端口同源托管**（`webStaticDir` + TLS） | `https://<lan-ip>:25545` | 同源 `wss://<lan-ip>:25545/ws` | 局域网纯离线部署、PICO / Quest 一体机内网联机 | 仅需放行单端口 `25545`；局域网使用自签/私有 CA 证书时需在头显设备信任证书或通过反代提供受信任证书 |

> **为什么不支持纯 `http://` 远程静态部署？**  
> 非 `localhost` 的明文 `http://` 页面属于不安全上下文（Insecure Context），浏览器会直接禁用 `navigator.xr`（WebXR）、`navigator.mediaDevices.getUserMedia`（麦克风）、`AudioWorklet`（语音采集）以及部分 `crypto.subtle` API。因此生产静态部署必须使用 **`https://`**。

---

## 5. 自动化验证与多端验收清单

### 自动化验证
- [ ] **Go 服务端与协议全量测试**：
  ```powershell
  $env:CGO_ENABLED = "0"
  go test -count=1 ./src/shared/... ./src/server/... ./src/client/...
  ```
- [ ] **前端类型检查、单元测试与静态构建**：
  ```powershell
  Push-Location src\client\desktop\frontend
  bunx tsc --noEmit && bun test && bun run build
  Pop-Location
  ```
- [ ] **原有桌面端回归构建**：运行 `.\scripts\build.ps1` 确认 `vrm-client-desktop.exe` 与 `vrm-bot.exe` 构建通过且本地回环功能正常。

### 多端联调与真机验收
- [ ] **纯浏览器桌面端闭环**：将构建产物部署至 HTTPS 静态服务，在桌面 Chrome/Edge 无 `?bridge` 参数打开：完成新建档案、从本地导入 `.vrm` 至 IndexedDB、连接启用密码与 TLS 的 `VRMLanServer`、加密聊天、语音收发、VRM 换装（含二次进房本地命中秒加载）与换座切房。
- [ ] **WebXR 模拟器与 PCVR 桌面浏览器**：借助 WebXR 浏览器模拟扩展（如 Immersive Web Emulator）或 SteamVR/OpenXR 桌面浏览器进入 `immersive-vr`，验证 `xrRig` 入座朝向、手部/手柄 3 点 IK 同步、激光射线换座与 3D 空间菜单操作。
- [ ] **一体机头显真机（PICO / Quest 浏览器）**：
  - 验证 **VR 模式（`immersive-vr`）**：72/90Hz 稳定渲染、`VRMFirstPerson` 不遮挡视线、转头时远端 3D HRTF 空间语音方位准确、裸手追踪（若开启）手指同步正常；
  - 验证 **MR 透视模式（`immersive-ar`）**：背景透明现实透视正常、地面座位环与远端 VRM 角色稳定锚定、可选 `mesh-detection` 扫描网格上传与桌面端同步可见。
- [ ] **全端跨平台同房互通**：同一房间内同时接入 **MyGo 桌面客户端 (`Type 2`)**、**Web 桌面端 (`Type 2`)**、**WebXR 浏览器端 (`Type 1`)**、**PICO 原生客户端 (`Type 1`)** 与 **AI Bot (`Type 0`)**，核验彼此模型显示、VMC 动作表情、加密语音与聊天气泡完全一致。
