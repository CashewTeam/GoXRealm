# VRM 联机服务端与客户端 — 开发计划与进度记录（已归档）

> **归档状态**：原定 Phase 1 ~ Phase 5 及后续体验完善里程碑已全部开发与验证完成，本文档于 **2026-11-28** 归档至 `docs/archive/dev-plan.md`，保留作为历史设计演进记录。
> 最新文档：[项目说明 (README)](../../README.md) | [系统架构设计](../architecture.md) | [通信协议规范](../protocol.md)

---

## 1. 阶段总览

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 1** | 双端 Go 核心 + 基础联机闭环 | 服务端启动，多个 Desktop 客户端进入公共大厅 `0`，实时移动互看 | `[x]` 已完成 |
| **Phase 2** | VRM 模型缓存与 VMC 姿态同步 | 导入 VRM (0.x/1.0) 缓存分发 + `.vrma` 动画驱动并打包标准 VMC/OSC 同步骨骼与形态键 | `[x]` 已完成 |
| **Phase 3** | 文本聊天与 3D 空间语音 | 房间内文本聊天 + 麦克风采集/VAD + 远端 3D `PositionalAudio` 播放与口型同步 | `[x]` 已完成 |
| **Phase 4** | 服务端 MyGo Native UI | 桌面服务端可视化管理界面（启停/重启、配置、房间玩家监控、流量与日志调试） | `[x]` 已完成 |
| **Phase 5** | 零证书加密、多房间与跨平台扩展 | X25519 + 房间密码 AES-256-GCM 加密、多房间管理、局域网发现、Headless 机器人与 Android 嵌入封装 | `[x]` 已完成 |
| **Post-P5** | 体验打磨、物理/表情修复与缓存治理 | 多档案配置与 UUID 身份、Pointer Lock / F5 第一人称视角、表情与口型调试面板、VRM0 形态键修复、固定 60Hz 动态骨、默认端口 `25545`、收敛加密去重与 TTL/一键清理缓存 | `[x]` 已完成 |

---

## 2. 详细任务清单

### Phase 1：双端 Go 核心 + 基础联机闭环

**服务端 (`src/server`)**
- [x] 初始化根 `go.mod` 及共享协议包（`src/shared/protocol/`：JSON 信封、12B 二进制包头编解码、`0x01 TRANSFORM`）
- [x] 实现 `core/` 核心引擎：`Config`（支持 `config.json` 自动生成与加载）、`Server` 生命周期、`RoomManager`（默认公共大厅 `roomId = 0`）、`Player` 会话与心跳超时清理
- [x] 实现 `transport/` 单端口 `HTTP + WebSocket`（默认 `:25545`）：`/api/v1/health`、`/api/v1/rooms`、`/ws` 握手（`hello`/`welcome`）、成员进退房广播、双队列慢客户端保护、坐标实时转发
- [x] 实现 `cmd/headless/` 命令行启动入口，方便无 UI 快速启动与联调

**客户端 (`src/client`)**
- [x] 初始化 `src/client/core` 纯 Go 客户端核心库：WS 连接、握手、心跳、坐标发送与远端状态事件回调
- [x] 初始化 `src/client/desktop`（MyGo WebUI 壳 + 本机回环桥接服务 + `frontend/` Vite + TS + Three.js）
- [x] 实现前端基础场景：登录页、地面网格场景、占位角色（胶囊体/朝向目镜/头顶名牌）、WASD + 鼠标控制、远端玩家位置插值同步与文字聊天

**Phase 1 验收**
- [x] 自动化端到端测试通过，`CGO_ENABLED=0` 编译产出 `bin/vrm-server.exe` 与 `bin/vrm-client-desktop.exe`
- [x] 双开桌面客户端联机实机验证通过

---

### Phase 2：VRM 模型缓存与 VMC 姿态同步

**服务端 (`src/server`)**
- [x] 实现 `core/avatar_store.go`：SHA-256 校验、本地 `./cache/avatars/` 落盘存储、单文件大小限制与总容量 LRU 淘汰（保护当前在线玩家引用的模型）
- [x] 实现 `transport/avatar_http.go`：`HEAD / PUT / GET /api/v1/avatars/{hash}`
- [x] 完善 `avatar_update` / `avatar_updated` 信令与 `0x02 VMC_OSC` 二进制帧广播

**客户端 (`src/client`)**
- [x] `client/core` 实现本地磁盘 VRM 缓存（`avatar_cache.go`）与本机回环 HTTP 文件直出接口
- [x] 前端集成 `@pixiv/three-vrm@3.6.0`（兼容 VRM 0.x 与 1.0，自动 `rotateVRM0` 对齐朝向与归一化骨骼坐标规范化）与 `@pixiv/three-vrm-animation@3.6.0`
- [x] 支持导入本地 `.vrm`（带程序化待机/行走/自动眨眼兜底）与 `.vrma` 动画（播放/暂停/停止切换）
- [x] 实现前端 **VMC/OSC 打包器（`src/vrm/oscVmc.ts`）**：25Hz 打包标准 OSC 1.0 `#bundle`（`/VMC/Ext/Bone/Pos`、`/VMC/Ext/Blend/Val`、`/VMC/Ext/Blend/Apply`）
- [x] 实现前端 **VMC/OSC 解包与回放器（`src/vrm/VrmAvatar.ts`）**：平滑插值应用到远端 VRM 骨骼与全部预设/自定义表情

**Phase 2 验收**
- [x] 自动化测试与双开多版本 VRM（VRM 0.x / 1.0）及 VRMA 联机验证通过

---

### Phase 3：文本聊天与 3D 空间语音

**服务端 (`src/server`)**
- [x] 完善 `chat` 文本消息广播（附带服务端时间戳）
- [x] 完善 `0x03 VOICE` 语音二进制帧原样转发，并在 `Config.VoiceMaxDistance` 中实现可选距离裁剪（含单元测试 `TestVoiceDistanceCulling`）

**客户端 (`src/client`)**
- [x] MyGo Desktop 窗口配置 `PermissionMicrophone` 授权回调、`BackgroundThrottling: ThrottlingOff` 与 `Autoplay: AutoplayAllow`
- [x] 前端实现带时间戳聊天面板与角色头顶 3D 聊天气泡（5 秒自动消失）
- [x] 前端实现麦克风采集（内联 `AudioWorklet` 重采样至 16kHz 20ms `PCM16`）、**音频输入设备选择与热切换**、VAD 自动语音检测（含 240ms 尾音保持）与按键说话（按住 `V` 键）、静音切换、实时音量条与耳返自测
- [x] 前端实现远端语音自适应抖动缓冲与 Three.js HRTF `PositionalAudio` 绑定至远端角色头部，联动名牌绿色说话指示灯与 VRM 口型动画（`aa`）

**Phase 3 验收**
- [x] 自动化测试与双开文本聊天、3D 语音、口型同步实机验证通过

---

### Phase 4：服务端 MyGo Native UI

- [x] 初始化 `src/server/cmd/desktop`（MyGo Native UI 入口 + `controller.go` 生命周期管理），对接 `core.Server` 启停/重启与 `SubscribeEvents()`
- [x] 实现 **控制栏**：启动 / 停止 / 重启按钮、状态指示灯与运行时长、本机局域网 IP + 端口一键复制（缓存网卡地址，消除切换标签卡顿）
- [x] 实现 **配置面板**：服务器名、纯数字监听端口（无前置冒号）、最大人数、房间密码、TLS 路径、VRM 缓存目录/上限/TTL 天数、语音最大距离、心跳超时编辑，支持「仅保存」「保存并重启」与「清理闲置缓存」
- [x] 实现 **房间与在线玩家面板**：实时展示所有房间在线玩家（UUID、昵称与会话 ID、客户端类型、VRM Hash、加入时间）
- [x] 实现 **调试信息面板**：顶部 4 张 KPI 卡片（在线人数、实时包速率 pkt/s、实时带宽 KB/s 与丢帧数、VRM 缓存统计）+ 可按级别筛选与清空的滚动日志流

**Phase 4 验收**
- [x] 自动化测试（含 `ui.NewTester` 三标签页无头渲染与帧耗时回归测试）与实机启停监控验证通过

---

### Phase 5：零证书加密、多房间与跨平台扩展

- [x] **零证书应用层加密**：新增纯 Go `src/shared/crypto`（X25519 ECDH + HMAC-SHA256 房间密码校验与密钥派生 + AES-256-GCM），保护 VRM 模型、聊天消息与语音二进制帧（`FLAG_ENCRYPTED` 确定性 12B Nonce），客户端 HUD 显示 `🔒 E2E` 状态徽章
- [x] **可选 TLS (`HTTPS/WSS`)**：服务端配置与 UI 支持可选加载外部 `tlsCertFile` / `tlsKeyFile`
- [x] **多房间支持**：实现 `room_list` / `room_create` / `room_switch` / `room_switched` / `POST /api/v1/rooms`，每房间独立 AES-256 密钥，空自定义房间自动回收
- [x] **局域网自动发现**：同端口 UDP `:25545` 广播响应（`src/server/transport/discovery.go`）与客户端扫描（`src/client/core/discovery.go`）
- [x] **Headless 机器人示例 (`src/client/headless`)**：复用 `client/core` 实现可模拟多玩家走位、穿戴 VRM、自动回复聊天的 CLI 机器人（`bin/vrm-bot.exe`）
- [x] **Android / PICO 嵌入封装 (`src/server/mobile`)**：提供符合 `gomobile bind` 约束的 `EmbeddedServer` 外观包（已通过 `TestMobileEmbeddedServer`）

---

### Post-Phase 5：体验打磨与关键修复

- [x] **无黑框 GUI 构建**：`vrm-server-ui.exe` 与 `vrm-client-desktop.exe` 统一使用 `-ldflags="-H=windowsgui"` 编译（固化到 `scripts/build.ps1`）
- [x] **客户端多档案配置与服务端 UUID 身份识别**：`client_config.json` 升级为 `ClientProfileStore`（下拉选择、新建、二次确认删除、昵称/地址/端口/模型自动保存），服务端以持久化 UUIDv4 标识玩家并顶掉同 UUID 重复连接
- [x] **游戏式视角控制与第一人称模式**：点击画布启用 Pointer Lock 自由转视角（`ESC` 释放），按 `F5` 切换第一/第三人称（仅对本地 VRM 启用 `VRMFirstPerson` 隐藏本地头部，静态缓存眼高避免呼吸动画导致镜头晃动）
- [x] **表情组与音频口型调试面板 + VRM 0.x 形态键修复**：新增可折叠调试浮窗（手动调节所有预设/自定义表情滑条并实时同步 VMC、查看麦克风状态/RMS/VAD 尾音/口型增益/阈值）；修复 `@pixiv/three-vrm` 丢弃多子网格 VRM 0.x 绑定及空 `blendShapeGroups` 模型无法驱动形态键的问题
- [x] **VRM 动态骨（SpringBone）固定 60 Hz 解算**：将 SpringBone 从浮动刷新率剥离为固定 `1/60s` 累加器 + 渲染帧四元数插值，加载时自动去重重叠动态骨关节并在 `rotateVRM0` 及挂载根节点后重置尾部历史
- [x] **默认端口升级与 UI 优化**：默认端口统一改为 `25545`，服务端 UI 端口框去掉前置冒号，客户端登录页拆分为独立 IP/域名框与端口框
- [x] **收敛加密去重与服务端缓存治理**：VRM 密文改为由明文 SHA-256 确定性派生的收敛加密（`v2:<SealBox>`），跨重连/跨房间/跨重启 100% 命中秒传；客户端磁盘统一只存明文缓存实现同模型零下载秒加载；服务端新增 TTL 自动过期清理与 UI「清理闲置缓存」按钮

---

## 3. 完整变更与里程碑日志

| 日期 | 记录 |
| :--- | :--- |
| 2026-11-28 | 完成初版架构设计、通信协议与开发计划，确立纯 Go 核心 + 单端口 `HTTP + WebSocket` + MyGo 双端形态 + 零证书加密路线。 |
| 2026-11-28 | **Phase 1**：完成 `src/shared/protocol`、`src/server/{core,transport,cmd/headless}`、`src/client/{core,desktop}` 基础联机闭环。 |
| 2026-11-28 | **Phase 2**：完成服务端 `AvatarStore`、客户端本地缓存、Three.js `@pixiv/three-vrm` 集成与标准 OSC 1.0 VMC 编解码回放。 |
| 2026-11-28 | **Phase 3**：完成文本聊天、头顶 3D 气泡、AudioWorklet 麦克风采集（设备热切换/VAD/PTT/耳返）、3D HRTF 语音与口型联动。 |
| 2026-11-28 | **Phase 4**：完成 MyGo Native UI 服务端管理端 `vrm-server-ui.exe`、实时指标与日志面板，修复标签切换卡顿与 GUI 黑框问题。 |
| 2026-11-28 | **Phase 5**：完成 X25519 + AES-256-GCM 零证书加密、可选 TLS、多房间管理、UDP 局域网发现、Headless 机器人与 Android/PICO `mobile` 封装。 |
| 2026-11-28 | **体验打磨**：落地多档案 `client_config.json` + UUID 身份、Pointer Lock / F5 第一人称、表情/口型调试面板与 VRM 0.x 形态键修复、固定 60 Hz SpringBone 物理、默认端口 `25545`、收敛加密缓存去重与 TTL/一键清理治理。 |
| 2026-11-28 | 全部既定目标达成，归档本开发计划至 `docs/archive/dev-plan.md`，同步更新 `architecture.md`、`protocol.md` 并编写根 `README.md`。 |
