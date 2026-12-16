# 01. 环境安装指南（Python + 官方 PICO CLI + Blender）

开始前建议先运行一次体检，确认本机已具备哪些组件：

```bash
python scripts/check_env.py
# 给 AI Agent 使用时建议加 --json：
python scripts/check_env.py --json
```

---

## 一、Python USD -> GLB 转换环境（Godot 配套 `.glb` 必需）

`usdz_to_glb.py` 需要以下 3 个 Python 包：
- `usd-core`（提供 `pxr` OpenUSD Python 绑定）
- `numpy`
- `Pillow`

### 推荐：使用一键脚本安装到独立 `.venv`（不污染系统 Python）
脚本会优先使用 `uv`（若未安装则自动回退 `python -m venv`），在 `world-toolkit/.venv` 中安装 `requirements.txt`：

- **Windows（PowerShell）**：
  ```powershell
  powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1
  ```
- **macOS / Linux**：
  ```bash
  bash scripts/setup_env.sh
  ```

> `build_world.py` 会自动优先检测并使用 `world-toolkit/.venv` 中的 Python 解释器。

### 手动安装（备选）
```bash
python -m venv .venv
# Windows:
.venv\Scripts\python.exe -m pip install -r requirements.txt
# macOS / Linux:
.venv/bin/python -m pip install -r requirements.txt
```

> **Python 版本提示**：`usd-core` 官方预编译轮子通常覆盖 Python `3.10 ~ 3.12`。若使用过新版本导致 pip 编译失败，请安装 Python `3.11` 或 `3.12`，或用 `uv venv --python 3.11 .venv`。

---

## 二、官方 PICO CLI 与 PICO Spatial Editor 安装指南（PICO `.bundle` 必需）

当需要把 `.usdz/.usd` 编译为 PICO AssetBundle（`.bundle`，支持 ShaderGraph 材质与 ASTC/KTX2 纹理压缩）或打包 `.spatialproject` 时，按 **PICO 官方 CLI 安装指南** 完成以下步骤：

### 1. 前置依赖
- **Node.js `>= 20`**（自带 `npm`）：`node --version`
- **Git**：`git --version`

### 2. 全局安装官方 `@picoxr/pico-cli`
```bash
npm install -g @picoxr/pico-cli
```
验证安装成功：
```bash
pico-cli --version
```

### 3. 初始化用户级 PICO 工具链与 Agent 集成（`pico-cli setup`）
```bash
# 交互式向导（推荐首次手动运行）
pico-cli setup

# 或非交互式自动配置（示例：配置中国区 spatial 平台与指定 Agent Host）
pico-cli setup --agent-tool claude-code --platform spatial --region cn --scope global --yes
# 支持的 --agent-tool：all | claude-code | codex | cursor | copilot | traecli | opencode2 | codebuddy | qoder | antigravity | grok | claude
# 支持的 --region：cn | row | us
```

### 4. 下载并安装 PICO Spatial Editor（内置 `spatialbundle` 编译器）
```bash
pico-cli editor install -y
```
验证 Spatial Editor 环境状态：
```bash
pico-cli editor doctor --format plain
# AI Agent 结构化检查：
pico-cli editor doctor --format json
```

### 5. 一键脚本合并安装（Python + 官方 PICO CLI + Spatial Editor）
- **Windows**：
  ```powershell
  powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1 -WithPico -InstallEditor
  ```
- **macOS / Linux**：
  ```bash
  bash scripts/setup_env.sh --with-pico --install-editor
  ```

### 6. 环境变量说明（一般无需手配，自动探测）
`usd_to_bundle.py` 按以下优先级自动定位 `spatialbundle` 可执行文件：
1. `PICO_SPATIALBUNDLE_BIN`（显式指定 `spatialbundle.exe` / `spatialbundle` 完整路径）
2. `pico-cli editor doctor --format json` 返回的所有已安装 Spatial Editor 目录（自动兼容 `6.3/editor/spatialbundle.exe` 扁平目录与 `SpatialEditor/` 子目录）
3. `PICO_HOME` 下的 `6.3/editor/` 与 `*/editor/`
4. 系统 `PATH`

---

## 三、可选：Blender（处理 `.blend/.fbx/.obj` 或 AI 辅助建模）

如果你需要：
- 将第三方 `.fbx` / `.obj` / `.blend` 模型导出为标准 `.glb` + `.usdz`；
- 从 `.glb` 反向生成 `.usdz` 再编为 PICO `.bundle`；
- 让 AI 通过 headless Blender 脚本或 Blender MCP 从零创作 3D 地图；

请安装 **Blender 4.0+**（建议 4.2 LTS）：
- 官网：https://www.blender.org/download/
- Windows 默认安装到 `C:\Program Files\Blender Foundation\Blender X.Y\blender.exe` 后，`check_env.py` 与 `build_world.py` 会自动发现；若安装在自定义路径，可设置环境变量 `BLENDER_BIN`。

---

## 四、最终验证
全部安装完成后运行：
```bash
python scripts/check_env.py --json
```
当 `capabilities.usd_to_glb` 与 `capabilities.usd_to_bundle` 均为 `true` 时，双端转换环境即已完全就绪。
