# VRM 联机服务端与客户端 — 系统架构设计（v1.0）

> 本文档描述当前已落地的系统分层、模块职责、技术选型与目录结构。
> 配合文档：[项目说明 (README)](../README.md) | [通信协议规范](protocol.md) | [开发计划归档](archive/dev-plan.md)
> 架构核心：**服务端与客户端均以纯 Go 核心库驱动（`CGO_ENABLED=0`）**，全平台统一 **单端口 `HTTP + WebSocket`（默认 `:25545`）**，开箱即用、零证书收敛加密、桌面端与无头端高度复用客户端 Go 代码。

---

## 1. 设计目标与核心特性

1. **轻量、纯 Go、零 CGO（服务端与客户端核心）**
   * 服务端核心（`src/server/core`）与客户端核心（`src/client/core`）均不依赖 UI 框架与 C 库（`CGO_ENABLED=0`）。
   * 服务端已提供符合 `gomobile bind` 约束的嵌入式外观包（`src/server/mobile`），可直接内嵌至 Android / PICO XR 客户端实现端内开房。
   * 客户端核心（`src/client/core`）被 **Desktop 客户端（MyGo WebUI）** 与 **Headless 机器人（AI / 压测）** 直接复用，网络、加密、VRM 缓存、协议编解码与局域网发现只维护一套 Go 代码。
2. **双形态服务端外壳**
   * **桌面管理端（`bin/vrm-server-ui.exe`）**：基于 [MyGo Native UI](https://mygo.run/zh)（`-H=windowsgui` 无控制台黑框），GPU 原生渲染，提供启停/重启、可视化 `config.json` 编辑、房间与在线玩家监控、实时流量/缓存指标、分级日志与一键清理闲置缓存。
   * **无头/嵌入式入口**：命令行入口（`src/server/cmd/headless`）与移动端嵌入层（`src/server/mobile`）。
3. **类 Minecraft 开服体验（单端口、零证书加密）**
   * 服务端单文件启动，首次运行自动生成 `config.json`，**仅需映射 1 个 TCP 端口（默认 `:25545`）** 即可联机，可选开启同端口 **UDP `:25545`** 局域网自动发现与可选外部 TLS 证书。
   * 默认启用 **零证书应用层加密（X25519 ECDH + 可选房间密码 HMAC 校验 + AES-256-GCM）**，无需域名与 SSL 证书即可端到端加密聊天与语音；VRM 模型采用 **收敛加密（Convergent Encryption）**，服务端硬盘仅存密文且支持跨重启/跨房间 100% 秒传去重。
4. **Desktop 客户端架构（MyGo WebUI + `client/core` + Three.js）**
   * 使用 MyGo WebUI 跨平台桌面窗口（`-H=windowsgui`、`BackgroundThrottling: ThrottlingOff`、`Autoplay: AutoplayAllow`、自动授予麦克风权限），规避普通浏览器的 CORS、非 HTTPS 禁麦与存储容量限制。
   * **Go 层（`src/client/core` + `src/client/desktop/bridge.go`）**：负责多玩家档案持久化（`client_config.json`）、网络通信、X25519/AES 加解密、本地明文 VRM 缓存、局域网扫描与本机回环 HTTP+WS 桥接。
   * **WebView 前端（Three.js + `@pixiv/three-vrm@3.6.0` + `@pixiv/three-vrm-animation@3.6.0`）**：负责 3D 渲染、VRM 0.x/1.0 加载与形态键绑定修复、固定 60 Hz SpringBone 动态骨物理、VRMA 动画与 25Hz 标准 VMC/OSC 骨骼表情同步、游戏式 Pointer Lock / `F5` 第一人称视角、AudioWorklet 语音采集与 3D HRTF 空间播放、表情与口型调试面板。
5. **多房间与持久化 UUID 身份模型**
   * 启动时自动创建 **公共大厅（`roomId = 0`）**，支持运行时动态创建/切换自定义房间（`roomId >= 1`，每房独立 AES-256 房间密钥，空房自动回收）。
   * 玩家以客户端生成的持久化 **UUIDv4** 作为服务端唯一身份标识，同 UUID 重复登录时自动顶掉旧会话。

---

## 2. 总体系统架构

```mermaid
flowchart TD
    subgraph ServerHost["服务端宿主层"]
        SUI["MyGo Native UI\n(src/server/cmd/desktop)"]
        SCLI["Headless CLI\n(src/server/cmd/headless)"]
        SEMB["Android / PICO 嵌入层\n(src/server/mobile)"]
    end

    subgraph ServerCore["服务端核心 (src/server/core — Pure Go)"]
        RM["RoomManager (大厅 0 + 多房间)"]
        SYNC["Realtime Router (坐标 / VMC 广播)"]
        VOICE["Voice Relay (密文转发 + 距离裁剪)"]
        AVATAR["AvatarStore (SHA-256 密文缓存 + LRU/TTL)"]
        SEC["Crypto & Auth (X25519 / 房间密码)"]
    end

    subgraph Gateway["统一接入层 (单端口 :25545)"]
        HTTP["HTTP API (/api/v1/...)"]
        WS["WebSocket (/ws: Text 信令 + Binary 实时流)"]
        UDP["UDP LAN 发现 (:25545)"]
    end

    subgraph ClientCore["客户端 Go 核心库 (src/client/core — 共享复用)"]
        CC_NET["WS / HTTP 客户端 & 心跳重连"]
        CC_SEC["X25519 + AES-256-GCM + 收敛加解密"]
        CC_CACHE["本地明文 VRM 缓存 (按 plainHash 去重)"]
        CC_CFG["多档案配置库 (client_config.json)"]
        CC_DISC["局域网 UDP 扫描"]
    end

    subgraph ClientApps["客户端应用层"]
        DESKTOP["Desktop 客户端 (Type 2)\nMyGo WebUI + 本机回环 Bridge + Three.js\n(VRM/VRMA · 60Hz 动态骨 · VMC · 3D 语音 · 表情调试)"]
        HEADLESS["Headless 机器人 (Type 0)\nsrc/client/headless (vrm-bot.exe)"]
        XR["XR 客户端 (Type 1 — 协议兼容)\nAndroid / PICO"]
    end

    SUI --> ServerCore
    SCLI --> ServerCore
    SEMB --> ServerCore
    ServerCore <--> Gateway

    Gateway <-->|"单端口 HTTP + WS + UDP (:25545)"| ClientCore
    Gateway <-->|"同协议 HTTP + WS (:25545)"| XR

    DESKTOP <-->|"本机回环 HTTP + WS Bridge"| ClientCore
    HEADLESS --> ClientCore
```

---

## 3. 服务端核心模块设计

### 3.1 生命周期与嵌入接口（`src/server/core`）
* `NewServer(cfg Config) *Server`
* `Start(ctx context.Context) error` / `Stop() error`
* `GetStatus() ServerStatus`（运行状态、运行时长、监听地址、在线人数、房间数、收发包与字节计数、丢帧数）
* `ListRooms() []RoomSnapshot`（房间 ID、名称、容量与成员列表，含 UUID、昵称、客户端类型、AvatarHash、加入时间）
* `CreateRoom(name string, maxPlayers int)` / `SwitchRoom(playerID, roomID uint32)`
* `SubscribeEvents() (uint64, <-chan DebugEvent)`（供 MyGo Native UI 与 CLI 实时消费系统、房间、鉴权与缓存日志）

### 3.2 房间与玩家管理
* **公共大厅与自定义房间**：启动时自动初始化不可销毁的 `RoomID = 0`（`"Public Lobby"`）；每个房间持有独立的 32 字节随机 AES-256 `roomKey`，自定义房间在最后一位成员离开后自动回收。
* **玩家类型枚举（`clientType`）**：`0 = Headless`、`1 = XR`、`2 = Desktop`。
* **玩家身份与会话**：持久化 `UUID`（UUIDv4）作为跨会话唯一标识（重复登录自动踢出旧连接）；同时分配连接期 `PlayerID`（`uint32`）用于 12 字节二进制帧紧凑寻址。

### 3.3 实时转发与慢客户端保护
* **零解码转发**：服务端覆写二进制包头中的 `PlayerID` 为发送者真实 ID 后广播给同房间其他成员；支持按 `VoiceMaxDistance` 对语音帧执行空间距离裁剪。
* **双队列隔离**：每个玩家连接独立维护**可靠信令发送通道**与**可丢弃实时帧缓冲**，弱网或慢客户端仅丢弃旧实时帧，绝不阻塞房间广播循环。

### 3.4 VRM 模型缓存服务（`AvatarStore`）
* 磁盘目录默认 `./cache/avatars/<blobHash>.vrm`，流式落盘同时校验 SHA-256 与单文件大小上限（默认 100 MB）。
* **收敛加密去重**：客户端用明文 SHA-256 确定性派生的密钥与 IV 加密 VRM，使同一份 VRM 在不同玩家、不同房间、甚至服务端重启后始终生成相同的 `blobHash`，100% 命中 `HEAD` 秒传，服务端硬盘全程仅保存密文。
* **三重缓存治理**：
  1. **LRU 容量淘汰**：超过总上限（默认 2 GB）自动按最近访问时间淘汰未在线使用的模型。
  2. **TTL 自动过期**：配置 `avatarCacheTtlDays`（默认 7 天，`0` 表示不过期），启动时及运行期每 10 分钟自动清理过期且无人穿戴的模型（缓存命中时同步刷新文件 `mtime`）。
  3. **手动一键清理**：服务端 UI 提供「清理闲置缓存」按钮（`PurgeUnused`），安全保护当前在线玩家穿戴的模型并释放其余闲置文件。

### 3.5 MyGo Native UI 管理端（`src/server/cmd/desktop`）
纯 Go 原生 GPU 渲染，包含顶部常驻状态区与 3 个功能标签页：
1. **顶部控制栏 + 4 张实时指标卡片**：启动/停止/重启、状态与运行时长、缓存的本机局域网地址一键复制、在线玩家数、实时包速率（pkt/s）、实时带宽（KB/s）与丢帧数、VRM 磁盘缓存数量与体积（服务停止时亦准确显示）。
2. **房间与玩家页**：实时列出各房间在线成员的 UUID、昵称（含 `#ID`）、客户端类型、VRM Hash 与加入时间。
3. **服务器配置页**：编辑服务器名、纯数字监听端口（自动映射为 `:port`）、最大人数、房间密码、TLS 证书/私钥路径、局域网 UDP 发现开关、VRM 缓存目录/单文件上限/总上限/过期天数、语音最大距离、心跳超时，支持「仅保存配置」「保存并重启服务」与「清理闲置缓存」。
4. **调试与日志页**：按级别（全部 / Info / Warn / Error / Debug）筛选与清空事件日志流。

---

## 4. 客户端共享核心与 Desktop 端架构

### 4.1 共享 Go 客户端核心（`src/client/core`）
* **连接与多房间管理**：支持 `host:port` / `http(s)://` / `ws(s)://` 地址规范化、X25519 + 房间密码握手、5 秒心跳与 RTT 计算、动态建房与切房。
* **收敛加解密与明文本地缓存（`avatar_cache.go`）**：
  * 本地 `cache/client_avatars/` 统一按 `plainHash` 仅保存一份**明文 VRM**，不再落盘冗余密文副本。
  * 上传时在内存中做收敛加密并仅向服务端执行 `HEAD -> PUT`。
  * 接收他人 `avatar_updated` 时先用当前 `roomKey` 解封出 `plainHash`：若本地明文缓存已命中则**零下载直接加载**；未命中时下载密文到内存校验解密并按 `plainHash` 写盘。
* **多玩家档案持久化（`config.go`）**：`client_config.json` 以 `ClientProfileStore` 保存多个玩家档案（`uuid`、`name`、`lastServerAddr`、`avatarPlainHash`、`avatarFileName`），支持新建、切换、删除与自动保存。
* **局域网发现（`discovery.go`）**：向目标 UDP 端口（默认 `25545`）发送局域网广播与本机回环探测，收集在线服务端列表。

### 4.2 Desktop 客户端（`src/client/desktop` — MyGo WebUI + Three.js）
* **本机回环 Bridge（`bridge.go`）**：Go 壳在 `127.0.0.1:<随机空闲端口>` 启动轻量 HTTP + WebSocket 回环服务：
  * HTTP 接口承载配置档案管理、连接/断开、局域网扫描、房间切换、聊天发送、VRM 上传/恢复与解密直出（零 Base64 序列化开销）。
  * WebSocket `/bridge/ws` 双向透传高速二进制帧（坐标 / VMC / 语音）与服务端信令事件。
* **WebView 前端模块（`frontend/src/`）**：
  * **VRM 与 VMC 引擎（`vrm/VrmAvatar.ts`, `vrm/oscVmc.ts`）**：
    * 兼容 VRM 0.x 与 VRM 1.0：自动 `rotateVRM0`、统一规范 VRM 1.0 骨骼坐标系（处理 VRM 0.x 归一化骨骼 X/Z 翻转）、加载时修复 `@pixiv/three-vrm` 对多子网格 VRM 0.x 丢弃形态键绑定及空 `blendShapeGroups` 模型的形态键回退匹配。
    * **固定 60 Hz SpringBone 动态骨物理**：将动态骨从浮动渲染帧率剥离，使用固定 `1/60s` 累加器 + 渲染帧四元数 `slerp` 插值，自动去重重叠关节并在模型朝向/位置初始化后重置尾部状态。
    * 支持导入 `.vrma` 动画（播放/暂停/停止），无动画时提供程序化待机/行走/自动眨眼，以 25 Hz 打包标准 OSC 1.0 `#bundle` 同步全部骨骼与活跃表情。
  * **3D 场景与相机控制（`scene/World.ts`）**：点击画面进入 Pointer Lock 自由转视角（`ESC` 释放），`F5` 切换第一/第三人称（仅对本地模型启用 `VRMFirstPerson` 隐藏头部，使用静态眼高防止呼吸动画引起镜头抖动），支持 WASD 移动、Shift 疾跑、Space 跳跃与头顶 3D 聊天气泡。
  * **语音与口型系统（`audio/VoiceManager.ts`, `audio/voiceCodec.ts`）**：内联 `AudioWorklet` 采集重采样至 16kHz 20ms `PCM16`，支持音频输入设备枚举与热切换、VAD（可调阈值 + 尾音保持）/ PTT（按住 `V`）/ 静音 / 耳返自测、远端 3D HRTF `PositionalAudio` 与 `aa` 口型驱动。
  * **表情组与口型调试面板**：默认隐藏、按钮一键呼出，实时显示麦克风状态 / RMS / VAD 尾音 / 口型输出与可调增益阈值，并提供当前模型全部预设与自定义表情滑条（拖动即时覆盖并通过 VMC 同步）。

---

## 5. 实际仓库目录结构

```text
VRMLanServer/
├── .gitignore                          # 忽略 assets/、bin/、cache/、config.json、client_config.json 等
├── README.md                           # 项目简介、快速开始与使用指南
├── go.mod / go.sum                     # 统一根 Go Module（CGO_ENABLED=0）
├── scripts/
│   └── build.ps1                       # 一键构建前端与全部 4 个 Go 可执行文件
├── docs/
│   ├── architecture.md                 # 系统架构设计（本文档）
│   ├── protocol.md                     # 通信协议规范
│   └── archive/
│       └── dev-plan.md                 # 历史开发计划与里程碑归档
└── src/
    ├── shared/
    │   ├── protocol/                   # 共享协议定义（JSON 信令、12B 二进制帧、UUID、常量）
    │   └── crypto/                     # 纯 Go 加密库（X25519、HMAC 密码校验、AES-256-GCM、收敛加密）
    ├── server/
    │   ├── core/                       # 纯 Go 服务端核心（Config、Server、Room、Player、AvatarStore）
    │   ├── transport/                  # 单端口 HTTP + WebSocket 网关与同端口 UDP 局域网发现
    │   ├── mobile/                     # Android / PICO gomobile 嵌入式服务端封装
    │   └── cmd/
    │       ├── desktop/                # MyGo Native UI 桌面服务端（vrm-server-ui.exe）
    │       └── headless/               # 命令行无头服务端（vrm-server.exe）
    └── client/
        ├── core/                       # 纯 Go 客户端共享 SDK（连接、收敛加解密、明文缓存、多档案、LAN 发现）
        ├── headless/                   # Headless AI / 压测机器人客户端（vrm-bot.exe）
        └── desktop/                    # MyGo WebUI 桌面客户端（vrm-client-desktop.exe）
            ├── main.go / bridge.go     # MyGo 窗口配置与本机回环 HTTP + WS Bridge
            └── frontend/               # Vite + TypeScript + Three.js + @pixiv/three-vrm
                └── src/
                    ├── bridge/         # BridgeClient 与协议编解码
                    ├── vrm/            # VrmAvatar、形态键修复、60Hz SpringBone、OSC/VMC 编解码
                    ├── audio/          # VoiceManager（AudioWorklet/VAD/PTT/3D 音频）与 PCM16 编解码
                    └── scene/          # Three.js 世界场景、Pointer Lock 与第一/第三人称相机
```
