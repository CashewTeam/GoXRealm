# XR 世界扫描实时上传与跨端同步实现计划（归档）

> 配合文档：[项目说明 (README)](../../README.md) | [系统架构设计](../architecture.md) | [通信协议规范](../protocol.md) | [第三阶段归档计划](dev-plan-v3.md)
> **归档状态（2026-11-30）**：原计划已完成落地，并在后续迭代中全面升级为 **纯 XR 空间网格（Spatial Mesh）模式**（移除平面模式 `xrPlanes` / `xrMode` / `set_xr_mode`，升级为带 zlib 压缩与 25 类逐顶点语义的 `payloadB64` 二进制块、桌面端语义聚类标注与三角网格物理碰撞、以及 PICO 端无 / 透明 / 线框三态本地预览）。当前最新规范请以 [protocol.md](../protocol.md) 与 [architecture.md](../architecture.md) 为准。

## 1. 目标与已确认约束

- **房间世界类型字段**：在服务端房间状态中新增 `worldType` 字段：
  - `0 = Default`（默认虚拟世界：地面、参考网格与 4 根立柱）
  - `1 = XR`（XR 扫描世界：由管理员 XR 客户端接管并实时上传的空间平面集合）
  - `2 = USD`（预留：预留 `worldAssetHash` 等扩展字段，桌面端复用基础网格并在 HUD 展示 USD 预留占位状态）
- **创房与切房权限**：允许普通（非管理员）玩家创建房间，创房请求可选传入初始 `worldType`（默认 `0`）；进入房间后修改房间世界类型、接管/释放 XR 世界仅管理员允许。
- **管理员 XR 接管与实时上传**：具备 `isAdmin` 权限的 XR 客户端可以接管当前房间的世界控制权，将本地实时扫描到的平面（三维变换、量化多边形三角网格、语义标签、朝向与尺寸）按 Room 空间坐标增量上传至服务端，并同步给订阅客户端。
- **桌面端渲染风格（已确认）**：
  - 使用**浅灰色不透明网格平面**（全局共享 1 个 `THREE.MeshStandardMaterial({ color: 0xcbd5e1, roughness: 0.85, metalness: 0.05, side: THREE.DoubleSide })`，`transparent: false`、`receiveShadow = true`）搭配全局共享 1 个深灰细边框材质（`THREE.LineBasicMaterial({ color: 0x475569 })` + `THREE.EdgesGeometry`），确保相邻平面轮廓清晰且显存占用极低；
  - 为每个 XR 平面附加 3D **语义文本框**（Billboard `THREE.Sprite`，Canvas2D 圆角深色胶囊标签，展示中文+英文语义如 `地板 · FLOOR` / `桌子 · TABLE` / `墙体 · WALL` 及 1 位小数米制尺寸），文本变化时才重绘纹理，并支持 HUD 开关控制显示。
- **桌面端接收与订阅**：桌面端在完成 `welcome` / `room_switched` 场景初始化及本地 Bridge WS 重连后主动发送 `world_subscribe(true)` 拉取/开启更新，彻底消除握手与 WebView 初始化竞态；游戏内右上角 HUD 提供管理员世界类型切换、接管状态展示与订阅/标签开关。
- **接管者断线保留策略（已确认）**：当接管中的 XR 管理员断线、切换房间或被取消管理员权限时，服务端自动将 `worldOwnerPlayerId` 清零并广播 `room_world_updated`，并在**存活房间**（公共大厅 `0` 或仍有其他成员的自定义房间）中**保留最后一份 XR 平面快照（`xrPlanes`）**，直到管理员切回 `0 (Default)` 或新 XR 管理员下发全量快照覆写；自定义房间成员走空时按既有 `reapEmptyRoomIfCustom` 规则回收，`Server.Stop()` 时重置大厅世界状态。
- **接管期间锁定常规坐标 + 独立临时转盘流程（已确认）**：一旦 XR 管理员接管当前房间（`worldOwnerPlayerId == localPlayerId`），常规 `LanPlacementRoot` 保持锁定，接管前预定位与接管后坐标重置统一通过独立的 Stage 空间**临时转盘**完成：
  - **非接管态**：保留个人「拖拽调整世界」与「按座位校准」（仅影响本端视角）。
  - **接管前准备（临时转盘 `STAGING_TAKEOVER`）**：管理员点击「准备接管 XR 世界」显示独立的**临时转盘**（带圆盘刻度、`+Z` 朝向箭标、移动/旋转手柄；拖拽或点「对齐到当前位置」只更新预览转盘，不移动当前房内玩家与 `LanPlacementRoot`）；确认位置与方向后点击 **「确认接管」**，一次性提交为新 `LanPlacementRoot`、隐藏转盘、发送 `room_world_update(action="takeover")` 并全量上传扫描平面；点击「取消」则丢弃预览。
  - **接管中锁定态**：自动关闭并隐藏常规「拖拽调整世界」手柄，禁用「按座位校准」/「重置原点」；更换座位或房间布局变更（`onSeatUpdated` / `onRoomLayoutUpdated`）仅更新接管者座位号与座位占位符指示（`localSeatIndex` / `assignedSeatTransform`），**不**触发 `pendingSeatCalibration`，不重置 `LanPlacementRoot`。
  - **接管后重置（临时转盘 `STAGING_RESET`）**：接管中管理员点击「重置世界坐标」弹出同一**临时转盘**（初始位姿对齐当前锁定的 `PlacementTransform`），可拖拽/旋转至新坐标（调整期间不扰动房内其他玩家与已同步平面）；点击 **「确认重置全体坐标」** 后：本地提交新 `LanPlacementRoot` 并隐藏转盘、发送 `room_world_update(action="reset_origin")` 通知服务端重算全员权威座位坐标并随 `room_world_updated(seats)` 广播（桌面端全员按新原点归位，接管者自身保持新转盘原点）、同时 `XRWorldSyncManager` 按新坐标系立刻发出一轮 `xr_world_sync(reset=true)` 全量覆写扫描平面；点击「取消」则原坐标保持不变。

---

## 2. 总体架构与数据流

```mermaid
flowchart LR
  subgraph XR["PICO XR 客户端 (SpatialPlaneDemo)"]
    PTM["PlaneTrackingManager"] --> PSM["PlaneScanManager (渲染节流前提取 RawScannedPlane 副本)"]
    PSM --> CONV["XRWorldModels (worldToLocal -> 毫米量化 -> <=256KB 分批)"]
    CONV --> SYNC["XRWorldSyncManager (首帧/确认reset_origin时全量reset=true + 600ms delta)"]
    STG["WorldStagingTurntableVisualizer (独立临时转盘预览)"] -->|确认接管 / 确认重置全体坐标| SYNC
    STG -->|提交 stagingPlacement| MC["MobileClient (vrmclient.aar)"]
    SYNC --> MC
    XRUI["LanDebugPanelView (准备接管 / 临时转盘操作 / 重置世界坐标)"] --> STG
    XRUI --> MC
  end

  subgraph SRV["VRMLanServer 服务端 (Go)"]
    ROOM["Room State (worldType, worldOwnerID, xrPlanes 缓存)"]
    SUB["Player.worldSubscribed 过滤 & <=256KB 分批单播"]
    ROOM --> SUB
  end

  subgraph DESK["桌面端 (Three.js + MyGo Bridge)"]
    BR["localBridge (/bridge/rooms/world, /bridge/world/subscribe)"]
    BC["BridgeClient (HTTP 控制 + WS 事件，welcome 后主动 world_subscribe)"]
    REN["XRWorldRenderer (共享浅灰不透明材质 + 共享边框材质 + 语义文本框 Sprite)"]
    HUD["HUD 世界与场景面板 (世界类型切换 / 订阅开关 / 标签开关)"]
    BR <--> BC
    BC --> REN
    HUD --> BC
  end

  MC -- "room_world_update / xr_world_sync" --> ROOM
  ROOM -- "room_world_updated" --> MC
  SUB -- "room_world_updated / xr_world_sync" --> BR
```

---

## 3. 协议与状态机设计（`src/shared/protocol`）

### 3.1 世界类型、上限约束与房间数据结构

- **新增枚举与保护常量**（`constants.go`）：
  - `RoomWorldType uint8`：`WorldTypeDefault = 0`、`WorldTypeXR = 1`、`WorldTypeUSD = 2`（预留），辅助函数 `NormalizeRoomWorldType(v)`、`String()`；
  - 安全上限常量：`MaxXRPlanesPerRoom = 256`、`MaxXRPlaneVertices = 512`、`MaxXRWorldSyncBatchBytes = 256 * 1024`（远低于 `wsReadLimitBytes = 1 MiB`）。
- **扩展 `RoomInfo` & `RoomCreateRequest`**（`signaling.go`）：
  - `WorldType RoomWorldType`（`json:"worldType"`，创房请求可选，默认 `0`，允许非管理员创房时指定）；
  - `WorldOwnerPlayerID uint32`（`json:"worldOwnerPlayerId,omitempty"`，0 表示无人接管）；
  - `WorldOwnerName string`（`json:"worldOwnerName,omitempty"`）；
  - `WorldAssetHash string`（`json:"worldAssetHash,omitempty"`，为 `WorldTypeUSD = 2` 预留）。
- **新增 Room 空间平面结构 `XRPlaneData`**：
  ```go
  type XRPlaneData struct {
      ID          string     `json:"id"`
      Semantics   string     `json:"semantics"`             // FLOOR / WALL / TABLE / ...
      Orientation uint8      `json:"orientation"`           // 0..4 对应 PICO PlaneOrientation
      Transform   Transform  `json:"transform"`             // Room 空间 pos + rot（右手 Y-up，米）
      Center      [3]float32 `json:"center,omitempty"`      // 局部顶点 AABB 中心（用于精准摆放标签）
      Size        [2]float32 `json:"size"`                  // boundingBoxSize（无顶点时回退矩形尺寸）
      Vertices    []float32  `json:"vertices,omitempty"`    // 毫米量化 [x0,y0,z0,...] 局部顶点
      Indices     []uint32   `json:"indices,omitempty"`     // 三角形索引
  }
  ```

### 3.2 新增 4 条 WebSocket JSON 信令（精简字段）

| 消息名 (`Envelope.Type`) | 方向 | Payload 关键字段 | 权限与处理规则 |
|---|---|---|---|
| `room_world_update` | C → S | `action`: `"set_type" \| "takeover" \| "release" \| "reset_origin"`、`worldType`、`worldAssetHash` | 仅 `player.IsAdmin()` 允许；`"takeover"` 额外校验 `player.ClientType == ClientTypeXR`，自动置 `worldType=1`、`worldOwnerPlayerId=player.ID`；`"reset_origin"` 仅当前接管者 `room.WorldOwnerID == player.ID` 允许，调用 `room.ResetSeats()` 重算全员座位坐标并随 `room_world_updated.seats` 广播 |
| `room_world_updated` | S → C | `roomId`、`worldType`、`worldOwnerPlayerId`、`worldOwnerName`、`worldAssetHash`、`seats?: []PlayerSeatAssignment` | 全房广播；`seats` 仅在 `reset_origin` 时填充；客户端约定 `worldType !== 1` 时自动清空 XR 平面（无需冗余 `clearPlanes` 字段） |
| `xr_world_sync` | C ↔ S | `roomId`、`revision`、`reset: bool`、`upserts: []XRPlaneData`、`removed: []string` | 仅 `room.WorldOwnerID == player.ID && player.IsAdmin()` 可上传；`reset=true` 表示新一轮全量快照首批（清空旧缓存），后续分批与增量设为 `reset=false`；服务端校验/合并后只序列化一次转发给 `worldSubscribed == true` 的同房其他客户端 |
| `world_subscribe` | C → S | `subscribed: bool` | 设置当前连接 `player.worldSubscribed`；当置为 `true` 且 `room.WorldType == 1` 存在缓存平面时，按 `<= 256 KB` 分批单播 `xr_world_sync`（首批 `reset=true`，其余 `reset=false`） |

### 3.3 核心状态转换与竞态规避表

| 触发事件 | `worldType` | `worldOwnerPlayerID` | `xrPlanes` 缓存 | 服务端动作 |
|---|---|---|---|---|
| 玩家完成 `RegisterPlayer` | 不变 | 不变 | 不变 | **不在握手阶段抢发 `xr_world_sync`**（保证首帧严格为 `welcome`） |
| 客户端就绪后发送 `world_subscribe(true)` | 不变 | 不变 | 不变 | 更新 `player.worldSubscribed=true`；若 `worldType==1` 且有缓存，分批单播 `xr_world_sync`（首批 `reset=true`） |
| XR 管理员发起 `takeover` | 设为 `1 (XR)` | 设为该 XR `player.ID` | 保留待新 `reset=true` 覆写 | 广播 `room_world_updated`；旧接管端检测到 `worldOwnerPlayerId != selfId` 自动停传，新接管端分批上传 `reset=true` 首包 |
| 接管者确认临时转盘重置 (`reset_origin`) | 保持 `1 (XR)` | 保持不变 | 清空或待新 `reset=true` 全量覆写 | 重算全员权威座位 Transform 并广播 `room_world_updated(seats)`（桌面端全员按新原点归位，XR 接管端以新转盘为准重传 `reset=true` 全量平面） |
| 接管者断线 / 切房 / 撤权 / `release` | **保持 `1 (XR)`** | **清零为 `0`** | **存活房间保留最后快照** | 广播 `room_world_updated`；自定义房走空仍由 `reapEmptyRoomIfCustom` 回收 |
| 管理员切回 `0 (Default)` | 设为 `0 (Default)` | 清零为 `0` | 清空 `xrPlanes` | 广播 `room_world_updated`，桌面端见 `worldType !== 1` 自动清场景切回默认 |
| 管理员切至 `2 (USD 预留)` | 设为 `2 (USD)` | 清零为 `0` | 清空 `xrPlanes` | 广播 `room_world_updated`，桌面端复用默认网格并在 HUD 提示 `USD（预留）` |

---

## 4. 分阶段详细改动清单

### Phase 1：Go 协议与服务端核心（`VRMLanServer`）

1. **[constants.go](../../src/shared/protocol/constants.go)** & **[signaling.go](../../src/shared/protocol/signaling.go)**：
   - 定义 `RoomWorldType`（`0 / 1 / 2`）、上限常量、`XRPlaneData` 与 4 条精简信令结构；
   - 将 `WorldType`、`WorldOwnerPlayerID`、`WorldOwnerName`、`WorldAssetHash` 加入 `RoomInfo`，并在 `RoomCreateRequest` 增加可选 `WorldType`。
2. **[room.go](../../src/server/core/room.go)**：
   - 新增字段：`worldType`、`worldOwnerID`、`worldOwnerName`、`worldAssetHash`、`xrPlanes map[string]protocol.XRPlaneData`、`lastRevision uint64`；
   - 新增线程安全方法：`SetWorldType(...)`、`TakeoverXRWorld(player)`、`ReleaseXRWorld(playerID)`、`ResetSeats() []protocol.PlayerSeatAssignment`（按当前 `layoutType` 重算房内全部玩家权威座位 Transform）、`ApplyXRWorldSync(...)`、`SnapshotXRPlanes()`；
   - 在 `Remove(playerID)` 中检测若离开者为 `worldOwnerID`，仅清零 owner 字段并**保留 `xrPlanes`**，返回是否需要广播 `room_world_updated`；补充公共切片/JSON 分批工具 `BuildXRWorldSyncBatches(roomID, rev, planes)`（复用给客户端与服务端单播）。
3. **[player.go](../../src/server/core/player.go)**：
   - 新增 `worldSubscribed bool` 及 `WorldSubscribed()` / `SetWorldSubscribed(bool)`；默认策略：`ClientTypeDesktop` / `ClientTypeHeadless` 默认 `true`，`ClientTypeXR` 默认 `false`。
4. **[server.go](../../src/server/core/server.go)**：
   - `CreateRoom` 支持可选初始 `worldType`（不限制非管理员创房）；`Server.Stop()` 重置大厅 `worldType=0`、owner 与 `xrPlanes`；
   - `HandleTextMessage` 处理 `TypeRoomWorldUpdate`（含 `"set_type"` / `"takeover"` / `"release"` / `"reset_origin"`）、`TypeXRWorldSync`、`TypeWorldSubscribe`：`"reset_origin"` 校验当前接管者后调用 `room.ResetSeats()` 并随 `room_world_updated` 广播全员新座位坐标；收到合法 `xr_world_sync` 并应用后，**只 `MarshalEnvelope` 一次**复用广播给同房 `worldSubscribed == true` 的其他成员；收到 `world_subscribe(true)` 且 `worldType == 1` 时分批单播全量快照；
   - `SwitchRoom`、`UnregisterPlayer`、`SetAdmin` 在原接管者离开或被撤权时广播 `room_world_updated`。
5. **[server_test.go](../../src/server/core/server_test.go)**：
   - 覆盖测试：非管理员可创房但禁止 `room_world_update`；Desktop 禁止 `takeover`；非接管者禁止 `reset_origin`，接管者 `reset_origin` 正确重算并广播全员 `seats`；`RegisterPlayer` 首帧仍是 `Welcome`、客户端发 `world_subscribe(true)` 后才收全量分批快照；`reset=true/false` 分批覆盖与增量广播过滤；接管者断线/切房/撤权后保留 `xrPlanes` 且空自定义房正确回收。

### Phase 2：Go 通用客户端、Mobile AAR 与 Desktop Bridge（`VRMLanServer`）

1. **[client.go](../../src/client/core/client.go)**：
   - `Callbacks` 新增 `OnRoomWorldUpdated`、`OnXRWorldSync`；
   - 新增方法 `UpdateRoomWorld(action, worldType, worldAssetHash)`、`SendXRWorldSync(payload)`、`SetWorldSubscribed(subscribed)`；
   - 在 `handleText` 处理 `TypeRoomWorldUpdated`（同步本地 `c.room`）与 `TypeXRWorldSync`。
2. **[mobile/client.go](../../src/client/mobile/client.go)**（收窄 JNI 接口面）：
   - 新增方法：`IsAdmin() bool`、`UpdateRoomWorld(action string, worldType int) error`、`SendXRWorldSyncJSON(syncJSON string) error`；
   - `ClientListener` 仅新增 `OnPlayerRoleUpdated(eventJSON string)` 与 `OnRoomWorldUpdated(eventJSON string)`（XR 端当前不订阅远端平面，不暴露多余 `OnXRWorldSync`/`SetWorldSubscribed` 绑定）；
   - 更新 `client_test.go` 并运行 `scripts/build-android.ps1` 重新编译拷贝 `vrmclient.aar` 至 `PICOArchive/SpatialPlaneDemo/app/libs/vrmclient.aar`。
3. **[desktop/bridge.go](../../src/client/desktop/bridge.go)**：
   - 增大 `bridgeWS.textCh` 缓冲（如 `256`）避免大房间同步脉冲期间静默丢帧；
   - 绑定 `OnRoomWorldUpdated` 与 `OnXRWorldSync` 转发至 WebView；
   - 新增 HTTP 路由：`POST /bridge/rooms/world` 与 `POST /bridge/world/subscribe`。

### Phase 3：桌面端 Three.js 渲染与游戏内管理员 UI（`src/client/desktop/frontend`）

1. **[protocol.ts](../../src/client/desktop/frontend/src/bridge/protocol.ts)** & **[BridgeClient.ts](../../src/client/desktop/frontend/src/bridge/BridgeClient.ts)**：
   - 同步 `RoomWorldType`、`XRPlaneData`（含 `center`）、`RoomWorldUpdatedData`（含可选 `seats?: PlayerSeatAssignment[]`）、`XRWorldSyncData`（`reset` 语义）；
   - 封装 `updateRoomWorld(...)` 与 `setWorldSubscribed(subscribed)`（与 `updateRoomLayout` 一致，仅走本地 Bridge HTTP 接口，无冗余直连 WS 代码）；
   - 在本地 Bridge WS `onopen` 重连成功且已在房间内时，触发一次 `setWorldSubscribed(currentSubscribed)` 拉取最新快照防止断线丢帧。
2. **新建 `src/scene/XRWorldRenderer.ts`**：
   - **全局共享材质**：整个渲染器实例只创建 **1 个** `THREE.MeshStandardMaterial`（浅灰不透明 `0xcbd5e1`，`roughness: 0.85`、`metalness: 0.05`、`side: THREE.DoubleSide`、`transparent: false`）与 **1 个** `THREE.LineBasicMaterial`（深石板灰 `#475569`）；
   - **几何构建**：优先使用 `vertices` + `indices` 构建 `THREE.BufferGeometry` 并执行 `computeVertexNormals()`；当无顶点数据时使用 `size[0], size[1]` 回退矩形（旋转对齐 Phase 4 实测确认的局部平面轴向）；
   - **语义文本框**：利用 `plane.center`（若无则取几何中心）与 `orientation` 计算标签位置，生成 Canvas2D 圆角深色胶囊 `THREE.Sprite`；记录每个平面上次格式化文本（尺寸保留 1 位小数，如 `地板 · FLOOR 3.2×2.8m`），**文本未变时不重绘 CanvasTexture**；
   - 支持 `applySync(sync)`（`sync.reset === true` 先清空再写入，否则增量合并 `upserts` 与 `removed`），删除/替换时仅释放各平面的 `BufferGeometry`、`EdgesGeometry` 与变更的 `Sprite` 纹理。
3. **[World.ts](../../src/client/desktop/frontend/src/scene/World.ts)**：
   - 将 `buildEnvironment()` 的默认实心地面、网格与 4 根柱子收纳进 `defaultWorldGroup`，并挂载 `xrWorldGroup`（由 `XRWorldRenderer` 管理）；
   - `worldType == 0` 或 `worldType == 2`（USD 预留复用基础参考地面与网格，无需单独空 Group）时隐藏/清空 `xrWorldGroup` 并显示 `defaultWorldGroup`；`worldType == 1` 时隐藏默认柱子与实心底板（仅保留 `y = -0.02` 极淡参考网格防视觉踩空）并展示 `xrWorldGroup`；
   - 在 `setSessionActive(false)` 与切换房间回调时务必清空 `XRWorldRenderer` 并重置 `worldType = 0`。
4. **游戏内管理员与订阅 UI（[index.html](../../src/client/desktop/frontend/index.html)、`style.css`、[main.ts](../../src/client/desktop/frontend/src/main.ts)）**：
   - 在收到 `welcome` / `room_switched` 并完成房间初始化后，若桌面端订阅开关为开启，主动调用 `bridge.setWorldSubscribed(true)` 获取当前 XR 快照；
   - 在 `onRoomWorldUpdated` 中若包含 `seats`（由 XR 管理员触发的 `reset_origin`），参照 `onRoomLayoutUpdated` 对本端调用 `world.applySeatPose(...)` 并对其他远端玩家调用 `world.snapRemoteToSeat(...)`，同时追加系统提示“XR 管理员已重置世界坐标，全员已按新原点归位”；
   - 在右上角 `#hud-top-right` 面板新增 **「世界与场景」** 卡片：
     - **管理员世界类型切换**（`默认 (0)` / `XR 扫描 (1)` / `USD (预留)`）：按 `myIsAdmin` 启用/禁用；
     - **世界状态徽标**：展示当前模式（含 `USD 预留`）、XR 接管者昵称（或“已保留快照·暂无接管者”）与当前平面数；
     - **用户交互开关**：**「订阅 XR 世界更新」** + **「显示语义文本框」**。
   - **前端单测**：补充 `XRWorldRenderer.test.ts`，覆盖 `reset: true/false` 分批/增量合并、顶点几何构建、回退矩形、标签去重重绘与资源释放。

### Phase 4：PICO XR 端扫描采集、坐标变换与接管上传（`PICOArchive/SpatialPlaneDemo`）

1. **`app/src/main/java/com/pico/spatial/sample/spatialmesh/manager/PlaneScanManager.kt`**：
   - 在 `handleUpdated` 的 **2 秒视觉重载节流之前** 提取纯数据快照 `RawScannedPlane`（深拷贝 `FloatArray` 顶点与 `IntArray` 索引，不保留 SDK `PlaneAnchor` 引用）；
   - 保留现有渲染 2 秒节流与 `@Volatile cachedFloorWorldY` 不变，对外提供只读快照查询 `snapshotRawPlanes()` 与增删改回调；
   - **Phase 4 首次真机联调确认点**：打印 1 条 `FLOOR` 与 `WALL` 的 `vertices` 前 3 点局部坐标，以实锤验证 PICO `PlaneAnchor` 局部坐标轴（XZ vs XY），同步对齐桌面端回退平面旋转方向。
2. **新建 `lan/core/XRWorldModels.kt`（纯 JVM）**：
   - 定义 `RawScannedPlane` 与 `RoomXRPlaneSnapshot`，实现 `PlacementTransform.worldToLocal(anchorPos, anchorRot)` 到 Room 空间变换、毫米量化（保留 3 位小数）、单平面顶点超限降采样裁剪（`<= 512` 顶点）；
   - 计算局部顶点 AABB 中心用于 `center` 字段；实现增量去抖判定（位姿/尺寸变化 `< 2 cm` 且顶点数、语义、朝向未变跳过）及 `<= 256 KB` 分批打包（首批 `reset = true`，后续 `reset = false`）；
   - 新增 `XRWorldModelsTest.kt` JVM 单测覆盖坐标映射、AABB `center`、毫米量化与分批逻辑。
3. **新建 `lan/ecs/WorldStagingTurntableVisualizer.kt`（独立临时转盘）**：
   - 挂载在 Stage 空间（与 `LanPlacementRoot` 平行，而非其子级），呈现可交互的**临时转盘**造型：半透明翡翠/金边圆盘刻度底环 + `+Z` 正方向指示箭头 + 中心「移动」圆盘手柄 + 前方「旋转」球形手柄，由 `stagingPlacement: PlacementTransform` 驱动位置与偏航角，拖拽预览期间**完全不修改** `LanPlacementRoot`；
   - 与常规 `WorldPlacementHandleVisualizer` 互斥显示（进入临时转盘预览时强制隐藏常规手柄）。
4. **新建 `lan/app/XRWorldSyncManager.kt`**：
   - 仅当 `isAdmin && worldType == 1 && worldOwnerPlayerId == localPlayerId` 时激活上传；
   - 接管成功后立即抓取全量快照分批上传（首包 `reset = true`）；提供显式 `triggerFullResync()` 方法，仅在「确认重置全体坐标（`reset_origin`）」提交新 `PlacementTransform` 时触发新一轮 `reset = true` 全量覆写；
   - 增量合并循环采用 **600 ms** 周期下发 `reset = false` 增量。
5. **`lan/core/LanPorts.kt`、`lan/app/LanSessionAdapter.kt`、`lan/ui/GameScene.kt` 与 `lan/ui/LanDebugPanelView.kt`**：
   - `LanUiSnapshot` 新增 `isAdmin`、`worldType`、`worldOwnerPlayerId`、`worldOwnerName`、`isUploadingXRWorld`、`uploadedPlaneCount`、`stagingMode: WorldStagingMode`（`NONE / TAKEOVER / RESET`）、`stagingPlacement: PlacementTransform?`（及派生 `isWorldTransformLocked`）；
   - `LanSessionAdapter` 对接 `onPlayerRoleUpdated` / `onRoomWorldUpdated`（在 `isLocalWorldOwner` 为真时忽略 `reset_origin` 下发回来的 `seats` 校准以免覆盖本地转盘原点），通过 `goIoExecutor` 派发 `UpdateRoomWorld` 与 `SendXRWorldSyncJSON`：
     - 新增临时转盘控制 API：`beginTakeoverStaging()`、`beginResetOriginStaging()`、`updateStagingPlacement(next)`、`alignStagingToCurrentUser()`、`cancelStaging()`、`confirmTakeoverStaging()`、`confirmResetOriginStaging()`；
     - 进入 `takeover` 或任一临时转盘预览态时自动置 `worldDragEnabled = false` 并清空 `pendingSeatCalibration`，并在 `setWorldDragEnabled` / `updatePlacementTransform` / `requestSeatCalibration` 中拦截接管期间的常规修改；
     - `onSeatUpdated` 与 `onRoomLayoutUpdated` 在本地为接管者时只更新 `localSeatIndex` / `assignedSeatTransform` 座位占位符，不写入 `pendingSeatCalibration`。
   - `GameScene.kt`：将 `stagingTurntable` 挂为与 `peersRoot` 平级的 Stage 实体，绑定其移动/旋转手势回调至 `LanSessionAdapter.updateStagingPlacement(...)`（同时传入当前 HMD 位姿用于「对齐到当前位置」），并在 `isUploadingXRWorld || stagingMode != NONE` 时隐藏/禁用常规 `worldHandles` 拖拽与重置原点入口；
   - `LanDebugPanelView.kt`：
     - 状态栏显示 `管理员` 与当前世界模式/接管者/平面数；
     - 非接管态管理员显示 **「准备接管 XR 世界」**；接管中显示 **「重置世界坐标」**、**「停止接管」** 与 **「切回默认世界」**（并禁用常规「拖拽调整世界」和「按座位校准」）；
     - 处于 `STAGING_TAKEOVER` 或 `STAGING_RESET` 时展示**临时转盘控制条**：显示预览坐标与偏航角、**「对齐到当前位置」**、**「确认接管」 / 「确认重置全体坐标」** 与 **「取消」**。

---

## 5. 验证计划

- **Go 服务端与客户端单测**：`go test ./src/shared/... ./src/client/... ./src/server/...`
- **桌面端单测与构建**：`src/client/desktop/frontend` 下运行 `bun test`、`bun run build`，并重编 `vrm-client-desktop.exe`
- **Android 端构建与单测**：重编 `vrmclient.aar` 后在 `SpatialPlaneDemo` 运行 `./gradlew.bat spotlessApply testDebugUnitTest assembleDebug --no-daemon`
- **真机联调验收**：
  - 普通玩家创房 + 管理员控制世界类型；
  - **接管前临时转盘**：点击「准备接管 XR 世界」后移动/旋转转盘不扰动房内玩家 → 点「确认接管」立即完成坐标锁定并上传 `reset=true` 全量浅灰网格与语义文本框；
  - **接管中锁定与换座**：增量同步约 `0.6s` 延迟；常规拖拽/校准禁用，换座仅移动接管者座位占位符，不重置 `LanPlacementRoot`；
  - **接管后临时转盘重置**：点击「重置世界坐标」调整临时转盘期间双端无抖动；点「取消」保持原样；点「确认重置全体坐标」后桌面端全员按新原点归位、XR 平面以新坐标系全量刷新；
  - **订阅/断线保留/还原**：桌面端订阅开关与标签开关正常；XR 接管者断线后保留最后一份快照，管理员切回 `默认 (0)` 清空（释放接管后恢复常规可调）。
