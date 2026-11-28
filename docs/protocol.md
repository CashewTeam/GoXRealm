# VRM 联机服务端 — 通信协议规范（v1.0）

> 本文档定义服务端与所有客户端（Desktop / Headless / XR）之间的统一通信协议。
> 配合文档：[项目说明 (README)](../README.md) | [系统架构设计](architecture.md) | [开发计划归档](archive/dev-plan.md)
> 全平台统一采用 **单端口 `HTTP + WebSocket`（默认 `:25545`）**，一套协议、零重复维护。

---

## 1. 单端口路由与通道总览

服务端默认监听 **1 个 TCP 端口（默认 `:25545`，可配置；可选开启 TLS 与同端口 UDP 局域网发现）**：

| 路径 / 通道 | 承载方式 | 用途 | 特点 |
| :--- | :--- | :--- | :--- |
| `GET /ws` -> **Text Frame** | WebSocket JSON | 握手（含 UUID 与密钥交换）、成员进退房、多房间创建/切换、VRM 更新通知、文本聊天、心跳 | 有序、可靠 |
| `GET /ws` -> **Binary Frame** | WebSocket 二进制 | 角色世界坐标、标准 VMC/OSC 骨骼与形态键、语音流 | 紧凑、零 JSON 开销、慢客户端可丢弃旧帧 |
| `HEAD/PUT/GET /api/v1/avatars/{hash}` | HTTP REST | VRM 模型基于 SHA-256 的去重查询、上传与下载（支持收敛加密密文缓存） | 独立连接、不阻塞实时 WS 通道 |
| `GET /api/v1/rooms` | HTTP REST | 获取当前所有房间列表及在线人数 | 供客户端刷新房间列表 |
| `POST /api/v1/rooms` | HTTP REST | 创建新自定义房间（`{"name": "...", "maxPlayers": 32}`） | 返回新建的 `RoomInfo` |
| `GET /api/v1/health` | HTTP REST | 健康检查、服务端名称/版本、是否启用密码与在线人数 | 探测服务器可达性 |
| `UDP :25545`（可选） | UDP 广播 | 局域网免输 IP 自动发现（`VRM_LAN_DISCOVER_V1`） | 与 TCP 同端口互不冲突 |

---

## 2. 枚举与基础约定

### 2.1 玩家类型（`clientType`）
| 值 | 名称 | 说明 |
| :---: | :--- | :--- |
| `0` | `Headless` | 无头 AI 玩家 / 自动化压测客户端（`vrm-bot`） |
| `1` | `XR` | XR 设备客户端（如 Android / PICO） |
| `2` | `Desktop` | 桌面 MyGo WebUI 客户端（`vrm-client-desktop`） |

### 2.2 玩家身份（`uuid` 与 `playerId`）
* `uuid`：客户端持久化保存的标准 UUIDv4（小写连字符格式），作为服务端跨会话唯一玩家标识；若同一 `uuid` 重复登录，服务端自动踢出旧连接（原因 `duplicate_login`）并接管会话。
* `playerId`（`uint32`）：单次连接由服务端自增分配，用于 12 字节二进制帧紧凑寻址。

### 2.3 房间 ID（`roomId`）
* `roomId = 0`：系统内置的**公共大厅（Public Lobby）**，常驻且不可销毁。
* `roomId >= 1`：用户动态创建的自定义房间，每个房间拥有独立的 32 字节 AES-256 房间密钥，房间清空后自动回收。

### 2.4 坐标系约定
* 统一采用 **右手坐标系（Y 轴向上，+Z 向前，单位：米）**，与 Three.js 和 VRM 1.0 保持一致：
  * `Position`: `(x, y, z)`
  * `Rotation`: 四元数 `(qx, qy, qz, qw)`
* VRM 0.x 客户端在收发 VMC 归一化骨骼数据时会在边界统一转换为规范 VRM 1.0 坐标系；未来接入左手坐标系引擎（如 Unity/PICO）时由客户端边界统一做手性转换。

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
建立 WebSocket 连接后，客户端必须首先发送 `hello` 完成注册：

```json
{
  "type": "hello",
  "seq": 1,
  "data": {
    "protocolVersion": 1,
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
> * `clientPubKey`（可选）用于零证书 X25519 ECDH 密钥协商；当服务端配置了房间密码时，`roomAuth = Base64(HMAC-SHA256(SHA256("vrmlan-pw:" + password), "vrmlan-auth-v1:" + clientPubKey))`（密码不明文传输）。

#### 2) 服务端 -> 客户端：`welcome`
服务端校验通过后分配 `playerId`，并返回当前房间成员快照及加密后的房间密钥：

```json
{
  "type": "welcome",
  "data": {
    "playerId": 1,
    "uuid": "c26305b3-d2be-4140-9928-d692f776be6a",
    "serverPubKey": "<Base64 32B X25519 公钥>",
    "roomKeyEnc": "<Base64 SealBox(sessionKey, roomKey)>",
    "room": {
      "roomId": 0,
      "name": "Public Lobby",
      "playerCount": 2,
      "maxPlayers": 32
    },
    "players": [
      {
        "playerId": 2,
        "uuid": "ba7236dc-bbe8-41dc-bc95-cd4f9e04a525",
        "name": "Bob",
        "clientType": 2,
        "avatarHash": "9f86d081884c7d659a2feaa0c55ad015...",
        "avatarEncrypted": true,
        "avatarIv": "v2:<Base64 SealBox(roomKey, plainSHA256)>",
        "transform": {
          "pos": [0.0, 0.0, 2.0],
          "rot": [0.0, 0.0, 0.0, 1.0]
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
    "avatarHash": "e3b0c442...",
    "avatarEncrypted": true,
    "avatarIv": "v2:<Base64 SealBox>",
    "transform": { "pos": [0, 0, 0], "rot": [0, 0, 0, 1] }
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

### 3.3 多房间管理

| 方向 | `type` | `data` 结构 | 说明 |
| :--- | :--- | :--- | :--- |
| C -> S | `room_list` | `{}` | 查询当前房间列表 |
| S -> C | `room_list` | `{"rooms": [RoomInfo...]}` | 返回所有活跃房间 |
| C -> S | `room_create` | `{"name": "新房间", "maxPlayers": 32}` | 创建房间并自动切入 |
| C -> S | `room_switch` | `{"roomId": 1}` | 切换到指定房间 |
| S -> C | `room_switched` | `{"room": RoomInfo, "players": [PlayerState...], "roomKeyEnc": "..."}` | 切换成功，下发目标房间的成员快照与新 `roomKeyEnc` |

### 3.4 角色模型变更（VRM 切换）

#### 1) 客户端 -> 服务端：`avatar_update`
玩家导入或恢复本地 VRM 并确认服务端 HTTP 缓存已有该文件后，通知房间更新模型：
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
> * **v2 收敛加密格式（默认）**：`encrypted = true`，`iv` 以 `"v2:"` 为前缀，承载经当前 `roomKey` 封装的 32 字节明文 `plainSHA256`。模型密文由 `plainSHA256` 确定性派生的 `(blobKey, blobNonce)` 加密生成，因此同一 VRM 永远产生相同的密文 `avatarHash`，跨重连、跨房间、跨服务端重启 100% 命中缓存秒传。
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

### 3.5 文本消息（聊天）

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

### 3.6 心跳保活（`ping` / `pong`）与错误响应（`error`）
* 客户端每 5 秒发送 `{"type": "ping", "data": {"t": 1764258000000}}`，服务端立即回 `pong`（带回原 `t` 用于计算 RTT）。
* 超过 `heartbeatTimeoutSec`（默认 15 秒）无活跃消息的连接由服务端判定超时并清理。
* 错误消息格式：`{"type": "error", "data": {"code": "ROOM_FULL", "message": "..."}}`。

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

* **`Version` (`uint8`)**：固定为 `1`。
* **`MsgType` (`uint8`)**：
  * `0x01`：`TRANSFORM` — 角色世界坐标与朝向
  * `0x02`：`VMC_OSC` — 标准 VMC 协议（OSC 1.0 `#bundle`）
  * `0x03`：`VOICE` — 语音帧
* **`Flags` (`uint16`)**：
  * `0x0001`：`FLAG_VOICE_OPUS`（预留 Opus 编码标识）
  * `0x0002`：`FLAG_VOICE_PCM16`（16kHz 单声道 20ms PCM16，桌面端当前使用）
  * `0x0100`：`FLAG_ENCRYPTED` — 置 `1` 时表示 `Payload` 经 `roomKey` 做 `AES-256-GCM` 加密（末尾 16 字节 Auth Tag），Nonce 确定性拼装为 `[MsgType(1B) | 0x00(3B) | PlayerID(4B) | SeqNum(4B)]`（12 字节，零额外头部开销）。
* **`PlayerID` (`uint32`)**：服务端强制覆写为该连接绑定的真实 `playerId`，防伪造。
* **`SeqNum` (`uint32`)**：发送端按 `MsgType` 独立递增序列号。

### 4.1 `0x01 TRANSFORM`（28 字节 Payload）
固定 7 个 `float32`（Big-Endian），加包头共 40 字节：
* `0..11`：`posX, posY, posZ`（世界坐标，米）
* `12..27`：`rotX, rotY, rotZ, rotW`（角色朝向四元数）

桌面端以 **25 Hz** 发送；服务端缓存最新坐标供新成员入房同步及语音距离裁剪。

### 4.2 `0x02 VMC_OSC`（标准 VMC 骨骼与表情）
Payload 为 **标准 OSC 1.0 `#bundle`** 二进制包（桌面端 25 Hz 打包）：
* `/VMC/Ext/Bone/Pos`：`(string boneName, float px, py, pz, qx, qy, qz, qw)`，统一采用规范 VRM 1.0 归一化骨骼坐标。
* `/VMC/Ext/Blend/Val`：`(string blendName, float value)`，支持全部预设表情（`aa`, `blink`, `happy` 等）及自定义表情组。
* `/VMC/Ext/Blend/Apply`：无参数，提交当前帧表情权重。

### 4.3 `0x03 VOICE`（语音帧）
* 桌面端通过 `AudioWorklet` 将麦克风音频重采样为 **16kHz 单声道 20ms PCM16**（`Flags = FLAG_VOICE_PCM16 | FLAG_ENCRYPTED`）。
* 启用 VAD（自由麦）或 PTT（按住 `V` 键）时仅在说话期间发送，服务端零解码转发（可选按 `VoiceMaxDistance` 做距离裁剪）。

---

## 5. VRM 模型 HTTP 缓存接口

所有 HTTP 接口挂载在同一端口（默认 `25545`），默认开启 CORS：

| 方法与路径 | 说明 | 响应 |
| :--- | :--- | :--- |
| `GET /api/v1/health` | 健康检查（服务名、版本、是否启用密码、在线人数） | `200 OK` JSON |
| `GET /api/v1/rooms` | 获取所有活跃房间列表 | `200 OK` JSON |
| `POST /api/v1/rooms` | 创建新房间（`{"name": "...", "maxPlayers": 32}`） | `201 Created` JSON |
| `HEAD /api/v1/avatars/{hash}` | 查询服务端是否已缓存指定 SHA-256 的 VRM（命中刷新访问时间） | `200 OK` / `404 Not Found` |
| `PUT /api/v1/avatars/{hash}` | 上传 VRM 二进制流，边写入边校验 SHA-256 与大小上限并执行 LRU 淘汰 | `201 Created` / `200 OK` / `400` / `413` |
| `GET /api/v1/avatars/{hash}` | 下载 VRM 二进制流（带 `Cache-Control: public, max-age=31536000, immutable`） | `200 OK` / `404 Not Found` |

### 收敛加密 VRM 分发时序图

```mermaid
sequenceDiagram
    participant A as 客户端 A (导入/恢复 VRM)
    participant S as Go 服务端 (AvatarStore)
    participant B as 客户端 B (同房间)

    A->>A: 计算明文 plainHash = SHA256(VRM)，本地存 1 份明文
    A->>A: 由 plainHash 派生 (blobKey, blobNonce) -> 确定性密文 + blobHash
    A->>S: HEAD /api/v1/avatars/{blobHash}
    alt 服务端未缓存 (404)
        A->>S: PUT /api/v1/avatars/{blobHash} (上传密文)
        S->>S: 校验 SHA-256 并落盘缓存密文
        S-->>A: 201 Created
    else 服务端已缓存 (200，跨重连/跨重启均命中)
        Note over A,S: 跳过上传，秒传完成
    end
    A->>S: WS avatar_update { avatarHash: blobHash, encrypted: true, iv: "v2:SealBox(roomKey, plainHash)" }
    S->>B: WS avatar_updated { playerId: A, avatarHash: blobHash, encrypted: true, iv: "v2:..." }
    B->>B: 用 roomKey 解封得 plainHash，查本地明文缓存
    alt 本地已存在该明文模型
        Note over B: 零下载，直接从本地明文缓存秒加载
    else 本地未命中
        B->>S: GET /api/v1/avatars/{blobHash}
        S-->>B: 200 OK (密文流)
        B->>B: 校验 blobHash -> 派生密钥解密 -> 校验 plainHash -> 存本地明文缓存并渲染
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
    "version": "0.2.0-phase5",
    "port": 25545,
    "tls": false,
    "passwordEnabled": false,
    "players": 2,
    "maxPlayers": 32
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
