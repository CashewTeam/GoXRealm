# VRM 联机客户端 — Godot 4 跨平台客户端架构与开发计划（VRMLanGodot）

> 配合文档：[项目说明 (README)](../README.md) | [Godot 客户端说明](../../VRMLanGodot/README.md) | [系统架构设计](architecture.md) | [通信协议规范 (v3.0)](protocol.md) | [第四阶段开发计划归档 (v4.0 PICO)](archive/dev-plan-pico.md) | [第五阶段开发计划归档 (v5.0 Web/WebXR)](archive/web-dev-plan.md)
> 状态图例：`[ ]` 待开始 · `[/]` 进行中 · `[x]` 已完成

> **最新进度里程碑**：Godot 桌面端已完成 Phase G0 / G1 / G2 / G4 主体功能，并已落地 **MToon FILMIC 抗过曝修复**、**ESC 独立视频设置面板（`VideoSettingsPanel.gd`）** 与 **AI Bot 模式全量迁移（`-- --bot` + 14 MCP 工具 + 寻路/视觉/ASR）**；当前 `VRMLanGodot` + `vrm-bridge` 已正式接替成为活跃桌面与 Bot 客户端，原 MyGo WebUI + Three.js 桌面端已归档。

---

## 1. 阶段总览、多端战略定位与开发环境

本计划定义面向 **Windows / macOS / Linux 桌面端、SteamVR / PCVR、以及 Quest / Android 跨平台端** 的 **Godot 4 客户端（独立工程目录 `E:\github\VRMLanGodot`）** 架构设计、PoC 验证关卡与分阶段实施路线。

在整体多端生态中，各客户端定位如下：
- **PICO OS 6（原生 Kotlin Spatial SDK + `vrmclient.aar`）**：专注 PICO Shared/Full Space 原生空间体验、Miraru 腕上毛玻璃 UI 与原生 `SpatialAudioTrackExtension` 空间音频（已于 Phase 15~20 落地）。
- **Apple Vision Pro（原生 Swift + RealityKit / SwiftUI + Go `XCFramework`）**：后续专注系统级眼动+捏合交互、ARKit 空间重建与原生空间音频。
- **其余全平台（`E:\github\VRMLanGodot`，Godot 4.7.2）**：统一承载 Windows / macOS / Linux 桌面端、PCVR（OpenXR）与 Quest / Android 端，通过 **Go Sidecar（桌面）** 或 **复用 `vrmclient.aar`（Android/Quest）** 直接复用 `VRMLanServer` 纯 Go 核心层。
- **单一事实源**：所有客户端共享 `src/shared` + `src/server` + `src/client/core`，保持单端口 `:25545`、零 TLS 证书局域网开箱直连、X25519 + AES-256-GCM 端到端加密、`v2:` 收敛加密 VRM 缓存与标准 OSC 1.0 VMC 姿态全端互通。

### 本机开发环境与资产路径

| 项目 | 路径 / 版本 | 说明 |
| :--- | :--- | :--- |
| **Godot 工程目录** | `E:\github\VRMLanGodot` | 独立 Godot 4 客户端工程根目录（与 `VRMLanServer` 平级隔离） |
| **Godot 版本与目录** | `Godot_v4.7.2-stable_win64` (`D:\Program Files\Godot_v4.7.2-stable_win64`) | 编辑器：`Godot_v4.7.2-stable_win64.exe`；控制台/无头测试：`Godot_v4.7.2-stable_win64_console.exe` |
| **Go 核心层与协议仓库** | `E:\github\VRMLanServer` | 提供 `src/shared`、`src/server`、`src/client/core`、`src/client/desktop/bridge.go` 与 `bin/android/vrmclient.aar` |
| **VRM 测试样本资产** | `E:\github\VRMLanServer\assets\VRM\` | `霞月汐.vrm`、`AliciaSolid.vrm`、`Seed-san.vrm`、`VRM1_Constraint_Twist_Sample.vrm`（覆盖 VRM 0.x / 1.0 与多子网格形态键） |
| **VRMA 测试动画资产** | `E:\github\VRMLanServer\assets\VRMA\` | `篮球-1174帧.vrma`、`舞蹈-478帧.vrma`、`なぜ謎ANSWER.vrma` |
| **核心外部插件** | `godot-vrm`（V-Sekai） / `godot-xr-tools` / `godot_openxr_vendors` | 运行时 VRM 加载与 MToon/SpringBone 支持；OpenXR（Phase G5 按需引入） |

### 已核验的关键工程决策与防坑准则

1. **Go Sidecar 无头抽离（零 CGO、极小改动）**：
   - 经代码核查，[`src/client/desktop/bridge.go`](../src/client/desktop/bridge.go)（2334 行）对 `mygo` 的耦合**仅存在于两处原生文件弹窗**：`handleModelsPick`（L969）与 `handleModelRelocate`（L1102）。
   - 将文件选择抽离为可选的 `FilePicker` 回调接口后，即可新增无头 CLI 入口编译跨平台 `vrm-bridge(.exe)`（纯 Go `CGO_ENABLED=0`），既保留原有 `vrm-client-desktop.exe` 与 `vrm-bot.exe` 零破坏运行，又让 Godot 桌面端免于折腾 GDExtension 与 CGO 跨语言内存管理。
2. **Sidecar 进程保活防僵尸 + 本机 Token 鉴权**：
   - Godot 桌面端启动子进程：`vrm-bridge --listen 127.0.0.1:0 --config <path> --exit-on-stdin-eof`。
   - Sidecar 绑定回环随机端口后向 `stdout` 输出单行 JSON 握手信息：
     ```json
     {"addr":"127.0.0.1:54321","token":"<32位随机hex>","pid":12345}
     ```
   - 所有 `/bridge/*` HTTP 请求校验 `X-Bridge-Token` 请求头（`/bridge/ws` 支持 `?token=` 校验），防止本机其他网页或进程越权调用。
   - Sidecar 后台阻塞监听 `os.Stdin`：只要 Godot 正常关闭、强杀或崩溃引起 `stdin` EOF，Sidecar 在 1 秒内优雅断房、停止内置服务端并退出，彻底杜绝僵尸进程与端口占用残留。
3. **跨宿主通信抽象层（桌面 Sidecar <-> Android/Quest AAR）**：
   - Godot 侧定义统一 `BridgeTransport` 抽象基类：Windows / macOS / Linux 桌面端实例化 `GoSidecarTransport`（HTTP + WebSocket）；后续扩展 Android / Quest 时切换 `AndroidAarTransport`（通过 Godot Android Plugin 直接桥接已有 [`bin/android/vrmclient.aar`](../bin/android/vrmclient.aar)），上层场景、角色、音频、UI 业务零分叉。
4. **右手坐标系与前向朝向边界统一对齐**：
   - 通信协议采用 **右手坐标系（Y 轴向上，`+Z` 向前，单位：米）**（见 [`docs/protocol.md`](protocol.md)）；Godot 4 同样为右手 Y-Up，但默认 **`-Z` 为角色与相机前向**（VRM 1.0 规范模型面向 `+Z`，`godot-vrm` 内部按需做模型空间对齐）。
   - 必须在 Phase G1 的 `VrmLoader`、`OscVmcCodec` 与 `Transform` 收发边界统一验证并固定 180° Y 轴朝向换算，确保 Godot 端与 Three.js 桌面端、PICO 原生端、AI Bot 同房时世界位置、朝向与左右手动作 100% 一致，绝不出现镜像或背对背。
5. **PoC 优先与硬性 Go/No-Go 门禁**：
   - 与 `@pixiv/three-vrm` 相比，`godot-vrm` 在运行时动态加载外部 `.vrm` 字节流、多子网格形态键修复、MToon 材质及 `.vrma` 动画支持上存在潜在风险。因此 **Phase G0 ~ G3 严格作为 PoC 验证阶段**，必须先在 **Phase G1** 跑通仓库全部 4 个样本 VRM 模型加载与跨端 VMC 动作同步门禁，通过后再投入 Phase G4 ~ G6 全量功能开发。
6. **一套 `Control` UI 复用于桌面与 OpenXR + Jolt 原生碰撞**：
   - 大厅、模型库、设置与房内控台全部采用 Godot 原生 `Control` 节点搭建；桌面模式下直接作为 2D HUD 叠加，OpenXR 模式下装入 `SubViewport` 挂在左手腕或空间浮窗上支持手柄射线点击。
   - 收到 `xr_world_sync` 压缩网格后，使用 Godot 内置 zlib 解压生成 `ArrayMesh` 与 `ConcavePolygonShape3D`，交由 Godot 4 内置 **Jolt Physics + `CharacterBody3D`** 自动处理地面支撑、滑移与自动登阶，无需像前端那样手写碰撞引擎。

| 阶段 | 类别 | 名称 | 核心目标 | 状态 |
| :--- | :---: | :--- | :--- | :---: |
| **Phase G0** | PoC | Go 无头 Sidecar（`vrm-bridge`）抽离与契约扩展 | 解耦 `bridge.go` 两处 `mygo` 弹窗，新增 `src/client/cmd/bridge`，实现 `stdout` 握手、`X-Bridge-Token`、`stdin` EOF 防僵尸与 `/bridge/models/add` | `[x]` |
| **Phase G1** | PoC (**门禁**) | Godot 4.7.2 初始化、VRM 运行时加载与跨端 VMC 对齐 | 初始化 `E:\github\VRMLanGodot`，验证 `godot-vrm` 加载 4 个 VRM 样本与 `.vrma` 方案，实现 `OscVmcCodec` 并与桌面端同房对齐 | `[x]` |
| **Phase G2** | PoC | Sidecar 托管、基础联机循环与远端 VRM 渲染 | 实现 `GoSidecarTransport` + `BridgeClient`，完成进房、座位导引、WASD 移动/蹲趴跳、1P/3P 切换、25Hz VMC 双向同步、聊天气泡与远端 VRM 加载 | `[x]` |
| **Phase G3** | PoC | 3D 空间语音与 XR 空间网格 Jolt 碰撞 | 实现 16kHz Mono PCM16 麦克风采集与 `AudioStreamPlayer3D` 空间语音/口型，以及 `xr_world_sync` 网格解压渲染与 Jolt 碰撞漫游（待真机 PICO 联调） | `[/]` |
| **Phase G4** | 正式版 | 完整桌面大厅、内置开服、视频设置与 Bot 迁移对齐 | 对齐原桌面端与 Bot 端全部功能（多档案/模型库/收藏服/LAN/内置开服/VRMA/程序化动画 + `FILMIC` + 独立视频设置面板 + `--bot` AI Bot 迁移）；原 WebUI 桌面端已归档 | `[x]` |
| **Phase G5** | 正式版 | OpenXR 跨平台 XR 模式（PCVR / Quest 共用） | 接入 OpenXR（`XROrigin3D`、VR/MR 透视、手柄/手追移动与射线换座、3 点/手追 IK 复用 VMC 同步、`SubViewport` 空间控台） | `[ ]` |
| **Phase G6** | 正式版 | Android/Quest AAR 桥接与全平台发布流水线 | 封装 Godot Android Plugin 复用 `vrmclient.aar`（`AndroidAarTransport`），产出 Win/macOS/Linux/Android 自动化打包流水线 | `[ ]` |

---

## 2. 总体系统架构与 `VRMLanGodot` 目录规划

```mermaid
flowchart LR
    subgraph GodotApp["Godot 4.7.2 客户端 (E:/github/VRMLanGodot)"]
        UI["Control UI 层\n大厅 / 模型库 / 房内菜单 / 调试面板\n(桌面 2D 叠加 | OpenXR SubViewport 空间面板)"]
        SCENE["场景与物理层 (Jolt Physics 3D)\nWorldController + CharacterBody3D + XrMeshWorld"]
        AVATAR["角色与姿态层\nVrmLoader (godot-vrm) + VrmAvatarController\nOscVmcCodec (25Hz) + 表情口型 + SpringBone"]
        AUDIO["音频引擎 (VoiceEngine)\nAudioEffectCapture (16kHz PCM16)\nAudioStreamPlayer3D + AudioStreamGenerator"]
        XR["OpenXR 扩展层 (OpenXrRig)\nXROrigin3D + 手柄/手追 IK + VR/MR 透视"]
        TRANS["BridgeClient + BridgeTransport 抽象\nGoSidecarTransport (桌面) | AndroidAarTransport (移动)"]
    end

    subgraph GoSidecar["Go 无头 Sidecar: vrm-bridge (CGO_ENABLED=0)"]
        BR["src/client/desktop/bridge 核心\nHTTP REST + WS (/bridge/ws) + Token 鉴权 + stdin EOF 退出"]
        CC["src/client/core\nX25519 + AES-256-GCM + v2 收敛加解密\nUDP LAN 发现 + client_config.json"]
        EMB["embedded_server.go\n进程内一键开服 + 明文模型直出"]
    end

    UI --> TRANS
    SCENE --> TRANS
    AVATAR --> TRANS
    AUDIO --> TRANS
    XR --> AVATAR
    XR --> UI
    TRANS <-->|"127.0.0.1 HTTP + WS\n(或 JNI 调用 vrmclient.aar)"| BR
    BR --> CC
    BR --> EMB
    CC <-->|"单端口 :25545 (TCP/UDP, 无需 TLS)"| SRV["VRMLanServer\n(连接 Desktop / PICO / VisionPro / Bot)"]
```

### `E:\github\VRMLanGodot` 推荐目录结构

```text
E:\github\VRMLanGodot\
├── project.godot                      # Godot 4.7.2 工程配置 (启用 Jolt Physics 3D, Forward+/Mobile)
├── addons/
│   ├── vrm/                           # godot-vrm 插件 (VRM 0.x/1.0 运行时导入 + MToon + SpringBone)
│   └── godot-xr-tools/                # OpenXR 交互组件 (Phase G5 引入)
├── bin/                               # 本地开发/打包放置的 Go Sidecar 二进制 (vrm-bridge.exe 等)
├── assets/
│   ├── fonts/                         # 中文字体资源 (避免系统字体回退异常)
│   └── animations/                    # 移植自 VRMLanServer 的 characterAnimations.json 等
├── src/
│   ├── autoload/
│   │   ├── BridgeClient.gd            # 全局联机状态、WS 信令/二进制帧调度与心跳
│   │   └── AppState.gd                # 档案、房间状态、权限、相机模式与信号总线
│   ├── net/
│   │   ├── BridgeTransport.gd         # 传输层基类 (定义桌面 Sidecar 与 Android AAR 统一接口)
│   │   ├── GoSidecarTransport.gd      # 启动/监控 vrm-bridge 进程 + HTTP/WS 通信
│   │   └── AndroidAarTransport.gd     # Phase G6: 对接 vrmclient.aar Godot Android Plugin
│   ├── avatar/
│   │   ├── VrmLoader.gd               # 运行时字节流加载 VRM + 朝向归一化 + 多网格表情修复
│   │   ├── StickmanAvatar.gd          # 默认火柴人占位骨架 (加载远端 VRM 期间兜底)
│   │   ├── OscVmcCodec.gd             # OSC 1.0 #bundle + 12B 二进制帧编解码 + 55 骨映射
│   │   ├── CharacterAnimator.gd       # 数据驱动待机/走/跑/跳/蹲/趴状态机
│   │   ├── VrmAvatarController.gd     # 本地/远端骨骼插值、口型、眨眼、1P 头部隐藏
│   │   └── LocalPlayerController.gd   # CharacterBody3D 物理移动、视角与 25Hz 上报
│   ├── world/
│   │   ├── WorldController.gd         # 默认环境、座位导引圆盘、远端玩家实体管理
│   │   ├── SeatingMath.gd             # 严格对齐 protocol/seating.go 的 Round / Side-by-side 计算
│   │   ├── XrMeshWorld.gd             # xr_world_sync 二进制解码 + ArrayMesh + Jolt 碰撞体
│   │   └── OverheadHud3D.gd           # 玩家头顶名牌、说话绿点与多行聊天气泡
│   ├── audio/
│   │   └── VoiceEngine.gd             # 16kHz PCM16 采集重采样、VAD/PTT 与 3D 空间语音回放
│   ├── xr/
│   │   ├── OpenXrRig.gd               # Phase G5: OpenXR 会话、MR 透视与 XROrigin3D 落座校准
│   │   ├── XrLocomotion.gd            # 摇杆移动、Snap Turn、瞬移与射线换座
│   │   └── XrAvatarIK.gd              # HMD + 双手柄/手追 IK 写入 Skeleton3D -> 走 VMC 同步
│   └── ui/
│       ├── Main.tscn / Main.gd        # 根场景与 Lobby <-> InWorld 切换
│       ├── lobby/                     # 档案快切、收藏服、LAN 扫描、内置服、模型库、直连弹窗
│       └── hud/                       # 房内左上角坐标/RTT、ESC 菜单、Tab 玩家表、聊天与表情调试
└── tests/                             # Godot --headless 可执行的单元测试脚本
    ├── test_osc_vmc_codec.gd
    ├── test_seating_math.gd
    ├── test_xr_mesh_codec.gd
    └── test_vrm_samples.gd
```

---

## 3. 分阶段详细设计与任务清单

### Phase G0（PoC）：Go 无头 Sidecar（`vrm-bridge`）抽离与契约扩展

> 目标：在 `VRMLanServer` 仓库内将现有桌面桥接逻辑抽离为独立无 GUI 的跨平台 Sidecar 二进制，耗时约 1~2 天。

1. **解除 `bridge.go` 对 `mygo` 的编译依赖（[`src/client/desktop/bridge.go`](../src/client/desktop/bridge.go)）**：
   - 定义平台文件选择器抽象：
     ```go
     type FilePicker interface {
         PickVRMFiles(multiple bool) ([]string, bool, error)
     }
     ```
   - 仅保留 `mygo` 入口（`app.go`）向 `localBridge` 注入 `mygo.Dialog.Open` 实现；`SetWindow` / `getWindow` 收口至桌面 WebUI 壳内部，使 `localBridge` 核心可完全不依赖 `github.com/egoist/mygo` 构建（或拆入独立内部文件/子包）。
2. **新增无头 Sidecar 入口（新增 `src/client/cmd/bridge/main.go`）**：
   - 支持 CLI 参数：`--listen`（默认 `127.0.0.1:0`）、`--config`（默认 `client_config.json`）、`--bot-config`、`--token`（未传时自动生成 32 位随机 hex）、`--exit-on-stdin-eof`（默认 `true`）；
   - 启动成功后向 `stdout` 写入单行 JSON 握手对象并 `Flush`：`{"addr":"127.0.0.1:<port>","token":"<token>","pid":<pid>}`，其余日志全部输出到 `stderr`（避免污染 `stdout` 解析）；
   - 监听 `os.Stdin` 读取直到 EOF，以及 `SIGINT`/`SIGTERM` 信号，触发 `bridge.Stop()` 优雅断开房内连接并关闭内嵌服务端；
   - 增加本机 Token 中间件：当配置了 Sidecar Token 时，校验 HTTP 请求头 `X-Bridge-Token` 或 `/bridge/ws?token=`。
3. **补齐面向 Godot 原生客户端的 REST 端点（[`bridge.go`](../src/client/desktop/bridge.go)）**：
   - **`POST /bridge/models/add`**：接收 `{"paths": ["C:\\...\\a.vrm"]}`（由 Godot 原生 `FileDialog` 多选返回），直接复用与 `handleModelsPick` 相同的 SHA-256 索引、校验与模型库落盘逻辑；
   - **增强 `POST /bridge/models/{id}/relocate`**：若请求体包含 `{"path": "..."}`，直接使用该路径重定位，不再尝试弹出 `mygo` 文件框；
   - **增强 `POST /bridge/connect`**：接受可选字段 `"clientType": 1 | 2`（默认走 `effectiveClientType()`），使 Godot 桌面端传 `2`、Godot OpenXR 端传 `1`；
   - **新增 `POST /bridge/xr/world-sync`**：透传 `protocol.XRWorldSyncData` 到 `client.SendXRWorldSync(...)`，为 Phase G5 Godot OpenXR 扫描网格留好口子。
4. **构建集成（[`scripts/build.ps1`](../scripts/build.ps1) / 新增 `scripts/build-bridge.ps1`）**：
   - 输出 `bin/client/vrm-bridge.exe`，并验证同时支持 `GOOS=darwin` / `GOOS=linux` 交叉编译。

- **任务项**
  - [x] 重构 `src/client/desktop/bridge.go` 将两处 `mygo.Dialog.Open` 抽离为 `FilePicker` 接口（保持 `vrm-client-desktop.exe` 与 `vrm-bot.exe` 编译与行为不变）。
  - [x] 新增 `src/client/cmd/bridge/main.go`，实现 `--listen` / `--config` / `--token` / `--exit-on-stdin-eof`、单行 `stdout` 握手 JSON 及鉴权中间件。
  - [x] 在 `bridge.go` 新增 `POST /bridge/models/add`、带路径参数的 `relocate`、`POST /bridge/connect` 的 `clientType` 覆盖及 `POST /bridge/xr/world-sync`。
  - [x] 编写 `src/client/desktop/bridge_sidecar_test.go`（覆盖 Token 鉴权、`models/add`、`clientType` 握手与 `stdin` EOF 退出）并新增 `scripts/build-bridge.ps1`。

---

### Phase G1（PoC 核心关卡）：Godot 4.7.2 初始化、VRM 运行时加载与跨端 VMC 对齐

> 目标：在 `E:\github\VRMLanGodot` 建立工程并打穿**最大技术风险（VRM 运行时加载 + VMC 骨骼四元数对齐 + VRMA 调研）**，耗时约 2~3 天。

1. **工程初始化与 插件集成（`E:\github\VRMLanGodot`）**：
   - 使用 `D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64.exe` 初始化 Godot 4.7.2 工程：开启 Jolt Physics 3D 物理引擎、配置默认渲染管线与抗锯齿、安装适配 Godot 4.x 的 `godot-vrm`（V-Sekai）插件至 `addons/vrm/`。
2. **`VrmLoader.gd` 运行时加载与兼容修复**：
   - 验证通过 `GLTFDocument` + `VRMDocumentExtension` 的 `append_from_buffer(bytes, "", state)` 从内存字节流动态加载模型（对应后续 Go Sidecar `/bridge/avatar/{hash}` 返回的明文流）；
   - 逐一实测 [`E:\github\VRMLanServer\assets\VRM\`](file:///e:/github/VRMLanServer/assets/VRM) 的 4 个模型：
     - `霞月汐.vrm`、`Seed-san.vrm`（通用 VRM 0.x / 1.0）；
     - `AliciaSolid.vrm`（重点核验**多子网格面部 BlendShape / 形态键**是否因空子网格丢失，必要时复刻 [`VrmAvatar.ts`](../src/client/desktop/frontend/src/vrm/VrmAvatar.ts) 的 `repairVrmExpressionBinds` 修复逻辑）；
     - `VRM1_Constraint_Twist_Sample.vrm`（重点核验 VRM 1.0 约束与 SpringBone）。
   - 核验模型导入后的根节点面向：确保与 `VRMLanServer` 协议约定的局部/世界朝向完全一致，记录 SpringBone 瞬移重置（`reset`）API。
3. **`OscVmcCodec.gd` 与 12B 二进制协议实现**：
   - 纯 GDScript 实现 Big-Endian 12B 包头编解码（对照 [`src/client/desktop/frontend/src/bridge/protocol.ts`](../src/client/desktop/frontend/src/bridge/protocol.ts)）与 OSC 1.0 `#bundle` 编解码（对照 [`oscVmc.ts`](../src/client/desktop/frontend/src/vrm/oscVmc.ts)）：
     - `/VMC/Ext/Bone/Pos`：`string boneName, float px, py, pz, qx, qy, qz, qw`；
     - `/VMC/Ext/Blend/Val`：`string blendName, float val`；
     - `/VMC/Ext/Blend/Apply`；
   - 编写 **55 根 VRM 标准骨骼 ↔ Godot `SkeletonProfileHumanoid` 映射表**，并在边界验证四元数手性与朝向转换（VRM `+Z` vs Godot `-Z`）。
4. **`.vrma` 动画可行性调研**：
   - 使用 [`assets/VRMA/`](file:///e:/github/VRMLanServer/assets/VRMA) 样本测试 `GLTFDocument` 解析 `VRMC_vrm_animation` 扩展提取骨骼动画轨道并驱动 `Skeleton3D` 的方案，输出明确的实施结论（原生节点映射 vs 轻量 JSON/GLB 动画提取器）。

> **Phase G1 Go/No-Go 门禁标准**：
> 1. 4 个仓库测试 VRM 均能从 `PackedByteArray` 运行时无报错加载，MToon 渲染正常、面部 `aa`/`blink` 表情可控、SpringBone 移动不炸骨；
> 2. 与现存 `vrm-client-desktop.exe` 连入同一 `vrm-server.exe`（或手写 WS 回环验证），互相看到的坐标、正反朝向、抬左右手与表情权重完全一致，无镜像反转。

- **任务项**
  - [x] 在 `E:\github\VRMLanGodot` 创建 Godot 4.7.2 工程，配置 Jolt Physics 3D 并接入 `godot-vrm` 插件（已修复 Godot 4.7 下 `VRMC_vrm.gd` 蒙皮网格空引用）。
  - [x] 实现 `src/avatar/VrmLoader.gd` 与 `tests/test_vrm_samples.gd`，跑通 4 个 `assets/VRM/*.vrm` 字节流加载、表情绑定检查与 SpringBone 重置（实测 4 个模型均 `faces_plus_z = true`，`aa`/`blink` 驱动通过）。
  - [x] 实现 `src/avatar/OscVmcCodec.gd` 与 `tests/test_osc_vmc_codec.gd`（Headless 单元测试验证 OSC `#bundle` 与 12B 帧头字节级互通）。
  - [x] 实测 4 个 VRM 样本 VMC 骨骼写入/读回闭环及 3 个 `.vrma` 样本调研（`GLTFDocument` 可直接解析出 `VRMC_vrm_animation.humanoid.humanBones` 与 50~53 条 `AnimationPlayer` 轨道供 Phase G4 重定向）。

---

### Phase G2（PoC 联机闭环）：Sidecar 托管、基础联机循环与远端 VRM 渲染

> 目标：跑通 Godot 启动 Sidecar → 连入服务器 → 双向位置/VMC/文字/头像同步，耗时约 2~3 天。

1. **传输抽象与 Sidecar 生命周期托管（`BridgeTransport.gd` + `GoSidecarTransport.gd` + `BridgeClient.gd`）**：
   - `GoSidecarTransport.gd` 启动 `vrm-bridge.exe`（通过 `OS.execute_with_pipe` 保留 `stdin` 管道），读取首行 JSON 获取 `addr` 与 `token`，使用 `HTTPRequest` 与 `WebSocketPeer`（`_process` 每帧 `poll()`）转发所有信令与二进制流；程序退出时主动 `POST /bridge/disconnect` 并关闭管道确保 Sidecar 退出。
2. **默认场景、座位几何与本地玩家控制器（`WorldController.gd` + `SeatingMath.gd` + `LocalPlayerController.gd`）**：
   - 复刻 [`seating.ts`](../src/client/desktop/frontend/src/scene/seating.ts) 在 `SeatingMath.gd` 中精确计算 `Round`（默认直径 3.75m、`12 点位屏占 Screen`、`#1~#7` 围坐面向圆心）与 `Side by side` 座位变换；渲染地面圆盘与编号导引；
   - `LocalPlayerController.gd` 基于 `CharacterBody3D` 实现 WASD 移动、Shift 疾跑、Space 跳跃、`C` 蹲下、`Z` 趴下、`R` 回座、`F5` 切换第一/第三人称视角（第一人称通过 `VisualInstance3D.layers` + `Camera3D.cull_mask` 隐藏本地 VRM 头部网格，不隐藏远端玩家）。
3. **远端玩家管理与基础状态同步（`VrmAvatarController.gd` + `StickmanAvatar.gd` + `OverheadHud3D.gd`）**：
   - 以 25Hz 发送本机 `TRANSFORM`（40B）与 `VMC_OSC`；对远端玩家位置/四元数/骨骼四元数进行指数平滑插值；
   - 远端玩家进房先显示 `StickmanAvatar`（火柴人占位），异步请求 Sidecar 解密后的明文 URL `/bridge/avatar/{hash}?encrypted=...&iv=...` 获取字节流后热切换为真实 VRM；
   - 头顶挂 `SubViewport` / `Label3D` 展示昵称与 5.2s~12s 自动消隐的多行聊天气泡。

- **任务项**
  - [x] 实现 `BridgeTransport.gd`、`GoSidecarTransport.gd` 与 `autoload/BridgeClient.gd`（含 Sidecar 自动拉起、Token 鉴权与断链清理；`test_sidecar_e2e.gd` 已实测握手/内嵌服/WS/加密头像上传解密回载与无僵尸进程退出）。
  - [x] 实现 `SeatingMath.gd` 与 `tests/test_seating_math.gd`，对照 Go `protocol/seating_test.go` 与 `seating.ts` 校验几何完全一致（`ALL SeatingMath TESTS PASSED`）。
  - [x] 实现 `WorldController.gd`、`LocalPlayerController.gd`、`VrmAvatarController.gd`、`StickmanAvatar.gd` 与 `OverheadHud3D.gd`。
  - [x] 构建最小联机 UI 入口（`src/ui/Main.tscn` + `Main.gd`，含内嵌服务端开关、填服务地址/昵称/选本地 VRM 加入、1P/3P 切换、聊天流），并通过 headless `--quit` 启动校验与 Sidecar E2E 联调。

---

### Phase G3（PoC 媒体与空间）：3D 空间语音与 XR 空间网格 Jolt 碰撞

> 目标：验证 Godot 的语音音质/延迟及 XR 实景扫描房间内的原生 Jolt 物理漫游，耗时约 2~3 天。

1. **实时 3D 空间语音引擎（`src/audio/VoiceEngine.gd`）**：
   - **采集端**：配置麦克风总线挂载 `AudioEffectCapture`，在固定间隔读取浮点采样、线性重采样为 **16 kHz Mono PCM16 20ms（320 samples / 640 bytes）**，计算 RMS 驱动 `VAD`（含 260ms hangover 拖尾）或 `PTT（V 键）`，组包 `MSG_VOICE`（`FLAG_VOICE_PCM16`）发送给 Sidecar（由 Go 核心加密转发）；
   - **播放端**：每位远端玩家在头部挂 `AudioStreamPlayer3D`（配 `AudioStreamGenerator`，启用距离衰减与空间方位），维护 40~60ms 轻量抖动缓冲将下行 16kHz PCM16 写入播放缓冲区；同步输出每玩家平滑 RMS 驱动本地/远端 VRM `aa` 口型与头顶绿色说话标识。
2. **XR 空间网格解码与 Jolt 物理碰撞（`src/world/XrMeshWorld.gd`）**：
   - 严格对照 [`XRMeshCodec.ts`](../src/client/desktop/frontend/src/scene/XRMeshCodec.ts) 解码 `xr_world_sync` 增量包：Base64 → `PackedByteArray.decompress_dynamic(-1, FileAccess.COMPRESSION_DEFLATE)`（zlib）→ `vertexCount(u16 LE)` / `indexCount(u32 LE)` / `flags(u8)` → `int16 LE` 毫米顶点转米 → `uint16 LE` 索引 → 25 类逐顶点语义色；
   - 使用 `ArrayMesh` 渲染语义着色网格（支持线框切换与语义聚类 3D 标签），同时调用 `mesh.create_trimesh_shape()`（`ConcavePolygonShape3D`）挂入 `StaticBody3D`，让 `CharacterBody3D` 直接在 PICO 原生端扫描的实景房屋/桌椅/楼梯上行走与登阶。

- **任务项**
  - [x] 实现 `src/audio/VoiceEngine.gd` 与 `tests/test_voice_engine.gd`（16kHz 线性重采样、VAD/PTT/静音/耳返自测、远端 `AudioStreamPlayer3D` 抖动缓冲播放与 `aa` 口型/绿名联动，已在 `project.godot` 开启 `audio/driver/enable_input=true`）。
  - [x] 实现 `src/world/XrMeshCodec.gd`、`src/world/XrMeshWorld.gd` 与 `tests/test_xr_mesh_codec.gd`（实测 RFC 1950 `0x78` zlib 编解码、语义聚类标签、线框/标签切换与 Jolt `ConcavePolygonShape3D` 碰撞生成，门/开口自动免碰撞）。
  - [ ] 联合 PICO 原生客户端开房接管 XR 世界，实测 Godot 客户端在真实头显扫描房间内走动与语音对话（真机联调待现场 PICO 设备接入验证）。

---

### Phase G4：完整桌面大厅与房内管理体验对齐（正式版功能补齐）

> 目标：将 PoC 升级为可日常替代现有桌面原型的完整跨平台客户端（对齐 `README.md` 全部桌面能力）。

1. **Minecraft 风格多人大厅 UI（`src/ui/lobby/`）**：
   - 顶部工具栏：多玩家档案快切与 CRUD（重命名/UUID 复制/默认头像）、原生多选 `FileDialog` 添加外部 `.vrm` 至模型库（`POST /bridge/models/add`、别名编辑、重定位、移除）、内置服务端一键启停/端口与密码配置/复制局域网 IP/「加入本机」；
   - 主体双区：收藏服务器列表（并发 Ping RTT、人数、密码锁标识、增删改）+ 局域网世界自动扫描（可配端口）+ 直接连接与密码校验弹窗。
2. **隐藏式房内 HUD 与管理控台（`src/ui/hud/`）**：
   - 左上角坐标与在线人数/RTT 卡片、左下角透明聊天流、`T` 键打开聊天输入栏、`Tab` 弹出在线玩家表、`ESC` 滑出/收起管理菜单；
   - 房间管理（刷新列表、新建房间、切房）、座位与布局（空座点选、`Round`/`Side by side` 切换、环形半径滑块、`R` 重置）、世界与场景（`Default`/`XR`/`USD` 切换、订阅开关、语义标签与线框开关）、成员管理员授撤、表情/口型调试面板（含 VAD 门限/增益调节）与 `.vrma` 播控。
3. **程序化角色动画引擎移植（`src/avatar/CharacterAnimator.gd`）**：
   - 读取 [`characterAnimations.json`](../src/client/desktop/frontend/src/vrm/animations/characterAnimations.json)，完整移植待机/走/跑/跳/滞空/落地缓冲/蹲下/趴下全身循环与 4 套手型微曲姿态，叠加 Smoothstep 状态平滑过渡与 60Hz SpringBone 插值。

- **任务项**
  - [x] 完成大厅全部 `Control` 视图与弹窗（`src/ui/UiTheme.gd` + `src/ui/lobby/LobbyView.gd`），对接 `BridgeClient` 全量配置、档案 CRUD、模型库（多选/重命名/重定位/移除）、收藏服务器 Ping、LAN 扫描与内置服务端启停/配置 API。
  - [x] 完成房内 HUD（`src/ui/hud/InWorldHud.gd`，含 `ESC`/`Tab`/`T` 状态机、房间/座位/布局半径/世界切换/成员管理员授撤/表情滑块与 `.vrma` 播控/VAD&PTT 语音面板）。
  - [x] 实现 `CharacterAnimator.gd`（加载 `characterAnimations.json` 驱动 10 态全身循环与 4 套手型 Smoothstep 过渡）与 `VrmaPlayer.gd`（3 个 VRMA 样本于 VRM 0.x/1.0 重定向通过），全套测试跑通。
  - [x] **MToon 抗过曝与独立视频设置面板**：将默认色调映射升级为 `TONE_MAPPER_FILMIC` 修复亮部过曝；在 ESC 菜单新增独立「视频设置」弹窗（`VideoSettings.gd` + `VideoSettingsPanel.gd`），支持渲染分辨率 `50%~200%`、抗锯齿、各向异性过滤、独占全屏/无边窗口/自由窗口及全屏分辨率预设并持久化至 `user://video_settings.cfg`。
  - [x] **AI Bot 端功能完整迁移至 Godot 端**：扩展 `vrm-bridge` CLI 参数（`--bot`、`--bot-config`、`--api-addr`、`--server`、`--password`、`--room`）与 ASR 查找，在 `VRMLanGodot` 实现 11 项前端 RPC、`BotController.gd`、`BotPathfinder.gd`（2.5D A* + Jolt 射线）、`VisionCapture.gd`（离屏 `SubViewport` JPEG + 视锥玩家）、`BotSettingsModal.gd`（含 14 工具 MCP JSON 一键复制）、`BotExpressionMixer`、顶栏人工接管条、右下角可折叠流式 ASR 监视器、输出静音与非破坏性低功耗渲染，全部 12 项 Godot Headless 测试（含 `test_bot_core.gd`、`test_bot_e2e.gd`、`test_video_settings.gd`）与 Go 单测全绿通过；原 MyGo WebUI + Three.js 桌面端与旧 `vrm-bot.exe` 正式标记为已归档。

---

### Phase G5：OpenXR 跨平台 XR 模式（PCVR / Quest 共用）

> 目标：让同一套 Godot 工程在 SteamVR / PCVR 与 Quest 等 OpenXR 设备上具备完整 VR / MR 能力。

1. **OpenXR 运行时与双模切换（`src/xr/OpenXrRig.gd`）**：
   - 初始化 `XRServer` OpenXR 接口，配置 `XROrigin3D` + `XRCamera3D` + 左右 `XRController3D` / `OpenXRHand`；
   - 支持 **VR 模式** 与 **MR 透视模式**（设置 `viewport.transparent_bg = true` 与 `xr_interface.environment_blend_mode = XRInterface.XR_ENV_BLEND_MODE_ALPHA_BLEND`，自动隐藏默认地板/立柱保留座位圆盘与远端玩家）；
   - 加入房间时以 `clientType = 1 (XR)` 握手（或在 Phase 21 协议落地后支持房内动态切换）。
2. **XR 输入操控与空间面板（`src/xr/XrLocomotion.gd` + `SubViewport` UI）**：
   - 左摇杆驱动 `CharacterBody3D` 移动（复用 Jolt 与 XR 网格碰撞）、右摇杆 Snap Turn（30°/45°）与地面弧线瞬移；手柄射线可点击地面座位圆盘换座；
   - 将 Phase G4 搭建好的房内 `Control` 面板直接放入 `SubViewport` 投射到左手腕或头前空间平面，配合 `Area3D` + 射线转换鼠标事件，实现零重复开发 UI 的空间点击操作。
3. **XR 3 点/手追 IK 驱动与 VMC 同步（`src/xr/XrAvatarIK.gd`）**：
   - 由 HMD + 左右手柄/手部追踪位姿驱动 VRM `Skeleton3D`（头颈对齐、站蹲高度映射、双臂 2-Bone IK + 肘部极向量防反折、手柄扳机/握把手指弯曲或 `OpenXRHand` 25 关节直接映射），结果自动由 `OscVmcCodec.gd` 以 25Hz 广播给全端。

- **任务项**
  - [ ] 配置 Godot OpenXR 导出与插件，实现 `OpenXrRig.gd`（VR/MR 透视与落座对齐）。
  - [ ] 实现 `XrLocomotion.gd`（摇杆移动/Snap Turn/瞬移/射线换座）与 `SubViewport` 3D 空间控台交互。
  - [ ] 实现 `XrAvatarIK.gd` 3 点/手追 IK 驱动并接入 25Hz VMC 同步，在 PCVR 或 OpenXR 模拟器完成双端互看验证。

---

### Phase G6：Android/Quest AAR 桥接与全平台发布流水线

> 目标：让 Godot 工程直接导出至 Android / Quest（不再需要 Sidecar 子进程），并固化全平台构建脚本。

1. **Godot Android Plugin 封装 `vrmclient.aar`（`AndroidAarTransport.gd`）**：
   - 在 Godot Android Plugin（Kotlin）中直接调用仓库现有的 [`bin/android/vrmclient.aar`](../bin/android/vrmclient.aar)（`mobile.MobileClient` 与 `mobile.EmbeddedServer`），按每帧批量轮询 `PollRemoteStates` / `PollVoiceFrames`（延续 Phase 15 零 JNI 风暴设计）；
   - 实现 `AndroidAarTransport.gd`，对外暴露与 `GoSidecarTransport.gd` 完全一致的信号与方法签名，使工程无需任何逻辑改动即可导出 Quest APK。
2. **跨平台构建与分发流水线**：
   - Windows：`Godot 导出 exe` + `vrm-bridge.exe`；
   - macOS：`Godot .app` Bundle（`Contents/MacOS/vrm-bridge` 通用二进制或对应架构）；
   - Linux：`Godot x86_64` + `vrm-bridge`；
   - Android / Quest：导出带 `vrmclient.aar` Plugin 的 `.apk`。

- **任务项**
  - [ ] 编写 Godot Android Plugin（Kotlin）包装 `vrmclient.aar`，实现 `AndroidAarTransport.gd` 并验证局域网连接与内嵌开服。
  - [ ] 编写跨平台 Sidecar 编译与 Godot CLI 自动化导出脚本，验证 Win / macOS / Linux / Quest 产物运行正常。

---

## 4. 开发与测试常用命令参考

### 启动 Godot 4.7.2 编辑器
```powershell
& "D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64.exe" --path "E:\github\VRMLanGodot" --editor
```

### 运行 Godot 无头单元测试（Phase G1~G3）
```powershell
& "D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64_console.exe" `
  --headless --path "E:\github\VRMLanGodot" --script res://tests/test_osc_vmc_codec.gd
```

### 构建 Go 无头 Sidecar 与全量测试（`E:\github\VRMLanServer`）
```powershell
$env:CGO_ENABLED = "0"
go test -count=1 ./src/shared/... ./src/server/... ./src/client/...
go build -o bin\client\vrm-bridge.exe ./src/client/cmd/bridge
```

---

## 5. 总体回归与多端联调验收清单

### 自动化验证
- [ ] `VRMLanServer` 仓库：`CGO_ENABLED=0 go test -count=1 ./src/shared/... ./src/server/... ./src/client/...` 全量通过（含 `vrm-bridge` 鉴权、`models/add` 与 `stdin` EOF 退出单测）。
- [ ] `VRMLanServer` 仓库：`.\scripts\build.ps1` 原有 `vrm-server.exe`、`vrm-server-ui.exe`、`vrm-client-desktop.exe`、`vrm-bot.exe` 构建无回归。
- [ ] `VRMLanGodot` 仓库：`Godot_v4.7.2-stable_win64_console.exe --headless` 下 `OscVmcCodec`、`SeatingMath`、`XrMeshCodec` 与 VRM 样本加载测试全部通过。

### PoC 阶段（G0 ~ G3）关键验收
- [ ] **Sidecar 生命周期**：启动 Godot 自动拉起 `vrm-bridge.exe`；强杀或正常关闭 Godot 后 `vrm-bridge.exe` 在 1 秒内自行退出，无后台残留进程。
- [ ] **Stage 1 Go/No-Go**：4 个测试 `.vrm` 加载、多子网格形态键、SpringBone 与跨端 VMC 骨骼/朝向全部对齐。
- [ ] **基础联机、语音与 XR 网格**：与现桌面端/PICO 端同房互看走动、互换 VRM、3D 空间语音清晰、在 PICO 扫描的 XR 实景网格内基于 Jolt 正常行走与上下台阶。

### 跨平台全生态联调验收（G4 ~ G6）
- [ ] **桌面跨系统**：Windows / macOS / Linux 运行 Godot 客户端均可通过 Go Sidecar 零配置局域网发现、一键内嵌开服与端到端加密联机。
- [ ] **OpenXR（PCVR / Quest）**：支持 VR 与 MR 透视切换、手柄/手追 3 点 IK 同步、`SubViewport` 空间菜单操作正常；Quest APK 复用 `vrmclient.aar` 独立运行无需 Sidecar。
- [ ] **多生态全端同房互通**：同一房间同时接入 **Godot 桌面端 (`Type 2`)**、**Godot OpenXR 端 (`Type 1`)**、**PICO 原生端 (`Type 1`)**、**AI Bot (`Type 0`)**（以及后续 **Apple Vision Pro 原生端 (`Type 1`)**），验证全端姿态、表情、语音、聊天与 XR 空间网格同步完全一致。
