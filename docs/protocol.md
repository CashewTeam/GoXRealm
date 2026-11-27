# VRM 联机服务端 — 通信协议规范（v0.2）

> 本文档定义服务端与所有客户端（Web / Desktop / 未来 XR & Headless）之间的统一通信协议。
> 全平台统一采用 **单端口 `HTTP + WebSocket`（默认 `:8080`）**，一套协议、零重复维护。

---

## 1. 单端口路由与通道总览

服务端默认仅监听 **1 个 TCP 端口（默认 `:8080`，可配置）**：

| 路径 / 通道 | 承载方式 | 用途 | 特点 |
| :--- | :--- | :--- | :--- |
| `GET /ws` -> **Text Frame** | WebSocket JSON | 握手（含密钥交换）、成员进退房、VRM 更新通知、文本聊天、心跳 | 有序、可靠 |
| `GET /ws` -> **Binary Frame** | WebSocket 二进制 | 角色世界坐标、标准 VMC/OSC 骨骼与形态键、语音流 | 紧凑、零 JSON 开销、慢客户端可丢弃旧帧 |
| `GET/HEAD/PUT /api/v1/avatars/{hash}` | HTTP REST | VRM 模型基于 SHA-256 的去重查询、上传与下载（支持密文缓存） | 独立连接、不阻塞实时 WS 通道 |
| `GET /api/v1/rooms` | HTTP REST | 获取房间列表（MVP 阶段固定返回大厅 `0`） | 供登录页预查询 |
| `GET /api/v1/health` | HTTP REST | 健康检查、服务端版本、是否需要密码与在线人数 | 供客户端探测服务器可达性 |

> 可选扩展（Phase 5）：若未来需要局域网免输 IP 自动发现，可额外开启同端口号的 **UDP `:8080`** 广播监听（操作系统中 TCP 与 UDP 端口互不冲突）。

---

## 2. 枚举与基础约定

### 2.1 玩家类型（`clientType`）
| 值 | 名称 | 说明 |
| :---: | :--- | :--- |
| `0` | `Headless` | AI 玩家 / 自动化压测客户端（预留） |
| `1` | `XR` | XR 设备客户端，如 Android PICO（预留） |
| `2` | `Desktop` | 桌面 MyGo WebUI / 浏览器客户端（MVP 目标） |

### 2.2 房间 ID（`roomId`）
* `roomId = 0`：系统内置的**公共大厅（Public Lobby）**，MVP 阶段所有玩家默认加入 `0`。
* `roomId > 0`：预留给后续用户自定义多房间。

### 2.3 坐标系约定
* 统一采用 **右手坐标系（Y 轴向上，单位：米）**，与 Three.js 和 VRM 1.0 保持一致：
  * `Position`: `(x, y, z)`
  * `Rotation`: 四元数 `(qx, qy, qz, qw)`
* 未来接入 Unity/PICO（左手坐标系）时，由客户端在收发边界统一做手性转换，服务端不感知引擎差异。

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
建立 WebSocket 连接后，客户端必须首先发送 `hello` 完成注册（MVP 阶段固定 `roomId: 0`）：

```json
{
  "type": "hello",
  "seq": 1,
  "data": {
    "protocolVersion": 1,
    "name": "Alice",
    "clientType": 2,
    "roomId": 0,
    "avatarHash": "e3b0c44298fc1c149afbf4c8996fb924...",
    "clientPubKey": "",
    "roomAuth": ""
  }
}
```
> * 若玩家尚未导入 VRM，可将 `avatarHash` 置为空字符串 `""`，由客户端渲染默认占位角色。
> * `clientPubKey`（可选，X25519 公钥 Base64）与 `roomAuth`（可选，房间密码校验摘要）用于零证书应用层密钥协商（MVP 初期可留空走明文调试）。

#### 2) 服务端 -> 客户端：`welcome`
服务端分配 `playerId`（`uint32`），并返回当前房间完整成员快照：

```json
{
  "type": "welcome",
  "data": {
    "playerId": 1001,
    "serverPubKey": "",
    "roomKeyEnc": "",
    "room": {
      "roomId": 0,
      "name": "Public Lobby"
    },
    "players": [
      {
        "playerId": 1000,
        "name": "Bob",
        "clientType": 2,
        "avatarHash": "9f86d081884c7d659a2feaa0c55ad015...",
        "transform": {
          "pos": [0.0, 0.0, 2.0],
          "rot": [0.0, 0.0, 0.0, 1.0]
        }
      }
    ]
  }
}
```
> 当开启应用层加密时，服务端返回 `serverPubKey`（用于双方派生点对点会话密钥）以及用该会话密钥加密后的 `roomKeyEnc`（房间共享密钥，用于同房玩家加解密 VRM 模型、语音与聊天）。

### 3.2 房间成员变更广播

#### 1) 服务端 -> 房间其他人：`player_join`
```json
{
  "type": "player_join",
  "data": {
    "playerId": 1001,
    "name": "Alice",
    "clientType": 2,
    "avatarHash": "e3b0c442...",
    "transform": { "pos": [0, 0, 0], "rot": [0, 0, 0, 1] }
  }
}
```

#### 2) 服务端 -> 房间其他人：`player_leave`
```json
{
  "type": "player_leave",
  "data": {
    "playerId": 1001,
    "reason": "disconnect"
  }
}
```

### 3.3 角色模型变更（VRM 切换）

#### 1) 客户端 -> 服务端：`avatar_update`
玩家导入或切换本地 VRM 并确认服务端 HTTP 缓存已有该文件后，通知房间更新模型：
```json
{
  "type": "avatar_update",
  "data": {
    "avatarHash": "e3b0c44298fc1c149afbf4c8996fb924...",
    "fileName": "my_avatar.vrm",
    "fileSize": 18452310,
    "encrypted": false,
    "iv": ""
  }
}
```
> 当开启应用层端到端加密时，`encrypted` 为 `true`，`iv` 为 12 字节 Base64 Nonce，`avatarHash` 为**密文**的 SHA-256，服务端仅缓存密文二进制。

#### 2) 服务端 -> 房间所有人：`avatar_updated`
```json
{
  "type": "avatar_updated",
  "data": {
    "playerId": 1001,
    "avatarHash": "e3b0c44298fc1c149afbf4c8996fb924...",
    "encrypted": false,
    "iv": ""
  }
}
```

### 3.4 文本消息（聊天）

#### 1) 客户端 -> 服务端：`chat`
```json
{
  "type": "chat",
  "data": {
    "text": "大家好！",
    "encrypted": false,
    "iv": ""
  }
}
```
> 若开启端到端加密，`encrypted` 为 `true`，`text` 存放 `AES-256-GCM` 密文的 Base64，`iv` 为 12 字节 Base64 Nonce，服务端原样广播。

#### 2) 服务端 -> 房间所有人：`chat`
```json
{
  "type": "chat",
  "data": {
    "playerId": 1001,
    "name": "Alice",
    "text": "大家好！",
    "encrypted": false,
    "iv": "",
    "timestamp": 1764258000000
  }
}
```

### 3.5 心跳保活（`ping` / `pong`）
* 客户端每 5 秒发送一次 `{"type": "ping", "data": {"t": 1764258000000}}`，服务端立即回 `pong`（带回原 `t`，方便客户端计算 RTT 延迟）。
* 超过 15 秒无任何消息的客户端由服务端判定超时并清理。

### 3.6 错误响应（`error`）
```json
{
  "type": "error",
  "data": {
    "code": "ROOM_FULL",
    "message": "Public Lobby is full"
  }
}
```

---

## 4. 实时二进制帧协议（WebSocket Binary Frame）

所有实时高频数据（角色坐标、VMC 骨骼姿态、语音流）共用同一个 **12 字节固定二进制包头**（网络字节序：**Big-Endian**）：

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

* **`Version` (`uint8`)**：当前固定为 `1`。
* **`MsgType` (`uint8`)**：
  * `0x01`：`TRANSFORM` — 角色世界坐标与朝向
  * `0x02`：`VMC_OSC` — 标准 VMC 协议（OSC Message 或 OSC Bundle）
  * `0x03`：`VOICE` — 语音帧
* **`Flags` (`uint16`)**：按消息类型扩展标志位（默认 `0`）：
  * `0x0100` (`FLAG_ENCRYPTED`)：预留端到端加密标志位。置 `1` 时表示 `Payload` 经房间密钥 `AES-256-GCM` 加密（末尾附带 16 字节 Auth Tag），Nonce 建议由 `[MsgType(1B) | 0x00(3B) | PlayerID(4B) | SeqNum(4B)]` 确定性拼装为 12 字节，零额外头部开销。
* **`PlayerID` (`uint32`)**：
  * 上行时客户端可填自己的 `playerId`（或 `0`），**服务端会强制覆写为该连接绑定的真实 `playerId`**，防止伪造。
  * 下行时客户端据此区分数据归属哪位远端玩家。
* **`SeqNum` (`uint32`)**：发送端按 `MsgType` 独立递增的序列号，便于接收端检测丢帧与平滑插值。

---

### 4.1 `0x01 TRANSFORM`（角色世界坐标，28 字节 Payload）
固定 7 个 `float32`（Big-Endian），总计 28 字节（加包头共 40 字节）：

| 偏移 | 字段 | 类型 | 说明 |
| :---: | :--- | :--- | :--- |
| 0..11 | `posX, posY, posZ` | `3 × float32` | 世界坐标（米） |
| 12..27 | `rotX, rotY, rotZ, rotW` | `4 × float32` | 角色朝向四元数 |

* 建议发送频率：**20Hz ~ 30Hz**，客户端收到后做线性插值（Lerp / Slerp）实现平滑移动。
* 服务端收到后除广播给同房间玩家外，也会更新该玩家在内存中的最新 `Transform`，供新加入玩家直接获取初始位置。

### 4.2 `0x02 VMC_OSC`（标准 VMC 骨骼与形态键）
Payload 为 **100% 标准 OSC 1.0 二进制数据包**（推荐使用 **OSC Bundle `#bundle`** 将单帧内多个骨骼与形态键合并到一个包里发送，大幅减少帧数）。

常用标准 VMC 地址：
* **骨骼姿态**：`/VMC/Ext/Bone/Pos`
  * 参数：`(string boneName, float px, float py, float pz, float qx, float qy, float qz, float qw)`
  * `boneName` 遵循 Unity HumanBodyBones / VRM 标准命名（如 `Hips`, `Spine`, `Chest`, `Head`, `LeftUpperArm` 等）。
* **表情/形态键**：`/VMC/Ext/Blend/Val`
  * 参数：`(string blendName, float value)`（如 `Blink`, `Joy`, `A`, `I`, `U`, `E`, `O`）
* **应用形态键**：`/VMC/Ext/Blend/Apply`（无参数）
* **根变换（可选）**：`/VMC/Ext/Root/Pos`

> **带宽优化建议**：
> * 发送频率建议 **20Hz ~ 30Hz**（MVP 阶段 20Hz 足够流畅）。
> * 可仅发送当前帧有变化的骨骼，客户端对远端骨骼做四元数球面插值（Slerp）。

### 4.3 `0x03 VOICE`（语音帧）
* **`Flags` 低 4 位定义音频编码格式**：
  * `0x0001`：`Opus`（推荐：48kHz, 单声道, 20ms 帧长）
  * `0x0002`：`PCM16`（调试兜底：16kHz, 单声道, int16）
* **Payload**：对应编码的单帧音频字节流。
* 客户端内置简单静音检测（VAD），静音期间不发送语音包；服务端直接原样转发。

---

## 5. VRM 模型 HTTP 缓存接口

所有接口挂载在同一 HTTP 端口（默认 `8080`），服务端默认开启 CORS（方便未来纯静态网站跨域访问）：

| 方法与路径 | 说明 | 响应 |
| :--- | :--- | :--- |
| `GET /api/v1/health` | 服务健康检查与基本信息（服务名、版本、大厅人数） | `200 OK` JSON |
| `GET /api/v1/rooms` | 获取当前房间列表（MVP 固定包含大厅 `0`） | `200 OK` JSON |
| `HEAD /api/v1/avatars/{hash}` | 查询服务端是否已缓存指定 SHA-256 的 VRM | `200 OK`（命中）/ `404 Not Found`（未命中） |
| `PUT /api/v1/avatars/{hash}` | 上传 VRM 二进制流（`Content-Type: application/octet-stream`），服务端边写入边校验 SHA-256 与大小限制 | `201 Created` / `200 OK`（已存在）/ `400`（Hash 不匹配）/ `413`（超限） |
| `GET /api/v1/avatars/{hash}` | 下载 VRM 文件，响应头带 `Cache-Control: public, max-age=31536000, immutable` | `200 OK` 二进制流 / `404 Not Found` |

### VRM 分发时序图

```mermaid
sequenceDiagram
    participant A as 客户端 A (导入新 VRM)
    participant S as Go 服务端 (AvatarStore)
    participant B as 客户端 B (同房间)

    A->>A: 计算本地 VRM 的 SHA-256 (hash)
    A->>S: HEAD /api/v1/avatars/{hash}
    alt 服务端未缓存 (404)
        A->>S: PUT /api/v1/avatars/{hash} (上传二进制)
        S->>S: 校验 SHA-256 并落盘缓存
        S-->>A: 201 Created
    else 服务端已缓存 (200)
        Note over A,S: 跳过上传，秒传完成
    end
    A->>S: WS 信令 avatar_update { avatarHash }
    S->>B: WS 信令 avatar_updated { playerId: A, avatarHash }
    B->>B: 查本地磁盘缓存 (client/core)
    alt 本地未命中
        B->>S: GET /api/v1/avatars/{hash}
        S-->>B: 200 OK (VRM 二进制流)
        B->>B: 写入本地磁盘缓存并加载渲染
    else 本地命中
        B->>B: 直接从本地缓存加载渲染
    end
```

---

## 6. 局域网自动发现（可选扩展，Phase 5）

* 服务端可选监听同端口号的 **UDP `:8080`**（与 TCP `:8080` 互不冲突）。
* 原生客户端向 `255.255.255.255:8080` 发送探测包：`VRM_LAN_DISCOVER_V1`。
* 服务端单播回复 JSON：
  ```json
  {
    "name": "My VRM Server",
    "version": "0.1.0",
    "port": 8080,
    "tls": false,
    "players": 3
  }
  ```

---

## 7. 安全与加密策略（零证书开箱即用）

1. **默认主方案（零证书、类 MC 单端口映射即可用）：应用层会话加密（X25519 + AES-256-GCM）**
   * 服务端启动时自动生成临时 X25519 密钥对（纯 Go `crypto/ecdh`，无需域名或 SSL 证书），并可选设置房间密码（Room Password）防陌生人接入与防中间人攻击。
   * 握手阶段（`hello` / `welcome`）完成 ECDH 密钥交换并下发加密后的房间密钥，随后：
     * **VRM 模型**：客户端加密后上传，服务端硬盘仅存储密文（`avatar_update.encrypted = true`），防止缓存目录被直接扒取模型。
     * **聊天消息**：`chat.encrypted = true`，`text` 承载密文 Base64。
     * **语音帧**：二进制包头 `Flags` 置 `0x0100 (FLAG_ENCRYPTED)`，Payload 为 `AES-256-GCM` 密文。
   * **全由 Go 原生标准库实现**：服务端与客户端（`src/client/core`）直接使用 Go `crypto/ecdh` + `crypto/aes`，性能极高且零第三方密码库依赖。
2. **可选传输层加密：`HTTPS + WSS`（TLS 1.3）**
   * 若房主有域名 / 反向代理 / Cloudflare Tunnel，也可按需在服务端或反代层开启 TLS。
