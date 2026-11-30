# VRM 联机服务端与客户端 — 第四阶段开发计划（v4.0：PICO 端完整联机生态与原生空间音频）

> 配合文档：[项目说明 (README)](../README.md) | [系统架构设计](architecture.md) | [通信协议规范 (v3.0)](protocol.md) | [第三阶段归档计划 (v3.0)](archive/dev-plan-v3.md) | [XR 世界扫描归档计划](archive/xr-world-scan-sync-plan.md) | [SpatialPlaneDemo README](file:///e:/github/PICOArchive/SpatialPlaneDemo/README.md) | [Miraru 软件架构规范](file:///e:/github/PICOArchive/PICO大赛/软件架构规范.md)
> 状态图例：`[ ]` 待开始 · `[/]` 进行中 · `[x]` 已完成

---

## 1. 阶段总览与关键架构决策

本阶段面向 **PICO XR 端（`SpatialPlaneDemo`）** 补齐与桌面端对齐的完整联机交互闭环，核心覆盖四大目标：
1. **本地开服、大厅、语音与消息全能力补齐**：打通单 AAR 内嵌开服、局域网/收藏大厅、房间内聊天消息与实时语音收发。
2. **Miraru 风格腕上联机大厅 UI**：功能全面对齐桌面端 `VRMLanClient`（多角色档案、收藏服并发测速、局域网扫描/直连、本地开服控制台），UI 视觉与空间交互严格对照 **Miraru 左手腕玻璃手表 UI**（`WatchPoseSolver` + `WatchUIView` + `WatchMenuView`）。
3. **房间内腕上控台 + 视野左下角 30s 消息 HUD + 玩家头顶气泡与语音态**：
   - 将 **世界接管与扫描预览 / 语音设置 / 座位与布局 / 房间切换** 收敛进腕上 UI；
   - 新增 **视野左下角房内消息 HUD**：平时仅显示近期消息，**30 秒无新消息自动隐藏**，可通过腕上 UI 顶部 **消息图标按钮** 手动常开/收起与输入发送；
   - 升级远端玩家头顶标识：同框展示 **聊天气泡消息** 与 **实时语音状态（说话声波 / 静音标识）**。
4. **PICO 原生空间音频语音播放**：远端玩家语音流采用 PICO Spatial SDK 6.2.8 原生 `SpatialAudioTrackExtension`（`SpatialAudioMode.OBJECT`）绑定至对应玩家头部 `Entity`，实现真实方位感、头部追踪 HRTF 与距离衰减。

### 已核验的关键工程决策与防坑准则

1. **单 AAR 合并导出（消除 `libgojni.so` 符号冲突）**：
   - Android 进程禁止同时打包两份 `gomobile` 产物（否则 `libgojni.so` 符号冲突）。因此不在 Kotlin 侧额外引入 `src/server/mobile` 的独立 AAR，而是在 [`src/client/mobile`](file:///e:/github/VRMLanServer/src/client/mobile/client.go) 新增 `embedded_server.go`，复用 `src/server/core` 与 `src/server/transport` 导出 `EmbeddedServer`（支持 `StartWithHost(..., hostUUID)` 自动授房主管理员权限、`LocalIPv4()`、`SetPlayerAdmin`），继续通过 [`scripts/build-android.ps1`](file:///e:/github/VRMLanServer/scripts/build-android.ps1) 编译输出唯一 [`bin/android/vrmclient.aar`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/libs/vrmclient.aar)。
2. **语音零 JNI 风暴架构（Go 环形缓冲 + 批量轮询）**：
   - 对照既有 `PollRemoteStates` 的设计模式，下行远端 `MsgVoice`（`0x03`, `16 kHz Mono PCM16`, `20 ms / 640 B`）在 `src/client/core` 解密后写入有界每玩家环形队列，Kotlin 音频播放协程定时调用 `PollVoiceFrames(maxFrames)` 批量拉取，彻底避免多人并发说话时每秒数百次反向 JNI 回调拖垮渲染主线程。
3. **PICO 原生空间音频选型（`SpatialAudioTrackExtension` + `@MainThread` 约束）**：
   - `ObjectAudioComponent` 仅面向静态音频资源文件；实时 `AudioTrack(MODE_STREAM)` PCM 流必须使用 PICO Spatial SDK 6.2.8 提供的 **`com.pico.spatial.audio.SpatialAudioTrackExtension`**，配置 `mode = SpatialAudioMode.OBJECT, isAmbisonic = false` 并绑定至每位远端玩家火柴人模型的 **头部子 `Entity`**。
   - 严格遵守官方约束：`attachToEntityWithBuilder` / `attachToEntityWithAudioTrack` / `release()` **必须在 `@MainThread` 执行**；单应用 Object/Ambient 空间音频实例上限为 **40 个**，成员离房、切房、断线或 `onStop` 时须立即释放在 `@MainThread` 清理。
   - **真机重点验证项**：需实测 `AudioAttributes.USAGE_MEDIA`（搭配 `AcousticEchoCanceler`）与 `USAGE_VOICE_COMMUNICATION` 在 PICO OS 6 上与 `SpatialAudioTrackExtension` HRTF 空间渲染及回声消除的兼容性。
4. **Miraru 腕上 UI 复刻与多输入源兜底**：
   - 复用 Miraru 在 PICO 真机验证过的 [`WatchPoseSolver`](file:///e:/github/PICOArchive/PICO大赛/Miraru/Packages/core-math/src/main/kotlin/net/aosaka/miraru/core/watch/WatchPoseSolver.kt) 参数（`referenceOrientation = Quat4(0.28731534f, -0.7305775f, 0.032827493f, 0.61857f)`、`maxAngle = 45°`、1 cm 位置死区、5 cm 甩手自动隐藏、`smoothingBase = 0.001f`）与 [`WatchMenuView`](file:///e:/github/PICOArchive/PICO大赛/Miraru/app/src/main/java/net/aosaka/miraru/watch/WatchMenuView.kt) 玻璃毛玻璃材质（`Modifier.backgroundMaterial(true, Material.Regular)`、`BOTTOM` / `LEADING` 双 TabBar 布局、`z = 8.dp` 浮层）。
   - 严格遵循 PICO 6.2.8 运行时权限要求：动态申请 `com.picovr.permission.HAND_TRACKING` 与 `android.permission.RECORD_AUDIO`。若裸手未开启手追、用户手持手柄或在模拟器环境运行，自动平滑降级到 **左手柄握把位姿** 或 **头显左下方偏移 `(-0.25, -0.10, -0.50)`**，保证腕上 UI 在任何交互模式下均可用。
5. **头顶单 `AttachmentPanel` 合一渲染 & 左下角轻量化 HUD**：
   - 远端玩家头顶复用 [`DebugStickmanVisualizer`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/lan/ecs/DebugStickmanVisualizer.kt) 已有的单枚 `AttachmentPanel`（自带 `LookAtComponent`），在同一个 Compose 内容体内上方叠放 **自适应多行聊天气泡（`5.2s ~ 12.0s` 消隐）**、下方展示 **昵称 + 座号 + 管理员角标 + 实时说话声波动画/静音标识**，避免多面板翻倍增加 Binder IPC 与显存消耗。
   - 左下角房内消息 HUD 挂载为独立 `AttachmentPanel`，由纯数学 `HudFollowSolver` 驱动在左下方视野锚点 `(-0.34, -0.22, -1.05)` 做带角度死区的平滑跟随，防止硬锁头显引起眩晕。
6. **UI 规范与纯 Kotlin 可测性**：
   - 全量使用 **PICO SpatialUI（`com.pico.spatial.ui.*` + `PicoTheme`）**，禁用 `androidx.compose.material` / `material3`；`WatchPoseSolver`、`HudFollowSolver`、`ChatHudStateMachine`、`ChatBubbleLayout`、`VoiceVadEngine` 等核心逻辑下沉至零 Android/PICO 依赖的 `lan/core/*` 并全部补齐 L1 JVM 单元测试。

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 15** | Go 移动端统一 AAR 能力补齐（开服 / 房间 / 聊天 / 语音） | 在 `src/client/mobile` 合并导出 `EmbeddedServer`，补全房间 CRUD、角色授权、聊天收发与下行语音环形缓冲轮询，同步新 `vrmclient.aar` | `[x]` |
| **Phase 16** | Miraru 风格腕上 UI 框架与权限体系 | 多权限运行时请求；移植 `WatchPoseSolver`（含手柄/头显降级）；实现腕上胶囊、玻璃面板、`BOTTOM`/`LEADING` 双布局与 `TabBar` | `[x]` |
| **Phase 17** | PICO 联机大厅 UI 与本地开服闭环（对齐桌面端） | 实现 `LanProfileStore` 持久化、内嵌服务端管理器，及腕上大厅 3 Tab：服务器（收藏+LAN+直连）、本地开服（配置+日志+加入本机）、档案与设置 | `[x]` |
| **Phase 18** | 房间内腕上控台（世界 / 语音 / 座位布局 / 房间） | 房内常驻快捷栏（快捷闭麦、左下角消息 HUD 开关与红点）；4 大房内 Tab 覆盖 XR 世界接管与转盘、语音调参、座位布局与角色授权、切房/创房 | `[x]` |
| **Phase 19** | 视野左下角 30s 消息 HUD 与玩家头顶气泡/语音态 | 实现 `ChatHudStateMachine`（30s 自动隐藏 + 手动常开 + 发送面板）与 `HudFollowSolver`；升级 `DebugStickmanVisualizer` 头顶气泡与语音状态动画 | `[x]` |
| **Phase 20** | PICO 原生空间音频与实时语音收发管线 | 实现 16kHz PCM16 采集（`AudioRecord` + AEC/VAD/PTT）与 PICO 原生 `SpatialAudioTrackExtension`（`OBJECT` 模式绑定头部 `Entity` + RMS 回传），全端联调 | `[ ]` |

---

## 2. 总体系统与交互架构

```mermaid
flowchart LR
    subgraph GoAAR["单 AAR Go 核心层 (VRMLanServer/src/client/mobile -> vrmclient.aar)"]
        MC["MobileClient\n房间/座位/角色/聊天/XR网格\n异步发送队列 + Downlink Voice Ring"]
        EMB["EmbeddedServer\nStartWithHost / Stop / BoundAddr\nLocalIPv4 / SetPlayerAdmin"]
        CORE["src/client/core + src/server/core + transport"]
        MC --> CORE
        EMB --> CORE
    end

    subgraph PicoData["Kotlin 核心与宿主层 (SpatialPlaneDemo)"]
        STORE["LanProfileStore (档案/收藏服/开服配置)"]
        ADAPT["LanSessionAdapter (单例状态机)\n+ EmbeddedServerManager"]
        CAP["VoiceCaptureEngine\n(AudioRecord 16kHz PCM16 + AEC/VAD/PTT)"]
        PLAY["SpatialVoicePlaybackEngine\n(AudioTrack + SpatialAudioTrackExtension · OBJECT)"]
    end

    subgraph PicoUI["空间交互与可视化层"]
        WRIST["腕上 UI (WatchUISystem + WatchUIView)\n未连房：大厅 / 本地开服 / 档案设置\n已连房：世界 / 语音 / 座位布局 / 房间"]
        CHATHUD["左下角消息 HUD (ChatHudView)\n30s 自动隐藏 · 腕表按钮常开 · 快捷发送"]
        OVERHEAD["头顶单 AttachmentPanel\n上：多行气泡(5.2~12s) / 下：昵称+声波"]
    end

    MC <-->|"HTTP + WS + UDP (:25545)"| SRV["远端桌面服 / 对端 PICO 内置服"]
    STORE --> ADAPT
    ADAPT <--> MC
    ADAPT <--> EMB
    CAP -->|"SendVoicePCM16"| MC
    MC -->|"PollVoiceFrames"| PLAY
    PLAY -->|"绑头 Entity + 输出 RMS"| OVERHEAD
    ADAPT --> WRIST
    ADAPT --> CHATHUD
    WRIST <-->|"消息开关 / 未读角标 / 闭麦"| CHATHUD
```

### 腕上 UI 状态切换结构（未连房 ↔ 已连房）

```text
[左手腕悬浮胶囊：未展开态]
  ├─ 显示：连接绿点 / 房内人数 / 闭麦小图标 / 未读消息红点角标
  └─ 触发：抬腕面向头显 45° 内自动浮现（支持悬停展开 / 点击固定），放下超过 5cm 自动隐藏

[展开态主面板 — 玻璃材质 + TabBar 底部/左侧切换]
  ├─ ① 未连房（联机大厅模式 · 功能对齐桌面端）
  │    ├─ Tab「服务器」：顶部档案快切 · 收藏服务器（测速/密码/编辑） · 局域网世界（可配端口扫描） · 直接连接
  │    ├─ Tab「本地开服」：启停内置服 · 一键「加入本机」 · 服配置表单 · 局域网 IP 复制 · 成员与日志
  │    └─ Tab「档案设置」：角色档案 CRUD · 网格预览（无/透明/线框） · 腕表布局（底部/左侧） · 高级调试窗入口
  │
  └─ ② 已连房（房间控台模式）
       ├─ 顶部常驻快捷栏：房间名称/RTT · [麦克风快捷开关] · [消息 HUD 图标(含红点)] · [断开回大厅]
       ├─ Tab「世界」：世界类型切换 · 临时转盘与 XR 接管/重置原点/锁定同步 · 网格预览（无/透明/线框）
       ├─ Tab「语音」：麦/听开关 · VAD/PTT 模式 · VAD 门限与实时电平 · 空间音频开关 · 成员单人静音
       ├─ Tab「座位」：当前座号 · 空座点选 · 回座 · 布局切换(Round/Side by side) · 管理员授权
       └─ Tab「房间」：在线房间刷新 · 一键切房 · 新建房间（名称/上限/布局/世界类型）
```

---

## 3. 分阶段详细设计与任务清单

### Phase 15：Go 移动端统一 AAR 能力补齐（开服 / 房间 / 聊天 / 语音）

1. **增强共享客户端核心（[`src/client/core/client.go`](file:///e:/github/VRMLanServer/src/client/core/client.go)）**：
   - 新增 `CreateRoomWithOptions(name string, maxPlayers int, layoutType *protocol.RoomLayoutType, worldType *protocol.RoomWorldType) error`，直接支持桌面/移动端按完整参数创建房间。
   - 新增下行语音环形缓冲（`voiceRing`）：在 `readLoop` 收到 `protocol.MsgVoice` 并经 `roomKey` 解密得到 `PCM16` 字节流与原始序号后，除保留原有 `OnBinaryFrame`（供桌面端使用）外，同步压入有界每客户端环形缓冲（单玩家容量上限如 32 帧 ≈ 640 ms，超限丢弃最旧帧防堆积延迟），新增 `PollVoiceFramesCompact(maxFrames int) []byte` 批量吐出。
2. **合并导出移动端内置服务端（新增 `src/client/mobile/embedded_server.go`）**：
   - 将服务端包装引入 `package mobile`，消除双 AAR 引起的 `libgojni.so` 冲突：
     - `EmbeddedServer.StartWithHost(serverName, listenAddr, cacheDir, roomPassword, hostUUID string, maxPlayers, defaultLayout, defaultWorld int) error`：启动单端口 `core.Server + transport.Server`，调用 `coreSrv.StartWithHost(ctx, hostUUID)` 自动将本机玩家 UUID 设为管理员并生成默认大厅；
     - `Stop() error`、`IsRunning() bool`、`BoundAddr() string`、`LocalIPv4() string`（返回当前局域网最佳非回环 IPv4，便于 PICO 端展示直连地址）；
     - `GetStatusJSON() (string, error)`（含在线数、包速率、房间列表）与 `SetPlayerAdmin(uuid string, isAdmin bool) error`；
     - `SetEventListener(EmbeddedServerListener)`（回调 `OnLog(level, category, message)`）。
3. **补全 `MobileClient` 方法集（[`src/client/mobile/client.go`](file:///e:/github/VRMLanServer/src/client/mobile/client.go)）**：
   - `ClientListener` 新增 `OnChat(chatJSON string)`。
   - 新增方法：
     - `FetchRoomsJSON(timeoutMs int) (string, error)`
     - `CreateRoom(name string, maxPlayers int, layoutType int, worldType int) error`
     - `SwitchRoom(roomID int) error`
     - `UpdateRoomLayout(layoutType int) error`
     - `UpdatePlayerRole(playerID int64, uuid string, isAdmin bool) error`
     - `SendChat(text string) error`
     - `SendVoicePCM16(pcm16 []byte) error`（内部设置 `Flags = protocol.FlagVoicePCM16`，经 `core.SendVoice` 自动用 `roomKey` AES-256-GCM 加密写入）
     - `PollVoiceFrames(maxFrames int) ([]byte, error)`（返回 `[frameCount(u16 LE)] + N * [playerID(u32), seq(u32), flags(u16), dataLen(u16), pcmBytes...]`）。

- **任务项**
  - [x] 扩展 `src/client/core/client.go`（`CreateRoomWithOptions` 与下行语音环形缓冲 `PollVoiceFramesCompact`）。
  - [x] 新增 `src/client/mobile/embedded_server.go`，集成纯 Go 嵌入式服务端及 `StartWithHost`/`LocalIPv4`/`SetPlayerAdmin`。
  - [x] 扩展 `src/client/mobile/client.go`（`OnChat`、房间/布局/角色/聊天/语音收发导出方法）及 `client_test.go` 单元测试。
  - [x] 运行 `CGO_ENABLED=0 go test ./src/shared/... ./src/server/... ./src/client/...` 与 [`scripts/build-android.ps1`](file:///e:/github/VRMLanServer/scripts/build-android.ps1) 生成并同步最新 `vrmclient.aar`。

---

### Phase 16：Miraru 风格腕上 UI 框架与权限体系

1. **多权限运行时管理（[`SpatialPermissions.kt`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/platform/SpatialPermissions.kt) & `AndroidManifest.xml`）**：
   - 清单声明并按 PICO 6.2.8 规范动态请求三项权限：`com.picovr.permission.SPATIAL_DATA`、`com.picovr.permission.HAND_TRACKING`、`android.permission.RECORD_AUDIO`；未授予麦克风或手追时应用不崩溃，而是展示授权提示胶囊并安全降级（无麦仅收听、无手追降级左手柄或头显前兜底）。
2. **纯 Kotlin 位姿解算器（新增 `lan/core/WatchPoseSolver.kt` + `WatchPoseSolverTest.kt`）**：
   - 完全对齐 Miraru `WatchPoseConfig` 与 `WatchPoseSolver`（`maxAngleRad = pi/4`、1 cm 位置死区、5 cm 甩手隐藏阈值、`smoothingBase = 0.001f` 帧率无关指数平滑、`lookAtNegZ` 面向头显），补充 **左手柄握把（`ControllerTrackingProvider` 左手）** 与 **头显左前下方固定偏移 `(-0.25, -0.10, -0.50)`** 的无手追平滑兜底算子。
3. **ECS 挂载系统（新增 `lan/ecs/WatchUISystem.kt` + [`GameScene.kt`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/ui/GameScene.kt) 接入）**：
   - 在 [`Main.kt`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/Main.kt) 移除强制常驻开启的旧平面大调试窗（改为可从腕上设置按需唤出 `openSpatialWindow(DEBUG_WINDOW_ID)`）；
   - 在 `SpatialView` 挂载 `AttachmentPanel(id = "WristUI", alignment = AttachmentPanelComponent.Alignment.BOTTOM_CENTER)`，由 `WatchUISystem` 按优先级读取左手腕关节 → 左手柄 → 头显兜底计算 `anchorEntity` 世界位姿与显示状态（合并变更跳过未变化帧，避免 Binder IPC 阻塞）。
4. **腕上 UI 壳体与交互（新增 `lan/ui/watch/WatchUIView.kt`, `WatchMenuView.kt`, `WatchPrefs.kt`）**：
   - 完全复刻 Miraru [`WatchUIView`](file:///e:/github/PICOArchive/PICO大赛/Miraru/app/src/main/java/net/aosaka/miraru/watch/WatchUIView.kt) 与 [`WatchMenuView`](file:///e:/github/PICOArchive/PICO大赛/Miraru/app/src/main/java/net/aosaka/miraru/watch/WatchMenuView.kt)：收起态圆点/胶囊按钮（含状态点与消息红点角标）、悬停高亮（`spatialHoverEffect`）、展开态透明毛玻璃面板（`Material.Regular`）及 `BOTTOM` / `LEADING` 双 `TabBar` 浮动切换。

- **任务项**
  - [x] 升级 `SpatialPermissions.kt` 与 `AndroidManifest.xml`，支持 `HAND_TRACKING` 与 `RECORD_AUDIO` 运行时权限。
  - [x] 新增 `lan/core/WatchPoseSolver.kt` 及其 L1 JVM 单测 `WatchPoseSolverTest.kt`。
  - [x] 新增 `lan/ecs/WatchUISystem.kt` 并挂载至 `GameScene.kt` 的 `SpatialView` `AttachmentPanel`。
  - [x] 实现 `lan/ui/watch/WatchUIView.kt`、`WatchMenuView.kt`、`WatchPrefs.kt` 腕表外观、动画与双布局切换。

---

### Phase 17：PICO 联机大厅 UI 与本地开服闭环（对齐桌面端）

1. **本地档案与服务端配置持久化（新增 `lan/app/LanProfileStore.kt`）**：
   - 使用私有 JSON 持久化（对齐桌面端 `client_config.json`）：
     - `profiles[]` + `activeUuid`（多角色档案：名称 + 标准 UUIDv4，自动创建默认档案）；
     - `savedServers[]`（收藏服务器列表：名称、地址、默认端口、可选保存密码）；
     - `lanScanPort`（默认 `25545`）与 `embeddedServerConfig`（服名称、监听端口、人数上限、房间密码、默认布局、默认世界类型）。
2. **进程内本地开服管理器（新增 `lan/app/EmbeddedServerManager.kt`）**：
   - 进程级单例封装 `mobile.EmbeddedServer`：启动前申请 `WifiManager.MulticastLock` 保障 UDP 局域网广播可见，传入 `cacheDir` 与当前活跃档案 UUID 授权自身为管理员；暴露只读 `StateFlow<EmbeddedServerSnapshot>`（运行状态、实际监听端口、局域网 `IP:Port`、在线人数、房间列表与最近 80 条日志）。
3. **腕上大厅三 Tab 实现（新增 `lan/ui/watch/LobbyWatchContent.kt`）**：
   - **Tab 1「服务器」**：
     - 顶部玩家档案快切栏；
     - **收藏服务器卡片**：新增/编辑/删除收藏，进入大厅与点击刷新时并发调用 `ProbeServerHealthJSON` 展示在线人数、加密/密码锁标记与 RTT，点击一键连接；
     - **局域网世界卡片**：端口输入 + 一键扫描，`DiscoverLANServersJSON` 列表展示房间地址与人数，含密码房间弹出精简数字/密码输入层；
     - **直接连接**：输入 `IP:Port` 与可选密码快速入房。
   - **Tab 2「本地开服」**：
     - 启/停本地服务端按钮 + 运行时直接弹出 **「加入本机 (`127.0.0.1:port`)」** 快捷按钮；
     - 服务端配置编辑区（服务端名称、端口、最大人数、房间密码、默认布局 `Round/Side by side`、默认世界 `Default/XR`）及成员管理员授/撤操作、实时状态与日志预览。
   - **Tab 3「设置与档案」**：
     - 角色档案新增/重命名/切换/删除；本地空间网格预览模式（**无 / 透明 / 线框**）；腕表 `TabBar` 位置（底部/左侧）；「打开独立高级调试窗」开关（唤出 `UnifiedDebugWindow` 备用）。

- **任务项**
  - [x] 实现 `lan/app/LanProfileStore.kt`（档案、收藏服、内置服配置持久化）与 `EmbeddedServerManager.kt`。
  - [x] 扩展 `LanSessionAdapter.kt`：集成多服务器并发健康探测、密码入房、与内嵌服务端一键联动。
  - [x] 实现 `LobbyWatchContent.kt` 三个大厅 Tab，完整对齐桌面端大厅功能并在 PICO 上跑通开服→同机自连/跨端互连闭环。

---

### Phase 18：房间内腕上控台（世界接管 / 语音 / 座位布局 / 房间切换）

1. **已连房态顶部常驻快捷栏（`InRoomWatchContent.kt`）**：
   - 紧凑一行展示：当前房间名 + 座号 `#N` + 在线人数 + `RTT ms`、**一键闭麦按钮（高亮红色表示已静音）**、**消息 HUD 按钮（高亮代表手动常开，带未读消息红点）**、以及 **断开回大厅按钮**。
2. **四大房内 Tab 功能迁移与补齐**：
   - **Tab 1「世界」**：复用 [`LanDebugPanelView.kt`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/lan/ui/LanDebugPanelView.kt) 与 `GameUIBridge` 核心状态流：本地预览三态（无/透明/线框）；非接管态的「拖拽调整世界」开关与「按座位校准」；管理员可见世界类型切换、`WorldStagingTurntableVisualizer` 临时转盘准备/确认接管、重置世界坐标、锁定网格增量同步与切回默认世界。
   - **Tab 2「语音」**：麦克风运行时授权与开关、采集模式切换（`自由麦 VAD` / `按住说话 PTT`，PTT 支持腕上长按或手柄按键触发）、VAD 触发灵敏度滑块与实时麦克风输入电平条、全局「关闭收听（Deafen）」、主输出音量、**PICO 原生空间音频（开启/关闭）**、耳返自测开关、房间在线成员单人静音与说话状态列表。
   - **Tab 3「座位」**：直观座位号按钮网格（标注空座 / 占用者昵称 / 本人当前座，点击切换空座）+ **「一键回座重置」**；管理员额外显示房间布局切换（`Round` / `Side by side`）及成员列表的 **设为/取消管理员** 开关（调用 `MobileClient.UpdatePlayerRole`）。
   - **Tab 4「房间」**：查询房间列表（`FetchRoomsJSON`），显示各房人数与世界类型并一键切房；内置 **「新建房间」** 折叠表单（房间名、人数上限、初始布局、初始世界类型），支持非管理员直接建房并切入。

- **任务项**
  - [x] 扩展 `LanSessionAdapter.kt`：新增 `fetchRooms()`、`createRoom(...)`、`switchRoom(...)`、`updateRoomLayout(...)`、`updatePlayerRole(...)` 及其 UI 状态字段。
  - [x] 实现 `lan/ui/watch/InRoomWatchContent.kt` 顶部快捷栏及 **世界 / 语音 / 座位 / 房间** 4 个 Tab 面板。
  - [x] 核对腕上 UI 各按钮触发与 `XRWorldSyncManager` / `WorldStagingTurntableVisualizer` / `RoomWorldAnchorManager` 交互无冲突。

---

### Phase 19：视野左下角 30s 消息 HUD 与玩家头顶气泡/语音状态

1. **纯 Kotlin 消息状态机与视野跟随数学（新增 `lan/core/ChatHudStateMachine.kt`, `HudFollowSolver.kt`, `ChatBubbleLayout.kt`）**：
   - **`ChatHudStateMachine`**（无框架计时器依赖，外部传入 `nowMs` 便于 JVM 确定性单测）：
     - 维护有序消息队列（上限 100 条）、未读计数 `unreadCount`、当前最新消息时间戳 `lastMessageAtMs`、以及手动常开状态 `pinnedOpen: Boolean`；
     - 默认折叠规则：当 `pinnedOpen == false` 且有近期消息时，在 `[lastMessageAtMs, lastMessageAtMs + 30_000L]` 窗口期内自动显示最近 `5` 条消息；超过 **30 秒** 无新消息时 `autoVisible` 变为 `false` 自动隐藏，并在收到新消息时立即清零计时再次展示；
     - 当用户在腕上 UI 点击 **消息图标按钮**，切换 `pinnedOpen = !pinnedOpen`：常开状态下无视 30s 自动隐藏持续显示，展示可滚动历史消息与发送输入栏，并清零 `unreadCount`。
   - **`HudFollowSolver`**：将 HUD 锚点放在头显坐标系左下方 `(-0.34f, -0.22f, -1.05f)`，当头显偏航或俯仰变化超过死区（例如水平 `14°` / 垂直 `10°`）时用帧率无关指数插值平滑追随并保持面向头显，避免强锁视角晕眩且不遮挡主视野与左手腕 UI。
   - **`ChatBubbleLayout`**：参考桌面端 [`chatBubble.ts`](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/scene/chatBubble.ts)，按字符数自动计算 `5200 ~ 12000 ms` 气泡停留时长并截断至最多 6 行，同玩家连续发消息自动替换刷新头顶气泡计时器。
2. **视野左下角房内消息 HUD（新增 `lan/ui/hud/ChatHudView.kt` & `GameScene.kt` 挂载）**：
   - 在 `SpatialView` 挂载独立 `AttachmentPanel(id = "ChatHudPanel", alignment = BOTTOM_LEFT)`；仅当连入房间且 `(pinnedOpen || autoVisible)` 为真时显示，带优雅淡入/淡出动画。
   - **平时精简态**：极简深色半透明消息卡片（仅显示最近 5 条近期消息，点击卡片本身也可唤出完整展开态）；
   - **手动展开态**（腕上消息图标打开）：保留消息滚动历史、快捷短语芯片（如 `你好` / `看这里` / `准备好了` / `收到`）+ Compose `BasicTextField` 文本输入框与发送按钮（调起 PICO 系统键盘发送 `LanSessionAdapter.sendChat(text)`）。
3. **玩家头顶气泡消息与语音状态升级（[`DebugStickmanVisualizer.kt`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/lan/ecs/DebugStickmanVisualizer.kt)）**：
   - 保持每个远端玩家 **仅挂 1 枚头顶 `AttachmentPanel`**（内含 `LookAtComponent`，位于头部上方随骨架移动）；
   - 在同一个 Compose `@Composable` 树中垂直排布两层（`Alignment.BottomCenter` 对齐使多行气泡向上生长不压住昵称）：
     - **上层（条件渲染）**：白色圆角对话气泡 + 小三角尖端（显示最新一条未过期文本消息，`AnimatedVisibility` 淡出）；
     - **下层（常驻胶囊）**：`[#座号] 昵称` + 管理员徽标 + **语音状态指示**（远端实时 RMS > 阈值时显示绿色动态声波脉冲点与高亮边框；被本地单人静音时显示红色静音标识）。

- **任务项**
  - [x] 新增 `lan/core/ChatHudStateMachine.kt`、`HudFollowSolver.kt`、`ChatBubbleLayout.kt` 并补齐 L1 JVM 单元测试（严格测试 30_000 ms 自动隐藏边界、新消息刷新、手动 `pinnedOpen` 切换与气泡时长计算）。
  - [x] 在 `LanSessionAdapter.kt` 接入 `OnChat` 监听与 `sendChat`、维护消息流与每位玩家的活跃头顶气泡状态。
  - [x] 实现 `lan/ui/hud/ChatHudView.kt` 并在 `GameScene.kt` 挂载左下角 `AttachmentPanel` 与 `HudFollowSolver` 驱动。
  - [x] 升级 `DebugStickmanVisualizer.kt` 头顶牌，实现气泡消息展示与实时语音声波/静音状态联动。

---

### Phase 20：PICO 原生空间音频与实时语音收发管线

1. **纯 Kotlin VAD 引擎（新增 `lan/core/VoiceVadEngine.kt` + `VoiceVadEngineTest.kt`）**：
   - 计算 20 ms（`320 samples`）PCM16 LE 切片的归一化 RMS，结合双状态阈值与 `260 ms` Hangover（拖尾保留避免句尾截断），支持 `FREE_MIC (VAD)` / `PTT` / `MUTED` 模式输出布尔发送门控。
2. **本地采集引擎（新增 `lan/audio/VoiceCaptureEngine.kt`）**：
   - 持有 `RECORD_AUDIO` 权限后，使用 `AudioRecord` 以 **`16000 Hz / CHANNEL_IN_MONO / ENCODING_PCM_16BIT`** 按 `20 ms`（`640 bytes`）周期采集；自动尝试挂接 Android 系统硬件级 `AcousticEchoCanceler` 与 `NoiseSuppressor`；
   - 经 `VoiceVadEngine` 判断激活时调用 `MobileClient.SendVoicePCM16(frame)` 加密发送；开启本地耳返自测时写入调试 `AudioTrack` 验证麦克风链路。
3. **PICO 原生空间音频播放引擎（新增 `lan/audio/SpatialVoicePlaybackEngine.kt`）**：
   - **播放器绑定模型**：为每位在房且近 3 秒有音频包的远端玩家懒创建一套 `PeerSpatialAudioChannel`：
     - 创建 `AudioTrack.Builder()` 配置 `16000 Hz / CHANNEL_OUT_MONO / ENCODING_PCM_16BIT / TRANSFER_MODE_STREAM`；
     - 实例化 `SpatialAudioTrackExtension()`，配置：
       ```kotlin
       val ext = SpatialAudioTrackExtension()
       ext.spatialAudioTrackExtensionConfig(
           mode = SpatialAudioTrackExtension.SpatialAudioMode.OBJECT,
           isAmbisonic = false,
           builder = audioTrackBuilder
       )
       ext.attachToEntityWithBuilder(headEntity, audioTrackBuilder) // @MainThread
       val audioTrack = audioTrackBuilder.build()
       ```
     - 将绑定目标设为 `DebugStickmanVisualizer` 的 **头部节点 `Entity`**（`Bone.HEAD` 世界坐标或锚点 `0, 1.55, 0` 偏移节点），使声源高度与走位方向精确贴合玩家头部。
   - **线程模型与抖动缓冲**：
     - 创建 `@MainThread` 任务派发通道负责 `attachToEntityWithBuilder` 与销毁时 `ext.release()` / `audioTrack.release()`，严防后台线程违反 SDK `@MainThread` 约束；
     - 独立高优先级协程（约 `10~15 ms` 节拍）调用 `MobileClient.PollVoiceFrames(64)` 取出所有远端玩家 PCM16 包，每通道经 `40~60 ms`（2~3 包）轻量化 Jitter Buffer 顺序喂入对应 `AudioTrack.write(...)`（对未开启 `spatialAudioEnabled` 的情况通过 `ext.enableSpatialAudio(enable, audioTrack)` 动态切换；对全局 Deafen 或单人静音应用增益/静音写入）；
     - 同步计算每玩家解码后 PCM16 RMS 并设置 `speakingTimeout = 320 ms` 更新 `PeerVoiceStatus`，实时驱动 Phase 19 头顶声波动画与腕上语音页电平显示。
   - **40 实例配额与生命周期安全**：
     - 超过 `30s` 无语音流、玩家离开房间（`player_leave`）、切换房间、断开连接或 `Stage onStop` 时，立即排入主线程清理空闲通道并调用 `ext.release()` + `audioTrack.release()`，确保活跃空间音频实例数恒远低于 PICO 系统 40 上限。

- **任务项**
  - [ ] 新增 `lan/core/VoiceVadEngine.kt` 及其 L1 JVM 单元测试。
  - [ ] 实现 `lan/audio/VoiceCaptureEngine.kt`（16kHz Mono PCM16、AEC/NS、VAD/PTT/闭麦/耳返）。
  - [ ] 实现 `lan/audio/SpatialVoicePlaybackEngine.kt`（`@MainThread` 绑定 `SpatialAudioTrackExtension(OBJECT)` 到玩家头部 `Entity`、抖动缓冲、RMS 统计与安全回收）。
  - [ ] 在 `DebugStickmanVisualizer.kt` 暴露稳定 `headAudioEntity` 子节点并接入 `GameScene.kt` 主循环与生命周期释放。

---

## 4. 总体回归与真机验收清单

### 自动化验证
- [ ] `VRMLanServer` 仓库：`CGO_ENABLED=0 go test -count=1 ./src/shared/... ./src/server/... ./src/client/...` 全量通过（含 `EmbeddedServer` 并发开服/鉴权、`PollVoiceFramesCompact`、`OnChat` 单测）。
- [ ] `VRMLanServer` 仓库：`.\scripts\build-android.ps1` 成功构建单份 `vrmclient.aar`（~3 MB 级，无双 AAR `libgojni.so` 冲突）。
- [ ] `SpatialPlaneDemo` 仓库：`.\gradlew.bat spotlessApply testDebugUnitTest assembleDebug --no-daemon` 通过（覆盖 `WatchPoseSolverTest`、`ChatHudStateMachineTest`、`HudFollowSolverTest`、`ChatBubbleLayoutTest`、`VoiceVadEngineTest` 及全部既有测试）。

### PICO 真机 + 桌面端双端实测验收
- [ ] **本地开服与大厅闭环**：PICO 断网/内网环境下在腕上 UI 启动「本地开服」，一键「加入本机」成功并以管理员身份进入大厅；桌面端 `vrm-client-desktop.exe` 局域网扫描发现该 PICO 服务端并顺利连入同房。
- [ ] **Miraru 腕上 UI 交互**：PICO 真机抬左手腕 45° 内自然浮现玻璃手表胶囊，悬停/点击展开；支持底部/左侧双 `TabBar` 切换与 5 cm 甩手自动隐藏；未开手追或改用手柄/模拟器时自动平滑降级可用。
- [ ] **房内控台与多房间**：在腕上 UI 内完成 XR 世界临时转盘接管/`reset_origin`、切换座位、`Round`/`Side by side` 布局切换、新建房间与切换房间，桌面端实时同步一致。
- [ ] **消息 HUD 与头顶气泡/语音态**：桌面端与 PICO 互发消息——视野左下角 HUD 即时弹出近期消息并维持 **30 秒后自动淡出隐藏**；点击腕上消息图标可手动常开历史/输入键盘发送且清空红点；对端玩家头顶上方弹出自适应多行气泡且不遮挡下方昵称与实时语音声波。
- [ ] **PICO 原生空间音频真机听感**：PC 与多端发送语音，在 PICO 中佩戴耳机/外放围绕对端火柴人行走与转头，明显感知左/右/前/后方位变化与近大远小衰减（`SpatialAudioMode.OBJECT`），开关空间音频与单人静音即时生效，连续切房/退房无崩溃与音频实例泄露。
