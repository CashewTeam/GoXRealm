# GoXRealm Server 功能模块与组件说明

本文档按代码目录梳理 `VRMLanServer` 仓库中的核心 Go 模块、脚本工具与配套组件，配合 [系统架构设计](architecture.md) 与 [通信协议规范](protocol.md) 查阅。

---

## 1. 交付产物与运行形态一览

| 产物 / 入口 | 源码路径 | 状态 | 职责说明 |
| :--- | :--- | :---: | :--- |
| `bin/server/vrm-server-ui.exe` | `src/server/cmd/desktop` | 活跃 | MyGo Native UI 桌面服务端管理台（无控制台黑框），支持持久化 USD 世界房间管理、封面与旋转配置、成员/管理员管理与流量监控 |
| `bin/server/vrm-server.exe` | `src/server/cmd/headless` | 活跃 | 轻量无头命令行服务端，适合 Windows / Linux 常驻部署 |
| `bin/client/vrm-bridge.exe` | `src/client/cmd/bridge` | 活跃 | Godot 4.7.2 客户端无头 Go Sidecar（`CGO_ENABLED=0 -tags headless_bridge`），提供多服联机、内置服、Bot 网关、14 工具 MCP 与流式 ASR |
| `bin/android/vrmclient.aar` | `src/client/mobile` + `src/server/mobile` | 活跃 | Android / PICO 单 AAR（`gomobile bind`），导出 `MobileClient`、`MobileHub` 与 `EmbeddedServer` |
| `vrm-bot-bridge/` | `vrm-bot-bridge/` | 活跃 | DSH（DeepSeek Harness）定制插件（`@local/vrm-bot-bridge`），对接 `/api/v1/bot/ws` 聊天/ASR 推送与 `POST /mcp` |
| `tools/world-toolkit/` | `tools/world-toolkit/` | 活跃 | **面向 AI Agent 与命令行的地图制作/转换工具包**（含 `AGENTS.md`、`SKILL.md`、多格式转 PICO `.bundle` + Godot `.glb`、Blender 无头导出、环境一键安装与产物双端质检；发布构建时自动打包进服务端输出目录） |
| `vrm-client-desktop.exe` / `vrm-bot.exe` | `src/client/cmd/desktop` / `bot` | 已归档 | 原 MyGo WebUI + Three.js 桌面端与独立 Bot 端，前端已由 `VRMLanGodot` 取代 |

---

## 2. 服务端核心与传输层（`src/server/`）

| 模块文件 | 职责与关键实现 |
| :--- | :--- |
| `src/server/core/server.go` & `room.go` & `player.go` | 房间状态机（常驻大厅 `#0` + 自定义房间）、成员会话、座位分配与管理员权限控制、`worldSyncMu` 串行化 XR 网格快照与实时增量广播（单房最高缓存 2048 块） |
| `src/server/core/config.go` & `events.go` | 服务端配置（默认名 `GoXRealm Server`、监听端口 `:25545`、缓存配额、密码、管理员 UUID）与运行遥测事件快照 |
| `src/server/core/persistent_rooms.go` | 独立服务端持久化房间配置读写：保存房间名、人数上限、座位布局、USDZ/`.bundle` 与 GLB 路径、封面路径及绕世界原点 XYZ 旋转矫正角度 |
| `src/server/core/world_store.go` & `cover_store.go` | 3D 世界资产与房间封面图的内容寻址存储、SHA-256 校验、收敛加密分块（`VRMCHNK1`）与磁盘配额管理 |
| `src/server/core/glb_convert.go` | 伴随 `.glb` 同名自动发现、直接 `.glb` 世界加载与 ShaderGraph 材质兼容性检测（运行时不再调用 Python / PICO SDK 转换） |
| `src/server/core/avatar_store.go` | VRM 密文缓存治理：按 Hash `HEAD` 秒传、单文件上限、LRU 总容量淘汰与 TTL 过期清理 |
| `src/server/transport/server.go` & `ws_session.go` | 单端口 HTTP + WebSocket 统一路由器，处理 `hello`/`welcome` 握手、X25519/HMAC 鉴权与二进制实时帧转发 |
| `src/server/transport/avatar_http.go` & `world_http.go` | 提供 VRM 头像、加密世界模型（`.usdz`/`.bundle`/`.glb`）与房间封面的流式 HTTP 上传/下载接口 |
| `src/server/transport/discovery.go` | 同端口 UDP 局域网广播发现响应（返回服务器名称、版本、端口、密码与在线人数） |
| `src/server/cmd/desktop/{main,app,controller}.go` | 桌面服务端管理台 UI（标题 `GoXRealm Server · 服务端管理台`），集成服务器启停、房间增删改（含封面选择、`.usdz`/`.bundle`/`.glb` 路径与自动匹配、XYZ 旋转矫正及快捷打开 `world-toolkit` 目录）、在线玩家管理、配置表单与日志面板 |
| `src/server/mobile/mobile.go` | 符合 `gomobile` 约束的嵌入式服务端外观层 |

---

## 3. 共享协议与加密层（`src/shared/`）

| 模块文件 | 职责与关键实现 |
| :--- | :--- |
| `src/shared/crypto/crypto.go` & `chunked.go` | X25519 ECDH 密钥协商、HKDF、AES-256-GCM 实时帧加解密，以及面向大文件 VRM / USD 世界的 `VRMCHNK1` 流式分块收敛加密 |
| `src/shared/protocol/binary.go` & `constants.go` | 12 字节统一二进制帧头（`0x01 Transform`、`0x02 VMC_OSC`、`0x03 Voice`）与协议常量 |
| `src/shared/protocol/vmc.go` | 纯 Go OSC 1.0 `#bundle` VMC 编解码、55 根标准人形骨骼与表情预设映射，以及 Go 边界 `reflectX` 左右手系转换 |
| `src/shared/protocol/signaling.go` & `world.go` & `seating.go` | WebSocket 控制信令模型、XR 网格同步数据结构与 `Round` / `Side by side` 确定性座位几何计算 |
| `src/shared/apppath/apppath.go` & `netutil/` | 跨平台配置/资源目录定位（支持 macOS `.app` bundle）与多平台 Socket 选项 |

---

## 4. 客户端核心、Sidecar 与 AI Bot 网关（`src/client/`）

### 4.1 通用客户端核心（`src/client/core/`）
- `client.go`：WebSocket/HTTP 联机状态机、X25519 加密会话、实时帧队列与事件回调。
- `config.go`：玩家多档案、VRM 模型外链索引、收藏服务器与内置服务端配置（默认名 `GoXRealm Embedded`）。
- `avatar_cache.go` & `world_cache.go`：VRM 形象与 USD/GLB 世界资产的本地流式加解密缓存。
- `discovery.go` & `dm_store.go` & `bot_config.go`：多网卡子网 UDP 局域网发现、本地私信记录持久化与 Bot 独立配置。

### 4.2 Godot 无头 Sidecar 与 Bot 网关（`src/client/desktop/` + `src/client/cmd/bridge/`）
- `sidecar.go` & `bridge.go` & `multi_server.go` & `embedded_server.go`：通过回环 HTTP/WS（`X-Bridge-Token` 鉴权 + `stdin EOF` 防僵尸退出）为 Godot 前端提供多服并发连接、内置开服、资产上传下载、好友与私信能力。
- `bot_api.go` & `bot_mcp.go`：监听 `127.0.0.1:25600`（`Bearer Token` 鉴权），提供 `/api/v1/bot/*` REST 接口、`/api/v1/bot/ws` 增量事件推送以及无状态 Streamable HTTP MCP Server（`POST /mcp`，14 个工具：`vrm_bot_get_state`、`vrm_bot_get_world_semantics`、`vrm_bot_get_vision`、`vrm_bot_get_photos`、`vrm_bot_poll_events`、`vrm_bot_session`、`vrm_bot_seat`、`vrm_bot_set_avatar`、`vrm_bot_move`、`vrm_bot_action`、`vrm_bot_expression`、`vrm_bot_vrma`、`vrm_bot_send_chat`、`vrm_bot_voice`）。
- `bot_audio.go` & `bot_asr*.go`：无声卡 16 kHz PCM16 语音收发与 VAD 分句；托管本机 `sherpa-onnx` 双语 Zipformer 流式 ASR 服务，向 WS/MCP 推送实时转写。
- `bot_vmc.go` & `bot_world.go` & `bot_photo.go`：本地 UDP VMC 动捕透传、XR 房间语义汇总及 VST 照片管理。

### 4.3 移动端 `gomobile` 导出（`src/client/mobile/`）
- `client.go`、`hub.go`、`embedded_server.go`：统一打包为单个 `vrmclient.aar`，供 PICO Spatial 客户端通过 JNI 调用多服大厅、进房、加密同步、语音与内置开服功能。

---

## 5. 面向 AI Agent 的地图制作工具包（`tools/world-toolkit/`）

| 文件 / 脚本 | 职责说明 |
| :--- | :--- |
| `AGENTS.md` / `SKILL.md` / `README.md` | AI Agent 5 步标准执行协议、`goxrealm-world-toolkit` 标准 Skill 定义与场景化引导提示词 |
| `docs/01-env-setup.md` ~ `04-troubleshooting.md` | Python / 官方 `@picoxr/pico-cli` / Spatial Editor / Blender 环境安装、地图规格（米制/Y-Up/5万~10万面预算/`rooms.json`）、多格式转换决策树与排障指南 |
| `scripts/check_env.py` & `setup_env.ps1` / `.sh` | 环境体检（支持 `--json`）与 Windows/macOS/Linux 一键创建 `.venv` 及安装官方 PICO CLI |
| `scripts/build_world.py` | 统一构建入口：自动输出 PICO `.bundle`/`.usdz` + 同名 Godot `.glb` + `world_report.json` |
| `scripts/usdz_to_glb.py` & `usd_to_bundle.py` & `blender_export_world.py` | USDZ→GLB（MaterialX/ShaderGraph 贴图烘焙与 EXR 天空球）、USD→PICO `.bundle`（ASCII 中转）与 Blender 无头导出 |
| `scripts/inspect_world.py` | 产物体积、包围盒尺寸、三角面预算、ShaderGraph、场景名与双端配对质检 |

---

## 6. 常用构建脚本（`scripts/`）

| 脚本 | 用途 |
| :--- | :--- |
| `scripts/build-bridge.ps1` | 以 `CGO_ENABLED=0 -tags headless_bridge` 编译 `bin/client/vrm-bridge.exe` 并同步至 `VRMLanGodot/bin/` |
| `scripts/build-android.ps1` / `build-android.sh` | 通过 `gomobile bind` 编译 `arm64-v8a` 单一 `vrmclient.aar` 并可选同步至 `VRMLanPICO/app/libs/` |
| `scripts/build.ps1` / `build.sh` | 批量构建 Windows / macOS 服务端产物（自动附带 `tools/world-toolkit`）及归档桌面端 |
