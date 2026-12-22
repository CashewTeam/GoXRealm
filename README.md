<h1 align="center">GoXRealm</h1>

<p align="center">
  <img src="docs/images/cover.jpg" alt="GoXRealm Cover" width="100%" />
</p>

**GoXRealm** 是一款面向 **PICO OS 6 空间计算设备**、**Meta Quest 一体机**、**PC 桌面 / PCVR** 与 **AI Bot** 的跨平台 VRM 虚拟形象与混合现实（MR / XR / USD 世界）局域网 / 自托管多人联机应用生态。

你可以使用自己的自建服务器，和好友在真实透视空间、共享扫描房间或 3D 虚拟世界中以自定义 VRM 形象实时相聚、空间语音聊天，甚至邀请大模型 AI 角色一起进房互动。

---

## 下载与生态仓库

| 组件 | 形态与获取方式 | 说明 |
| :--- | :--- | :--- |
| **GoXRealm PICO 客户端** | 请前往 PICO Vibe Lab 下载 | 专为 PICO OS 6 打造的原生 Spatial 客户端，支持 VRM、多模态动捕、扫描共享空间与原生 USD 世界 |
| **GoXRealm Server（独立服务端）** | 本开源仓库 · 详见 [`README.server.md`](README.server.md) | 纯 Go 单端口服务端（含图形管理台 `vrm-server-ui` 与无头版 `vrm-server`），托管房间、加密缓存与自定义 3D 世界 |
| **GoXRealm Godot 客户端** | 独立开源仓库：[CashewTeam/GoXRealmGodot](https://github.com/CashewTeam/GoXRealmGodot) | 基于 Godot 4.7.2 的 PC/Mac 桌面 / PCVR / Meta Quest / AI Bot 客户端。Quest 的 [Go 桥接和联机测试](src/client/questbridge/) 在本仓库维护 |
| **World Toolkit（世界制作工具包）** | 本仓库 [`tools/world-toolkit/`](tools/world-toolkit/README.md) | 面向 AI Agent 与命令行的 3D 世界制作、多格式转双端地图（`.bundle` + `.glb`）与质检工具包 |

---

## PICO 端核心功能

### 1. 原生 VRM 0.x / 1.0 虚拟形象与物理表现
- **本地模型库自由导入**：通过系统文件选择器直接导入 `.vrm` 模型，支持多角色档案快切。
- **材质与动态骨骼物理**：内置卡通渲染（Cel）与 PBR 材质模板，支持 **SpringBone 动态骨骼**（发丝、衣摆自然摆动，可独立开关），进房后自动加密同步形象并展示下载/加载进度。

### 2. 多模态动捕与自然交互
- **裸手十指 + 手柄无缝切换**：优先采用 PICO 裸手十指追踪，自动衔接手柄追踪；手部或手柄丢追时，双臂平滑回落至身体两侧，不僵直悬空。
- **自动走路步态与姿态校准**：支持自动站/坐、站姿蹲伏、锁定坐姿切换及一键站姿/坐姿高度校准；无全身追踪时在真实房间走动可自动触发自然步态动画。
- **全身追踪与面部捕捉（可选开关）**：支持接入 PICO 全身追踪（FBT）与面部表情/眼球注视同步（支持中立表情校准），并可在主设置页与腕上菜单随时开关。

### 3. 三种空间世界形态
- **透视混合空间（Mixed）**：在真实房间中与好友围坐或并排共处，支持空间原点校准、`WorldAnchor` 持久化锚定与转盘微调。
- **实时共享 XR 扫描空间**：房主接管房间世界时按需开启空间网格扫描，实时将真实房间共享给同房好友；访客可在 **沉浸（Progressive）** 或 **透视（Mixed）** 模式间自由选择。
- **原生 USD / `.bundle` 3D 世界**：加入服务端托管的虚拟场景房间，自动下载解密并加载 3D 世界模型，支持地面与楼梯可行走碰撞。

### 4. 四分页主窗口、抬腕控制台与沉浸漫游
- **四分页空间主窗口**：提供 `世界 / 角色 / 社交 / 设置` 清晰导航，首次启动自动进入权限引导页，逐项完成空间感知、裸手、麦克风等授权后进入首页大厅。
- **左手抬腕控制台（Watch UI）**：进房后抬起左手即可呼出，包含 **世界 / 动捕 / 语音 / 座位** 四大快控页、顶部即时聊天输入框、消息 HUD 开关与一键 VST 空间拍照。
- **沉浸漫游与头显本机开服**：Progressive 模式下支持左手手势/摇杆平滑移动、右手转向与抛物线瞬移；无需电脑也可直接在头显「设置 → 内置服务端」一键开房。

---

## 多端共享能力（PICO · Quest · PC/Mac 桌面 · PCVR · AI Bot）

- **全平台实时同房**：PICO 和 Quest 头显、Godot 桌面端 / PCVR 与 AI Bot 共用同一房间协议，实时同步 VRM 形象、25 Hz 骨骼/表情与头顶聊天气泡。
- **跨端一致的世界体验**：PICO 扫描上传的房间网格自动同步至 Godot 端生成 Jolt 物理碰撞（支持楼梯、防穿模并允许穿门穿窗）；服务端托管的自定义世界自动为 PICO 下发 `.bundle`/`.usdz`、为 Godot 下发同名 `.glb`。
- **零证书端到端加密**：免配置域名和 HTTPS 证书，默认采用 **X25519 + AES-256-GCM** 端到端加密，可选房间密码保护，服务端磁盘仅存密文。
- **3D 空间语音与社交通信**：16 kHz 语音采集（VAD 自动检测 / 按键说话 / 闭麦），远端语音绑定在角色 3D 头部位置随距离与方位发声；支持局域网自动发现、多服务器收藏、好友列表、1v1 私信以及 10 秒自动淡出的左下角透明消息 HUD。
- **多人座位系统**：支持 **圆环围坐（`Round`）** 与 **平行并排（`Side by side`）** 布局、地面空座指引、点击换座与管理员授权。

---

## 开服指南

服务端管理台的「名称审核」支持自定义黑白名单，也可以编辑 `config.json` 同目录下的 `moderation.json` 热更新。详见[离线名称审核](README.server.md#离线名称审核)。


根据使用场景任选以下三种方式之一（默认统一使用单端口 `:25545`，局域网内客户端可自动发现，跨网只需映射这 1 个 TCP 端口）：

### 方式 1：客户端内置一键开服（最简单，免部署）
适合好友同局域网快速聚会（2~7 人）：
- **PICO 端**：进入「设置 → 内置服务端」，点击启动即可展示本机局域网 IPv4，同网好友扫描或输入 IP 即可加入。
- **Godot 端**：在大厅左侧「本地服务器」卡片或「设置 → 本地内置服务端」点击启动并加入本机。
- 房主自动拥有管理员权限，可直接调整座位布局、接管共享 XR 空间或为好友授管理权。

### 方式 2：独立服务端图形管理台（推荐，支持托管 USD / GLB 世界）
适合长期稳定开房，或希望托管多个自定义 3D 世界房间：
1. 从本仓库 [Releases](https://github.com/CashewTeam/GoXRealm/releases) 下载服务端压缩包（或按 [`README.server.md`](README.server.md) 自行编译），运行 **`vrm-server-ui.exe`**。
2. 首次启动自动生成 `config.json` 并开始监听 `:25545`，界面顶部可直接一键复制局域网连接地址。
3. 在「房间管理」中可新建持久化房间，设置房间名、人数上限、自定义封面图、`.bundle`/`.usdz`/`.glb` 世界文件路径以及绕世界原点的 X / Y / Z 旋转矫正角度。

### 方式 3：无头命令行服务端（适合 Windows / Linux 服务器）
```powershell
# 运行命令行无头服务端（默认监听 :25545，首次启动自动生成 config.json）
.\vrm-server.exe
```

### 公网 / 异地联机说明
如需与异地好友通过公网联机，**推荐使用独立服务端（`vrm-server-ui` 或 `vrm-server`）配合路由器端口映射或 FRP 内网穿透**。服务端所有核心通信（HTTP 资产下载 + WebSocket 实时同步与语音）仅复用 **1 个 TCP 端口（默认 `25545`）**，无需映射 UDP，也无需域名与 SSL 证书：
- **有公网 IP（路由器端口映射）**：在路由器将外部 TCP 端口转发至运行服务端的内网设备 `:25545`，并在本机防火墙放行该 TCP 端口；好友在客户端输入 `公网IP`（或 DDNS 域名）与对应端口即可连接。
- **无公网 IP（FRP 内网穿透）**：使用 `frpc` 添加一条 `type = "tcp"` 隧道，将本机 `127.0.0.1:25545` 映射至中转服务器的公网端口；好友填写中转服务器地址与映射端口即可直连（亦可使用具备 TCP 转发能力的同类内网穿透工具，或直接将 `vrm-server` 部署在云服务器上）。
- **公网安全建议**：开放公网连接时建议在服务端管理台或 `config.json` 中设置 **`roomPassword`（房间密码）**；房间通讯默认已开启 **X25519 + AES-256-GCM 端到端加密**，如有需要也可选配 `tlsCertFile` / `tlsKeyFile` 启用 TLS。

> 完整编译命令、`config.json` 字段说明、多端配套构建脚本与模块结构请查阅：[**服务端详细文档 (`README.server.md`)**](README.server.md)。

---

## 3D 世界制作指南（面向 AI Agent / `tools/world-toolkit`）

独立服务端只负责世界加载、加密缓存与分发，不强耦合 Python 或 PICO SDK。所有地图制作、格式转换与质检都集中在 **[`tools/world-toolkit/`](tools/world-toolkit/README.md)**（发布版服务端压缩包也会一并附带，在管理台可直接点击快捷按钮打开该目录）。

### 推荐方式：直接交给 AI 助手制作或转换
工具包内置标准 Agent 操作手册 [`AGENTS.md`](tools/world-toolkit/AGENTS.md) 与 Skill [`SKILL.md`](tools/world-toolkit/SKILL.md)（`goxrealm-world-toolkit`）。用 **Antigravity / Claude Code / Cursor / Codex** 等任意 AI 助手打开 `tools/world-toolkit/`，直接发送需求即可：
- **一键装环境**：让 AI 阅读 `AGENTS.md` 和 `docs/01-env-setup.md`，自动体检并安装 Python 转换环境（`usd-core`）及官方 `@picoxr/pico-cli` / PICO Spatial Editor。
- **已有模型转双端世界**：支持将 `.usdz` / `.usd` / `.fbx` / `.obj` / `.blend` / `.glb` 自动转换为 PICO `.bundle` + 同名 Godot `.glb`。
- **AI 配合 Blender 从零建图**：按 `docs/02-world-spec.md`（米制单位、Y-Up、网格物体与贴图使用英文命名、原点留出座位活动区、面数预算控制）自动生成室内外场景并导出双端产物。
- **仅给 PC 端用**：支持 `--target godot` 仅导出或质检 `.glb`。

### 命令行手动使用示例
```powershell
Set-Location tools\world-toolkit

# 1. 环境体检
python scripts/check_env.py

# 2. 一键安装环境（加 -WithPico -InstallEditor 可同时安装官方 PICO CLI 与编辑器）
powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1

# 3. 一键转换双端世界（输出 <Name>.bundle + 同名 <Name>.glb + world_report.json）
python scripts/build_world.py "D:\Models\MyScene.usdz" --out-dir "D:\Worlds\MyScene" --name MyScene

# 4. 产物双端质检（面数预算 / 包围盒 / ShaderGraph / 双端配对）
python scripts/inspect_world.py "D:\Worlds\MyScene\MyScene.bundle"
```
完成后将生成的 `.bundle`（同目录下放同名 `.glb`，服务端会自动配对）在服务端管理台新建房间即可。详见 [`tools/world-toolkit/README.md`](tools/world-toolkit/README.md)。

---

## AI Bot 托管指南

通过 **[GoXRealm Godot 客户端](https://github.com/CashewTeam/GoXRealmGodot)** 的 Bot 模式，可以让大模型 Agent 化身自定义 VRM 角色进房，与 PICO 和 PC 好友聊天、语音互动、自由走动、做表情与播放 `.vrma` 动作。

### 1. 启动 AI Bot 模式
- **图形界面开启**：在 Godot 客户端「设置」中开启 Bot 模式；
- **命令行独立双开**（与普通客户端配置文件隔离，互不冲突）：
  ```powershell
  & "Godot_v4.7.2-stable_win64.exe" --path "<VRMLanGodot目录>" -- `
    --bot --server "127.0.0.1:25545" --room 0
  ```
- 进房后顶部提供一键 **「人工接管」**，右下角内置可折叠的 **Sherpa-ONNX 离线流式语音识别（ASR）监视器**（支持在设置页一键下载双语流式模型），默认开启本地静音与低功耗节能渲染。

### 2. 接入大模型 Agent（MCP / 插件 / Python）
启动 Bot 模式后，本地回环地址 **`http://127.0.0.1:25600`**（使用 `bot_config.json` 中自动生成的 `Bearer Token` 鉴权）会同时提供 REST API、增量事件 WebSocket 与内置 **Streamable HTTP MCP Server（`POST /mcp`）**，提供 **14 个开箱即用的工具**：
- **感知**：`vrm_bot_get_state`、`vrm_bot_get_world_semantics`（读取 XR 房间家具/门窗/墙体语义）、`vrm_bot_get_vision`（离屏纯净 3D 截图 + 可见玩家列表）、`vrm_bot_get_photos`、`vrm_bot_poll_events`
- **行动与表达**：`vrm_bot_session`、`vrm_bot_seat`、`vrm_bot_set_avatar`、`vrm_bot_move`（2.5D A\* 寻路/跟随/注视）、`vrm_bot_action`、`vrm_bot_expression`、`vrm_bot_vrma`、`vrm_bot_send_chat`、`vrm_bot_voice`

三种常见接入方式：
1. **任意 MCP 客户端**：在 Godot Bot 设置弹窗点击 **「一键复制 MCP 配置 JSON」** 粘贴即可接入。
2. **DSH（DeepSeek Harness）实时对话插件**：安装本仓库 [`vrm-bot-bridge/`](vrm-bot-bridge/docs/DETAIL.zh.md) 插件，自动将房间聊天与流式语音 ASR 实时推送给 Agent 会话并挂载 `vrm-bot` MCP 工具。
3. **Python 零依赖示例**：Bot 进房后直接运行：
   ```powershell
   python examples/bot_agent_demo.py
   ```

---

## 文档导航

- [**GoXRealm Server 详细文档 (`README.server.md`)**](README.server.md) — 独立服务端编译、部署、配置表与跨端产物构建
- [**GoXRealm Godot 客户端仓库 (`CashewTeam/GoXRealmGodot`)**](https://github.com/CashewTeam/GoXRealmGodot) — PC 桌面端、PCVR 与 AI Bot 客户端
- [**3D 世界制作与转换工具包 (`tools/world-toolkit/README.md`)**](tools/world-toolkit/README.md) — 面向 AI Agent 与命令行的地图制作、转换与质检指南
- [**服务端模块与组件说明 (`docs/modules.md`)**](docs/modules.md) — Go 核心、USD 托管、Sidecar、Bot 网关与移动 AAR 拆解
- [**系统架构设计 (`docs/architecture.md`)**](docs/architecture.md) · [**通信协议规范 (`docs/protocol.md`)**](docs/protocol.md) · [**Windows 开发环境说明 (`docs/Windows开发环境.md`)**](docs/Windows开发环境.md)
- [**DSH Bot 桥接插件说明 (`vrm-bot-bridge/docs/DETAIL.zh.md`)**](vrm-bot-bridge/docs/DETAIL.zh.md)
