# VRM 联机服务端与客户端 — 第二阶段开发计划归档（v2.0）

> 配合文档：[项目说明 (README)](../../README.md) | [系统架构设计](../architecture.md) | [通信协议规范](../protocol.md) | [第一阶段归档计划](dev-plan.md)
> 状态：**已全部完成并归档**（`[x]` 已完成）

---

## 1. 阶段总览

本阶段围绕 **单客户端开房闭环**、**类 Minecraft 服务器大厅体验**、**独立 VRM 模型资产库** 以及 **面向 XR/多人分享的标准化座位空间系统** 四大目标推进，并已完成后续 HUD 与数据驱动角色动画体验优化：

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 6** | 构建目录分离 + 客户端内置服务端 + 零重复缓存 | `bin/server/` 与 `bin/client/` 分离；客户端进程内集成可启停内置服务端；内置服务端直接索引复用客户端明文/模型库，避免磁盘双份缓存 | `[x]` 已完成 |
| **Phase 7** | 客户端 VRM 模型库管理 | `client_config.json` 扩展独立模型库；支持原生选择添加（路径引用不搬家）、修改别名、仅从列表移除（绝不删除本地原文件）及缺失检测 | `[x]` 已完成 |
| **Phase 8** | Minecraft 风格服务器管理主页与独立角色配置 | 启动默认进入「服务器列表 + LAN 发现 + 内置服务端控制」主页；顶部支持玩家档案快切，通过独立页面管理角色配置 | `[x]` 已完成 |
| **Phase 9** | 服务端与客户端座位系统（`Round` / `Side by side`） | 房间新增布局类型 `0 (Round)` / `1 (Side by side)`，按规范几何排列分配 `SeatIndex`（默认上限 7 人），支持控制初始位/视角、`R` 键重置、空位调整与管理员权限控制 | `[x]` 已完成 |
| **补充优化** | HUD 交互、视角持久化与数据驱动角色动画 | 隐藏式 ESC 菜单与 Tab 玩家列表、0ms 即时操作态、`cameraMode` 自动保存、`characterAnimations.json` 数据驱动动画与蹲/趴/跳状态 | `[x]` 已完成 |

---

## 2. 详细设计方案与任务清单

### Phase 6：构建目录分离 + 客户端内置服务端 + 零重复缓存

#### 6.1 构建产物目录分离（`scripts/build.ps1`）
将纯服务端与客户端运行目录彻底拆开，避免双方在同目录混用 `config.json` 和 `cache/`，方便本地独立启动与联合调试：

```text
bin/
├── server/                     # 独立纯服务端运行目录（独立 config.json 与 cache/avatars/）
│   ├── vrm-server-ui.exe       # MyGo Native UI 服务端管理端（-ldflags="-H=windowsgui"）
│   └── vrm-server.exe          # Headless CLI 服务端
└── client/                     # 客户端运行目录（独立 client_config.json 与 cache/）
    ├── vrm-client-desktop.exe  # MyGo WebUI 桌面客户端（-ldflags="-H=windowsgui"）
    └── vrm-bot.exe             # Headless AI / 压测机器人
```

- **任务项**
  - [x] 修改 `scripts/build.ps1` 输出到 `bin/server/` 与 `bin/client/`，同步更新 `README.md` 与测试运行说明中的路径。

#### 6.2 客户端内置服务端集成（`src/client/desktop/embedded_server.go` + `bridge.go`）
在桌面客户端进程内直接复用 `src/server/core` 与 `src/server/transport`（无需拉起外部子进程），让房主无需再单独打开服务端即可一键开房：

- **持久化配置扩展（`client_config.json` -> `embeddedServer`）**：
  ```json
  "embeddedServer": {
    "serverName": "VRMLan Embedded",
    "port": 25545,
    "maxPlayers": 7,
    "defaultRoomLayout": 0,
    "roomPassword": "",
    "voiceMaxDistance": 0,
    "enableLanDiscovery": true,
    "avatarCacheTtlDays": 7
  }
  ```
- **Bridge HTTP 接口（`src/client/desktop/bridge.go`）**：
  - `GET /bridge/embedded-server/status`：返回运行状态、监听端口、局域网可连接地址列表、当前在线人数、当前配置、最近错误。
  - `POST /bridge/embedded-server/start`：保存并应用最新设置，启动内置 `core.Server` + `transport.Server`（自动将房主 UUID 设为管理员）。
  - `POST /bridge/embedded-server/stop`：优雅断开房客并停止内置服务端（应用退出 `bridge.Stop()` 时同步自动关闭）。
  - `PUT /bridge/embedded-server/config`：未启动或准备重启前保存配置。
- **任务项**
  - [x] 实现 `src/client/desktop/embedded_server.go`，封装内建 `core.Server` + `transport.Server` 生命周期与局域网 IP 枚举。
  - [x] 扩展 `localBridge` 路由、配置读写与关闭钩子。

#### 6.3 内置服务端与客户端缓存「零重复」机制（`AvatarStore` 索引复用）
在 `src/server/core/avatar_store.go` 增加可选接口 `LocalPlainAvatarProvider`：
1. **启动索引建立**：客户端模型库与 `cache/client_avatars/` 同步维护收敛加密 `blobHash -> localPlainPath` 索引。
2. **`HEAD /api/v1/avatars/{blobHash}` 零写入命中**：`AvatarStore.Has` 先查本地明文提供方，房主自己秒传跳过上传、不在内置服务端缓存目录重复落盘密文。
3. **`GET /api/v1/avatars/{blobHash}` 内存流式加密输出**：远端玩家请求下载时直接从明文流式收敛加密写出，磁盘仅保留 1 份原文件/明文。

- **任务项**
  - [x] 在 `src/shared/crypto` 提取 `ComputeConvergentBlobHashFromFile`。
  - [x] 在 `src/server/core/avatar_store.go` 引入 `LocalPlainAvatarProvider` 并适配 `transport/avatar_http.go`。
  - [x] 在 `src/client/desktop/embedded_server.go` 实现并注入该 Provider，补充集成/单元测试。

---

### Phase 7：客户端 VRM 模型库管理（添加 / 别名 / 移除不删文件）

#### 7.1 数据结构（`src/client/core/config.go` -> `client_config.json`）
- 新增 `SavedModel` 条目（`id`、`alias`、`fileName`、`sourcePath`、`plainHash`、`fileSize`、`addedAt`）。
- 仅记录磁盘原文件绝对路径 `sourcePath` 与明文哈希（不重复拷贝大文件）；从列表移除时绝不调用 `os.Remove` 删除用户原 `.vrm` 文件。
- **任务项**
  - [x] 扩展 `src/client/core/config.go` 模型库结构、去重校验与旧版配置平滑迁移。
  - [x] 在 `src/client/desktop` 实现原生 `.vrm` 多选文件框添加、`sourcePath` 直读上传与 Bridge 模型管理接口。
  - [x] 前端完成「模型库管理」弹窗及局内快速换装集成。

---

### Phase 8：Minecraft 风格服务器管理主页与独立角色配置

- 新增 `SavedServer` 与 `POST /bridge/servers/ping` 并发测速探活。
- 重构启动页为 **Home Hub**：顶部档案快切、独立「角色配置」与「模型库」弹窗、「内置服务端」快捷控制区、双分区「收藏服务器」与「局域网世界」列表、按需房间密码弹窗（经典 macOS 暗黑材质，零 `backdrop-filter`）。
- **任务项**
  - [x] 扩展 `src/client/core/config.go` 与 `src/client/desktop/bridge.go` 支持服务器列表持久化与并发 `health` Ping 探测。
  - [x] 完成新版 Minecraft 风格主页与所有交互模态框。

---

### Phase 9：服务端与客户端座位系统（`Round` / `Side by side` + 管理员权限 + 地面指引）

#### 9.1 房间布局与几何规范（`src/shared/protocol/seating.go`）
- **房间布局枚举 (`RoomLayoutType`)**：
  - `0` = `Round`（**默认**，圆环直径 `3.75 m`、半径 `1.875 m`；正北 12 点 `(0, 0, -1.875)` 保留为「屏占 Screen」焦点位；`#1~#7` 对称围坐且严格面向圆心）。
  - `1` = `Side by side`（平行并排，横向间距 `0.96 m`，每排最多 7 人，面向 `-Z` 屏占方向）。
- **座位与管理员信令**：
  - 默认房间上限设为 `7` 人。
  - 进房/切房下发最小空座 `seatIndex` 与 `spawnTransform`，客户端入场自动落座并对齐视线（$\text{camYaw} = \text{seatFaceYaw} + \pi$）。
  - 地面直接绘制放射状座位圆盘与旋转对齐的 `#1~#7` 序号贴花与「屏占 Screen」标记，支持点击空座切换（`seat_select` / `seat_updated`）与 `R` 键回座重置。
  - 房间座位排布（`room_layout_update`）限制仅**管理员**可修改：独立服务端配置 `adminUuids` 且 UI 支持一键设为/取消管理员（`player_role_updated`）；客户端内置服务端自动授予房主管理员权限。
- **任务项**
  - [x] 调整纯服务端与内置服务端默认 `MaxPlayers = 7`。
  - [x] 新增 `src/shared/protocol/seating.go` 及 Go / TS 双端几何单元测试。
  - [x] 扩展信令协议与服务端/前端管理员权限校验及广播。

---

### 后续体验优化补充（已落地：`113bfbf`、`f0aa47a`）

1. **隐藏式游戏 HUD 与过渡动画（`113bfbf`）**：
   - 平时仅保留左上角等宽灰色双行信息卡（第 1 行世界坐标 `Pos`、第 2 行在线人数与 Ping 延迟）与左下角聊天记录；去掉冗余加密绿标与独立左上重置按钮。
   - 按 **`Tab`** 显示房间在线玩家列表（含座位号、管理员标签、UUID 缩写与客户端类型）。
   - 按 **`ESC`** 展开管理菜单：顶部居中滑入房间名卡片与正下方「返回主页」按钮，右侧滑入房间管理 / 座位与布局 / VRM&VRMA / 语音面板及右下角操作指引，左下滑出聊天输入框；全部面板配备方向性位移渐显过渡（零 `backdrop-filter`）。
2. **视角模式持久化与 0ms 即时操作态（`113bfbf`）**：
   - 新增 `PUT /bridge/preferences` 将 `cameraMode`（`first` / `third`）自动保存至 `client_config.json` 与 `localStorage`，下次进房自动恢复。
   - 通过即时操作态 + `Escape` 松键后延后请求 Pointer Lock 修复 Chromium/WebView2 约 1.25 秒冷却延迟及按 ESC 重复进退问题，实现首次点击 / 按 ESC 后 **0ms 立即操控**。
3. **独立数据驱动角色动画引擎（`f0aa47a`）**：
   - 将程序化骨骼动画从代码硬编码抽离至 `src/client/desktop/frontend/src/vrm/animations/characterAnimations.json`、`types.ts` 与 `CharacterAnimator.ts`。
   - 细化双臂自然微屈与 30 根手指自然弯曲弧度（修正拇指内收方向）、细腻走/跑步态（减弱左右横摆）、`jumpStart` / `jumpAir` / `land` 三段跳跃、**`C` 键蹲下 / `Z` 键趴下** 姿态及动作状态切换间的 Smoothstep 四元数自动平滑过渡。
   - 第一人称蹲下或趴下时自动隐藏本地身体避免穿模挡视野，进入疾跑前倾状态时平滑前移第一人称相机位置。

---

## 3. 最终验收结果

- [x] `CGO_ENABLED=0 go test -count=1 ./...` 全量通过（`shared/crypto`、`shared/protocol`、`server/core`、`server/cmd/desktop`、`client/core`）。
- [x] `bunx tsc --noEmit` 与 `bun test` 全量通过（`9 pass, 0 fail`：Voice PCM16、Seating 几何、OSC/VMC、CharacterAnimator 状态机与手部弯曲/平滑过渡）。
- [x] `.\scripts\build.ps1` 构建输出 `bin/server/` 与 `bin/client/` 全部 4 个产物正常，已完成实机交互、视角、动画与多人联调验证。
