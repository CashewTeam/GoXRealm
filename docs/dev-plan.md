# VRM 联机服务端与客户端 — 开发计划与进度记录

> 配合文档：[系统架构设计](architecture.md) | [通信协议规范](protocol.md)
> 状态图例：`[ ]` 待开始 · `[/]` 进行中 · `[x]` 已完成

---

## 1. 阶段总览

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 1** | 双端 Go 核心 + 基础联机闭环 | 服务端启动，两个 Desktop 客户端进入公共大厅 `0`，第三人称移动互看 | `[x]` 已完成 |
| **Phase 2** | VRM 模型缓存与 VMC 姿态同步 | 导入 VRM (0.x/1.0) 缓存分发 + `.vrma` 动画驱动并打包标准 VMC/OSC 同步骨骼与形态键 | `[x]` 已完成 |
| **Phase 3** | 文本聊天与 3D 空间语音 | 房间内文本聊天 + 麦克风采集/VAD + 远端 3D `PositionalAudio` 播放 | `[x]` 已完成 |
| **Phase 4** | 服务端 MyGo Native UI | 桌面服务端可视化管理界面（启停/重启、配置、房间玩家监控、流量与日志调试） | `[x]` 已完成 |
| **Phase 5** | 零证书加密、多房间与跨平台扩展 | X25519 + 房间密码 AES-256-GCM 加密、多房间管理、局域网发现、Headless 机器人与 Android 嵌入预研 | `[x]` 已完成 |

---

## 2. 详细任务清单

### Phase 1：双端 Go 核心 + 基础联机闭环

**服务端 (`src/server`)**
- [x] 初始化 Go Module（根 `go.mod`）及共享协议包（`src/shared/protocol/`：JSON 信封、12B 二进制包头编解码、`0x01 TRANSFORM`）
- [x] 实现 `core/` 核心引擎：`Config`（支持 `config.json` 自动生成与加载）、`Server` 生命周期、`RoomManager`（默认公共大厅 `roomId = 0`）、`Player` 会话与心跳超时清理
- [x] 实现 `transport/` 单端口 `HTTP + WebSocket`（默认 `:8080`）：`/api/v1/health`、`/api/v1/rooms`、`/ws` 握手（`hello`/`welcome`）、成员进退房广播、双队列慢客户端保护、坐标实时转发
- [x] 实现 `cmd/headless/` 命令行启动入口，方便无 UI 快速启动与联调

**客户端 (`src/client`)**
- [x] 初始化 `src/client/core` 纯 Go 客户端核心库：WS 连接、握手、心跳、坐标发送与远端状态事件回调
- [x] 初始化 `src/client/desktop`（MyGo WebUI 壳 + 本机回环桥接服务 + `frontend/` Vite + TS + Three.js）
- [x] 实现前端基础场景：登录页（玩家名、服务器 `IP:端口`）、地面网格场景、占位角色（胶囊体/朝向目镜/头顶名牌）、WASD + 鼠标第三人称控制、远端玩家位置插值同步与基础文字聊天

**Phase 1 验收标准**
- [x] 自动化端到端测试通过（`TestServerJoinRelayAndAntiSpoof`、`TestEndToEndTwoClientsInLobby`），`CGO_ENABLED=0` 成功编译 `bin/vrm-server.exe` 与 `bin/vrm-client-desktop.exe`
- [ ] 手动双开 `bin/vrm-client-desktop.exe` 联机验证（实机视觉与键鼠操作验收）

---

### Phase 2：VRM 模型缓存与 VMC 姿态同步

**服务端 (`src/server`)**
- [x] 实现 `core/avatar_store.go`：SHA-256 校验、本地 `./cache/avatars/` 落盘存储、单文件大小限制与总容量 LRU 淘汰（保护当前在线玩家引用的模型）
- [x] 实现 `transport/avatar_http.go`：`HEAD / PUT / GET /api/v1/avatars/{hash}`
- [x] 完善 `avatar_update` / `avatar_updated` 信令与 `0x02 VMC_OSC` 二进制帧广播

**客户端 (`src/client`)**
- [x] `client/core` 实现本地磁盘 VRM 缓存（`avatar_cache.go`：SHA-256 计算、`HEAD -> PUT` 秒传/上传、`GET` 下载校验缓存）与本机回环 HTTP 文件直出接口（`/bridge/avatar/upload`、`/bridge/avatar/{hash}`）
- [x] 前端集成 `@pixiv/three-vrm@3.6.0`（兼容 VRM 0.x 与 1.0，自动 `rotateVRM0` 对齐朝向）与 `@pixiv/three-vrm-animation@3.6.0`
- [x] 支持导入本地 `.vrm`（带程序化待机/行走/自动眨眼兜底）与 `.vrma` 动画（播放/暂停/停止切换）
- [x] 实现前端 **VMC/OSC 打包器（`src/vrm/oscVmc.ts`）**：将本地 VRM 归一化骨骼与表情以 25Hz 打包为标准 OSC 1.0 `#bundle`（`/VMC/Ext/Bone/Pos`、`/VMC/Ext/Blend/Val`、`/VMC/Ext/Blend/Apply`）发送
- [x] 实现前端 **VMC/OSC 解包与回放器（`src/vrm/VrmAvatar.ts`）**：将收到的远端 VMC 数据平滑插值应用到对应远端 VRM 模型上

**Phase 2 验收标准**
- [x] 自动化测试通过：`TestAvatarStorePutHasOpenAndLRU`、`TestEndToEndTwoClientsInLobby`（含 VRM 上传/秒传/广播/下载缓存命中 + VMC 转发）、`bun test`（OSC/VMC 编解码往返校验），成功编译最新 `bin/vrm-server.exe` 与 `bin/vrm-client-desktop.exe`
- [ ] 手动双开测试：使用 `assets/VRM/` 下的 0.x (`AliciaSolid.vrm`) / 1.0 (`Seed-san.vrm`) 模型与 `assets/VRMA/` 动画验证跨客户端渲染与缓存秒传

---

### Phase 3：文本聊天与 3D 空间语音

**服务端 (`src/server`)**
- [x] 完善 `chat` 文本消息广播（附带服务端时间戳）
- [x] 完善 `0x03 VOICE` 语音二进制帧原样转发，并在 `Config.VoiceMaxDistance` 中实现可选距离裁剪（含单元测试 `TestVoiceDistanceCulling`）

**客户端 (`src/client`)**
- [x] MyGo Desktop 窗口配置 `PermissionMicrophone` 授权回调、`BackgroundThrottling: ThrottlingOff` 与 `Autoplay: AutoplayAllow`（保证双开测试失焦窗口不降频、正常播放 3D 语音）
- [x] 前端实现带时间戳聊天面板与角色头顶 3D 聊天气泡（5 秒自动消失）
- [x] 前端实现麦克风采集（内联 `AudioWorklet` 重采样至 16kHz 20ms `PCM16`）、**音频输入设备选择与热切换**、VAD 自动语音检测（含 240ms 尾音保持）与按键说话（按住 `V` 键）、静音切换、实时音量条与耳返自测
- [x] 前端实现远端语音自适应抖动缓冲与 Three.js HRTF `PositionalAudio` 绑定至远端角色头部，同时联动名牌绿色说话指示灯与 VRM 口型动画（`aa`）

**Phase 3 验收标准**
- [x] 自动化测试通过：`TestVoiceDistanceCulling`、`TestEndToEndTwoClientsInLobby`（含 `0x03 VOICE` 转发）、`bun test`（PCM16 编解码与重采样测试），成功编译最新 `bin/vrm-server.exe` 与 `bin/vrm-client-desktop.exe`
- [ ] 手动双开测试：收发文字聊天验证头顶气泡；开启麦克风说话验证另一端 3D 空间方位、距离衰减与 VRM 口型同步

---

### Phase 4：服务端 MyGo Native UI

- [x] 初始化 `src/server/cmd/desktop`（MyGo Native UI 入口 + `controller.go` 生命周期管理），对接 `core.Server` 启停/重启与 `SubscribeEvents()`
- [x] 实现 **控制栏**：启动 / 停止 / 重启按钮、状态指示灯与运行时长、本机局域网 IP + 端口一键复制
- [x] 实现 **配置面板**：服务器名、单端口监听地址、最大人数、房间密码、VRM 缓存目录/上限、语音最大距离、心跳超时编辑，支持「仅保存」与「保存并重启」并持久化至 `config.json`
- [x] 实现 **房间与在线玩家面板**：实时展示大厅 `0` 在线玩家（ID、昵称、客户端类型、VRM Hash、加入时间）
- [x] 实现 **调试信息面板**：顶部 4 张 KPI 卡片（在线人数、实时包速率 pkt/s、实时带宽 KB/s 与丢帧数、VRM 缓存统计）+ 可按级别筛选与清空的滚动日志流

**Phase 4 验收标准**
- [x] 自动化测试通过（`TestServerControllerLifecycleAndNativeUIViews`，含真实客户端接入快照、`ui.NewTester` 三标签页无头渲染验证与热重启），成功编译 `bin/vrm-server-ui.exe`
- [ ] 双击 `bin/vrm-server-ui.exe` 手动实机体验启停、改配置重启与客户端联机监控

---

### Phase 5：零证书加密、多房间与跨平台扩展

- [x] **零证书应用层加密**：新增纯 Go `src/shared/crypto`（X25519 ECDH + HMAC-SHA256 房间密码校验与密钥派生 + AES-256-GCM），服务端与 `client/core` 自动加密 VRM 模型（服务端硬盘仅存密文，客户端内存解密直出）、聊天消息与语音二进制帧（`FLAG_ENCRYPTED` 确定性 12B Nonce），客户端 HUD 显示 `🔒 E2E` 状态徽章
- [x] **可选 TLS (`HTTPS/WSS`)**：服务端配置（`config.json` 及 MyGo Native UI 配置面板）支持可选加载外部 `tlsCertFile` / `tlsKeyFile`
- [x] **多房间支持**：实现 `room_create` / `room_switch` / `room_switched` / `POST /api/v1/rooms`，每房间独立 AES-256 密钥，空自定义房间自动回收；Desktop 客户端顶部栏支持刷新、切换与新建房间
- [x] **局域网自动发现**：同端口 UDP `:8080` 广播响应（`src/server/transport/discovery.go`）与客户端扫描（`src/client/core/discovery.go`），登录页新增「扫描」一键发现并填入局域网服务端
- [x] **Headless 机器人示例 (`src/client/headless`)**：复用 `client/core` 实现可模拟多玩家走位、穿戴 VRM、自动回复聊天的 CLI 机器人（`bin/vrm-bot.exe`）
- [x] **Android / PICO 嵌入封装 (`src/server/mobile`)**：提供完全符合 `gomobile bind` 类型约束的 `EmbeddedServer` 外观包（已通过 `TestMobileEmbeddedServer` 验证）

---

## 3. 开发环境检查项

- [x] Go：`go1.27.4 windows/amd64`（位于 `C:\Program Files\Go\bin\go.exe`，`CGO_ENABLED=0` 编译通过）
- [x] Node.js `v24.15.0` / Bun `1.4.5`（前端 `tsc + vite build` 通过）
- [x] MyGo `v0.10.0`（`github.com/egoist/mygo`，Windows WebView2 单文件编译通过）

---

## 4. 变更与进度日志

| 日期 | 记录 |
| :--- | :--- |
| 2026-11-28 | 完成初版 [architecture.md](architecture.md)、[protocol.md](protocol.md) 与 [dev-plan.md](dev-plan.md)；确定单端口 `HTTP + WebSocket`、共享纯 Go `client/core`、MyGo Native UI / WebUI 双端形态及零证书应用层加密方向；配置 `.gitignore` 忽略本地测试素材 `assets/`。 |
| 2026-11-28 | **Phase 1 开发完成**：实现共享协议包 `src/shared/protocol`、纯 Go 服务端核心 `src/server/core`、单端口 `HTTP + WebSocket` 网关 `src/server/transport`、命令行服务端 `src/server/cmd/headless`、共享 Go 客户端核心 `src/client/core` 与 MyGo WebUI + Three.js 桌面客户端 `src/client/desktop`；单元测试与端到端联机测试全部通过，成功编译 `bin/vrm-server.exe` 与 `bin/vrm-client-desktop.exe`。 |
| 2026-11-28 | **Phase 2 开发完成**：实现服务端 `AvatarStore`（SHA-256 去重落盘 + LRU 淘汰）与 HTTP 缓存接口、`client/core` 本地磁盘 VRM 缓存与回环直出接口、前端 `@pixiv/three-vrm` + `@pixiv/three-vrm-animation` 集成及标准 OSC 1.0 VMC 打包/解包回放器；Go 测试与 Bun 单元测试全部通过，重新编译生成最新可执行文件。 |
| 2026-11-28 | **Phase 3 开发完成**：实现服务端语音距离裁剪配置（`VoiceMaxDistance`）、MyGo 麦克风权限授权与后台不降频设置、前端 `AudioWorklet` 16kHz PCM16 麦克风采集（音频输入设备选择热切换 / VAD / 按住 `V` 键说话 / 耳返自测）、HRTF 3D `PositionalAudio` 空间语音、VRM 说话口型（`aa`）与角色头顶 3D 聊天气泡；全部测试通过并重新编译双端二进制。 |
| 2026-11-28 | **Phase 4 开发完成**：基于 `github.com/egoist/mygo/ui` 实现纯 Go GPU 原生渲染服务端管理台 `src/server/cmd/desktop`（`ServerController` 生命周期与实时吞吐采样、启停/重启与一键复制局域网地址、房间/玩家监控、可视化 `config.json` 配置编辑、分级可筛选调试日志流），通过 `ui.NewTester` 无头渲染测试并编译产出 `bin/vrm-server-ui.exe`。 |
| 2026-11-28 | **Phase 5 开发完成**：全量落地零证书应用层加密（X25519 + 房间密码 + AES-256-GCM 保护 VRM 密文落盘/聊天/语音）、可选 TLS、多房间创建/切换/自动回收、同端口局域网 UDP 自动发现、Headless 机器人（`bin/vrm-bot.exe`）与 Android/PICO `gomobile` 嵌入包（`src/server/mobile`）；全部前后端测试通过并产出全部 4 个零 CGO 二进制。 |
| 2026-11-28 | **客户端多档案配置管理 + 服务端 UUID 玩家识别**：升级 `client_config.json` 为多玩家档案库 `ClientProfileStore`（自动兼容迁移旧单配置），支持启动页下拉按昵称选择配置、新建/删除配置（带二次确认）、修改昵称与服务器地址防抖自动保存、登录页直接选择/更换/清除 VRM 模型并自动保存，进房自动恢复加载；服务端以 `UUID` 作为唯一标识（同 UUID 重复登录自动顶掉旧会话）。 |
