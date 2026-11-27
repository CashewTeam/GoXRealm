# VRM 联机服务端与客户端 — 系统架构设计（v0.3）

> 本文档定义系统分层、模块职责、技术选型与阶段规划。
> 架构核心：**服务端与客户端均以纯 Go 核心库驱动**，全平台统一 **单端口 `HTTP + WebSocket`（默认 `:8080`）**，开箱即用、零证书加密、桌面端与无头端高度复用客户端 Go 代码。

---

## 1. 设计目标与核心约束

1. **轻量、纯 Go、零 CGO（服务端与客户端核心）**
   * 服务端核心（`src/server/core`）与客户端核心（`src/client/core`）均不依赖 UI 框架与 C 库（`CGO_ENABLED=0`）。
   * 服务端核心后续可通过 `gomobile` / `c-shared` 内嵌至 Android / PICO XR 客户端，实现端内本地开房。
   * 客户端核心（`src/client/core`）被 **Desktop 客户端（MyGo WebUI）** 与 **Headless 客户端（AI / 压测）** 直接复用，网络、加密、VRM 缓存、协议编解码只写一套 Go 代码。
2. **双形态服务端外壳**
   * **桌面管理端**：基于 [MyGo Native UI](https://mygo.run/zh) 构建，GPU 原生渲染、启动快、体积小，提供启停/重启、配置修改、房间与在线玩家查看、流量/日志调试面板。
   * **无头/嵌入式入口**：CLI 启动入口与 Go SDK 生命周期接口，供服务器部署或移动端集成。
3. **类 Minecraft 开服体验（单端口、零证书加密）**
   * 服务端单文件启动，首次运行自动生成 `config.json`，**仅需映射 1 个 TCP 端口（默认 `:8080`）** 即可联机。
   * 默认采用 **应用层会话加密（X25519 ECDH + 可选房间密码 + AES-256-GCM）**，无需域名和 SSL 证书即可加密 VRM 模型、语音与聊天；服务端硬盘仅存 VRM 密文，天然防扒模型。
4. **Desktop 客户端架构（MyGo WebUI + `client/core` + Three.js）**
   * 不再考虑纯静态浏览器部署，桌面端统一使用 **MyGo 跨平台应用**（Windows / macOS / Linux），彻底规避浏览器的 CORS、Mixed Content、非 HTTPS 禁麦与 IndexedDB 容量限制。
   * **Go 层（`src/client/core`）**：负责全部网络通信、X25519/AES 加密解密、本地磁盘 VRM 缓存、协议编解码与局域网发现。
   * **WebView 前端（Three.js + `@pixiv/three-vrm`）**：专注 3D 渲染、VRM 动画驱动、VMC 骨骼采样/回放、键鼠第三人称控制、麦克风采集与 3D 空间语音播放。
5. **房间模型（先单大厅、预留多房间扩展）**
   * MVP 阶段服务端启动时自动创建 **公共大厅（`roomId = 0`）**，玩家连接后默认加入大厅 `0`。
   * 内部仍按 `RoomManager -> Room` 结构建模，后续开放多房间时无需重构核心。

---

## 2. 总体系统架构

```mermaid
flowchart TD
    subgraph ServerHost["服务端宿主层"]
        SUI["MyGo Native UI\n(启停/配置/房间监控/调试日志)"]
        SCLI["Headless CLI"]
        SEMB["Android / PICO 嵌入层 (未来)"]
    end

    subgraph ServerCore["服务端核心 (src/server/core — Pure Go)"]
        RM["RoomManager (默认大厅 0)"]
        SYNC["Realtime Router (VMC / 坐标广播)"]
        VOICE["Voice Relay (语音密文纯转发)"]
        AVATAR["AvatarStore (SHA-256 磁盘缓存)"]
        SEC["Crypto & Auth (X25519 / 房间密码)"]
    end

    subgraph Gateway["统一接入层 (单端口 :8080)"]
        HTTP["HTTP API (/api/v1/...)"]
        WS["WebSocket (/ws: Text 信令 + Binary 实时流)"]
    end

    subgraph ClientCore["客户端 Go 核心库 (src/client/core — 共享复用)"]
        CC_NET["WS / HTTP 客户端 & 重连心跳"]
        CC_SEC["X25519 + AES-256-GCM 加解密"]
        CC_CACHE["本地磁盘 VRM 缓存"]
        CC_PROTO["协议 & VMC/OSC 编解码"]
    end

    subgraph ClientApps["客户端应用层"]
        DESKTOP["Desktop 客户端 (Type 2)\nMyGo WebUI + Three.js + three-vrm\n(3D 渲染 / 动画 / 键鼠 / 语音)"]
        HEADLESS["Headless 客户端 (Type 0 — 未来)\nAI 玩家 / 自动化压测"]
        XR["XR 客户端 (Type 1 — 未来)\nAndroid PICO"]
    end

    SUI --> ServerCore
    SCLI --> ServerCore
    SEMB --> ServerCore
    ServerCore <--> Gateway

    Gateway <-->|"单端口 HTTP + WS (:8080)"| ClientCore
    Gateway <-->|"同协议 HTTP + WS (:8080)"| XR

    DESKTOP <-->|"MyGo IPC + 本机回环流"| ClientCore
    HEADLESS --> ClientCore
```

---

## 3. 服务端核心模块设计

### 3.1 生命周期与嵌入接口（`core.Server`）
* `NewServer(cfg Config) (*Server, error)`
* `Start(ctx context.Context) error` / `Stop() error` / `Restart(cfg Config) error`
* `GetStatus() ServerStatus`（运行状态、运行时长、监听地址、连接数、上下行速率）
* `ListRooms() []RoomSnapshot`（房间 ID、名称、当前人数、成员列表、各成员类型与延迟）
* `SubscribeEvents() <-chan DebugEvent`（供 MyGo Native UI 实时展示连接、进退房、缓存命中与异常日志）

### 3.2 房间与玩家管理（`RoomManager`）
* **默认大厅**：启动时自动初始化 `RoomID = 0`（`"Public Lobby"`），不可被销毁。
* **玩家类型枚举**：
  * `0`：`Headless`（AI 玩家 / 自动化测试，复用 `src/client/core`）
  * `1`：`XR`（Android PICO 等 XR 设备，后续适配）
  * `2`：`Desktop`（MyGo WebUI + Three.js 桌面端）
* **玩家会话（`Player`）**：分配自增 `PlayerID`（`uint32`），保存 `Name`、`ClientType`、`RoomID`、`AvatarHash`、`Transform`、`LastActiveAt`。

### 3.3 实时转发与慢客户端保护
* **零解码转发**：服务端强制覆写二进制包头中的 `PlayerID` 为发送者真实 ID 后广播给同房间其他玩家；语音与加密内容服务端均不解码/不解密。
* **双队列隔离**：每个玩家独立维护**可靠信令队列**与**实时帧队列（VMC/坐标/语音）**。网络拥堵时仅丢弃旧实时帧，绝不阻塞房间转发循环或丢失可靠信令。

### 3.4 VRM 模型缓存服务（`AvatarStore`）
* 以 `.vrm`（明文或密文）的 **SHA-256** 作为唯一标识 `avatarHash`。
* 本地目录 `./cache/avatars/<sha256>.vrm` 落盘缓存 + 内存索引，支持单文件大小上限（默认 100MB）与总缓存上限 LRU 淘汰（默认 2GB）。
* 开启应用层加密时，客户端加密后上传，服务端磁盘中仅保存密文，防止服务器硬盘被直接提取模型。

### 3.5 MyGo Native UI 管理端（`src/server/cmd/desktop`）
纯 Go 编写，包含 4 个核心视图区：
1. **控制栏**：启动 / 停止 / 重启按钮、运行状态指示灯、本机 IP 与端口快捷复制。
2. **配置面板**：监听端口（默认 `8080`）、最大玩家数、房间密码（可选）、VRM 缓存上限、是否开启加密（自动保存 `config.json`）。
3. **房间与玩家面板**：大厅 `0`（及未来多房间）内的在线玩家列表（ID、昵称、客户端类型、VRM Hash、延迟）。
4. **调试面板**：实时流量统计（收发包/秒、带宽 KB/s）、可过滤的滚动日志流。

---

## 4. 客户端共享核心与 Desktop 端架构

### 4.1 共享 Go 客户端核心（`src/client/core`）
所有客户端（Desktop / Headless）共用的纯 Go SDK：
* **连接管理**：连接服务端 `ws://IP:8080/ws`、完成 `hello/welcome` 握手（含 X25519 密钥交换与房间密码校验）、心跳保活与断线通知。
* **加解密引擎**：基于 Go 原生 `crypto/ecdh` + `crypto/aes`（AES-256-GCM）实现 VRM 文件、聊天与语音帧的高性能加解密。
* **本地磁盘 VRM 缓存**：维护本地 `./cache/avatars/<hash>.vrm`，自动处理 `HEAD -> PUT` 上传与 `GET` 下载解密，免去浏览器存储限制。
* **协议与状态同步**：提供强类型 Go API（`SendTransform`、`SendVMC`、`SendVoice`、`SendChat`、`UploadAvatar`）及回调事件流，Headless 客户端可直接引入调用。

### 4.2 Desktop 客户端（`src/client/desktop` — MyGo WebUI + Three.js）
* **Go 与 WebView 的高效桥接**：
  * **控制类交互**（登录连接、聊天发送、选择本地 VRM 文件、成员进退房通知）：走 **MyGo Typed IPC**（类型安全、开发简洁）。
  * **大数据与高频流**（30MB VRM 文件加载、20~30Hz 骨骼/坐标/语音二进制流）：由 Desktop Go 壳子在 `127.0.0.1:<随机空闲端口>` 开启极轻量的**本机回环服务**（仅供当前 WebView 访问）：
    * `GET http://127.0.0.1:<port>/avatar/{hash}`：直接将 `client/core` 解密后的 VRM 流喂给 Three.js `GLTFLoader`，零 Base64 序列化开销。
    * `ws://127.0.0.1:<port>/bridge`：高速双向透传二进制实时帧（坐标 / VMC / 语音）给 Three.js 与 Web Audio，避免大流量走 JSON IPC 阻塞主线程。
* **WebView 前端职责（Vite + TS + Three.js + `@pixiv/three-vrm` + `@pixiv/three-vrm-animation`）**：
  1. 启动页：输入玩家名、服务器地址（`IP:端口`）、可选房间密码。
  2. 角色与 VMC 验证闭环：导入本地 `.vrm`（兼容 VRM 0.x 与 1.0）-> 加载本地 `.vrma` 动画文件驱动骨骼 -> 采样为标准 VMC/OSC 帧发送 -> 接收并还原远端玩家 VRM 骨骼与形态键。
  3. 键鼠第三人称控制：WASD 移动、空格跳跃、鼠标旋转视角、滚轮缩放。
  4. 语音模块：Web Audio API 麦克风采集 + 静音检测（VAD），远端语音通过 Three.js `PositionalAudio` 实现 3D 空间音效（本地 WebView 环境天然支持麦克风，无 HTTPS 限制）。

---

## 5. 推荐仓库目录结构

```text
VRMLanServer/
├── .gitignore                   # 忽略 assets/、cache/、构建产物等
├── assets/                      # 本地测试素材（已加入 .gitignore，不提交 Git）
│   ├── VRM/                     # 测试用 VRM 模型（含 VRM 0.x / 1.0 示例）
│   └── VRMA/                    # 测试用 VRMA 骨骼动画文件
├── docs/
│   ├── architecture.md          # 系统架构设计（本文档）
│   ├── protocol.md              # 通信协议规范
│   └── dev-plan.md              # 开发计划与进度记录
├── src/
│   ├── shared/                  # (可选) 服务端与客户端共用的 protocol 包，避免定义重复
│   ├── server/
│   │   ├── go.mod
│   │   ├── core/                # 纯 Go 服务端核心库（无 UI 依赖，可嵌入 Android/PICO）
│   │   │   ├── config.go
│   │   │   ├── server.go
│   │   │   ├── room.go
│   │   │   ├── player.go
│   │   │   ├── avatar_store.go
│   │   │   ├── crypto.go
│   │   │   └── events.go
│   │   ├── protocol/            # 协议编解码（二进制包头、JSON 信令结构）
│   │   ├── transport/           # 单端口 HTTP + WebSocket 接入层
│   │   │   ├── server.go
│   │   │   ├── ws_session.go
│   │   │   ├── avatar_http.go
│   │   │   └── discovery.go     # 可选：局域网 UDP 发现（Phase 5）
│   │   └── cmd/
│   │       ├── desktop/         # MyGo Native UI 桌面服务端入口
│   │       └── headless/        # 纯命令行服务端入口
│   └── client/
│       ├── core/                # 纯 Go 客户端核心库（Desktop 与 Headless 共用）
│       │   ├── client.go        # 连接、握手、心跳、事件回调
│       │   ├── crypto.go        # X25519 + AES-256-GCM 加解密
│       │   ├── avatar_cache.go  # 本地磁盘 VRM 缓存与 HTTP 上传下载
│       │   └── session.go       # 实时二进制帧与信令收发
│       ├── headless/            # 预留：AI / 压测客户端（直接复用 client/core）
│       └── desktop/             # MyGo WebUI 桌面客户端
│           ├── go.mod
│           ├── main.go          # MyGo 窗口 + IPC 绑定 + 本机回环桥接
│           └── frontend/        # Vite + TS + Three.js + @pixiv/three-vrm
│               ├── src/
│               │   ├── bridge/  # 对接本地 Go client/core（IPC + 回环流）
│               │   ├── vrm/     # VRM 加载、动画驱动、VMC 采样与回放
│               │   ├── audio/   # 麦克风采集、VAD、3D PositionalAudio
│               │   ├── scene/   # Three.js 场景、第三人称相机与键鼠控制
│               │   └── ui/      # 登录页、房间 HUD、聊天气泡、调试叠加层
│               └── package.json
└── VRM 联机服务端.txt
```

---

## 6. 分阶段开发路线（MVP -> 完整版）

| 阶段 | 目标 | 核心交付物 |
| :--- | :--- | :--- |
| **Phase 1: 双端 Go 核心 + 基础联机闭环** | 跑通「服务端启动 -> 客户端核心接入大厅 0 -> 两个桌面端看到彼此移动」 | `server/core` + `transport` + `cmd/headless`；`client/core`；`client/desktop`（MyGo WebUI + Three.js 基础场景与第三人称移动） |
| **Phase 2: VRM 模型缓存与 VMC 姿态** | 跑通 VRM 导入缓存分发 + 动画驱动 VMC 骨骼与形态键同步 | 服务端 `AvatarStore` + 客户端本地磁盘缓存；前端 VRM 加载、动画播放、VMC/OSC 打包与远端骨骼还原 |
| **Phase 3: 语音与聊天消息** | 跑通文本聊天 + 麦克风 3D 空间语音 | 信令聊天转发；前端麦克风采集、语音二进制帧收发与 `PositionalAudio` 播放 |
| **Phase 4: 服务端 MyGo Native UI** | 完成开箱即用的桌面服务端管理界面 | 服务端 **MyGo Native UI**（启停/配置/房间监控/流量与日志调试面板） |
| **Phase 5: 零证书加密、多房间与扩展** | 完善安全加密、多房间与跨平台铺路 | X25519 + 房间密码 AES-256-GCM 加密（VRM/语音/聊天）、多房间切换、局域网 UDP 发现、Headless 机器人示例、Android 嵌入绑定 |
