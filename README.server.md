# GoXRealm Server（Go 服务端与跨端核心库）

> 返回面向用户的项目总览主页：[**GoXRealm 主 README (`README.md`)**](README.md)

**GoXRealm Server**（仓库名 `VRMLanServer`）是 **GoXRealm** 生态的纯 Go（`CGO_ENABLED=0`）单端口联机服务端、桌面客户端 Sidecar 后端与移动端核心库。

只需开放 **1 个端口（默认 `25545`）**，无需域名与 SSL 证书，即可让 **PICO OS 6 头显**、**Godot PC 桌面 / PCVR 客户端** 以及 **AI Bot 托管角色** 在局域网或自建服务器上快速相聚，支持 VRM 虚拟形象、实时 3D 空间语音、XR 扫描空间共享与 USD 3D 世界托管。

---

## 手动发布 GitHub Release

将 [发布工作流](.github/workflows/release.yml) 推送到默认分支后，打开 **Actions → Release server → Run workflow**，选择分支和至少一个平台。Windows x64、Linux x64 和 macOS Apple Silicon 默认全选。推送代码或标签不会启动发布。

`Release tag` 留空时仅构建，在运行页下载 Artifacts。填写新标签（如 `v1.2.0`）后，所有选中平台构建成功时自动发布正式 Release，附带 SHA256SUMS.txt。已有标签不会被覆盖。

工作流在选中平台分别测试内置场景并打包命令行版、图形版、world-toolkit 和本说明。macOS 应用采用临时签名，未经 Apple 公证。发布使用仓库自带的 GITHUB_TOKEN，需允许工作流写入仓库内容。

## 服务器公告

图形版在配置页勾选「启用服务器公告」，填写标题和正文，点击「仅保存配置」即可向当前连接的客户端推送。取消勾选后保存会撤回公告并保留草稿。命令行版在 `config.json` 的顶层添加以下字段，修改文件后重启服务。

```json
{
  "announcement": {
    "enabled": true,
    "title": "本周观影安排",
    "content": "周六晚八点在影院集合。"
  }
}
```

每个服务器可开启一条公告。只有启用且标题非空的公告会发送到已连接客户端。PICO 和 Godot 主菜单自动轮换多个服务器的公告，点击标题阅读正文。公共服务器使用连接密码 `roomPassword`，不要把管理密码 `adminPassword` 放入客户端配置。

## 上行带宽与实时通信

独立服务端默认按 **10 Mbps** 上行分配资源。图形版在配置页填写「上行带宽」，点击「仅保存配置」即刻调整，正在下载的连接也会生效。「实时带宽」卡片显示当前资源下载总上限。命令行版可在 `config.json` 顶层设置 `"uplinkMbps": 10` 后重启。允许 0 到 10000 的整数。0 关闭资源下载限速，语音和动作调度仍然启用。客户端内置的局域网服务默认不限速。

VRM、世界资源和封面共享一个下载额度。以 10 Mbps 为例，空闲时下载上限为 9.5 Mbps。实时通信活跃时，服务端从 8.4 Mbps 中扣除最近四个 250 毫秒窗口里的 WebSocket 峰值速率。如果额度耗尽，下载会暂停并每 40 毫秒重试。已有下载仍受客户端 600 秒总超时约束。

- 服务端按实际转发的连接数、骨骼包和位置包大小估算一轮动作的总字节数。动作使用最多约 78% 的配置带宽，并先扣除语音和信令占用，带宽紧张时只转发各玩家最新的动作。下载与动作共用同一条上行链路。
- 每个接收端有独立的 32 帧语音队列。队满时淘汰最旧帧，发送前丢弃已排队 80 毫秒及以上的语音。每轮优先发送至多 4 帧语音，给信令和动作保留发送机会。
- 单次 WebSocket 写入或语音排队达到 20 毫秒时，该接收端动作上限为 30 Hz，下载上限收紧到 4 Mbps。达到 60 毫秒时上限为 15 Hz 和 2 Mbps。严重拥堵结束 1 秒后退出严重档，连续 3 秒无拥堵后恢复常规调度。实际频率还取决于全服带宽和客户端发送频率。
- 带宽预算是应用层估计。TCP 缓冲、链路开销和同机其他流量会影响实际延迟。如果线路还承担其他业务，可将上行带宽设置为本服务可用的份额。

### 联机协议 v2

服务端、PICO、Godot 桌面端和 Quest 需要同步升级。服务端只接受 `protocolVersion: 2`，旧客户端无法进入。

- 动作以 25 Hz 采样。每秒至少发送一次完整姿势，期间只引用最近的关键帧。跳过中间增量帧不会影响还原。骨骼旋转使用 6 字节，预设表情保留浮点权重，自定义表情和扩展按原始 OSC 消息传输。
- 根节点静止时每 600 毫秒同步一次，慢速移动约 15 Hz，正常移动默认 25 Hz。重新移动和传送会唤醒发送，头手动作独立同步。
- 16 kHz 单声道语音使用 24 kbps Opus，每帧 20 毫秒，编码后沿用原语音加密流程。
- 桌面和 Android 客户端共用 Go 编解码逻辑。升级时应同步更新 Windows 的 `bin/vrm-bridge.exe` 或重新构建 Android 桥接库。客户端使用 [gopus v0.1.2](https://github.com/thesyncim/gopus/tree/v0.1.2)。

## 空房与共享浏览器

大厅、内置世界和自定义世界的常驻房间在最后一人离开时释放浏览器控制权。连续无人 60 秒后，服务端清空网页和播放状态，保留房间。期间有人重进会取消清理，下次空房重新计时。临时房间仍按 `emptyRoomTtl` 自动销毁。切换房间时，PICO 和 Godot 客户端以目标房间的服务端快照为准，保留本机音量和网页登录信息。

## 核心功能亮点

### 1. 开箱即用的单端口服务端（默认 `:25545`）
- **单端口全协议复用**：HTTP REST、WebSocket 实时同步与同端口 UDP 局域网自动发现共用同一端口，并支持可选外部 TLS 证书（`HTTPS / WSS`）。
- **多种部署形态**：
  - **桌面管理台（`vrm-server-ui`）**：基于 MyGo Native UI 的原生图形界面，支持一键启停/重启、局域网 IP 快捷复制、持久化房间管理、在线成员与管理员授权、实时包速率/带宽遥测、分级日志过滤与一键清理闲置缓存。
  - **无头命令行端（`vrm-server`）**：适合 Windows / Linux 服务器后台常驻运行。
  - **移动端与桌面内置开服**：同一套 Go 核心可直接嵌入 PICO 头显（`vrmclient.aar`）与 Godot 客户端（`vrm-bridge`），实现“无需独立部署、房主一键开房”。

### 2. 持久化 USD / `.bundle` / `.glb` 世界托管
- **图形化房间与世界管理**：独立服务端管理台支持新建、编辑与删除持久化房间，可绑定房间名、人数上限、座位布局、自定义封面图片以及 3D 世界模型。
- **双端轻量加载与自动配对**：独立服务端只负责世界资产加载、加密缓存与分发（不强耦合 Python / PICO SDK 转换依赖），支持直接加载 `.bundle` / `.usdz` / `.glb`，自动检测 ShaderGraph 材质提醒、自动匹配同目录同名 `.glb` 伴随文件，并在管理台支持手动配置绕世界原点的 **X / Y / Z 旋转矫正角度** 及一键打开地图工具包目录。
- **流式分块收敛加密缓存**：大体积 3D 世界模型复用 VRM 模型的收敛加密与内容寻址缓存机制（`VRMCHNK1` 流式分块加密），跨房间与重启秒级命中。

### 3. 面向 AI Agent 的 3D 世界制作与转换工具包（`tools/world-toolkit`）
- **开箱即用的 Agent 协议与 Skill**：内置 [AGENTS.md](tools/world-toolkit/AGENTS.md) 与标准 [SKILL.md](tools/world-toolkit/SKILL.md)（`goxrealm-world-toolkit`），可直接交给 Antigravity、Claude Code、Cursor、Codex 等 AI 助手自动完成环境体检、依赖安装、3D 场景制作与双端导出。
- **多格式一键转双端地图**：支持将 `.usdz` / `.usd` / `.fbx` / `.obj` / `.blend` / `.glb` 一键编译为 PICO 原生 `.bundle` 与 Godot 自包含 `.glb`（支持 MaterialX / ShaderGraph 贴图烘焙、EXR 天空球及中文路径自动 ASCII 中转），并支持仅导出 Godot 端（`--target godot`）。
- **AI 辅助建模与自动质检**：配合规范文档与 Blender 无头导出脚本，可让 AI 从零生成符合米制、Y-Up、原点出生区要求的室内外世界，并通过 `inspect_world.py` 自动完成面数预算（推荐 ≤ 5 万面 / 警戒 10 万面）、包围盒尺寸、ShaderGraph 与双端配对质检。

### 4. 零证书端到端加密与 VRM 资产治理
- **默认端到端加密**：客户端握手采用 X25519 ECDH 密钥协商 + AES-256-GCM 加密，可选房间密码 HMAC 认证；聊天消息、3D 语音与 VRM / 世界模型均受加密保护，服务端磁盘仅保存密文。
- **VRM 缓存去重与清理**：支持 VRM 0.x / 1.0 资产按 Hash 秒传（`HEAD` 命中）、单文件大小限制、总容量 LRU 自动淘汰与 TTL 过期清理（默认 7 天）。

### 5. 多房间、座位系统与 XR 空间网格中继
- **房间与座位布局**：内置常驻公共大厅 `#0` 及自定义房间，支持 **圆环围坐（`Round`）** 与 **平行并排（`Side by side`）** 布局，进房自动分配空座并支持管理员动态切换布局与互授管理员权限。
- **实时 XR 空间同步**：中继 PICO 端扫描上传的 3D 语义房间网格（zlib 压缩 + 25 类语义标签，单房最高缓存 2048 块，串行快照回放与增量广播），让其他头显与 PC 玩家实时进入并漫游。
- **25 Hz 骨骼姿态与 3D 空间语音**：透传低延迟位置帧、标准 OSC 1.0 VMC 全身骨骼/表情帧（Go 边界自动完成跨端手性对齐）以及 16 kHz PCM16 空间语音帧。

### 6. 跨端核心后端与 AI Bot / MCP / ASR 网关
- **Godot 桌面端无头 Sidecar（`vrm-bridge`）**：为 Godot 客户端提供多服务器连接、端到端加密、本地内置开服、好友/私信持久化，以及本地 AI Bot 自动化网关。
- **AI Bot 与 MCP Server**：在 `127.0.0.1:25600`（Bearer Token 鉴权）提供 HTTP REST、事件 WebSocket 与内置 Streamable HTTP MCP Server（`POST /mcp`，14 个工具），支持接入外部大模型 Agent 与 `vrm-bot-bridge` 插件，并内置 Sherpa-ONNX 流式语音识别（ASR）托管。
- **PICO 移动端统一 AAR（`vrmclient.aar`）**：通过 `gomobile bind` 导出单一零 CGO Android AAR，为 PICO 客户端提供完整联机与本机开服能力。

---

## 快速开始

### 环境要求
- **Go `1.24+`**（纯 Go `CGO_ENABLED=0` 构建，无需安装 C 编译器；独立服务端运行本身不依赖 Python 或 PICO SDK）
- **Python 3 / Blender / `@picoxr/pico-cli`**（可选，仅在使用 `tools/world-toolkit` 制作或转换 3D 世界地图时需要，支持一键脚本或交由 AI 助手自动安装）

### 1. 构建并运行服务端（Windows PowerShell）

```powershell
$env:CGO_ENABLED = "0"

# 构建图形化服务端管理台（无控制台黑框）
go build -ldflags="-H=windowsgui" -o bin\server\vrm-server-ui.exe .\src\server\cmd\desktop

# 构建命令行无头服务端
go build -o bin\server\vrm-server.exe .\src\server\cmd\headless

# 运行无头服务端（默认监听 :25545，首次启动自动生成 config.json）
.\bin\server\vrm-server.exe
```

> **公网 / 异地部署提示**：公网联机推荐使用独立服务端（`vrm-server-ui` / `vrm-server`）配合 **路由器端口映射** 或 **FRP 内网穿透**（或直接部署至云服务器）。只需转发 **1 个 TCP 端口（默认 `25545`）** 即可承载全部 HTTP 与 WebSocket 流量（无需映射 UDP、无需 SSL 证书）；建议在公网开放时设置 `roomPassword` 防止陌生人进入。

### 2. 构建跨端配套产物

```powershell
# 构建 Godot 桌面端无头 Sidecar（自动同步至 VRMLanGodot/bin/vrm-bridge.exe）
.\scripts\build-bridge.ps1

# 构建 PICO / Android 移动端 AAR（需已安装 Android NDK 与 gomobile）
.\scripts\build-android.ps1
```

### 3. 制作或转换 GoXRealm 3D 世界（`tools/world-toolkit`）

既可以直接把 `tools/world-toolkit/` 交给 AI 助手按 [tools/world-toolkit/README.md](tools/world-toolkit/README.md) 中的提示词自动操作，也可以手动命令行执行：

```powershell
Set-Location tools\world-toolkit

# 1) 环境体检（检查 Python / usd-core / pico-cli / Spatial Editor / Blender）
python scripts/check_env.py

# 2) 一键安装转换环境（仅转 Godot .glb；加 -WithPico -InstallEditor 可同时安装官方 PICO CLI 与编辑器）
powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1

# 3) 一键构建双端地图（产出 <Name>.bundle + 同名 <Name>.glb + world_report.json）
python scripts/build_world.py "D:\Models\MyScene.usdz" --out-dir "D:\Worlds\MyScene" --name MyScene

# 4) 产物双端质检
python scripts/inspect_world.py "D:\Worlds\MyScene\MyScene.bundle"
```

### 4. 运行 Go 单元测试与集成测试

```powershell
$env:CGO_ENABLED = "0"
go test -count=1 ./...
```

---

## 常用服务端配置（`config.json`）

首次启动自动生成，也可在 `vrm-server-ui` 界面内直接修改保存：

| 字段 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `serverName` | `"GoXRealm Server"` | 局域网发现与大厅展示的服务器名称 |
| `listenAddr` | `":25545"` | 单端口监听地址（HTTP + WebSocket + UDP 发现） |
| `maxPlayers` | `7` | 单个房间默认最大在线人数 |
| `defaultRoomLayout` | `0` | 默认座位布局（`0` = Round 圆环，`1` = Side by side 并排） |
| `roomPassword` | `""` | 可选房间密码（留空不设密码，仍自动开启 ECDH 加密） |
| `adminUuids` | `[]` | 管理员玩家 UUID 列表（也可在管理台在线列表一键切换） |
| `avatarCacheDir` | `"./cache/avatars"` | VRM 密文缓存目录 |
| `maxAvatarBytes` / `maxCacheBytes` | `100 MB` / `2 GB` | 单文件上限与总缓存 LRU 上限 |
| `avatarCacheTtlDays` | `7` | 闲置缓存自动过期天数（`0` 表示不过期） |
| `enableLanDiscovery` | `true` | 是否开启同端口 UDP 局域网自动发现 |
| `tlsCertFile` / `tlsKeyFile` | `""` | 可选外部 TLS 证书与私钥路径 |

> 注：原基于 MyGo WebUI + Three.js 的旧桌面端（`src/client/cmd/desktop`、`src/client/cmd/bot`）已归档，当前桌面端与 AI Bot 客户端请使用独立的 **[Godot 4.7.2 客户端（GoXRealmGodot）](https://github.com/CashewTeam/GoXRealmGodot)**。

---

## 进阶与开发者文档

- **[面向 Agent 的世界制作与转换工具包 (`tools/world-toolkit/README.md`)](tools/world-toolkit/README.md)**：AI 助手话术、一键装环境、多格式转 `.bundle`/`.glb` 与自动质检指南（含 [AGENTS.md](tools/world-toolkit/AGENTS.md) 与 [SKILL.md](tools/world-toolkit/SKILL.md)）。
- **[功能模块与产物说明 (`docs/modules.md`)](docs/modules.md)**：服务端、USD 世界托管、Agent 世界工具包、Go Sidecar、AI Bot/MCP/ASR 网关及移动端 AAR 的完整模块清单。
- **[系统架构设计 (`docs/architecture.md`)](docs/architecture.md)**：整体架构与核心数据流设计。
- **[通信协议规范 (`docs/protocol.md`)](docs/protocol.md)**：单端口信令、二进制帧、加密握手与 VMC/XR 同步协议细节。
- **[Windows 开发环境说明 (`docs/Windows开发环境.md`)](docs/Windows开发环境.md)**：本地 Go / Android / Godot 联调环境配置指南。
- **[Godot 跨平台客户端开发计划 (`docs/godot-dev-plan.md`)](docs/godot-dev-plan.md)**：Godot 前端与 Go Sidecar 协作架构说明。
- **[DSH Bot 桥接插件说明 (`vrm-bot-bridge/docs/DETAIL.zh.md`)](vrm-bot-bridge/docs/DETAIL.zh.md)**：`@local/vrm-bot-bridge` 安装与聊天/ASR/MCP 联调指南。
