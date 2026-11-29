# VRM 联机服务端与客户端 — 第三阶段开发计划归档（v3.0）

> 配合文档：[项目说明 (README)](../../README.md) | [系统架构设计](../architecture.md) | [通信协议规范](../protocol.md) | [第二阶段归档计划](dev-plan-v2.md)
> 状态：**已归档（2026-11-30）** · 核心里程碑 Phase 10 ~ Phase 14 已全部落地（图例：`[x]` 已完成 · `[ ]` 待人工补充验收）

---

## 1. 阶段总览与设计决策

本阶段围绕 **「共用桌面端入口 + 独立 `bot_config.json` + 可切换 AI Bot / Agent 托管模式」** 展开。不另起独立 Go 渲染栈，而是直接复用 `src/client/desktop` 现有的 VRM 0.x/1.0 渲染、60 Hz SpringBone 物理、[CharacterAnimator](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/vrm/animations/CharacterAnimator.ts)、[characterAnimations.json](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/vrm/animations/characterAnimations.json)、VRMA 播控与零重复缓存体系，使 AI Bot 能够 **看见其他玩家的模型样貌与动作**，并对外提供标准自动化接口与 MCP Server。

### 已确认关键架构决策与工程防坑准则
1. **启动形态（独立双编译入口 + 共享 3D WebUI 包）**：
   - `src/client/desktop` 提供共享 3D WebUI + Bridge 引擎包（`package desktop`），由 `src/client/cmd/desktop` 编译为普通人类端 **`bin/client/vrm-client-desktop.exe`**，由 `src/client/cmd/bot` 编译为独立 AI Bot 客户端 **`bin/client/vrm-bot.exe`**（替代原 `src/client/headless`）。
   - 人类端隐藏 Bot 自动化入口；Bot 端默认隔离读写 `bot_client_config.json` 与 `bot_config.json`，始终激活 Bot 网关并以 `Headless (0)` 进房，支持 `-config`/`-bot-config`/`-api-addr`/`-server` 多开隔离。
2. **独立 Bot 配置文件（`bot_config.json`）**：
   - Bot 设置单独持久化于 **`bot_config.json`**（支持 `-bot-config` 指定独立路径），与人类客户端 `client_config.json`（档案/模型库/收藏服/视角）彻底隔离。
3. **服务端身份标识（`ClientTypeHeadless = 0`）**：
   - 当当前窗口开启 Bot 模式（主页开关、`-bot` 参数或通过外部 API/MCP 连接）时，握手 `hello` 自动上报 **`clientType = 0 (protocol.ClientTypeHeadless)`**，服务端管理 UI 显示为 `Headless`、其他客户端玩家列表显示为 `Bot`；未开启 Bot 模式仍保持 `clientType = 2 (ClientTypeDesktop)`。
4. **单一状态源（Go <-> WebView 双向 RPC）与边界清晰化**：
   - 涉及连接/进退房/换装/动作/视觉的外部接口由 Go 网关通过 `bridge` 双向请求-响应 RPC（带 `requestId` 与超时保护）驱动前端执行并返回真实状态，避免 Go 与 WebView UI 状态撕裂。
   - **HTTP REST / MCP 负责全部指令控制**；**WebSocket (`/api/v1/bot/ws`) 专注实时流传输**（下行事件与分轨音频流、上行连续 TTS 音频与摇杆/VMC 帧），避免双协议重复维护。
5. **默认本机安全策略**：
   - Bot 网关仅绑定 `127.0.0.1`、关闭宽泛浏览器 CORS、首次生成默认随机 `authToken`（强制 `Bearer` 鉴权）、对本地路径参数校验扩展名白名单（`.vrm`/`.vrma`/`.wav`）与文件上限。
6. **UI 与构建约束**：
   - 桌面 UI 严格沿用经典 Apple macOS 暗黑材质（**零 `backdrop-filter`**）；Go 层保持 **纯 Go `CGO_ENABLED=0`**。

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 10** | 独立 `bot_config.json`、窗口级开关、双向 RPC 与后台驱动 | 独立的精简 `bot_config.json`；主页「Bot 自动化」窗口级开关与设置弹窗；局内 AI 托管条与人工接管；Go<->WebView 双向 RPC；后台 25Hz 保底驱动与省电渲染 | `[x]` 已完成 |
| **Phase 11** | 自动化网关（HTTP REST + 流式 WS）与动作/表情控制 | `bot_api.go` 本机鉴权网关（`:25600`）；`BotController.ts` 实现寻路/跟随/注视/蹲趴跳/座位/VRMA/带时长表情与聊天订阅 | `[x]` 已完成 |
| **Phase 12** | Go 无声卡语音管线（带防爆内存上限）与透传式 UDP VMC | 绕开本机声卡在 Go 层收发 `MsgVoice`（分轨 PCM + 25s 强切 VAD 分句 + 20ms 发声打断）；WebView 仅静默放音保留口型 RMS；UDP VMC 直透复用前端解码与 3 层混合 | `[x]` 已完成 |
| **Phase 13** | 离屏纯净视觉感知与全链路验收 | 复用 `WebGLRenderTarget` 异步导出纯净 3D JPEG（带 3s 超时与视野玩家元数据）；单测、Python 示例与实机多窗验收 | `[x]` 已完成 |
| **Phase 14** | 精简内置 MCP Server（12 个高内聚 `vrm_bot_*` 工具） | 同网关 `POST /mcp`（Streamable HTTP JSON-RPC 2.0，零外部运行时依赖），提供 12 个高内聚工具直连 AI Agent 与一键复制配置 | `[x]` 已完成 |

---

## 2. 总体架构图

```mermaid
flowchart LR
    EXT["外部 AI Agent / 语音智能体 / 桌宠 / VMC 动捕源"]

    subgraph DesktopGo["Go 层 (src/client/desktop)"]
        CORE["src/client/core\n(WS/HTTP/X25519/AES/模型缓存)"]
        BCFG["bot_config.json\n独立精简配置 (6+1字段)"]
        API["bot_api.go + bot_mcp.go\nHTTP REST + 流式 WS (/bot/ws) + MCP (POST /mcp)"]
        VMC["bot_vmc.go\nUDP (:39539) 原始包校验透传"]
        VOICE["bot_audio.go 无声卡语音管线\n分轨 PCM / 有界 VAD 分句 / TTS 20ms 切片打断"]
        BRIDGE["bridge.go\n本机回环 + 双向请求响应 RPC"]
    end

    subgraph DesktopFE["WebView 前端 (src/client/desktop/frontend)"]
        BOTUI["主页 Bot 窗口开关 & 精简设置弹窗\n局内托管状态条 / 一键人工接管"]
        BOTCTRL["BotController.ts\n导航 / 跟随 / 注视 / 25Hz 后台保底心跳"]
        SCENE["World.ts + VrmAvatar.ts + CharacterAnimator\n(Layer 0 基础动画 · Layer 1 外部 VMC · Layer 2 表情口型)"]
        VISION["VisionCapture.ts\n复用 RenderTarget 异步 JPEG + 视野元数据"]
    end

    EXT <-->|"HTTP / WS / MCP (/mcp)"| API
    EXT -->|"UDP OSC (:39539)"| VMC --> BRIDGE
    API <--> VOICE
    API <--> BCFG
    API <-->|"双向 RPC (requestId)"| BRIDGE <--> BOTCTRL
    VOICE -->|"仅推送 RMS 驱动 aa 口型"| BOTCTRL
    BOTCTRL --> SCENE
    SCENE --> VISION -->|"异步 JPEG + 元数据"| BRIDGE --> API
    CORE <--> VOICE
    CORE <-->|"单端口 :25545"| SRV["VRMLanServer / 内置服务端"]
    BOTUI --> BRIDGE
```

---

## 3. 详细设计方案与任务清单

### Phase 10：独立 `bot_config.json`、窗口级开关、双向 RPC 与后台保底驱动

#### 10.1 独立配置文件与精简字段（`src/client/core/bot_config.go` -> `bot_config.json`）
单独读写 `bot_config.json`（列入 `.gitignore`，命令行可用 `-bot-config` 指定不同路径方便多 Bot 隔离），仅保留核心字段：

```go
type BotConfig struct {
    ListenAddr      string `json:"listenAddr"`      // 默认 "127.0.0.1:25600"
    AuthToken       string `json:"authToken"`       // 首次自动生成 32 位随机 Hex Token（强制 Bearer 鉴权）
    VmcUdpEnabled   bool   `json:"vmcUdpEnabled"`   // 是否开启 UDP VMC 动作接收（默认 false）
    VmcUdpAddr      string `json:"vmcUdpAddr"`      // 默认 "127.0.0.1:39539"
    VmcBlendMode    string `json:"vmcBlendMode"`    // "upper_body"（默认）| "full"
    MuteOutputAudio bool   `json:"muteOutputAudio"` // Bot 模式下静音本机扬声器（默认 true，仅静音放音不阻断口型）
    LowPowerRender  bool   `json:"lowPowerRender"`  // 省电模式（默认 true：关闭阴影贴图、pixelRatio=1.0）
}
```
> 内部工程默认值直接固化合理阈值，不膨胀配置页：视觉默认 `640×360`（接口可按次指定参数），VAD 采用 `threshold = 0.015` / `silence = 500ms` / 单句上限 `25s`；当 Bot 网关启动时自动同步挂载 `POST /mcp`。

- **窗口级运行时开关与命令行参数**（`src/client/desktop/main.go` + `bridge.go`）：
  - 新增 `-bot`、`-bot-config`、`-api-addr`、`-auto-server`、`-auto-password`、`-auto-room`。
  - `botActive` 为窗口进程内存状态（普通启动默认为 `false`，点主页开关启动网关或带 `-bot` 才变为 `true`）。
  - `bridge.go` 在 `handleConnect` 握手时依据 `botActive` 决定：`true` -> **`protocol.ClientTypeHeadless (0)`**；`false` -> `protocol.ClientTypeDesktop (2)`。

#### 10.2 Go <-> WebView 双向 RPC 与 UI（经典 macOS 暗黑风格）
- **双向 RPC 机制**：Go 通过 `/bridge/ws` 下发 `{type:"rpc_req", requestId, method, params}` 并等待前端执行完毕回传 `{type:"rpc_resp", requestId, ok, data, error}`（默认超时 `5s`，视觉抓取超时 `3s`），确保进房/换装/动作/截图严格同步真实状态。
- **主页顶栏与设置弹窗**（`index.html` / `main.ts` / `style.css`）：
  - 顶部 `toolbar-right` 新增 **「Bot 自动化」** 窗口开关（开启即启动网关，端口冲突时弹窗明确报错）与设置齿轮弹窗（仅编辑上述 `bot_config.json` 配置项 + Token 复制/重置 + **「一键复制 MCP 配置 JSON」**）。
- **局内托管体验**：
  - Bot 模式进房后展示状态胶囊 `AI 托管中 · :25600`，支持 **「人工接管 / 恢复 AI 托管」** 一键切换，并提示用户挂机时保持窗口置于后台或缩窗（避免 Windows 任务栏最小化挂起 GPU 渲染）。
  - 严禁使用 `backdrop-filter`。

#### 10.3 WebView 后台 25Hz 保底心跳与省电模式（`World.ts`）
- `setInterval(..., 40)` 监测距离上次 `rAF` 超过 `60ms` 时自动推进 `BotController`、动画更新与 25Hz `TRANSFORM`/`VMC_OSC` 发包，保证后台挂机不掉线、动作不冻结。

- **任务项**
  - [x] 新增 `src/client/core/bot_config.go`（`BotConfig`、`LoadOrCreateBotConfig`、`SaveBotConfig`、随机 Token 自动生成）及 `bot_config_test.go`。
  - [x] 在 `src/client/desktop/main.go` 与 `bridge.go` 支持 `-bot` / `-bot-config` / `-api-addr` / `-auto-*`、窗口级 `botActive` 切换（自动决定 `ClientTypeHeadless (0)`）、`/bridge/bot/config` 与双向 RPC 信道。
  - [x] 实现主页「Bot 自动化」窗口级开关与精简设置弹窗（含一键复制 MCP 配置 JSON）、局内人工接管状态条（零 `backdrop-filter`）。
  - [x] 在 `World.ts` 实现后台 25Hz 保底驱动与 `lowPowerRender` 动态切换。

---

### Phase 11：自动化网关（HTTP REST + 流式 WS）与导航 / 动画 / 表情控制

#### 11.1 本机安全网关（`src/client/desktop/bot_api.go`）
- 仅绑定回环地址（强制校验非 `127.0.0.1` / `localhost` 不放行外网或给出明确约束），不返回开放跨域 CORS 头，所有接口校验 `Authorization: Bearer <authToken>`。
- 本地文件路径入参强制校验扩展名（`.vrm` / `.vrma` / `.wav`）及大小上限（WAV ≤ 20 MB，VRMA ≤ 30 MB）。

#### 11.2 HTTP REST 控制与查询接口清单

| 方法与路径 | 请求 / 参数 | 职责与返回值 |
| :--- | :--- | :--- |
| `GET /api/v1/bot/state` | `?chatLimit=30&includeAssets=true` | 全量状态：自身连接/`playerId`/`uuid`/`seatIndex`/`posture`/`animState`、房间与座位、在线玩家（距离 `distance`、方位角 `bearingDeg`、正在说话）、最近聊天，可选附带可用模型与表情列表 |
| `GET /api/v1/bot/events` | `?sinceSeq=0&limit=50` | 增量拉取未读事件列表（聊天、玩家进退房、VAD 语音分句元数据） |
| `POST /api/v1/bot/session` | `{"action":"connect"\|"disconnect"\|"switch_room", "serverAddr", "password", "roomId"}` | 通过前端 RPC 执行连接（自动使用 `ClientTypeHeadless=0`）、断开或切房并返回结果 |
| `POST /api/v1/bot/seat` | `{"action":"select"\|"reset", "seatIndex"}` | 选空座（被占时返回空闲座号列表）或回座重置 |
| `POST /api/v1/bot/avatar` | `{"modelId"}` 或 `{"filePath"}` | 按模型库 ID 或白名单 `.vrm` 路径换装并同步房间 |
| `POST /api/v1/bot/motion/move` | `{"mode":"move_to"\|"follow"\|"look_at"\|"stop", "x", "z", "playerId", "distance", "yaw", "pitch", "sprint"}` | 25Hz 平滑转向、走到坐标、跟随玩家、注视或停止回归待机 |
| `POST /api/v1/bot/motion/action` | `{"posture":"stand"\|"crouch"\|"prone"}` 或 `{"jump":true}` | 切换蹲/趴/站姿（平滑过渡）或触发跳跃 |
| `POST /api/v1/bot/expression` | `{"blends":{"happy":0.8},"durationMs":3000,"fadeMs":250}` | 触发表情组合权重并按期平滑淡出（传空 `{}` 立即复位） |
| `POST /api/v1/bot/vrma` | `{"action":"play"\|"stop", "filePath", "loop":true}` | 加载并播/停本地 `.vrma` 骨骼动画 |
| `POST /api/v1/bot/chat` | `{"text":"你好！"}` | 发送房间文本聊天 |

#### 11.3 流式实时 WebSocket（`GET /api/v1/bot/ws?topics=...`）
仅聚焦 **事件订阅 + 连续流上行**（低频命令统一走 HTTP/MCP，不重复造控制协议）：
- **下行订阅 `topics`**：`chat`、`players`、`state`（默认 2Hz）、`voice_pcm`、`voice_utterance`、`lifecycle`。
- **上行高频流**：`move_input` 连续摇杆向量、TTS 实时音频流片与二进制 VMC 帧。

#### 11.4 前端运动控制器（`frontend/src/bot/BotController.ts`）
- 驱动平滑寻路（Arrival 减速收刹）、目标跟随、头部/身体注视与表情寿命管理；人工接管时安全暂停自动指令。

- **任务项**
  - [x] 实现 `src/client/desktop/bot_api.go` 鉴权中间件、路径白名单校验、HTTP 接口与 `/api/v1/bot/ws` 主题流。
  - [x] 实现 `src/client/desktop/frontend/src/bot/BotController.ts`，扩展 `VrmAvatarController` 支持自动化表情淡入淡出通道。
  - [x] 补全 Go 网关鉴权/路径安全/事件轮询单测与 TS `BotController` 寻路状态单测。

---

### Phase 12：Go 无声卡语音管线（有界防泄漏）与透传式 UDP VMC 融合

#### 12.1 Go 层无声卡语音管线（`src/client/desktop/bot_audio.go`）
完全脱离本机物理声卡收发语音，同时保障视觉截图时房间里人物口型正常张合：
- **远端语音获取（防底噪内存无限膨胀）**：
  1. **实时分轨原始 PCM 流（`voice_pcm`）**：解密 `MsgVoice` 后带 `(playerId, seq, 16kHz, pcm16Bytes)` 通过 `/api/v1/bot/ws` 实时推出。
  2. **按玩家有界 VAD 自动分句（`voice_utterance`）**：静音超 `500ms` **或单句时长达上限 `25s`** 立即截断封装成 WAV，环形缓存严格封顶（最多保留最近 `20` 句 / 总计不超过 `10 MB` 内存，超限淘汰最旧条目），通过 WS 通知或 `GET /api/v1/bot/voice/utterances/{id}.wav` 下载。
- **保留口型的扬声器静音方案**：
  - 在前端 [VoiceManager.ts](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/audio/VoiceManager.ts) 新增 `setOutputMuted(muted)`：仅把 `AudioListener` 输出增益置 `0`，**不断开 Go->WebView 音频帧用于计算 RMS 驱动远端角色 `aa` 口型的路径**。
- **TTS 语音发送与打断**：
  - `POST /api/v1/bot/voice/speak`（支持 `wavPath`/`wavBase64`）与 `POST /api/v1/bot/voice/stop`；支持 `interrupt: true` 打断未播完队列，并内置重采样与 20ms 精确定时切片发包，同步回推 RMS 驱动 Bot 本地 `aa` 口型。

#### 12.2 零重复透传式 UDP VMC 与三层姿态混合
- **UDP 轻量校验透传（`src/client/desktop/bot_vmc.go`）**：
  - 监听可配本机 UDP（如 `127.0.0.1:39539`），校验报文头为 `#bundle` 或 `/VMC/` 后**直接将原始 OSC 字节经回环 WS 透传给前端 [oscVmc.ts](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/vrm/oscVmc.ts) `decodeVmcPacket()`**，零 Go OSC 解析重复代码。
- **三层姿态混合器（`VrmAvatar.ts`）**：
  - **Layer 0（内置基础动画）**：`CharacterAnimator`。
  - **Layer 1（外部 VMC 覆写）**：支持 `upper_body`（保留 Layer 0 下半身走跑）与 `full`（全骨骼接管）；若超过 `400ms` 未收到新帧，在 `0.25s` 内通过 Smoothstep `slerp` 自动平滑回退到 Layer 0。
  - **Layer 2（表情与口型叠加）**：`调试滑条 > 自动化/VMC 表情 > 语音 RMS 口型 > 自动眨眼`。

- **任务项**
  - [x] 实现 `src/client/desktop/bot_audio.go`：分轨 PCM、带 `25s` 强切与 `20 条/10MB` 上限的 VAD 分句、TTS 20ms 切片发声与打断，并补充单测。
  - [x] 在 `VoiceManager.ts` 增加 `setOutputMuted(true)` 保持远端嘴型正常动作；实现 `bot_vmc.go` 轻量校验透传。
  - [x] 扩展 `VrmAvatarController` 实现 Layer 0 / Layer 1 (`upper_body` & `full`) / Layer 2 混合与 400ms 超时平滑回退及单测。

---

### Phase 13：离屏纯净视觉感知与全链路验收

#### 13.1 离屏视觉抓取（`frontend/src/bot/VisionCapture.ts` + `GET /api/v1/bot/vision`）
- **复用渲染靶与异步导出**：在 `World.ts` 懒创建并复用单份 `WebGLRenderTarget` 与离屏 Canvas，通过异步 `toBlob("image/jpeg", 0.78)` 导出纯净 3D 画面（默认 `640×360`，无任何 HUD），Go 网关 RPC 附带 `3s` 超时保护。
- **三种机位模式**：`first_person`（Bot 视角）、`look_at&playerId=N`（全身特写）、`overview`（全局俯视），支持 `?format=json` 同传 Base64 JPEG 与视锥体可见玩家清单（`playerId`、`name`、`distance`、`screenBbox`、`speaking`）。

#### 13.2 示例与跨层验收
- **示例脚本（`examples/bot_agent_demo.py`）**：零重依赖演示视觉抓取、聊天响应、寻路跟随与语音发送。

- **任务项**
  - [x] 实现 `VisionCapture.ts` 复用 `WebGLRenderTarget` 抓取、3 种机位与视锥体可见玩家投影统计，对接 `GET /api/v1/bot/vision`。
  - [x] 编写 `examples/bot_agent_demo.py` 示例并更新 `README.md` 与 `docs/architecture.md`。

---

### Phase 14：精简内置 MCP Server（12 个高内聚 `vrm_bot_*` 工具）

#### 14.1 Streamable HTTP 零依赖挂载（`src/client/desktop/bot_mcp.go`）
在已有 `bot_api` 网关上直接挂载纯 Go 无状态 Streamable HTTP `POST /mcp`（JSON-RPC 2.0，复用 `Authorization: Bearer <token>`）：
- 支持 `initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`。
- 专一维护 Tools（不重复维护冗余 Resource 映射与早期独立 `stdio` 桥接），直接兼容 Antigravity / Claude / Cursor 等现代 MCP 客户端；并在主页 Bot 设置弹窗提供「一键复制 MCP 配置 JSON」。

#### 14.2 12 个高内聚 MCP Tools（省 Token、高准确率、带 Annotations 与操作报错指引）

| 类别 | Tool 名称 | 核心参数与行动模式 | Annotations | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| **感知与视觉** | `vrm_bot_get_state` | `chatLimit?`, `includeAssets?` | `readOnlyHint: true` | 一次查全自身位置/姿态、房间/玩家相对距离方位与近期聊天；`includeAssets=true` 顺带返回可用模型与表情表 |
| | `vrm_bot_get_vision` | `mode?: "first_person"\|"look_at"\|"overview"`, `playerId?` | `readOnlyHint: true` | **多模态双块返回**：标准 MCP `image` 内容块（`image/jpeg`）+ 视野玩家结构化元数据 |
| | `vrm_bot_poll_events` | `sinceSeq?`, `limit?` | `readOnlyHint: true` | 增量拉取未消费聊天、成员变更及 VAD 分句音频索引/数据 |
| **会话与资产** | `vrm_bot_session` | `action: "connect"\|"disconnect"\|"switch_room"`, `serverAddr?`, `password?`, `roomId?` | `idempotentHint: false` | 连接（自动以 `ClientTypeHeadless=0` 登录）、断开或切换房间 |
| | `vrm_bot_seat` | `action: "select"\|"reset"`, `seatIndex?` | `idempotentHint: true` | 选中空座或一键复位回座 |
| | `vrm_bot_set_avatar` | `modelId?` \| `filePath?` | `idempotentHint: true` | 按模型库 ID 或白名单 `.vrm` 路径换装 |
| **移动与动作** | `vrm_bot_move` | `mode: "move_to"\|"follow"\|"look_at"\|"stop"`, `x?`, `z?`, `playerId?`, `distance?`, `yaw?`, `pitch?`, `sprint?` | `idempotentHint: true` | 寻路移动、持续跟随、注视目标或停止待机 |
| | `vrm_bot_action` | `posture?: "stand"\|"crouch"\|"prone"`, `jump?: boolean` | `idempotentHint: false` | 切换蹲/趴/站姿或跳跃 |
| | `vrm_bot_expression` | `blends: Record<string, number>`, `durationMs?`, `fadeMs?` | `idempotentHint: true` | 设置或复位表情权重并支持定时平滑淡出 |
| | `vrm_bot_vrma` | `action: "play"\|"stop"`, `filePath?`, `loop?` | `idempotentHint: false` | 播放或停止 `.vrma` 骨骼动画 |
| **聊天与语音** | `vrm_bot_send_chat` | `text: string` | `openWorldHint: true` | 发送房间文本聊天 |
| | `vrm_bot_voice` | `action: "speak"\|"stop"`, `wavPath?`, `wavBase64?`, `interrupt?` | `openWorldHint: true` | 房间内发声播放音频（自动驱动 `aa` 口型）或随时打断 |

> 所有报错统一带 `isError: true` 与可执行下一步指引（如未连房提示调 `vrm_bot_session(connect)`、座位被占返回可用空座、无效表情提示用 `vrm_bot_get_state(includeAssets=true)` 查询）。

- **任务项**
  - [x] 实现 `src/client/desktop/bot_mcp.go`（`POST /mcp` JSON-RPC 2.0、12 个 `vrm_bot_*` 工具 Schema 与调用分发、鉴权校验）。
  - [x] 补充 MCP 协议单测（`initialize`、`tools/list`、`vrm_bot_get_vision` 图像块、报错引导与鉴权拒绝），并使用真实 Agent / MCP Inspector 完成闭环验证。

---

## 4. 实施节奏与验收标准

### 推荐执行顺序
1. **Phase 10**（独立 `bot_config.json` + 窗口级开关 + 双向 RPC + 后台 25Hz 保底）-> 多开隔离零冲突。
2. **Phase 11**（HTTP REST + 流式 WS + `BotController` 导航/动画/表情/聊天）-> 打通文本与动作 AI 控制闭环。
3. **Phase 12**（Go 有界无声卡语音 + UDP VMC 校验透传 & 三层姿态融合）-> 接入语音智能体与外部动作源。
4. **Phase 13**（离屏纯净视觉 + 视野元数据 + Demo 联调）-> 补齐多模态视觉能力。
5. **Phase 14**（精简 12 工具内置 MCP Server `POST /mcp`）-> 让 AI Agent 零胶水直连入房。

### 总体回归与验收标准
- [x] `CGO_ENABLED=0 go test -count=1 ./...` 全量通过（包含 `BotConfig` 持久化与随机 Token 生成、`bot_api` 鉴权与路径安全校验、25s 强切与 20 条上限 VAD 分句 + 20ms 切片时序、MCP 12 工具 JSON-RPC 单测）。
- [x] `bunx tsc --noEmit && bun test` 全量通过（包含 `BotController` 寻路跟随、三层 VMC `upper_body` 融合与 400ms 平滑回退测试），`style.css` 保持 `backdrop-filter = 0`。
- [x] `.\scripts\build.ps1` 构建成功（纯 Go 零 CGO，GUI 保持 `-H=windowsgui` 无控制台黑框）。
- [ ] **实机双窗 + AI Agent 联调验收**：服务端 + 玩家窗口 A（人类 `Desktop`）+ 共用入口窗口 B（本窗口打开 Bot 开关并以 `Headless`/`Bot` 进房，独立读 `bot_config.json` 且不误伤窗口 A 身份） -> Agent 通过 `vrm_bot_get_vision` 清晰看到玩家 A 模型与张嘴口型（静音扬声器下口型照常联动） -> 接收 VAD 分句 WAV -> Agent 驱动 Bot 走到身旁做表情/播 VRMA/语音回复并平滑过渡 -> UDP `:39539` 推 VMC 动作中断后平滑回归待机。
