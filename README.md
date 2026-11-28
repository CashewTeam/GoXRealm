# VRMLanServer

轻量级、纯 Go 驱动的局域网 / 自托管 VRM 多人联机服务端与桌面客户端（类 Minecraft 单端口开服体验）。

仅需开放 **1 个端口（默认 `25545`）**，无需域名与 SSL 证书，开箱支持 **VRM 0.x / 1.0 模型分发与收敛加密缓存、VRMA 骨骼动画、标准 VMC/OSC 姿态同步、3D 空间语音与口型同步、多房间联机与局域网自动发现**。

---

## 核心功能

### 服务端（纯 Go、`CGO_ENABLED=0`）
- **单端口统一网关（默认 `:25545`）**：HTTP REST + WebSocket 复用同一 TCP 端口，可选同端口 UDP 局域网自动发现与可选 TLS（`HTTPS/WSS`）。
- **多种运行形态**：
  - **桌面管理端 (`vrm-server-ui.exe`)**：基于 MyGo Native UI 的原生 GPU 渲染管理台（无控制台黑框），支持一键启停/重启、局域网地址快捷复制、房间与在线玩家监控、可视化配置编辑、实时包速率/带宽监控、分级日志过滤与一键清理闲置缓存。
  - **无头命令行端 (`vrm-server.exe`)**：适合 Linux/Windows 服务器或后台常驻部署。
  - **移动端嵌入包 (`src/server/mobile`)**：纯 Go 零 CGO，符合 `gomobile bind` 约束，可供 Android / PICO 客户端内嵌开房。
- **零证书端到端加密**：内置 X25519 ECDH 密钥交换 + 可选房间密码 HMAC 认证 + AES-256-GCM，自动保护聊天、3D 语音与 VRM 模型；服务端硬盘仅保存密文。
- **高效 VRM 缓存治理**：基于收敛加密实现跨重连、跨房间、跨服务端重启 100% 命中 `HEAD` 秒传；支持单文件上限、总容量 LRU 自动淘汰、TTL 过期自动清理（默认 7 天）与 UI 一键清理闲置缓存。
- **多房间与 UUID 玩家识别**：内置常驻公共大厅 `#0`，支持动态创建/切换自定义房间（空房自动回收）；以客户端持久化 UUID 唯一标识玩家，同 UUID 重复登录自动顶掉旧会话。

### 桌面客户端（MyGo WebUI + Three.js + `@pixiv/three-vrm`）
- **多玩家档案自动保存**：启动页支持下拉选择已有配置（按昵称展示）、新建/二次确认删除配置、修改昵称/服务器地址/独立端口号与预选 VRM 模型均自动保存至 `client_config.json`，进房自动恢复上次模型。
- **局域网一键扫描**：登录页点击「扫描」按当前端口探测局域网在线服务端，点击结果自动填入 IP 与端口。
- **VRM 0.x / 1.0 渲染与完整姿态同步**：
  - 自动适配 VRM 0.x 与 VRM 1.0 骨骼朝向，并自动修复部分 VRM 0.x 模型多子网格或空绑定导致的形态键失效问题。
  - **固定 60 Hz SpringBone 动态骨物理**（带高刷屏渲染帧插值与重叠关节去重），在不同刷新率显示器下保持一致自然的物理摆动。
  - 支持导入 `.vrma` 骨骼动画（播放/暂停/停止），无动画时提供程序化待机/行走与自动眨眼，以 25 Hz 打包标准 **OSC 1.0 VMC** 帧实时同步骨骼与全部表情。
- **游戏式视角控制**：点击 3D 画面锁定鼠标自由转视角（`ESC` 释放），按 `F5` 在第一人称 / 第三人称间切换（第一人称自动隐藏本地模型头部且镜头稳定不随呼吸晃动）。
- **3D 空间语音、口型与聊天**：
  - 支持麦克风设备选择与热切换、自由麦（VAD 可调阈值）/ 按键说话（按住 `V`）/ 静音 / 耳返自测。
  - 远端语音绑定 3D HRTF `PositionalAudio`，实时驱动角色 `aa` 口型与头顶说话指示灯；支持房间文本聊天与角色头顶 3D 聊天气泡。
- **表情组与音频口型调试面板**：默认隐藏，点击「表情组 / 口型调试」展开，可实时查看麦克风采集状态/RMS/VAD 尾音/口型权重，并手动拖动角色全部预设与自定义表情滑条（实时同步至远端）。

---

## 组件一览

| 产物 / 目录 | 说明 |
| :--- | :--- |
| `bin/server/vrm-server-ui.exe` (`src/server/cmd/desktop`) | 服务端桌面管理端（MyGo Native UI，无黑框） |
| `bin/server/vrm-server.exe` (`src/server/cmd/headless`) | 服务端无头命令行版 |
| `bin/client/vrm-client-desktop.exe` (`src/client/desktop`) | 桌面 3D 联机客户端（MyGo WebUI + Three.js，内置快速开房服务端，无黑框） |
| `bin/client/vrm-bot.exe` (`src/client/headless`) | 无头 AI / 联机压测机器人（复用 `src/client/core`） |
| `src/server/mobile` | Android / PICO `gomobile` 嵌入式服务端外观包 |

---

## 快速开始

### 环境要求
- **Go** `1.22+`（纯 Go `CGO_ENABLED=0` 构建，无需安装 C 编译器）
- **Bun** `1.x`（或 Node.js `20+`，用于构建客户端前端）
- **Windows WebView2 Runtime**（Windows 10/11 通常已预装，供桌面客户端运行）

### 1. 安装前端依赖并一键构建全部可执行文件（Windows PowerShell）

```powershell
# 首次构建需安装前端依赖
Push-Location src\client\desktop\frontend
bun install
Pop-Location

# 一键构建前端与全部 4 个 Go 可执行文件（分目录输出至 bin/server/ 与 bin/client/）
.\scripts\build.ps1
```

### 2. 启动服务端与客户端
1. **启动服务端**（可选：也可直接在客户端登录页启动内置服务端）：双击 `bin\server\vrm-server-ui.exe`（或命令行运行 `.\bin\server\vrm-server.exe`），默认监听 `:25545`，首次启动自动生成 `config.json`。
2. **启动客户端**：双击 `bin\client\vrm-client-desktop.exe`（支持本地多开测试），选择或新建玩家配置，输入服务器 IP（默认 `127.0.0.1`）与端口（默认 `25545`）或点击「扫描」，点击连接进入大厅。
3. **可选启动测试机器人**：
   ```powershell
   .\bin\client\vrm-bot.exe -server 127.0.0.1:25545 -bots 2 -name Bot
   ```

---

## 客户端快捷键与操作

| 按键 / 操作 | 功能 |
| :--- | :--- |
| `W` `A` `S` `D` / 方向键 | 移动 |
| `Shift` | 疾跑 |
| `Space` | 跳跃 |
| 左键点击 3D 画面 | 锁定鼠标自由旋转视角（Pointer Lock） |
| `ESC` | 释放鼠标指针 |
| 右键拖拽 / 滚轮 | 未锁定时旋转视角 / 第三人称缩放视距 |
| `F5` | 切换第三人称 / 第一人称视角 |
| 按住 `V` | 按键说话模式（PTT）下发言 |
| 右侧「表情组 / 口型调试」 | 打开/关闭表情滑条与音频口型实时调试面板 |

---

## 配置文件说明

### 服务端 `config.json`（首次启动自动生成）
| 字段 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `serverName` | `"VRMLanServer"` | 服务器显示名称 |
| `listenAddr` | `":25545"` | 单端口监听地址（服务端 UI 中直接输入端口号） |
| `maxPlayers` | `32` | 单房间最大在线人数 |
| `roomPassword` | `""` | 可选房间密码（留空不校验密码，仍自动启用 ECDH 加密） |
| `avatarCacheDir` | `"./cache/avatars"` | VRM 密文缓存目录 |
| `maxAvatarBytes` | `104857600` (100 MB) | 单个 VRM 文件大小上限 |
| `maxCacheBytes` | `2147483648` (2 GB) | 服务端总缓存上限（超限自动 LRU 淘汰） |
| `avatarCacheTtlDays` | `7` | 闲置缓存自动过期天数（`0` 表示不过期） |
| `voiceMaxDistance` | `0` | 语音最大传播距离（米，`0` 表示房间内不限制） |
| `heartbeatTimeoutSec` | `15` | 心跳超时时间（秒） |
| `enableLanDiscovery` | `true` | 是否开启同端口 UDP 局域网自动发现 |
| `tlsCertFile` / `tlsKeyFile` | `""` | 可选外部 TLS 证书与私钥路径 |

### 客户端 `client_config.json`（首次启动自动生成）
- 保存多份玩家档案（`activeUuid` + `profiles[]`），包含玩家 `uuid`、昵称 `name`、上次服务器 `lastServerAddr`、已保存模型的明文哈希 `avatarPlainHash` 与文件名 `avatarFileName`；所有修改实时防抖自动保存，明文模型去重缓存在 `./cache/client_avatars/`。

---

## 运行测试

```powershell
# Go 全量单元测试与端到端联机集成测试
$env:CGO_ENABLED = "0"
go test ./...

# 前端单元测试（OSC/VMC 与 PCM16 音频编解码）
Push-Location src\client\desktop\frontend
bun test
Pop-Location
```

---

## 相关文档

- [系统架构设计 (docs/architecture.md)](docs/architecture.md)
- [通信协议规范 (docs/protocol.md)](docs/protocol.md)
- [下一阶段开发计划 v2.0 (docs/dev-plan.md)](docs/dev-plan.md)
- [第一阶段开发计划归档 (docs/archive/dev-plan.md)](docs/archive/dev-plan.md)
