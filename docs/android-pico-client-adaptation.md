# Android / PICO 客户端适配设计文档（Go 核心层 · SpatialPlaneDemo 联机验证 · Miraru 架构对齐）

> 配合文档：[项目说明 (README)](../README.md) | [系统架构设计](architecture.md) | [通信协议规范](protocol.md) | [第三阶段计划 (v3.0)](dev-plan.md) | [Miraru 软件架构规范](file:///e:/github/PICOArchive/PICO大赛/软件架构规范.md)
> 验证宿主：`E:\github\PICOArchive\SpatialPlaneDemo`（PICO OS 6 / Spatial SDK `6.2.8`、Kotlin `2.0.0`、AGP `8.8.0`、`minSdk = 26`、`arm64-v8a`、`StageStyle.Mixed`）。
> 最终落点：**Miraru（`net.aosaka.miraru`）** 的局域网联机层（`RemotePeerDriver` + `AssetStore` 哈希通道）。
> 核心原则：**`SpatialPlaneDemo` 阶段不做 VRM 渲染、不做原生 glTF 解析、不做角色换装系统**，仅用于打通 **玩家间坐标位置传输** 与 **骨骼动画网络预览（3D 火柴人/关节点调试可视化）**，同时提前按 **Miraru 三层单向依赖与右手系 `HumanoidPoseFrame` 总线** 落地 Kotlin 侧架构，确保后续可平滑迁入 `Miraru`。
> 协议兼容性：**100% 兼容现有 VRMLanServer v2.0 单端口协议（默认 `:25545`）**，无需改动服务端协议。

---

## 1. 目标边界与 Miraru 对齐架构

### 1.1 验证范围界定（SpatialPlaneDemo vs Miraru）

| 阶段 / 范围 | 模块 / 能力 | 协议 / 代码对应 | 说明 |
| :--- | :--- | :--- | :--- |
| **本阶段验证** | XR 客户端握手与端到端加密 | `ClientTypeXR = 1`、`hello`/`welcome`、X25519 + AES-256-GCM | 复用零证书端到端加密与可选房间密码校验 |
| **本阶段验证** | 玩家间局部坐标与朝向传输 | 二进制帧 `0x01` (`MsgTransform`) | 28 字节 `Pos[3] + Rot[4]`（右手系 Y-up），相对共享 `PlacementRoot` 传输 |
| **本阶段验证** | 骨骼动画预览与同构姿态帧同步 | 二进制帧 `0x02` (`MsgVMCOSC`) | Go 边界自动完成 `reflectX`（左手 VMC ↔ 右手 `HumanoidPoseFrame`），宿主以极简 3D 火柴人/关节点预览，不加载 VRM |
| **本阶段验证** | 空间原点与地面高度隔离 | `FloorHeightProvider` + `PlacementRoot` | 在 `SpatialPlaneDemo` 中用 `PlaneScanManager` 的 `FLOOR` 平面实现，与同步逻辑解耦 |
| **本阶段验证** | 局域网发现与连通性探测 | UDP `:25545`、`GET /api/v1/health` | 支持免输 IP 发现局域网服务端及连前校验密码状态 |
| **可选纯网络验证** | 内容寻址加密文件传输通道 | `/api/v1/avatars/{hash}`、`EnsurePlainAvatarFile` | 仅验证收敛加密上传/下载/SHA-256 缓存命中，不触发渲染；留给 `Miraru AssetStore` 对接 |
| **明确不做（留待 Miraru）** | VRM 解析、`.usdz`/`.usdr` 构建与角色渲染 | `Miraru core/*` (`VRMToUSD`) + `CharacterGroup` | `Miraru` 采用纯 Kotlin `VRMToUSD` 自解析 `.vrm` 并产出 `.usdz`/`.usdr`，不走 PICO 原生 glTF 解析器 |
| **明确不做（后续扩展）** | 语音、文本聊天、房间管理、端内开房 | `0x03` (`MsgVoice`)、`chat`、`src/server/mobile` | 初版直连 PC 端 `vrm-server` 或桌面内置服务端联调 |

### 1.2 三层单向依赖架构（严格对齐 Miraru 规范第 3 节）

为了避免演示代码写完即废，`SpatialPlaneDemo` 内的联机验证代码必须遵循 **由内向外单向依赖**，直接对应 `Miraru` 的 `core/*` → `editor-asset` → `app` 边界：

```mermaid
flowchart TD
    subgraph HostApp["app 层 (宿主会话 · AAR 适配 · Debug UI — 对齐 Miraru app)"]
        UI["LanDebugPanelView (class XxxView + SpatialUI PicoTheme)\n扫描/连接 · IP/RTT · 原点重设 · 测试骨骼波浪发包开关"]
        ADAPT["LanSessionAdapter (进程级单例 · 跨 ON_RESUME 保活)\n持有 vrmclient.aar · cacheDir · MulticastLock · 只读 StateFlow"]
        FLOOR["SpatialPlaneFloorAdapter\n将 PlaneScanManager FLOOR 平面适配为 FloorHeightProvider / PlacementRoot"]
    end

    subgraph ECSDebug["editor-asset / debug 呈现层 (对齐 Miraru editor-asset)"]
        SYS["PeerSyncComponent / Runtime / System\nDidAdd-WillRemove 对账 · 仅通过窄接口读写姿态"]
        VIS["DebugStickmanVisualizer\n纯 ECS 基础球体与线段渲染远端位置与火柴人骨骼 (零 VRM)"]
    end

    subgraph PureCore["core/* 纯 Kotlin/JVM 层 (零 android.*/com.pico.*/compose.*)"]
        MODEL["HumanoidPoseFrame / PeerTransform / RemotePeerSnapshot\n统一右手系规范化骨架 · 时间戳 · BlendShape 字典"]
        CODEC["CompactFrameCodec + SimpleHumanoidFK\nLittle-Endian ByteBuffer 编解码 · 纯数学火柴人关节世界坐标解算"]
        PORTS["LanSessionPort / RemotePeerPoseSource / LocalPoseSink\n纯接口契约 (未来直插 Miraru RemotePeerDriver)"]
    end

    subgraph GoMobile["vrmclient.aar (src/client/mobile — gomobile bind)"]
        MC["MobileClient + ClientListener"]
    end

    subgraph GoCore["共享纯 Go 核心层 (CGO_ENABLED=0)"]
        CC["src/client/core\nWS/HTTP · 异步覆盖写队列 · 远端快照缓存 · 文件 Blob 缓存"]
        PROTO["src/shared/protocol\n12B 二进制帧 · VMC/OSC 编解码 & reflectX 手性转换边界"]
        CRYPTO["src/shared/crypto\nX25519 · HMAC · AES-256-GCM · 收敛加密"]
    end

    SRV["VRMLanServer (:25545)"]

    UI --> ADAPT
    FLOOR --> ADAPT
    SYS --> PORTS
    SYS --> VIS
    VIS --> CODEC
    ADAPT -.->|"实现"| PORTS
    ADAPT --> CODEC
    ADAPT --> MC

    MC --> CC
    CC --> PROTO
    CC --> CRYPTO
    CC <-->|"单端口 HTTP + WS + UDP (:25545)"| SRV
```

### 1.3 各层职责与红线约束

| 层级 | 职责 | 工程红线（对接 Miraru 规范） |
| :--- | :--- | :--- |
| **Go 核心层** (`src/shared/protocol` + `src/client/core` + `src/client/mobile`) | 网络连接、X25519/AES-256-GCM 加解密、异步覆盖发送、快照聚合、**外部 VMC/OSC 编解码与 `reflectX` 左右手系转换**、通用哈希文件传输 | 不做 `.vrm` GLB 骨骼映射解析，不感知 `.usdr`/渲染细节 |
| **纯 Kotlin `core/*` 层**（JVM 可直接单测） | `HumanoidPoseFrame`、标准 55 骨枚举、紧凑二进制 `ByteBuffer` 编解码、纯数学简单 FK 火柴人解算、联机端口窄接口 | **严禁 `import android.*`、`com.pico.*`、`androidx.compose.*`**；必须支持 L1 JVM 秒级单元测试 |
| **ECS 调试呈现层**（对齐 `editor-asset`） | `Component`（纯数据）+ 嵌套 `Runtime` + 无状态 `System` + `DidAdd`/`WillRemove` 清理；用原生简单 Mesh（胶囊/球/线段）渲染远端坐标与火柴人骨骼 | **严禁**直接持有 `MobileClient`、网络连接、文件 `Uri` 或 `PlaneScanManager`，只消费窄接口 `RemotePeerPoseSource` / `LocalPoseSink` |
| **宿主 `app` 层**（`SpatialPlaneDemo`） | 持有进程级单例 `MobileClient`（防 `MainStage` 重建断连）、配置 `cacheDir`、申请 `MulticastLock`、提供只读 `StateFlow` 与独立 Debug UI 面板 | 联机控台保持与主玩法隔离，遵循 `class XxxView` + `@Composable fun Body()` + `SpatialUI (PicoTheme)` |

---

## 2. 当前 Go 核心能力与缺口盘点

对照当前仓库实现，现有能力与接入 `SpatialPlaneDemo` / 预适配 `Miraru` 所需补齐的缺口如下：

| 现有模块 | 当前状态 | 适配缺口与调整方向 | 优先级 |
| :--- | :--- | :--- | :---: |
| `src/server/mobile/mobile.go` | 已有服务端 `gomobile` 封装 | 客户端侧缺少对应的 `src/client/mobile` 导出包 | **P0** |
| `src/client/core/client.go` | 纯 Go WS/HTTP/加密连接完整，`ClientTypeXR` 枚举已定义 | `ConnectOptions`、`Callbacks`、`context.Context`、`uint32` 等类型均不兼容 `gomobile bind` | **P0** |
| `src/client/desktop/frontend/src/vrm/oscVmc.ts` | TS 侧完整实现 OSC `#bundle` 编解码、拇指映射与左手系转换 | Go 层 `SendVMC` 与 `readLoop` 仅透传裸 `[]byte`，缺少纯 Go VMC/OSC 编解码；且需在 Go 网络边界直接完成 **`reflectX` 转右手系**，向 JNI 导出与 `Miraru HumanoidPoseFrame` 同构的紧凑帧 | **P0** |
| `src/client/core/avatar_cache.go` | 默认 `NewAvatarCache("")` 向 `./cache/client_avatars` 建目录；`GetAvatarBytes` 返回 `[]byte` | Android 进程工作目录 `/` 只读导致缓存静默为 `nil`；需暴露纯文件路径接口 `EnsurePlainAvatarFile` / `UploadAndAnnounceAvatarFromFile`，定位为面向 `Miraru AssetStore` 的通用哈希加密 Blob 通道 | **P0** |
| `src/client/core/client.go` (`SendRawBinary`) | 持有 `writeMu` 同步 `conn.Write`（3 秒超时） | 弱网阻塞 XR 主线程导致掉帧，需改造成异步队列 + 实时帧最新覆盖（Conflation） | **P1** |
| `src/client/core/client.go` (`readLoop`) | 每帧收到二进制包即调用 `OnBinaryFrame` | 多人 25 Hz 场景产生 250~300 次/秒反向 JNI 回调，需改为 Go 侧聚合最新状态 + `PollRemoteStates` | **P1** |
| `src/client/core/client.go` (`pingLoop`) | 仅定时发 `ping`，未检测服务端 `pong` 超时 | Android 息屏/切 Wi-Fi 半开连接难以及时感知断线，需补齐读活性/Pong 超时检测 | **P1** |
| `src/client/desktop/bridge.go` | `GET /api/v1/health` 探测写在桌面 Bridge 层 | 应下沉为 `client/core.ProbeServerHealth` 供移动端复用 | **P1** |
| `src/client/core/discovery.go` | 仅向 `255.255.255.255` 和 `127.0.0.1` 广播 | 部分 Android 路由器/热点需同时向活跃网卡子网定向广播地址探测 | **P1** |
| `scripts/build.ps1` | 仅编译 Windows `.exe` | 缺少输出 `vrmclient.aar`（`android/arm64`, `-androidapi 26`）的 `gomobile bind` 构建脚本 | **P2** |

---

## 3. P0 必须补齐项（详细设计）

### 3.1 新增客户端 `gomobile` 导出层（`src/client/mobile/`）

#### 3.1.1 `gomobile bind` 类型约束检查
`gobind` 对导出符号有严格限制，以下 `client/core` 原生类型**禁止直接暴露**在 `src/client/mobile` 的公开签名中：
- 无符号整型与定长数组：`uint32`、`uint16`、`uint8`、`[3]float32`、`[4]float32`（需改为 `int` / `int32` / `int64` / `float32` 展开参数或 `[]byte`）。
- 结构体中的函数字段：`core.Callbacks`（需改为 Go `interface`，由 Kotlin 实现）。
- 结构体切片返回值：`[]protocol.PlayerState`、`[]protocol.DiscoveryInfo`（需序列化为 JSON 字符串或紧凑 `[]byte`）。
- 超过两个返回值：`UploadAndAnnounceAvatar` 返回 `(string, bool, error)` 不合法（`gomobile` 仅支持无返回、单返回值、或 `(T, error)`）。
- `context.Context` 参数：移动端方法应只接收超时毫秒数 `timeoutMs int`，在 Go 内部构建 `context.WithTimeout`。
- **依赖纯净性**：`src/client/mobile` 只能依赖 `src/client/core`、`src/shared/protocol`、`src/shared/crypto` 与标准库/`websocket`，**严禁**引入 `src/client/desktop` 或 `github.com/egoist/mygo`。

#### 3.1.2 `src/client/mobile` 接口草案

建议新建 `src/client/mobile/client.go`（纯网络与通用文件通道，不含任何 VRM 解析接口）：

```go
package mobile

// ClientListener receives low-frequency asynchronous lifecycle & signaling events on Android/PICO.
// High-frequency Transform / HumanoidPose frames are pulled once per frame via PollRemoteStates.
type ClientListener interface {
    OnConnected(welcomeJSON string)
    OnDisconnected(reason string)
    OnPlayerJoin(playerJSON string)
    OnPlayerLeave(playerID int64, reason string)
    OnAvatarUpdated(eventJSON string)
    OnServerError(code string, message string)
}

type MobileClient struct {
    // wraps *clientcore.Client
}

func NewMobileClient() *MobileClient
func (m *MobileClient) SetListener(l ClientListener)

// 初始化 Android 私有缓存目录（必须在 Connect / EnsureBlobFile 前调用，传 context.cacheDir.absolutePath + "/vrm_cache"）
func (m *MobileClient) SetCacheDir(dir string) error

// 连接与生命周期（内部自动以 ClientTypeXR = 1 发起 hello 握手）
func (m *MobileClient) Connect(serverAddr, uuid, name, password, avatarHash string, roomID int, timeoutMs int) (string, error)
func (m *MobileClient) Disconnect()
func (m *MobileClient) IsConnected() bool
func (m *MobileClient) IsEncrypted() bool
func (m *MobileClient) PlayerID() int64
func (m *MobileClient) RTTMs() int64

// 状态与网络探测（低频使用）
func (m *MobileClient) GetRoomInfoJSON() (string, error)
func (m *MobileClient) GetPlayersJSON() (string, error)
func (m *MobileClient) DiscoverLANServersJSON(port int, timeoutMs int) (string, error)
func (m *MobileClient) ProbeServerHealthJSON(serverAddr string, timeoutMs int) (string, error)

// 实时局部坐标与右手系 HumanoidPose 紧凑帧发送（非阻塞写入异步覆盖槽）
func (m *MobileClient) SendTransform(px, py, pz, rx, ry, rz, rw float32) error
func (m *MobileClient) SendPoseCompact(compactFrame []byte) error
func (m *MobileClient) SendVMCRaw(oscBundle []byte) error

// 渲染帧轮询：一次 JNI 调用取回所有有更新的远端玩家局部坐标 + 已转为右手系的 HumanoidPose
func (m *MobileClient) PollRemoteStates(lastSeq int64) ([]byte, error)

// 通用内容寻址加密文件通道（面向 Miraru AssetStore，SpatialPlaneDemo 阶段仅作可选网络验证）
func (m *MobileClient) EnsurePlainAvatarFile(hash string, encrypted bool, iv string, timeoutMs int) (string, error)
func (m *MobileClient) UploadAvatarFile(filePath string, fileName string, timeoutMs int) (string, error)
```

---

### 3.2 纯 Go VMC / OSC 1.0 编解码与 `reflectX` 右手系边界（`src/shared/protocol/vmc.go`）

根据 `Miraru` 架构定案（第 1 节 & 第 7.2 节）：
> **进程内部全链路统一保持右手系**，所有驱动源统一消费/产出同构的 **`HumanoidPoseFrame`**（`hipsPosition` + 标准 Humanoid 骨名规范化局部旋转 + BlendShape 字典 + 时间戳），**仅在外部 UDP/OSC VMC 收发边界做 `reflectX` 左右手系转换与 OSC 编解码**。

因此，Go 核心层的 `src/shared/protocol/vmc.go` 直接承担这个**外部网络协议边界**角色：

```text
Miraru / SpatialPlaneDemo 内部 (纯右手系 HumanoidPoseFrame)
   │  ▲
   ▼  │  JNI 紧凑二进制帧 (全程右手系，无手性转换负担)
Go 核心层 (src/shared/protocol/vmc.go — 外部 VMC 边界: OSC 编解码 + reflectX)
   │  ▲
   ▼  │  WebSocket 0x02 MsgVMCOSC (标准 Unity 左手系 OSC #bundle)
VRMLanServer / PC Desktop Client
```

#### 3.2.1 线上 OSC 1.0 格式对齐（`MsgVMCOSC = 0x02`）
与 [`src/client/desktop/frontend/src/vrm/oscVmc.ts`](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/vrm/oscVmc.ts) 保持字节级一致（大端序、字符串以 `\0` 结尾并 4 字节对齐填充）：
1. **Bundle 包头（16 字节）**：`"#bundle\x00"`（8B）+ OSC Immediate Timetag `0x0000000000000001`（8B）。
2. **元素结构**：`[int32 elemLen]` + `elemBytes`，支持嵌套 `#bundle`（解码时需递归展开）。
3. **OSC 地址与参数**：
   - `/VMC/Ext/Bone/Pos`，tags `",sfffffff"`：`(boneName string, px, py, pz, qx, qy, qz, qw float32)`。
   - `/VMC/Ext/Blend/Val`，tags `",sf"`：`(blendName string, weight float32)`。
   - `/VMC/Ext/Blend/Apply`，tags `","`：无参数，提交当前帧表情权重。

#### 3.2.2 标准骨骼枚举 `HumanBoneID` 与拇指命名映射
VRM 1.0 与 Unity `HumanBodyBones` 在**大拇指骨骼命名**上存在已知差异，Go 层映射表必须与 [`oscVmc.ts`](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/vrm/oscVmc.ts#L57-L70) 完全一致：

| VRM 1.0 / `HumanoidPoseFrame` 规范名 | 线上 VMC / Unity `HumanBodyBones` 名 | 说明 |
| :--- | :--- | :--- |
| `leftThumbMetacarpal` | `LeftThumbProximal` | 编码为 OSC 时转成 Unity 名；解码时映射回 `leftThumbMetacarpal` |
| `leftThumbProximal` | `LeftThumbIntermediate` | 同上 |
| `leftThumbDistal` | `LeftThumbDistal` | 同名 |
| `rightThumbMetacarpal` | `RightThumbProximal` | 同上 |
| `rightThumbProximal` | `RightThumbIntermediate` | 同上 |
| `rightThumbDistal` | `RightThumbDistal` | 同名 |
| 其余躯干/四肢/手指骨骼 | 首字母大写的 PascalCase（如 `hips` ↔ `Hips`） | 含 22 根核心躯干四肢骨骼 + 30 根手指指节共 52~55 根标准骨骼 |

同时，在 Go 边界内同步完成 `SYNC_EXPRESSION_PRESETS`（`blink` ↔ `Blink`、`aa` ↔ `A`、`happy` ↔ `Joy` 等）标准表情键映射，为 `Miraru` 的 `ExpressionSet` / `BlendShapeCompositor` 预留统一索引 `BlendPresetID`（`uint8`）。

#### 3.2.3 边界 `reflectX` 手性转换公式（统一在 Go 层完成）
- **`0x01 Transform`**：线上协议本身就是 **右手系 Y-up**，Go 层原样透传，不做转换。
- **`0x02 VMC_OSC` 骨骼姿态**：线上是 Unity 左手系，**在 Go `vmc.go` 编解码边界执行 `reflectX`（X 轴镜像）与右手系规范化姿态互转**：
  - 位置：`(-px, py, pz)`
  - 旋转四元数：`(qx, -qy, -qz, qw)`
  - 这样跨过 JNI 到达 Kotlin 侧的永远是**纯右手系规范化骨骼数据**，Kotlin 侧（无论是 `SpatialPlaneDemo` 火柴人还是未来的 `Miraru` `HumanoidPoseFrame` 总线）无需再关心左右手系切换。

#### 3.2.4 同构 `HumanoidPoseFrame` 紧凑 JNI 二进制格式（Little-Endian）
为直接兼容 `Miraru` 的 `HumanoidPoseFrame`（`hipsPosition` + 规范化局部旋转 + `blends` + `timestampMs`），设计如下定长对齐紧凑格式（Kotlin 侧用 `ByteBuffer.order(ByteOrder.LITTLE_ENDIAN)` 零拷贝读取）：

- **`SendPoseCompact(compactFrame []byte)` 上行格式**：
  - 头部（16 字节）：`[timestampMs(int64), boneCount(uint16), blendCount(uint16), flags(uint32)]`
  - 紧跟 `boneCount` 条定长骨骼记录（每条 **32 字节**，右手系）：
    `[boneId(uint8), hasPos(uint8), reserved(uint16), px, py, pz(3*float32), qx, qy, qz, qw(4*float32)]`
  - 紧跟 `blendCount` 条表情记录（每条 **8 字节**，初版 Demo 可传 `blendCount = 0`）：
    `[blendPresetId(uint8), reserved[3](3B), weight(float32)]`
- **`PollRemoteStates(lastSeq int64)` 下行格式**：
  - 头部（12 字节）：`[latestSeq(uint64), playerCount(uint16), flags(uint16)]`
  - 每个有更新的玩家块：
    - 固定头（56 字节）：`[playerId(uint32), transformSeq(uint32), poseSeq(uint32), timestampMs(int64), hasTransform(uint8), hasPose(uint8), boneCount(uint16), blendCount(uint16), reserved(uint16), pos[3]float32, rot[4]float32]`
    - 紧跟 `boneCount` 条 32 字节右手系骨骼记录 + `blendCount` 条 8 字节表情记录。
  - 若自 `lastSeq` 以来无任何更新，直接返回空切片（零内存分配）。

---

### 3.3 Android 沙箱路径适配与面向 `Miraru AssetStore` 的 Blob 文件通道

1. **修复隐式 `./cache` 路径失效问题**：
   - [`NewClient`](file:///e:/github/VRMLanServer/src/client/core/client.go#L79-L87) 当前默认调用 `NewAvatarCache("")` 向 `./cache/client_avatars` 建目录，在 Android 只读 `/` 下会静默失败导致 `avatarCache == nil`。
   - 改为允许 `NewClient` 延迟初始化缓存（或提供 `NewClientWithCacheDir`），并在 `MobileClient` 初始化时显式调用 `SetCacheDir(context.cacheDir + "/vrm_cache")`。
2. **文件级通用加密 Blob 接口**：
   - 在 `src/client/core/client.go` 新增 `EnsurePlainAvatarFile(ctx, hash, encrypted, iv) (localPath, cacheHit, err)` 与 `UploadAndAnnounceAvatarFromFile(ctx, filePath, fileName) (hash, uploaded, err)`，并补齐非 `v2:` 旧格式密文解密后写盘。
   - **定位说明**：在 `SpatialPlaneDemo` 中该接口**仅作为可选的纯网络链路验证**（验证收敛加密上传/下载/SHA-256 秒传与本地写盘）；未来接入 `Miraru` 时，Go 层将下载解密后的文件交接给 `Miraru` 的 `AssetStore`（按 `AssetId + Hash` 入库并交由 `VRMToUSD` 生成 `.usdz`/`.usdr`），实现协议传输与资产管理的彻底解耦。

---

## 4. P1 强烈建议补齐项（XR 流畅度与移动端稳定性）

### 4.1 客户端异步发送队列与最新帧覆盖（Conflation）
- 参照服务端 [`wsSession`](file:///e:/github/VRMLanServer/src/server/transport/ws_session.go#L22-L108) 的双通道隔离，将客户端 [`SendRawBinary`](file:///e:/github/VRMLanServer/src/client/core/client.go#L635-L665) 的同步 `conn.Write` 改为独立 `writeLoop` goroutine：
  - `textCh`（FIFO 队列）承载可靠 JSON 信令；
  - `MsgTransform` 与 `MsgVMCOSC` 各自使用非阻塞单槽最新帧覆盖（Latest-Only Slot）+ 可配节流（默认 `40ms` = 25 Hz），保证 `SpatialView` 72/90 Hz 主循环不被 Wi-Fi 波动卡死。

### 4.2 渲染帧轮询快照（`PollRemoteStates`）
- [`readLoop`](file:///e:/github/VRMLanServer/src/client/core/client.go#L796-L812) 收到二进制帧后直接解码、执行 `reflectX`（针对 `MsgVMCOSC`）并更新 Go 内存中的 `remotePlayerStates` 与单调递增 `stateVersion`。
- 渲染层每帧调用一次 `PollRemoteStates(lastSeq)` 批量取回有变化的玩家数据，把每秒数百次跨线程反向 JNI 回调收敛为 **固定 1 次/帧**。

### 4.3 移动端网络与局域网发现健壮性
1. **15s 读活性 / Pong 超时检测**：[`pingLoop`](file:///e:/github/VRMLanServer/src/client/core/client.go#L728-L744) 监测 `lastRxTime`，超过 15 秒未收包即主动关闭并回调 `OnDisconnected`，及时感知 Android 休眠或切换 Wi-Fi 导致的半开连接。
2. **健康探测下沉**：将 [`bridge.go`](file:///e:/github/VRMLanServer/src/client/desktop/bridge.go#L1246-L1306) 的 `GET /api/v1/health` 探测下沉到 `src/client/core`（`ProbeServerHealth`）。
3. **局域网子网定向广播**：增强 [`DiscoverLANServers`](file:///e:/github/VRMLanServer/src/client/core/discovery.go#L31-L32)，遍历活跃 IPv4 网卡并向子网定向广播地址发包，提升 PICO Wi-Fi 发现成功率。

---

## 5. `SpatialPlaneDemo` 联机验证接入方案（按 Miraru 规范落地）

### 5.1 Gradle、权限与 `.aar` 集成

1. **构建并导入 `.aar`**（适配 [`settings.gradle.kts`](file:///e:/github/PICOArchive/SpatialPlaneDemo/settings.gradle.kts) 与 [`app/build.gradle.kts`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/build.gradle.kts)）：
   - 在 `VRMLanServer` 新增 `scripts/build-android.ps1`：
     ```powershell
     gomobile bind `
       -target=android/arm64 `
       -androidapi 26 `
       -ldflags="-s -w" `
       -o ./bin/android/vrmclient.aar `
       ./src/client/mobile
     ```
   - 拷贝至 `E:\github\PICOArchive\SpatialPlaneDemo\app\libs\vrmclient.aar`，并在 `app/build.gradle.kts` 添加：
     ```kotlin
     implementation(files("libs/vrmclient.aar"))
     ```
   - 遵循 `SpatialPlaneDemo` 现有 `spotless` 规则（`ktfmt("0.50").kotlinlangStyle()`）。
2. **权限与明文流量配置**（保留 [`AndroidManifest.xml`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/AndroidManifest.xml) 已有的 `com.picovr.permission.SPATIAL_DATA` 及 [`SpatialPermissions.kt`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/platform/SpatialPermissions.kt) 运行时授权）：
   - 补充 `INTERNET`、`ACCESS_NETWORK_STATE`、`ACCESS_WIFI_STATE`、`CHANGE_WIFI_MULTICAST_STATE`；
   - 配置 `network_security_config.xml` 允许局域网明文 HTTP/WS；
   - 扫描局域网前后通过 `WifiManager.createMulticastLock("vrmlan_discover")` 申请并释放组播锁。

### 5.2 Kotlin 侧三层代码划分（可平滑迁入 Miraru）

在 `SpatialPlaneDemo` 中按以下三层划分联机验证模块（不改坏现有平面扫描与射击逻辑）：

| 对齐 Miraru 层级 | 建议包路径 / 文件 | 职责与实现要点 |
| :--- | :--- | :--- |
| **纯 Kotlin `core` 层**<br>（零 Android/PICO 依赖，可跑 L1 JVM 单测） | `lan/core/HumanoidPoseFrame.kt`<br>`lan/core/CompactFrameCodec.kt`<br>`lan/core/SimpleHumanoidFK.kt`<br>`lan/core/LanPorts.kt` | • 定义同构 `HumanoidPoseFrame`、`PeerTransform`、`RemotePeerSnapshot` 与 `HumanBoneID`（55 骨父子拓扑表）；<br>• 用纯 `ByteBuffer` 解析 `PollRemoteStates` / 编码 `SendPoseCompact`；<br>• `SimpleHumanoidFK` 根据传入的 `hipsPosition` + 各骨骼局部旋转，纯数学算出骨架 55 个关节的局部 3D 坐标供火柴人预览；<br>• 定义窄接口 `LanSessionPort`、`RemotePeerPoseSource`、`LocalPoseSink`、`FloorHeightProvider`。 |
| **宿主 `app` 会话层** | `lan/app/LanSessionAdapter.kt`<br>`lan/app/SpatialPlaneFloorAdapter.kt` | • **进程级单例持有 `MobileClient`**：应对 [`MainStage`](file:///e:/github/PICOArchive/SpatialPlaneDemo/app/src/main/java/com/pico/spatial/sample/spatialmesh/ui/GameScene.kt#L94-L118) 在 `ON_PAUSE -> ON_RESUME` 自增 `restartKey` 重建 `PlaneGameView` 的机制，防止恢复或弹窗时断连；<br>• 对外仅暴露只读 `StateFlow`（连接态、成员列表、RTT、错误事件）并实现 `RemotePeerPoseSource` / `LocalPoseSink`；<br>• **坐标与地面分离**：维护房间共享原点 `PlacementRoot`（可由用户点击按钮或基于 `PlaneScanManager` 扫描到的 `FLOOR` 平面 Y 高度设定）；发送 `Transform` 时自动把 `HMDTrackingProvider` 的绝对世界坐标减去 `PlacementRoot`（`pos.y` 投影到 `floorY` 并对齐 VRM `+Z` 朝向）转换为**相对联机局部坐标**。 |
| **ECS Debug 呈现层**<br>（对齐 `editor-asset`） | `lan/ecs/PeerSyncComponent.kt`<br>`lan/ecs/PeerSyncSystem.kt`<br>`lan/ecs/DebugStickmanVisualizer.kt` | • **严格遵守 Miraru ECS 模板**：`Component`（纯数据）+ 嵌套 `Runtime` + 无状态 `System` + `DidAdd`/`WillRemove` 幂等清理；<br>• **禁止**在 ECS 层直接访问 `MobileClient` 或 `PlaneScanManager`，仅通过注入的窄接口拉取快照和上报 HMD 局部坐标；<br>• **无 VRM 调试可视化**：为每个远端玩家挂载一个位于 `PlacementRoot` 下的 `Entity`，用简单 `MeshResource`（例如底座胶囊/坐标轴表示玩家坐标朝向 + 关节点小球与连线表示 `SimpleHumanoidFK` 计算出的火柴人骨架）实时验证位姿与动作同步（注意合并更新并跳过未变更帧，避免高频 Binder IPC 阻塞主线程）。 |
| **隔离 Debug UI** | `lan/ui/LanDebugPanelView.kt` | • 效仿 Miraru 第 4 节 Debug 窗写法：`class LanDebugPanelView`，提供唯一 `@Composable fun Body()`，严格使用 `SpatialUI` (`com.pico.spatial.ui.design.*` + `PicoTheme`)；<br>• 提供：局域网扫描/直连输入、在线玩家与 RTT 监视、重置 `PlacementRoot`（对齐脚下 `FLOOR` 平面）、**内置程序化测试骨骼发包开关**（例如正弦挥手 / 呼吸 / 原地踏步帧，用于无真机全追时向 PC 端发送标准 `HumanoidPoseFrame` 测试流），以及可选的「Blob 文件加密收发测试」按钮。 |

### 5.3 联机验证运行时序图

```mermaid
sequenceDiagram
    participant UI as "LanDebugPanelView (SpatialUI)"
    participant App as "LanSessionAdapter (单例 · app 层)"
    participant ECS as "PeerSyncSystem + StickmanVisualizer"
    participant Core as "CompactFrameCodec + SimpleFK (core 层)"
    participant Go as "vrmclient.aar (Go边界: OSC + reflectX)"
    participant Srv as "VRMLanServer (:25545)"

    UI->>App: 启动发现 / Connect(addr, uuid, name, pw)
    App->>Go: SetCacheDir(cacheDir) & SetListener(...)
    App->>Go: Connect(ClientTypeXR = 1)
    Go->>Srv: WS hello (X25519 + roomAuth)
    Srv-->>Go: WS welcome (roomKeyEnc + 玩家快照)
    Go-->>App: OnConnected -> 更新只读 StateFlow

    loop 每帧 SpatialView System.update
        ECS->>App: 上报 HMD 相对于 PlacementRoot 的局部坐标 (floorY 投影)
        opt 开启本地测试骨骼发送
            Core-->>ECS: 生成右手系测试 HumanoidPoseFrame (挥手/踏步)
            ECS->>Core: encodeCompactPose(frame)
            App->>Go: SendPoseCompact(bytes)
            Go->>Go: reflectX 转为左手系并打包 OSC #bundle
        end
        App->>Go: SendTransform(localPos, localRot)
        Go->>Srv: 异步写协程 ~25 Hz 发送最新 0x01 + 0x02

        Srv-->>Go: 广播其他玩家 0x01 + 0x02
        Go->>Go: 解码 OSC 并执行 reflectX -> 写入右手系快照缓存
        ECS->>App: pollRemoteSnapshots(lastSeq)
        App->>Go: PollRemoteStates(lastSeq)
        Go-->>Core: 返回右手系紧凑快照字节流
        Core-->>ECS: 解码为 RemotePeerSnapshot (含位置 + HumanoidPoseFrame)
        ECS->>Core: SimpleHumanoidFK 计算关节 3D 坐标
        ECS->>ECS: 更新调试胶囊位置与火柴人关节点/连线
    end
```

---

## 6. 分阶段实施路线与联调验收清单

### Phase A：Go 协议与核心补齐（`VRMLanServer` 仓库）
- [ ] 新增 `src/shared/protocol/vmc.go`：实现 OSC 1.0 `#bundle` 编解码、`HumanBoneID` / `BlendPresetID` 枚举、Unity↔VRM 拇指映射表、**Go 边界 `reflectX` 手性转换**以及匹配 `HumanoidPoseFrame` 的 Little-Endian 紧凑 JNI 二进制编解码，并补齐单元测试（与前端 [`oscVmc.ts`](file:///e:/github/VRMLanServer/src/client/desktop/frontend/src/vrm/oscVmc.ts) 互解一致）。
- [ ] 改造 `src/client/core/client.go`、`avatar_cache.go`、`discovery.go`：
  - 支持显式 `cacheDir` 初始化、新增 `EnsurePlainAvatarFile` 与 `UploadAndAnnounceAvatarFromFile`（通用加密 Blob 通道）。
  - 实现异步写队列（信令 FIFO + `Transform`/`VMC` 最新帧覆盖 + 25 Hz 节流）。
  - 维护远端最新右手系状态快照缓存及 `PollRemoteStates`。
  - 补齐 15s 读活性超时断开、下沉 `ProbeServerHealth`、增强子网广播。

### Phase B：移动端 `.aar` 导出（`VRMLanServer` → `SpatialPlaneDemo`）
- [ ] 新增 `src/client/mobile/client.go`，严格遵循 `gomobile bind` 类型约束暴露 `MobileClient` 与 `ClientListener`（不引入 `mygo`，不含 VRM 解析逻辑）。
- [ ] 新增 `scripts/build-android.ps1`（`-target=android/arm64 -androidapi 26`），产出 `vrmclient.aar` 并拷贝至 `E:\github\PICOArchive\SpatialPlaneDemo\app\libs\vrmclient.aar`。

### Phase C：`SpatialPlaneDemo` 宿主集成与纯 JVM 测试
- [ ] 在 `lan/core/*` 完成 `HumanoidPoseFrame`、`CompactFrameCodec`、`SimpleHumanoidFK` 与窄接口编写，跑通 **L1 JVM 单元测试**（零 Android/PICO 依赖）。
- [ ] 在 `SpatialPlaneDemo` 配置 AAR、网络权限与 `MulticastLock`，实现 `LanSessionAdapter`、`SpatialPlaneFloorAdapter`、`PeerSyncSystem`、`DebugStickmanVisualizer` 与 `LanDebugPanelView`，验证切前后台 `MainStage` 重建不断连。

### Phase D：PC 桌面端 + `SpatialPlaneDemo` 双端联调验收标准
1. **LAN 发现与加密入房**：PICO 通过 `DiscoverLANServersJSON` 扫到 PC 端 `vrm-server`，以 `ClientTypeXR (1)` 加密握手进入大厅，PC 桌面端玩家列表正确显示 XR 玩家。
2. **坐标传输与 `PlacementRoot` / `FLOOR` 对齐**：PC 端移动/蹲趴/回座与 PICO 头显走动在双端实时同步；PICO MR 视野中远端调试标识贴合 `FLOOR` 平面高度，且支持一键重置 `PlacementRoot`。
3. **骨骼动画双向预览（火柴人 ↔ VRM）**：
   - PC 端播放 `.vrma` 或 `CharacterAnimator`（跑/跳/蹲/趴/挥手）时，PICO 端火柴人骨架动作方向、左右手及大拇指朝向完全正确（`reflectX` 无镜像错误）；
   - PICO 端开启本地程序化测试骨骼发送后，PC 端 VRM 角色同步做出对应动作，切前后台与弱网下 PICO 帧率稳定无阻塞。
4. **可选加密文件通道验证**：触发一次 `EnsurePlainAvatarFile` / `UploadAvatarFile`，确认收敛加密下载、SHA-256 校验与本地缓存命中均正常（为后续接入 `Miraru AssetStore` 铺平道路）。

---

## 7. 向 Miraru 正式工程迁移路径（验收后）

当 `SpatialPlaneDemo` 完成联机验证后，迁入 `Miraru`（`net.aosaka.miraru`）只需 3 步平替，Go 层与核心 Kotlin 代码几乎零重写：
1. **迁移 `lan/core/*` → `Miraru` `Packages/core-lan`**：保留 `HumanoidPoseFrame`、`CompactFrameCodec` 与端口接口，直接接入 `Miraru` 主干姿态总线。
2. **替换 `PeerSyncSystem` + `DebugStickmanVisualizer` → `Miraru` `RemotePeerDriver`**：将远端解码出的右手系 `HumanoidPoseFrame` 直接投喂给 `Miraru` 的 `CharacterGroup` 槽位（走 `VRMToUSD` + `.usdr` + `CharacterRigProfile` + `SkeletonPoseComponent` / `BlendShapeCompositor` 完整渲染管线），移除临时火柴人可视化。
3. **对接 `FloorHeightProvider` 与 `AssetStore`**：将 `SpatialPlaneFloorAdapter` 替换为 `Miraru` 现成的 `FloorHeightProvider` 与 `PlacementRoot`；将 `EnsurePlainAvatarFile` 返回的文件句柄直接交给 `Miraru` 的 `AssetStore` 按 Hash 入库与转码。
