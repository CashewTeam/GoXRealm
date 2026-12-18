# VRM 联机生态 Windows 开发环境说明（Go / Godot / PICO）

> 本文档专用于 **Windows 本机环境**，涵盖 **Go 服务端与 SDK（`VRMLanServer`）**、**Godot 桌面与 Bot 客户端（`VRMLanGodot`）** 以及 **PICO OS 6 XR 客户端（`VRMLanPICO`）** 三端开发环境。以下路径、环境变量与工具版本均已在当前 Windows 11 主机核验。

---

## 1. 本机基础环境与工具链（已核验）

### 1.1 平级工作区与核心产物同步关系

| 仓库目录 | 定位与职责 | 跨仓同步的关键产物 |
|---|---|---|
| `E:\github\VRMLanServer` | 纯 Go 服务端、`src/client/core`、`vrm-bridge` Sidecar、Android `vrmclient.aar` 源码 | `bin\client\vrm-bridge.exe` → `VRMLanGodot`<br>`bin\android\vrmclient.aar` → `VRMLanPICO` |
| `E:\github\VRMLanGodot` | 活跃桌面端（`Desktop (2)`）与 AI Bot 端（`Headless (0)`），基于 Godot 4.7.2 + Jolt Physics | 运行时自动拉起 `bin\vrm-bridge.exe` |
| `E:\github\VRMLanPICO` | PICO OS 6 Spatial SDK XR 客户端（原迁移自 `PICOArchive/SpatialPlaneDemo`） | `app\libs\vrmclient.aar` |

### 1.2 本机已安装的编译与调试工具链

| 项目 | 当前路径 / 版本 | 说明 |
|---|---|---|
| **操作系统** | Windows 11 (`10.0.26300`, `x64`) | 默认命令终端：`pwsh`（PowerShell） |
| **Go 工具链** | `C:\Program Files\Go\bin\go.exe`（`go1.27.4 windows/amd64`） | `GOROOT = C:\Program Files\Go`、`GOPATH = C:\Users\Con11\go`、全局建议 `CGO_ENABLED = 0` |
| **Go 辅助工具** | `C:\Users\Con11\go\bin` | 已装 `gomobile.exe`、`gobind.exe`、`mygo.exe` |
| **Godot 4.7.2（GUI）** | `D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64.exe` | 版本 `4.7.2.stable.official.ed1daf0bf`；用于打开编辑器与带窗口运行 |
| **Godot 4.7.2（Console/Headless）** | `D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64_console.exe` | 无头脚本、单元测试及需要查看实时 stdout/stderr 与退出码时使用 |
| **系统默认 `JAVA_HOME`** | `C:\Program Files\Microsoft\jdk-25.0.3.9-hotspot` | **JDK 25 与 PICO Gradle 8.10.2 / AGP 8.8.0 及 `gomobile`（`-source/-target 1.8`）不兼容**，构建前需切换为 JDK 21 |
| **可用 JDK 21（推荐）** | `C:\Program Files\Microsoft\jdk-21.0.11.10-hotspot` | Microsoft OpenJDK `21.0.11+10-LTS`（Android 构建与 `gomobile bind` 均推荐） |
| **Android Studio 自带 JBR** | `D:\Program Files\Android\Android Studio\jbr` | OpenJDK `21.0.8`（Android Studio 内置 Gradle JDK 可直接使用） |
| **Android SDK (`ANDROID_HOME`)** | `E:\AndroidSDK` | 已装 `platforms/android-34`、`android-35`、`android-36`、`android-37.0`，`build-tools/35.0.0`、`36.1.0`、`37.0.0` 等 |
| **Android NDK** | `E:\AndroidSDK\ndk\28.0.13004108`、`E:\AndroidSDK\ndk\28.2.13676358` | `scripts\build-android.ps1` 会自动选取最新版本用于 `gomobile bind` |
| **PICO SDK 根目录 (`PICO_HOME`)** | `E:\AndroidSDK\PICO` | 包含 `6.0` / `6.1` / `6.2` / `6.3`（当前工具链、知识库与工程均已迁移至 `6.3`；`6.2` 仅保留历史 `agent-vault` 与 `templates`） |
| **PICO OS 6 v6.3 工具链** | `E:\AndroidSDK\PICO\6.3` | Spatial Editor `6.3.8`、PICO Emulator `6.3.0`、PICO Agent Vault `6.3.0`（`agent-vault/spatial`） |
| **Spatial Editor 6.3.8** | `E:\AndroidSDK\PICO\6.3\editor\Spatial Editor.exe` | 相比 6.2 取消了 `SpatialEditor\` 子目录；PICO 3D 资产工程位于 `E:\github\VRMLanPICO\editor-asset\src\main\res3d\SpatialPackContent` |
| **PICO 模拟器 6.3.0** | `E:\AndroidSDK\PICO\6.3\emulator\swan_rls_spaceos_K_pico_emulator_win64_20261130\emulator.exe` | 已创建托管 AVD `Pico_Emulator_6_3`（`C:\Users\Con11\.pico\avd`），另自带内置 `Pico` AVD 与 `start-emulator.bat` |
| **Android Studio** | `D:\Program Files\Android\Android Studio` | — |
| **VS Code** | `C:\Users\Con11\AppData\Local\Programs\Microsoft VS Code\bin\code.cmd` | 建议从带对应环境变量的终端启动 |
| **`pico-cli`** | `C:\Users\Con11\AppData\Roaming\npm\pico-cli.ps1` | 版本 `0.6.1`（Node `v24.15.0`），配置：`C:\Users\Con11\.pico\.pico-env.json`（已同步为 `"version": "6.3"`、`"agentVaultWorkspace": "6.3/agent-vault/spatial"`） |
| **ADB 工具** | `D:\AI\ADB\adb.exe`（v36.0.0） / `E:\AndroidSDK\platform-tools\adb.exe`（v37.0.1） | **注意版本混用**：`PATH` 中前者优先，若提示 `adb server version doesn't match`，先 `adb kill-server` 或统一使用 `E:\AndroidSDK\platform-tools\adb.exe` |
| **Git / Git LFS** | `D:\Program Files\Git\cmd\git.exe`（`2.54.0.windows.1`） / `git-lfs/3.7.1` | 仓库版本管理 |
| **Python / Node / Bun** | Python `3.12.10` · Node `v24.15.0` · Bun `1.4.5` | Python 见 `examples\bot_agent_demo.py`；Bun 仅用于已归档的旧 WebUI 前端维护 |

---

## 2. Go 端开发环境（`E:\github\VRMLanServer`）

### 2.1 编译环境与注意事项
- **零 CGO 纯 Go 构建**：核心服务端、协议、加解密与 Sidecar 均保持 `CGO_ENABLED=0`，无需配置 MinGW / MSVC C 编译器。
- **若新终端 `go` 不在 `PATH` 中**：手动加入 `C:\Program Files\Go\bin` 与 `C:\Users\Con11\go\bin`（包含 `gomobile.exe` / `gobind.exe`）。
- **无头 Sidecar 隔离标签**：Godot Sidecar 入口 `src/client/cmd/bridge` 使用 `-tags headless_bridge` 编译，必须保持零依赖 `github.com/egoist/mygo`。
- **本地流式 ASR 资产路径（Bot 模式可选）**：默认相对路径为 `assets\asr\sherpa-onnx-online-websocket-server.exe` 与 `assets\asr\streaming-zipformer-zh-en\`，Sidecar 会自动通过工作目录与向上最多 4 级父目录探测。
- **`gomobile` 与 JDK 21**：执行 `.\scripts\build-android.ps1` 编译 `vrmclient.aar` 时，脚本会自动优先选用 JDK 21 / JDK 17、自动探测 `E:\AndroidSDK` 及最新 NDK；请勿单独依赖系统默认的 JDK 25，否则 `javac -source/-target 1.8` 会报错。

### 2.2 常用 Go 构建与测试命令（PowerShell）

```powershell
$env:CGO_ENABLED = "0"
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $env:PATH = "C:\Program Files\Go\bin;C:\Users\Con11\go\bin;" + $env:PATH
}
Set-Location E:\github\VRMLanServer

# 1. 运行全量 Go 单元测试与集成测试
go test -count=1 ./...

# 2. 验证 headless_bridge 隔离测试与零 GUI 依赖
go test -tags headless_bridge -count=1 ./src/client/desktop/... ./src/client/cmd/bridge/...
go list -tags headless_bridge -deps ./src/client/cmd/bridge | Select-String "egoist/mygo"  # 应无输出

# 3. 构建独立服务端（桌面管理端无黑框 / 无头 CLI）
go build -ldflags="-H=windowsgui" -o bin\server\vrm-server-ui.exe .\src\server\cmd\desktop
go build -o bin\server\vrm-server.exe .\src\server\cmd\headless

# 4. 构建 Godot 无头 Go Sidecar 并自动同步到 E:\github\VRMLanGodot\bin\vrm-bridge.exe
.\scripts\build-bridge.ps1

# 5. 编译 Android / PICO 单 AAR 并同步至 E:\github\VRMLanPICO\app\libs\vrmclient.aar
.\scripts\build-android.ps1 -CopyTo "E:\github\VRMLanPICO\app\libs\vrmclient.aar"

# （归档）仅需维护旧版 MyGo WebUI 桌面端时才需要构建：
# Push-Location src\client\desktop\frontend && bun install && Pop-Location && .\scripts\build.ps1
```

---

## 3. Godot 端开发环境（`E:\github\VRMLanGodot`）

### 3.1 工程配置与目录说明
- **渲染器与物理引擎**：`project.godot` 配置为 `4.7`、`Forward Plus` 与 `Jolt Physics`，启用插件 `addons/vrm`（`godot-vrm`）与 `addons/Godot-MToon-Shader`（已在环境管线配置 `TONE_MAPPER_FILMIC` 防止 MToon 亮部过曝）。
- **Sidecar 运行依赖**：运行桌面/Bot 联机前，需确保 `E:\github\VRMLanGodot\bin\vrm-bridge.exe` 已存在（可通过 `VRMLanServer\scripts\build-bridge.ps1` 生成同步）。
- **用户配置与缓存路径（`user://`）**：Windows 下默认位于 `%APPDATA%\Godot\app_userdata\VRMLanGodot\`，保存 `bot_client_config.json`、`bot_config.json`、`video_settings.cfg` 等；Sidecar 工作目录下的 `client_config.json` 与 `cache\` 存放档案与模型明文缓存。
- **Console 与 GUI 可执行文件区别**：命令行运行 `--headless` 单元测试或需要捕获控制台日志/退出码时，务必使用 **`Godot_v4.7.2-stable_win64_console.exe`**；GUI 版 `.exe` 在 Windows 下为子系统窗口程序，不会同步回显标准输出流。

### 3.2 常用 Godot 启动与测试命令（PowerShell）

```powershell
$godotGui = "D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64.exe"
$godotCon = "D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64_console.exe"
Set-Location E:\github\VRMLanGodot

# 1. 打开 Godot 4.7.2 编辑器
& $godotGui --path . --editor

# 2. 启动普通桌面客户端（Desktop 2）
& $godotGui --path .

# 3. 启动独立 AI Bot 客户端（注意用户参数须写在 -- 之后）
& $godotGui --path . -- `
  --bot `
  --config "user://bot_client_config.json" `
  --bot-config "user://bot_config.json" `
  --api-addr "127.0.0.1:25600" `
  --server "127.0.0.1:25545" `
  --room 0

# 4. 主场景无头加载冒烟验证
& $godotCon --headless --path . res://src/ui/Main.tscn --quit

# 5. 运行全部 15 个 Godot Headless 测试脚本
Get-ChildItem "tests\test_*.gd" | ForEach-Object {
    Write-Host "==> Running $($_.Name)" -ForegroundColor Cyan
    & $godotCon --headless --path . --script ("res://tests/" + $_.Name)
    if ($LASTEXITCODE -ne 0) { throw "Test failed: $($_.Name)" }
}
```

---

## 4. PICO 端开发环境（`E:\github\VRMLanPICO`）

### 4.1 必踩提醒：JDK 25 与 Gradle 8.10.2 冲突

系统环境变量 `JAVA_HOME` 指向 JDK 25。直接运行 `.\gradlew.bat` 会报 Java 版本过高错误，**每次在 PowerShell 新会话编译前必须先切换为 JDK 21**：

```powershell
$env:JAVA_HOME = "C:\Program Files\Microsoft\jdk-21.0.11.10-hotspot"
$env:Path = "$env:JAVA_HOME\bin;$env:Path"
Set-Location E:\github\VRMLanPICO
```

> 若使用 Android Studio 打开 `E:\github\VRMLanPICO`：请在 `Settings -> Build, Execution, Deployment -> Build Tools -> Gradle -> Gradle JDK` 中选择 `jbr-21` 或 `Microsoft OpenJDK 21.0.11`。
>
> **6.3 SDK 与扁平编辑器目录说明**：`VRMLanPICO` 已升级至 Spatial SDK `6.3.4`（`gradle\libs.versions.toml` `spatialBom = "6.3.4"`，`editor-asset\build.gradle` `com.pico.spatial.tools` `6.3.0` / `spatialToolsVersion = 6.3`）。由于 `com.pico.spatial.tools:6.3.0` 通过 `PICO_HOME` 查找时仍默认拼接 `6.3/editor/SpatialEditor`，而 Windows 版 Spatial Editor `6.3.8` 将 `Spatial Editor.exe` 与 `spatialbundle.exe` 直接放在 `6.3\editor\` 下，已在 `editor-asset\build.gradle` 中通过 `spatialEditorDirectory` 自动回退到扁平目录，无需手动新建符号链接。

### 4.2 代码格式化、单元测试与编译 APK（PowerShell）

```powershell
$env:JAVA_HOME = "C:\Program Files\Microsoft\jdk-21.0.11.10-hotspot"
$env:Path = "$env:JAVA_HOME\bin;$env:Path"
Set-Location E:\github\VRMLanPICO

# 格式化 Kotlin / Gradle / Java 代码（Spotless + ktfmt）
.\gradlew.bat spotlessApply

# 运行 L1 JVM 单元测试
.\gradlew.bat testDebugUnitTest --no-daemon

# 编译 Debug APK
.\gradlew.bat :app:assembleDebug --no-daemon
```

编译产物输出路径：
`E:\github\VRMLanPICO\app\build\outputs\apk\debug\app-debug.apk`

### 4.3 安装、启动与实时日志

```powershell
# 查看已连接设备（真机或模拟器）
adb devices -l

# 安装并启动（Debug 包名为 com.cashewteam.vrmlanpico.debug，Release 包名为 com.cashewteam.vrmlanpico）
.\gradlew.bat installDebug
adb shell monkey -p com.cashewteam.vrmlanpico.debug -c android.intent.category.LAUNCHER 1

# 仅看本工程关键日志与崩溃栈
adb logcat -s VRMLanPICO:I AndroidRuntime:E
```

### 4.4 `SPATIAL_DATA` 权限说明（重要）

平面检测（`PlaneTrackingManager`）与网格检测相同，在 PICO OS 6 上依赖危险运行时权限 `com.picovr.permission.SPATIAL_DATA`：

- 工程内已在启动时通过 `SpatialPermissions` 自动检查并弹窗请求；
- 若在自动化测试、模拟器或被拒绝后需要手动授权，可执行：

```powershell
adb shell pm grant com.cashewteam.vrmlanpico.debug com.picovr.permission.SPATIAL_DATA
```

### 4.5 PICO 6.3 模拟器与真机连接

1. **模拟器（PICO Emulator 6.3.0）**：已创建托管 AVD `Pico_Emulator_6_3`（`C:\Users\Con11\.pico\avd`），且工程根目录 `VRMLanPICO\start-emulator.bat` 已同步迁移至 `6.3`，支持以下启动方式：
   ```powershell
   # 方式 A：使用工程脚本启动（自动优先选用 Pico_Emulator_6_3，缺失时回退内置 Pico）
   E:\github\VRMLanPICO\start-emulator.bat
   E:\github\VRMLanPICO\start-emulator.bat --run   # 启动后自动安装 APK、授权并启动

   # 方式 B：使用 pico-cli 检查与启动托管 AVD
   pico-cli emulator doctor
   pico-cli emulator list
   pico-cli emulator start --avd Pico_Emulator_6_3
   ```
   > **环境变量避坑**：当系统已设置 `ANDROID_HOME` / `ANDROID_SDK_ROOT` 为 `E:\AndroidSDK` 时，直接运行 `6.3\emulator\...\emulator.exe` 会触发 `PANIC: Broken AVD system path. Check your ANDROID_SDK_ROOT value [E:\AndroidSDK]!`。`VRMLanPICO\start-emulator.bat`（以及官方 `6.3` 包自带 `start-emulator.bat`）会在解析完 `adb.exe` 后自动清空宿主 `ANDROID_HOME`、`ANDROID_SDK_ROOT`、`ANDROID_SDK_HOME`、`USER_HOME`（托管 AVD 仅保留 `ANDROID_AVD_HOME`），并设置 `ANGLE_DEFAULT_PLATFORM=vulkan` 与 `VULKAN_SEQ_NO_CHECK=1`；若遇到渲染或黑屏问题可调整 `-gpu angle_indirect`。此外，`adb screencap` 仅截取普通 2D 视图，空间 3D 效果请直接在模拟器窗口观察。

2. **真机 USB / 无线 ADB 连接**：
   ```powershell
   # 1. USB 连上头显后查看设备与 Wi-Fi IP
   adb devices -l
   adb shell ip -4 addr show wlan0

   # 2. 开启头显无线调试端口 5555 并连接
   adb tcpip 5555
   adb connect <头显IP>:5555
   ```

### 4.6 修改 3D 资产（Spatial Editor 6.3.8）

如果需要调整 PICO 端特效或 3D 资源，用 Windows 版 Spatial Editor 打开：

- 启动程序：`E:\AndroidSDK\PICO\6.3\editor\Spatial Editor.exe`（6.3 起不再置于 `SpatialEditor\` 子目录下）
- 打开工程：`E:\github\VRMLanPICO\editor-asset\src\main\res3d\SpatialPackContent`

保存后再执行 `.\gradlew.bat :app:assembleDebug --no-daemon` 重新打包即可。

### 4.7 与原 Mac 环境（`PICOArchive/Agent/开发环境.md`）的主要差异

| 对比项 | Mac 环境 | Windows 本机环境（本文档） |
|---|---|---|
| Shell 与包装脚本 | `zsh` + `./gradlew` + `Agent/scripts/*.sh` | `pwsh` + `.\gradlew.bat` |
| JDK 位置 | `/Volumes/Wine/Android/PICO/jdk/current` | 系统默认 JDK 25，PICO/AAR 构建需切换 `C:\Program Files\Microsoft\jdk-21.0.11.10-hotspot` |
| Android / PICO SDK | `/Volumes/Wine/Android/PICO/sdk/6.2` | `E:\AndroidSDK` 与 `E:\AndroidSDK\PICO\6.3`（`6.2` 仅保留 `agent-vault`/`templates`） |
| Spatial Editor / Emulator | `.app` 包与 Mac `.sh` 启动脚本 | `Spatial Editor.exe` 与 `start-emulator.bat` / `emulator.exe` |
| 平台差异注意事项 | 大小写不敏感的 Wine 卷 | 路径分隔符 `\`、PowerShell `$env:` 语法、`PATH` 中双 `adb.exe` 版本注意 |
