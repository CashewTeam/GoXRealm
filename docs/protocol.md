# VRM 联机服务端 — 通信协议规范（v3.0）

> 本文档定义服务端与所有客户端（Desktop / Headless / XR）之间的统一通信协议。
> 配合文档：[项目说明 (README)](../README.md) | [系统架构设计](architecture.md) | [XR 世界扫描计划归档](archive/xr-world-scan-sync-plan.md) | [第三阶段归档计划 (v3.0)](archive/dev-plan-v3.md) | [第二阶段归档计划 (v2.0)](archive/dev-plan-v2.md) | [第一阶段归档计划 (v1.0)](archive/dev-plan.md)
> 全平台统一采用 **单端口 `HTTP + WebSocket`（默认 `:25545`）**，一套协议、零重复维护。

---

## 1. 单端口路由与通道总览

服务端默认监听 **1 个 TCP 端口（默认 `:25545`，可配置；可选开启 TLS 与同端口 UDP 局域网发现）**：

| 路径 / 通道 | 承载方式 | 用途 | 特点 |
| :--- | :--- | :--- | :--- |
| `GET /ws` -> **Text Frame** | WebSocket JSON | 握手（UUID 与密钥交换）、成员进退房、多房间/座位/布局/管理员信令、VRM 更新、聊天、心跳 | 有序、可靠 |
| `GET /ws` -> **Binary Frame** | WebSocket 二进制 | 角色世界坐标、标准 VMC/OSC 骨骼与形态键、语音流 | 紧凑、零 JSON 开销、慢客户端可丢弃旧帧 |
| `HEAD/PUT/GET /api/v1/avatars/{hash}` | HTTP REST | VRM 模型基于 SHA-256 的去重查询、上传与下载（支持收敛加密与本地明文流加密直出） | 独立连接、不阻塞实时 WS 通道 |
| `GET /api/v1/rooms` | HTTP REST | 获取当前所有房间列表（含布局类型与在线人数） | 供客户端刷新房间列表 |
| `POST /api/v1/rooms` | HTTP REST | 创建自定义房间（`{"name": "...", "maxPlayers": 7, "layoutType": 0, "worldType": 0}`，普通成员亦可创房） | 返回新建的 `RoomInfo` |
| `GET /api/v1/health` | HTTP REST | 健康检查、服务端名称/版本、是否启用密码与在线人数 | 供客户端主页并发探测服务器状态 |
| `UDP :25545`（可选） | UDP 广播 | 局域网免输 IP 自动发现（`VRM_LAN_DISCOVER_V1`） | 与 TCP 同端口互不冲突 |

---

## 2. 枚举与基础约定

### 2.1 玩家类型（`clientType`）
| 值 | 名称 | 说明 |
| :---: | :--- | :--- |
| `0` | `Headless` | 无头 AI 玩家 / Bot 客户端（当前 `VRMLanGodot -- --bot`；原 `vrm-bot` 已归档） |
| `1` | `XR` | XR 设备客户端（如 Android / PICO） |
| `2` | `Desktop` | 桌面 Godot 4.7.2 客户端（`VRMLanGodot` + `vrm-bridge`；原 MyGo WebUI 客户端 `vrm-client-desktop` 已归档） |

### 2.2 玩家身份与管理员（`uuid`、`playerId`、`isAdmin`）
* `uuid`：客户端持久化保存的标准 UUIDv4（小写连字符格式），作为服务端跨会话唯一玩家标识；若同一 `uuid` 重复登录，服务端自动踢出旧连接（原因 `duplicate_login`）并接管会话。
* `playerId`（`uint32`）：单次连接由服务端自增分配，用于 12 字节二进制帧紧凑寻址。
* `isAdmin`（`bool`）：由服务端 `config.json` 的 `adminUuids`、客户端内置服务端房主自动授权或服务端/现有管理员运行时授权决定；仅管理员可切换房间座位布局（`room_layout_update`）、更改房间世界类型/释放 XR 控制权（`room_world_update`）或修改成员管理员权限（`player_role_update`）；其中 `room_world_update(action="takeover")` 及 `xr_world_sync` 仅允许具备管理员权限的 XR 客户端（`clientType = 1`）执行。

### 2.3 房间 ID（`roomId`）与坐标系约定
* `roomId = 0`：系统内置的**公共大厅（Public Lobby）**，常驻且不可销毁。
* `roomId >= 1`：用户动态创建的自定义房间，每个房间拥有独立的 32 字节 AES-256 房间密钥，房间清空后自动回收。
* 统一采用 **右手坐标系（Y 轴向上，+Z 向前，单位：米）**，与 VRM 1.0（及原 Three.js 端）保持一致；Godot（默认 `-Z` 前向）、VRM 0.x 与其余坐标系端在客户端边界统一做轴系转换。

### 2.4 房间座位布局（`layoutType` & `seatIndex`）
* **`layoutType = 0` (`Round`，默认)**：
  * 圆环直径 **`3.75 m`**（半径 `1.875 m`），正北 12 点 `(0, 0, -1.875)` 预留为共享「屏占 / Screen」焦点位，不分配给玩家。
  * `#1~#7` 对称围坐于圆周 7 个点（相邻弦长约 `1.44 m`），初始严格面向圆心 `(0, 0, 0)`；超过 7 人时每 7 座外扩一圈（`R = 1.875 + ring * 1.50 m`）。
* **`layoutType = 1` (`Side by side`)**：
  * 全员面向共享方向 **`-Z`**（`rotY = π`），同排横向间距 **`0.96 m`**，每排最多 7 人从中心向两侧交替排布（`z = +1.25 + row * 1.20`）。
* **`seatIndex`**：入房与切房由服务端分配最小空闲座位号（`>= 1`），并随 `spawnTransform` 下发权威初始坐标与朝向四元数。

### 2.5 房间世界类型（`worldType`）
* **`0` (`Default`，默认)**：标准虚拟房间场景（地面、参考网格与 4 根立柱）。
* **`1` (`XR`)**：XR 空间网格（Spatial Mesh）世界。**已全面移除平面模式（Plane Mode）**，仅通过 `xr_world_sync` 同步压缩二进制空间网格分块，并记录当前接管者 `worldOwnerPlayerId` / `worldOwnerName`（可选）。
* **`2` (`USD`，预留)**：预留第三方 USD 场景类型，房间信息携带可选 `worldAssetHash` 字段。

---

## 3. 可靠信令协议（WebSocket Text Frame — JSON）

所有信令消息采用统一的 JSON 信封格式：

```json
{
  "type": "message_type",
  "seq": 1,
  "data": {}
}
```

### 3.1 连接与握手

#### 1) 客户端 -> 服务端：`hello`
```json
{
  "type": "hello",
  "seq": 1,
  "data": {
    "protocolVersion": 2,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "name": "Alice",
    "clientType": 2,
    "roomId": 0,
    "avatarHash": "",
    "clientPubKey": "<Base64 32B X25519 公钥>",
    "roomAuth": "<Base64 HMAC-SHA256 房间密码证明>"
  }
}
```
> * 若客户端未传 `uuid`，服务端会自动分配一个临时 UUIDv4 并随 `welcome` 返回。
> * 当服务端配置了房间密码时，`roomAuth = Base64(HMAC-SHA256(SHA256("vrmlan-pw:" + password), "vrmlan-auth-v1:" + clientPubKey))`。

#### 2) 服务端 -> 客户端：`welcome`
```json
{
  "type": "welcome",
  "data": {
    "playerId": 1,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "isAdmin": true,
    "serverPubKey": "<Base64 32B X25519 公钥>",
    "roomKeyEnc": "<Base64 SealBox(sessionKey, roomKey)>",
    "room": {
      "roomId": 0,
      "name": "Public Lobby",
      "layoutType": 0,
      "worldType": 0,
      "worldOwnerPlayerId": 0,
      "worldOwnerName": "",
      "worldAssetHash": "",
      "playerCount": 2,
      "maxPlayers": 7
    },
    "seatIndex": 1,
    "spawnTransform": {
      "pos": [-1.875, 0.0, 0.0],
      "rot": [0.0, 0.7071068, 0.0, 0.7071068]
    },
    "players": [
      {
        "playerId": 2,
        "uuid": "ba7236dc-bbe8-41dc-bc95-cd4f9e04a525",
        "name": "Bob",
        "clientType": 2,
        "isAdmin": false,
        "seatIndex": 2,
        "avatarHash": "9f86d081884c7d659a2feaa0c55ad015...",
        "avatarEncrypted": true,
        "avatarIv": "v2:<Base64 SealBox(roomKey, plainSHA256)>",
        "transform": {
          "pos": [1.875, 0.0, 0.0],
          "rot": [0.0, -0.7071068, 0.0, 0.7071068]
        }
      }
    ]
  }
}
```

### 3.2 房间成员变更广播

#### 1) 服务端 -> 房间其他人：`player_join`
```json
{
  "type": "player_join",
  "data": {
    "playerId": 1,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "name": "Alice",
    "clientType": 2,
    "isAdmin": false,
    "seatIndex": 1,
    "avatarHash": "e3b0c442...",
    "avatarEncrypted": true,
    "avatarIv": "v2:<Base64 SealBox>",
    "transform": { "pos": [-1.875, 0, 0], "rot": [0, 0.7071068, 0, 0.7071068] }
  }
}
```

#### 2) 服务端 -> 房间其他人：`player_leave`
```json
{
  "type": "player_leave",
  "data": {
    "playerId": 1,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "reason": "disconnect"
  }
}
```

### 3.3 多房间、座位与管理员管理

| 方向 | `type` | `data` 结构 | 说明 |
| :--- | :--- | :--- | :--- |
| C -> S | `room_list` | `{}` | 查询当前房间列表 |
| S -> C | `room_list` | `{"rooms": [RoomInfo...]}` | 返回所有活跃房间 |
| C -> S | `room_create` | `{"name": "新房间", "maxPlayers": 7, "layoutType": 0, "worldType": 0}` | 创建房间并自动切入（允许普通成员创建，可选初始 `worldType`） |
| C -> S | `room_switch` | `{"roomId": 1}` | 切换到指定房间 |
| S -> C | `room_switched` | `{"room": RoomInfo, "seatIndex": 1, "spawnTransform": Transform, "players": [PlayerState...], "roomKeyEnc": "..."}` | 切换成功，下发目标房间成员快照、新 `roomKeyEnc` 与分配座位坐标 |
| C -> S | `seat_select` | `{"seatIndex": 3}` | 请求移动到目标空座位（若已被占用返回错误） |
| S -> C | `seat_updated` | `{"playerId": 1, "seatIndex": 3, "transform": Transform}` | 广播成员座位号与最新基准变换 |
| C -> S | `room_layout_update` | `{"layoutType": 1}` | **仅管理员**请求切换当前房间座位布局（非管理员返回 `FORBIDDEN`） |
| S -> C | `room_layout_updated` | `{"roomId": 0, "layoutType": 1, "seats": [{"playerId": 1, "seatIndex": 1, "transform": Transform}...]}` | 广播新布局类型与全员重排后的座位变换 |
| C -> S | `player_role_update` | `{"playerId": 2, "uuid": "...", "isAdmin": true}` | **仅管理员**授予或取消房间成员管理员权限 |
| S -> C | `player_role_updated` | `{"playerId": 2, "uuid": "...", "isAdmin": true}` | 服务端 UI 或管理员修改成员权限时实时广播 |

### 3.4 XR 世界控制与空间网格同步（纯 Mesh 模式）

#### 1) 客户端 -> 服务端：`room_world_update`（仅管理员）
```json
{
  "type": "room_world_update",
  "data": {
    "action": "takeover",
    "worldType": 1,
    "worldAssetHash": ""
  }
}
```
* **`action` 动作枚举**（为空时默认按 `"set_type"` 处理）：
  * `"set_type"`：切换 `worldType`（`0=Default` / `1=XR` / `2=USD`）；切离 `XR` 时自动清零接管者并清空缓存网格。
  * `"takeover"`：**仅 `clientType = 1 (XR)` 管理员允许**，强制将房间切入 `worldType = 1` 并登记当前玩家为接管者（`worldOwnerPlayerId`）。
  * `"release"`：释放当前接管者（`worldOwnerPlayerId = 0`），并在存活房间内保留最后一份 XR 网格快照；接管者断线、切房或被取消管理员权限时服务端自动执行同等释放并保留快照。
  * `"reset_origin"`：**仅当前 `worldOwnerPlayerId` 接管者允许**，服务端重算房间内全部成员的权威座位坐标并通过 `room_world_updated.seats` 广播，桌面端全员按新原点归位，XR 接管者随后发送 `reset: true` 全量新坐标系网格。

#### 2) 服务端 -> 房间所有人：`room_world_updated`
```json
{
  "type": "room_world_updated",
  "data": {
    "roomId": 0,
    "worldType": 1,
    "worldOwnerPlayerId": 2,
    "worldOwnerName": "PICO-XR",
    "worldAssetHash": "",
    "seats": [
      { "playerId": 1, "seatIndex": 1, "transform": { "pos": [-1.875, 0, 0], "rot": [0, 0.7071068, 0, 0.7071068] } }
    ]
  }
}
```
> 注：仅 `reset_origin` 动作会附带 `seats` 数组。

#### 3) 客户端 -> 服务端：`world_subscribe`
```json
{
  "type": "world_subscribe",
  "data": {
    "subscribed": true
  }
}
```
* 客户端在 `welcome` / `room_switched` 完成场景初始化后发送 `subscribed: true`。
* 若房间处于 `worldType = 1` 且已有缓存 XR 网格，服务端在房间级 **`worldSyncMu`** 串行保护下按 **`<= 256 KB`（`MaxXRWorldSyncBatchBytes`）** 分批单播当前完整快照（第 0 批 `reset: true`，后续批次 `reset: false`），保证同 `revision` 的多批次快照完整连续到达后再放行后续增量广播，杜绝乱序丢批。
* **上传者本人与未订阅客户端** 不会收到实时转发的 `xr_world_sync`。

#### 4) XR 接管者 -> 服务端 -> 已订阅客户端：`xr_world_sync`
```json
{
  "type": "xr_world_sync",
  "data": {
    "roomId": 0,
    "revision": 12,
    "reset": false,
    "meshUpserts": [
      {
        "id": "mesh-anchor-uuid-01",
        "transform": { "pos": [0.125, 0.0, -1.42], "rot": [0, 0, 0, 1] },
        "bounds": [2.4, 1.8, 0.6],
        "payloadB64": "<Base64 压缩二进制网格块>"
      }
    ],
    "meshRemoved": ["mesh-anchor-uuid-old"]
  }
}
```
* **服务端校验、并发序与限额**：仅当前房间 `isAdmin && worldOwnerPlayerId == playerId` 的上传被接受；单房最多缓存 **`2048`** 个 Mesh 分块（`MaxXRMeshChunksPerRoom`），单块上限 **`16384`** 顶点（`MaxXRMeshVerticesPerChunk`）与 **`98304`** 索引（`MaxXRMeshIndicesPerChunk`），单条信令包建议不超过 **`256 KB`**（WebSocket 单帧读上限 `4 MiB`，发送队列 `256` 条）。服务端校验失败或超容量丢块时记录告警日志；上传写库与广播通过 `worldSyncMu` 与 `world_subscribe` 快照互斥，确保多批次全量快照不被实时增量插队。
* **`payloadB64` 二进制布局（Little-Endian）**：

```text
+--------------------+----------------------+-------------+------------------------------+
| vertexCount (2B)   | indexCount (4B)      | flags (1B)  | Body (Raw or zlib compressed)|
| uint16 LE          | uint32 LE            | uint8       |                              |
+--------------------+----------------------+-------------+------------------------------+
```
  * **`flags` 位定义**：
    * `0x01`（`XRMeshFlagHasSemantics`）：Body 末尾附带逐顶点 `uint8` 语义 ID 数组（长度 `vertexCount`）。
    * `0x02`（`XRMeshFlagZlib`）：Body 使用标准 **zlib（RFC 1950）** 压缩（仅当压缩后体积严格小于原始 Body 时置位）。
  * **未压缩 Body 顺序**：
    1. `verticesMm`：`int16 LE × vertexCount × 3`（局部坐标毫米定点，默认按 `5 mm` 栅格量化降噪）；
    2. `indices`：`uint16 LE × indexCount`（三角形索引，`0 <= idx < vertexCount`）；
    3. `semantics`（可选）：`uint8 × vertexCount`。
  * **语义 ID 映射表（`protocol.XRSemanticNames`，0..24）**：

| ID | 名称 | ID | 名称 | ID | 名称 | ID | 名称 | ID | 名称 |
| :---: | :--- | :---: | :--- | :---: | :--- | :---: | :--- | :---: | :--- |
| `0` | `UNKNOWN` | `5` | `WINDOW` | `10` | `HUMAN` | `15` | `BED` | `20` | `WASHING_MACHINE` |
| `1` | `FLOOR` | `6` | `OPENING` | `11` | `BEAM` | `16` | `PLANT` | `21` | `AIR_CONDITIONER` |
| `2` | `CEILING` | `7` | `TABLE` | `12` | `COLUMN` | `17` | `SCREEN` | `22` | `LAMP` |
| `3` | `WALL` | `8` | `SOFA` | `13` | `CURTAIN` | `18` | `VIRTUAL_WALL` | `23` | `WALL_ART` |
| `4` | `DOOR` | `9` | `CHAIR` | `14` | `CABINET` | `19` | `REFRIGERATOR` | `24` | `STAIRWAY` |

### 3.5 角色模型变更（VRM 切换）

#### 1) 客户端 -> 服务端：`avatar_update`
```json
{
  "type": "avatar_update",
  "data": {
    "avatarHash": "<64位小写十六进制 SHA-256（加密模式下为密文哈希）>",
    "fileName": "my_avatar.vrm",
    "fileSize": 18452310,
    "encrypted": true,
    "iv": "v2:<Base64 SealBox(roomKey, plainSHA256[32B])>"
  }
}
```
> * **v2 收敛加密格式（默认）**：`iv` 以 `"v2:"` 为前缀，承载经当前 `roomKey` 封装的 32 字节明文 `plainSHA256`。模型密文由 `plainSHA256` 确定性派生的 `(blobKey, blobNonce)` 加密生成，因此同一 VRM 永远产生相同的密文 `avatarHash`，跨重连、跨房间、跨服务端重启 100% 命中缓存秒传。
> * **旧版兼容格式**：若 `encrypted = true` 且 `iv` 不带 `"v2:"` 前缀，客户端回退按 `roomKey + Base64(12B Nonce)` 解密。

#### 2) 服务端 -> 房间所有人：`avatar_updated`
```json
{
  "type": "avatar_updated",
  "data": {
    "playerId": 1,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "avatarHash": "e3b0c44298fc1c149afbf4c8996fb924...",
    "encrypted": true,
    "iv": "v2:<Base64 SealBox>"
  }
}
```

### 3.6 文本消息（聊天）

#### 1) 客户端 -> 服务端：`chat`
```json
{
  "type": "chat",
  "data": {
    "text": "<明文或 AES-256-GCM 密文 Base64>",
    "encrypted": true,
    "iv": "<Base64 12B Nonce>"
  }
}
```

#### 2) 服务端 -> 房间所有人：`chat`
```json
{
  "type": "chat",
  "data": {
    "playerId": 1,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "name": "Alice",
    "text": "<明文或密文 Base64>",
    "encrypted": true,
    "iv": "<Base64 12B Nonce>",
    "timestamp": 1764258000000
  }
}
```

### 3.7 心跳保活（`ping` / `pong`）与错误响应（`error`）
* 客户端每 5 秒发送 `{"type": "ping", "data": {"t": 1764258000000}}`，服务端立即回 `pong`（带回原 `t` 用于计算 RTT）。
* 超过 `heartbeatTimeoutSec`（默认 15 秒）无活跃消息的连接由服务端判定超时并清理。
* 错误消息格式：`{"type": "error", "data": {"code": "ROOM_FULL", "message": "..."}}`，常见错误码包括 `FORBIDDEN`、`ROOM_FULL`、`ROOM_NOT_FOUND`、`SEAT_OCCUPIED`、`INVALID_SEAT`、`INVALID_AUTH`、`INVALID_ROLE`、`INVALID_WORLD`、`INVALID_WORLD_SYNC`、`INVALID_WORLD_SUBSCRIBE` 等。

---

## 4. 实时二进制帧协议（WebSocket Binary Frame）

所有实时高频数据共用同一个 **12 字节固定二进制包头**（网络字节序：**Big-Endian**）：

```text
 0               1               2               3
 0 1 2 3 4 5 6 7 0 1 2 3 4 5 6 7 0 1 2 3 4 5 6 7 0 1 2 3 4 5 6 7
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|  Version (1B) |  MsgType (1B) |          Flags (2B)           |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                        PlayerID (4B)                          |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                         SeqNum (4B)                           |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                      Payload (变长字节流) ...                   |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
```

* **`Version` (`uint8`)**：固定为 `2`。
* **`MsgType` (`uint8`)**：
  * `0x01`：`TRANSFORM` — 角色世界坐标与朝向
  * `0x02`：`VMC_OSC` — 标准 VMC 协议（OSC 1.0 `#bundle`）
  * `0x03`：`VOICE` — 语音帧
* **`Flags` (`uint16`)**：
  * `0x0001`：`FLAG_VOICE_OPUS`（标准语音使用 24 kbps Opus）
  * `0x0200`：`FLAG_PACKED_VMC`，紧凑动作包
  * `0x0400`：`FLAG_POSE_DELTA`，仅与 `FLAG_PACKED_VMC` 一起使用
  * `0x0002`：`FLAG_VOICE_PCM16`（16kHz 单声道 20ms PCM16，桌面端当前使用）
  * `0x0100`：`FLAG_ENCRYPTED` — 置 `1` 时表示 `Payload` 经 `roomKey` 做 `AES-256-GCM` 加密（末尾 16 字节 Auth Tag），Nonce 确定性拼装为 `[MsgType(1B) | 0x00(3B) | PlayerID(4B) | SeqNum(4B)]`（12 字节，零额外头部开销）。
* **`PlayerID` (`uint32`)**：服务端强制覆写为该连接绑定的真实 `playerId`，防伪造。
* **`SeqNum` (`uint32`)**：发送端按 `MsgType` 独立递增序列号。

### 4.1 `0x01 TRANSFORM`（28 字节 Payload）
固定 7 个 `float32`（Big-Endian），加包头共 40 字节：`posX, posY, posZ, rotX, rotY, rotZ, rotW`。默认 25 Hz，低于 0.15 m/s 且旋转低于 15°/s 时降至 15 Hz。相对上次发送位置偏移小于 0.5 mm 且旋转小于 0.05° 时每 600 ms 发送一次。重新移动或传送立即发送，动作帧不受影响。

### 4.2 `0x02 VMC_OSC`（标准 VMC 骨骼与表情）
桥接层仍使用标准 OSC 1.0 `#bundle`，网络层按以下格式传输。多字节整数均为大端序。

* `0x0200` 完整帧由 8 字节 OSC 时间戳和顺序记录组成。骨骼标记低 6 位为骨骼 ID，位 7 表示附带 3 个 float32 位置分量，位 6 表示单位旋转。非单位旋转写 6 字节，最高位为 0，接下来 2 位选择绝对值最大的分量并统一其符号为正，其余三个分量按原顺序各用有符号 15 位存储，量化系数 23168。
* `0xfd` 后接 1 字节预设表情 ID 和原始 float32 权重，`0xfe` 表示 Apply，`0xff` 后接 uint16 长度和自定义 OSC 消息。
* `0x0600` 增量帧先写 uint32 关键帧序号，再写本帧 8 字节时间戳。记录按关键帧顺序逐条替换，`0xfc` 后接 1 字节连续复用记录数（1–255）。每个增量帧独立引用完整帧，接收端按玩家分别缓存，序号不符时丢弃。持续发送时每秒更新关键帧，玩家加入、切房、换模型、记录数变化或增量包没有节省时也会发送完整帧。服务端合并待发动作时保留被引用的关键帧。
* 无法紧凑表示的 OSC 数据原样透传。解码后的消息包括以下类型。

* `/VMC/Ext/Bone/Pos`：`(string boneName, float px, py, pz, qx, qy, qz, qw)`，统一采用规范 VRM 1.0 归一化骨骼坐标（含全身、手部指节）。
* `/VMC/Ext/Blend/Val`：`(string blendName, float value)`，支持全部预设表情及自定义表情组。
* `/VMC/Ext/Blend/Apply`：无参数，提交当前帧表情权重。

### 4.3 `0x03 VOICE`（语音帧）
* **桌面端（`VRMLanGodot`）**：通过 `AudioEffectCapture` 将麦克风音频线性重采样为 **16kHz 单声道 20ms PCM16**（网络层编码后为 `FLAG_VOICE_OPUS | FLAG_ENCRYPTED`），经 `AudioStreamPlayer3D` + `AudioStreamGenerator` 渲染 3D 空间语音并驱动口型（原 WebUI `AudioWorklet` / Three.js HRTF 实现已归档）。
* **PICO XR 端**：通过 Android `AudioRecord` 采集并重采样为同规格 **16kHz 单声道 20ms PCM16**，经 Go 核心加密收发后由 PICO 原生空间音频（`AudioComponent` + `AudioSource.fromStream` + 抖动缓冲）绑定至远端玩家头部 3D 实体播放。
* 全平台启用 VAD（自由麦）或 PTT（按住发言）时仅在说话期间发送，服务端零解码转发（可选按 `VoiceMaxDistance` 做距离裁剪）。

---

## 5. VRM 模型 HTTP 缓存接口

所有 HTTP 接口挂载在同一端口（默认 `25545`），默认开启 CORS：

| 方法与路径 | 说明 | 响应 |
| :--- | :--- | :--- |
| `GET /api/v1/health` | 健康检查（服务名、版本、是否启用密码、在线人数） | `200 OK` JSON |
| `GET /api/v1/rooms` | 获取所有活跃房间列表 | `200 OK` JSON |
| `POST /api/v1/rooms` | 创建新房间（`{"name": "...", "maxPlayers": 7, "layoutType": 0, "worldType": 0}`） | `201 Created` JSON |
| `HEAD /api/v1/avatars/{hash}` | 查询服务端或内置本地明文库是否命中该 `blobHash` | `200 OK` / `404 Not Found` |
| `PUT /api/v1/avatars/{hash}` | 上传 VRM 二进制流，边写入边校验 SHA-256 与大小上限并执行 LRU 淘汰 | `201 Created` / `200 OK` / `400` / `413` |
| `GET /api/v1/avatars/{hash}` | 下载 VRM 密文流（内置服可从本地明文实时流式加密响应） | `200 OK` / `404 Not Found` |

### 收敛加密 VRM 分发时序图

```mermaid
sequenceDiagram
    participant A as 客户端 A (导入/模型库直读 VRM)
    participant S as Go 服务端 (AvatarStore)
    participant B as 客户端 B (同房间)

    A->>A: 计算明文 plainHash = SHA256(VRM)
    A->>A: 由 plainHash 派生 (blobKey, blobNonce) -> 确定性密文 + blobHash
    A->>S: HEAD /api/v1/avatars/{blobHash}
    alt 服务端与内置明文提供方均未命中 (404)
        A->>S: PUT /api/v1/avatars/{blobHash} (上传密文)
        S->>S: 校验 SHA-256 并落盘缓存密文
        S-->>A: 201 Created
    else 已命中 (200，包括内置服务端索引房主本地明文)
        Note over A,S: 跳过上传与落盘，零重复秒传完成
    end
    A->>S: WS avatar_update { avatarHash: blobHash, encrypted: true, iv: "v2:SealBox(roomKey, plainHash)" }
    S->>B: WS avatar_updated { playerId: A, avatarHash: blobHash, encrypted: true, iv: "v2:..." }
    B->>B: 用 roomKey 解封得 plainHash，查本地明文缓存与模型库
    alt 本地已存在该明文模型
        Note over B: 零下载，直接秒加载
    else 本地未命中
        B->>S: GET /api/v1/avatars/{blobHash}
        S-->>B: 200 OK (密文流)
        B->>B: 校验 blobHash -> 派生密钥解密 -> 校验 plainHash -> 存明文缓存并渲染
    end
```

---

## 6. 局域网自动发现（UDP）

* 当 `enableLanDiscovery = true` 时，服务端自动监听同端口号的 **UDP `:25545`**（与 TCP `:25545` 互不冲突）。
* 客户端向 `255.255.255.255:<port>` 与 `127.0.0.1:<port>` 发送探测包：`VRM_LAN_DISCOVER_V1`。
* 服务端单播回复 JSON（`protocol.DiscoveryInfo`）：
  ```json
  {
    "name": "VRMLanServer",
    "version": "2.0.0",
    "port": 25545,
    "tls": false,
    "passwordEnabled": false,
    "players": 2,
    "maxPlayers": 7
  }
  ```

---

## 7. 安全与加密策略

1. **默认主方案（零证书、类 MC 单端口映射即可用）：X25519 + AES-256-GCM 应用层加密**
   * 服务端启动生成 X25519 密钥对，配合可选房间密码（HMAC 校验并混入会话密钥派生），握手时下发用会话密钥加密的 `roomKeyEnc`。
   * **VRM 模型（v2 收敛加密）**：以明文 `plainSHA256` 派生密钥与 IV 加密上传，服务端磁盘仅存密文且支持跨重启去重；`plainSHA256` 仅通过当前 `roomKey` 加密封装发给同房成员。
   * **聊天消息**：`chat.encrypted = true`，`text` 为 AES-256-GCM 密文 Base64，`iv` 为 12 字节随机 Nonce。
   * **语音帧**：二进制包头 `Flags` 置 `0x0100 (FLAG_ENCRYPTED)`，Payload 为 AES-256-GCM 密文，Nonce 由包头字段确定性拼装。
2. **可选传输层加密：`HTTPS + WSS`（TLS）**
   * 在 `config.json` 或服务端 UI 中配置 `tlsCertFile` 与 `tlsKeyFile` 后，单端口网关自动切换为 TLS 模式。
