# VRM 联机服务端与客户端 — 第二阶段开发计划（v2.0）

> 配合文档：[项目说明 (README)](../README.md) | [系统架构设计](architecture.md) | [通信协议规范](protocol.md) | [第一阶段归档计划](archive/dev-plan.md)
> 状态图例：`[ ]` 待开始 · `[/]` 进行中 · `[x]` 已完成

---

## 1. 阶段总览

本阶段围绕 **单客户端开房闭环**、**类 Minecraft 服务器大厅体验**、**独立 VRM 模型资产库** 以及 **面向 XR/多人分享的标准化座位空间系统** 四大目标推进：

| 阶段 | 名称 | 核心目标 | 状态 |
| :--- | :--- | :--- | :---: |
| **Phase 6** | 构建目录分离 + 客户端内置服务端 + 零重复缓存 | `bin/server/` 与 `bin/client/` 分离；客户端进程内集成可启停内置服务端；内置服务端直接索引复用客户端明文/模型库，避免磁盘双份缓存 | `[x]` 已完成 |
| **Phase 7** | 客户端 VRM 模型库管理 | `client_config.json` 扩展独立模型库；支持原生选择添加（路径引用不搬家）、修改别名、仅从列表移除（绝不删除本地原文件）及缺失检测 | `[x]` 已完成 |
| **Phase 8** | Minecraft 风格服务器管理主页与独立角色配置 | 启动默认进入「服务器列表 + LAN 发现 + 内置服务端控制」主页；顶部支持玩家档案快切，通过独立页面管理角色配置 | `[x]` 已完成 |
| **Phase 9** | 服务端与客户端座位系统（`Round` / `Side by side`） | 房间新增布局类型 `0 (Round)` / `1 (Side by side)`，按规范几何排列分配 `SeatIndex`（默认上限 7 人），支持控制初始位/视角、`R` 键重置与空位调整 | `[x]` 已完成 |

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

- **持久化配置扩展（`client_config.json` -> `EmbeddedServerSettings`）**：
  ```json
  "embeddedServer": {
    "serverName": "我的 VRM 房间",
    "port": 25545,
    "maxPlayers": 32,
    "roomPassword": "",
    "defaultRoomLayout": 0,
    "enableLanDiscovery": true,
    "voiceMaxDistance": 0
  }
  ```
- **Bridge HTTP 接口（`src/client/desktop/bridge.go`）**：
  - `GET /bridge/embedded-server/status`：返回运行状态、监听端口、局域网可连接地址列表、当前在线人数、当前配置、最近错误。
  - `POST /bridge/embedded-server/start`：保存并应用最新设置，启动内置 `core.Server` + `transport.Server`。
  - `POST /bridge/embedded-server/stop`：优雅断开房客并停止内置服务端（应用退出 `bridge.Stop()` 时同步自动关闭）。
  - `PUT /bridge/embedded-server/config`：未启动或准备重启前保存配置。
- **任务项**
  - [x] 实现 `src/client/desktop/embedded_server.go`，封装内建 `core.Server` + `transport.Server` 生命周期与局域网 IP 枚举。
  - [x] 扩展 `localBridge` 路由、配置读写与关闭钩子。

#### 6.3 内置服务端与客户端缓存「零重复」机制（`AvatarStore` 索引复用）
**问题**：纯客户端保存明文 VRM（或模型库外部 `sourcePath` 引用），而服务端对网络暴露的是基于收敛加密的密文（按 `blobHash` 索引）。若内置服务端再单独落盘一份房主自己的密文，磁盘上就会同时存在「客户端明文 + 服务端密文」两份冗余文件。

**设计方案**：在 `src/server/core/avatar_store.go` 增加可选接口 `LocalPlainAvatarProvider`：
```go
type LocalPlainAvatarProvider interface {
    // 返回本地可按收敛加密直接提供服务的 blobHash -> 本地明文文件路径 映射
    LookupPlainPathByBlobHash(blobHash string) (plainPath string, ok bool)
    ContainsBlobHash(blobHash string) bool
}
```
1. **启动索引建立（不生成密文文件）**：
   - 客户端模型库与 `cache/client_avatars/` 每次登记或保存明文 VRM 时，同步计算并记录对应的收敛加密 `blobHash`（或内存中 `blobHash -> localPlainPath` 索引，无需额外写密文）。
2. **`HEAD /api/v1/avatars/{blobHash}` 零写入命中**：
   - `AvatarStore.Has(blobHash)` 先检查外部 `LocalPlainAvatarProvider`；若房主本机已有该模型明文，直接返回 `200 OK`，房主自己秒传跳过上传、**不在内置服务端 `cache/avatars/` 中重复落盘密文**。
3. **`GET /api/v1/avatars/{blobHash}` 内存流式加密输出**：
   - 当远端玩家请求下载该模型时，内置服务端按 `plainPath` 读取房主本地明文并在内存中按确定性 `(blobKey, blobNonce)` 收敛加密（AES-256-GCM 吞吐通常 > 1 GB/s），直接写入 HTTP 响应，磁盘依然只保留 1 份明文/原文件。
4. **仅远端陌生模型落盘，且房主下载解密后自动回迁索引（可选自动去重）**：
   - 只有远端玩家上传了房主本机不存在的模型时，内置服务端才将密文写入共享缓存；一旦房主客户端加载并按明文写入本地缓存，内置服务端检测到明文就绪即可安全回收磁盘上的对应密文副本，实现全生命周期**本地零重复缓存**。

- **任务项**
  - [x] 在 `src/shared/crypto` 提取轻量辅助函数 `ComputeConvergentBlobHashFromFile(path string) (plainHash, blobHash string, err error)`，流式计算明文哈希与密文哈希。
  - [x] 在 `src/server/core/avatar_store.go` 引入 `LocalPlainAvatarProvider` 与 `OpenStreamOrEncryptedReader(hash)` 抽象，并适配 `transport/avatar_http.go`。
  - [x] 在 `src/client/desktop/embedded_server.go` 实现并注入该 Provider；补充单元测试验证「同机房主上传秒传 + 内置服务端缓存目录下不产生多余 `.vrm` 密文 + 远端客户端仍可正常下载解密」。

---

### Phase 7：客户端 VRM 模型库管理（添加 / 别名 / 移除不删文件）

#### 7.1 数据结构（`src/client/core/config.go` -> `client_config.json`）
将原单薄的文件名记录升级为独立的 **模型库（`Models`）**：

```go
type SavedModel struct {
    ID        string `json:"id"`                   // 模型条目唯一 ID (UUIDv4)
    Alias     string `json:"alias"`                // 用户自定义显示别名（默认去除 .vrm 后缀的文件名）
    FileName  string `json:"fileName"`             // 原始文件名（如 Seed-san.vrm）
    SourcePath string `json:"sourcePath,omitempty"` // 用户磁盘上的原始绝对路径（优先直接读取，不复制文件）
    PlainHash string `json:"plainHash"`            // 明文 VRM SHA-256（用于秒传、收敛加密与完整性校验）
    FileSize  int64  `json:"fileSize,omitempty"`   // 文件字节数
    AddedAt   int64  `json:"addedAt,omitempty"`    // 添加时间戳
}
```
- **玩家档案关联**：`ClientProfile` 中保留 `AvatarPlainHash` / `AvatarFileName` 并新增可选 `AvatarModelID`，升级旧版 `client_config.json` 时自动将已有 `AvatarPlainHash` 迁移成模型库首条记录。
- **「不重复搬家」与「移除绝不删物理文件」约束**：
  - 点击「添加模型」通过 MyGo / Windows 原生文件对话框获取 `sourcePath`，仅流式计算哈希与记录元数据，**不复制大文件到缓存目录**（登录/换装上传时直接按 `sourcePath` 读取）。
  - 点击「从列表移除」只从 `client_config.json` 删除该 `SavedModel` 条目并同步解绑引用它的玩家默认模型设置，**绝对不调用 `os.Remove` 删除用户的原始 `.vrm` 文件**；若用户在外部移动或删除了原文件，UI 标红显示「原文件不存在」，支持重新定位或移除条目。

#### 7.2 Bridge API 与前端页面
- **Bridge API**：
  - `GET /bridge/models`：返回模型库列表（附带 `existsOnDisk` 布尔状态）。
  - `POST /bridge/models/pick`：弹出原生 `.vrm` 多选文件框，加入模型库并返回更新后列表。
  - `PUT /bridge/models/{id}`：修改模型 `alias` 别名或重新定位路径。
  - `DELETE /bridge/models/{id}`：仅从模型库中移除记录，不删除磁盘原文件。
  - `POST /bridge/models/{id}/apply`：局内一键换装或绑定到当前玩家档案。
- **前端界面**：
  - 独立 **「模型库管理」弹窗/页面**：网格或列表展示模型卡片（别名、原文件名、体积、`SHA-256` 缩写、文件状态标签），支持「+ 添加模型」「重命名别名」「移除（保留原文件）」。
  - 角色配置页与局内右上角模型面板均可直接从模型库一键选用/切换，也可保留临时导入单次测试。
- **任务项**
  - [x] 扩展 `src/client/core/config.go` 模型库结构、默认去重校验与旧版配置平滑迁移。
  - [x] 在 `src/client/desktop` 实现原生文件选择添加（验证是否需复用 MyGo dialog API 或系统原生选择方案）、`sourcePath` 直读上传与 Bridge 模型管理接口。
  - [x] 前端完成模型库管理页面及局内快速切换集成。

---

### Phase 8：Minecraft 风格服务器管理主页与独立角色配置

#### 8.1 服务器收藏数据结构（`client_config.json`）
```go
type SavedServer struct {
    ID        string `json:"id"`
    Name      string `json:"name"`               // 自定义服务器显示名称（如 "宿舍联机服"）
    Host      string `json:"host"`               // IP 或域名
    Port      int    `json:"port"`               // 端口号（默认 25545）
    LastSeen  int64  `json:"lastSeen,omitempty"`
    CreatedAt int64  `json:"createdAt,omitempty"`
}
```
- **Bridge API**：
  - `GET /bridge/servers`、`POST /bridge/servers`（添加）、`PUT /bridge/servers/{id}`（编辑）、`DELETE /bridge/servers/{id}`（移除）。
  - `POST /bridge/servers/ping`：并发请求目标服务器 `GET /api/v1/health` 测算 RTT、获取服务端名称、版本、在线人数、密码状态（避免 WebView CORS/超时阻塞）。

#### 8.2 全新客户端主页布局（仿 Minecraft 多人游戏大厅）
启动客户端后不再直接展示单个表单，而是进入 **主大厅界面（Home Hub）**：

1. **顶部快捷导航栏（Top Bar）**：
   - **当前身份快切胶囊**：直接展示当前玩家昵称 + 绑定模型别名，下拉即可**一步切换不同玩家档案**（自动同步 `activeUUID`）。
   - **「角色配置」按钮**：打开**独立的玩家档案管理弹窗/页面**（新建档案、修改昵称、查看 UUID、从模型库选定或清除模型、二次确认删除档案，全自动保存）。
   - **「模型库」按钮**：打开独立 VRM 模型管理页面。
   - **「内置服务端」控制区**：一键开启 / 停止内建服务端，旁置齿轮按钮修改内置服务配置（服务名、端口、密码、默认房间布局 `Round / Side by side`）；运行中显示状态绿点、可复制局域网 IP:端口 与 **「快速进入本机」** 按钮。
2. **主列表区（双分区布局，类 MC 多人游戏）**：
   - **已收藏服务器（Saved Servers）**：
     - 操作栏：「添加服务器」「直接连接（临时 IP+端口）」「刷新状态」。
     - 列表卡片：显示服务器自定义名称、地址 `host:port`、实时状态绿/红灯、在线人数（如 `4/32`）、延迟（如 `3 ms`）、🔒 密码标识；支持选中后点「加入服务器」或双击快速进入，以及「编辑」「删除（带二次确认）」。
   - **局域网世界（LAN Worlds）**：
     - 进入主页自动触发并支持手动刷新 UDP 局域网扫描，实时展示局域网内发现的所有服务器（包括其他主机客户端开启的内置服务端），支持「直接加入」或一键「收藏到列表」。
3. **密码按需弹窗**：点击带 🔒 锁图标的服务器时弹出房间密码输入模态框，验证通过直接进入 3D 世界；从世界点击「断开连接 / 返回主页」回到本大厅页。

- **任务项**
  - [x] 扩展 `src/client/core/config.go` 与 `src/client/desktop/bridge.go` 支持服务器列表持久化与并发 `health` Ping 探测。
  - [x] 重构 `src/client/desktop/frontend` 启动页为 Minecraft 风格服务器管理主页 + 独立「角色配置」弹窗 + 顶部档案快切 + 内置服务端管理面板（经典 macOS 界面风格，无液态玻璃）。
  - [x] 保留所有原有联机后 HUD 功能并确保断线/退出流畅返回新主页。

---

### Phase 9：服务端与客户端座位系统（`Round` / `Side by side` + 初始坐标视角 + 手动重置）

#### 9.1 房间布局类型枚举与几何规范（`src/shared/protocol/seating.go`）
在共享协议层实现纯确定性座位几何计算函数（服务端权威计算、客户端前端复用同一几何定义绘制辅助地面标志）：

- **房间布局枚举 (`RoomLayoutType`)**：
  - `0` = `Round`（**默认**，圆环围坐，适合日常聊天与社交）
  - `1` = `Side by side`（**平行并排**，适合内容分享、同屏观影或 VR 协作场景）

- **模式 `0: Round`（按原示意图等比放大 1.5 倍）**：
  - 基准圆环：**直径 `3.75 m`**（半径 $R = 1.875\text{ m}$），圆周等分 8 个方位点（相邻两点弦长 $2 R \sin(22.5^\circ) \approx 1.435\text{ m} \approx 1.44\text{ m}$）。
  - 正北 12 点方位 `(0, 0, -1.875)` 为预留 **「屏占 / Screen」焦点位**，不作为玩家座位分配。
  - 第 `1 ~ 7` 号座位严格按图示对称分布，且**每位玩家初始严格面朝圆心 `(0, 0, 0)`**：

  ```text
              [ 屏占 / Screen ] (0, -1.875)
         (#6) (-1.33, -1.33)      (#7) (+1.33, -1.33)

    (#1) (-1.875, 0) <--- 3.75m ---> (#2) (+1.875, 0)
         \  1.44m                      1.44m  /
         (#4) (-1.33, +1.33)      (#5) (+1.33, +1.33)
                \  1.44m          1.44m  /
                      (#3) (0, +1.875)
  ```

  | 座位号 `SeatIndex` | 位置方位 | 世界坐标 `(x, y, z)` | 朝向目标 / Yaw 角度（VRM 模型 `+Z` 为正前方） |
  | :---: | :--- | :--- | :--- |
  | **#1** | 正左方（9 点） | `(-1.875, 0, 0.000)` | 面朝圆心 `(0,0,0)` -> `+X` 方向（`yaw = +π/2`） |
  | **#2** | 正右方（3 点） | `(+1.875, 0, 0.000)` | 面朝圆心 `(0,0,0)` -> `-X` 方向（`yaw = -π/2`） |
  | **#3** | 正下方（6 点） | `(0.000, 0, +1.875)` | 面朝圆心 `(0,0,0)` -> `-Z` 方向（`yaw = π`） |
  | **#4** | 左下方（7:30） | `(-1.326, 0, +1.326)` | 面朝圆心 `(0,0,0)` -> `atan2(+1.326, -1.326)` (`+135°`) |
  | **#5** | 右下方（4:30） | `(+1.326, 0, +1.326)` | 面朝圆心 `(0,0,0)` -> `atan2(-1.326, -1.326)` (`-135°`) |
  | **#6** | 左上方（10:30） | `(-1.326, 0, -1.326)` | 面朝圆心 `(0,0,0)` -> `atan2(+1.326, +1.326)` (`+45°`) |
  | **#7** | 右上方（1:30） | `(+1.326, 0, -1.326)` | 面朝圆心 `(0,0,0)` -> `atan2(-1.326, +1.326)` (`-45°`) |
  | **#8+** | 超过 7 人扩展外圈 | 按 `ring = (seat-1)/7` 外扩半径 `R = 1.875 + ring * 1.50 m` 同规则排布 | 面朝圆心 `(0,0,0)` |

- **模式 `1: Side by side`（平行排列）**：
  - 全体面向统一共享内容方向 **`-Z`（屏占方向）**（`rotY = π`，相机默认朝 `-Z` 前视）。
  - 同排横向间距 **`0.96 m`**，每排最多 `7` 人，按中心向外左右交替分配座位：`#1 (0, 0, +1.25)`、`#2 (-0.96, 0, +1.25)`、`#3 (+0.96, 0, +1.25)`、`#4 (-1.92, 0, +1.25)`、`#5 (+1.92, 0, +1.25)`、`#6 (-2.88, 0, +1.25)`、`#7 (+2.88, 0, +1.25)`；第 `8+` 号向后增排（`z = +1.25 + row * 1.20`）。

#### 9.2 服务端与协议扩展
- **服务端配置 (`src/server/core/config.go` & `server/cmd/desktop`)**：
  - 新增 `defaultRoomLayout`（`0` = Round / `1` = Side by side），纯服务端桌面 UI 与客户端内置服务端配置界面均支持设置。
- **房间与玩家状态 (`src/server/core/room.go`, `player.go`, `server.go`)**：
  - `Room` 新增 `LayoutType uint8` 及座位占用表：玩家入房/切房时分配**当前最小空闲座位号 `SeatIndex >= 1`**，并以该座位的 `Transform` 作为玩家权威初始出生位。
  - 支持在房间内切换布局模式或切换指定空座：新增信令 `room_layout_update`（服务端更新房间 `LayoutType` 后重算全体成员新基准位置/朝向并通过 `room_layout_updated` 广播）以及可选 `seat_select` / `seat_reset`。
- **共享协议字段扩展 (`src/shared/protocol/signaling.go`)**：
  - `RoomInfo` 增加 `layoutType`；`RoomCreateRequest` 增加 `layoutType`。
  - `PlayerState` 增加 `seatIndex`（`int`）。
  - `WelcomeData` 与 `RoomSwitchedData` 增加 `seatIndex` 与 `spawnTransform`（当前玩家入场基准坐标与四元数）。

#### 9.3 客户端初始视角对齐、地面指引与手动重置功能
- **精准入场定位与视角朝向（`src/client/desktop/frontend/src/scene/World.ts`）**：
  - 由于本地 VRM 正面默认朝向 `+Z`（当角色旋转四元数 `localQuat` 为 `rotY` 时，模型实际面向水平方向为 `(sin(rotY), 0, cos(rotY))`），而 Three.js 相机当 `camYaw = y` 时前视向量为 `(-sin(y), 0, -cos(y))`，二者精确关系为：
    $$\text{camYaw} = \text{seatFaceYaw} + \pi$$
  - 进入房间 / 切换房间时调用 `applySeatPose(seatIndex, spawnTransform)`：
    - 设置 `localPos`、`localQuat` 与 `localVelY = 0`；
    - 设置 `camYaw = seatFaceYaw + π`、`camPitch`（第一人称 `0.0`，第三人称 `0.22` 使相机自然位于角色斜后方并正对角色前方视线目标）；
    - 立即调用 `localVrm.resetSpringBones()`，避免瞬移导致动态骨抽搐。
- **3D 地面座位指引**：
  - 在世界中按当前房间 `layoutType` 于地面绘制淡雅简洁的圆环/座位圆点与序号贴花（突出当前自己所在座位与 12 点「屏占」前沿标记），便于用户或未来 XR 头显联机时直观校准坐姿与方向。
- **手动重置功能**：
  - 在桌面客户端 HUD 新增显眼的 **「重置位置与视角 (R)」** 按钮，并绑定快捷键 **`R`**（在聊天等文本输入框内输入时不触发）。
  - 触发重置时一键调用 `resetToAssignedSeat()`：将自身角色位置与朝向恢复到服务端分配的当前座位基准、同步重置第一/第三人称相机视角到座位正面朝向、重置 `SpringBone` 物理状态，并立即发送一条 `TRANSFORM` 同步包让所有房间玩家看到自己已归位。
- **房间布局与座位 HUD**：
  - 顶部 HUD 显示当前房间布局名称与自身座位号（如 `大厅 #0 · Round · 座位 #1`）；新建房间按钮弹出框可选择 `0 (Round)` 或 `1 (Side by side)`，并提供房内切换布局入口。

- **任务项**
  - [x] 将纯服务端与内置服务端默认 `MaxPlayers` 调整为 `7`，并在配置/建房时支持默认座位布局配置。
  - [x] 新增 `src/shared/protocol/seating.go` 实现 `RoomLayoutRound` / `RoomLayoutSideBySide` 几何计算及全覆盖单元测试（校验 `#1~#7` 距离 `2.50m`/`0.96m` 与面朝向精度）。
  - [x] 扩展 `src/shared/protocol/signaling.go` 与 `src/server/core/{config,room,player,server}.go` 支持房间布局、座位分配、权威初始坐标下发、空位调整（`seat_select`）、仅管理员可修改房间座位排布（客户端内置服房主自动为管理员）与动态管理员变更广播。
  - [x] 更新服务端 MyGo UI 与客户端内置服务端支持默认布局设置、房间列表显示布局/座位及一键设置/取消玩家管理员。
  - [x] 更新桌面客户端 HUD、`World.ts` 与 `BridgeClient.ts`：进房/切房自动落座对齐视角、地面座位与「屏占」标记绘制、`R` 键 & 按钮一键重置座位视角、点击空位调整座位及新建/切换房间布局交互。

---

## 3. 实施节奏与验收标准

### 推荐执行顺序
1. **Phase 6**（构建目录拆分 + 内置服务端 + 零重复缓存） -> 先打通「单客户端也能开服 + 目录干净互不污染」的工程底座。
2. **Phase 7**（VRM 模型库管理） -> 提供完整的模型索引与路径直读能力，供内置服务端零重复缓存与新版主页共同依赖。
3. **Phase 8**（Minecraft 风格主页 + 独立角色配置与快切） -> 替换登录入口为全新游戏级大厅主页。
4. **Phase 9**（服务端与客户端座位系统 + 手动重置） -> 补齐协议、权威出生位、视角校准、地面标识与 `R` 键归位闭环。

### 总体回归与验收标准
- [x] `go test ./...` 全量通过（包含内置服务端零重复缓存测试、模型库 CRUD 与不删原文件测试、服务器收藏配置持久化测试、`Round`/`Side by side` 座位几何与入房/离房重用/空位调整测试）。
- [x] `bun test` 前端测试全量通过（含座位朝向 / `camYaw` 对齐单元测试）。
- [x] `.\scripts\build.ps1` 成功构建至 `bin/server/` 与 `bin/client/`，所有 GUI 产物继续保持无控制台黑框。
- [ ] 实机多窗联调验证：客户端 A 在新版主页开启内置服务端并直接加入 -> 切换模型库模型、切换角色档案 -> 客户端 B 通过 LAN 扫描或收藏夹加入同一房间 -> 核对 `#1` 与 `#2` 分居 `2.50m` 左右两侧相对而坐 -> 点击空位调整座位并移动离开后按 `R` 键精准回归各自座位坐标与正视视角 -> 切为 `Side by side` 验证全员同向并排 `-Z`。
