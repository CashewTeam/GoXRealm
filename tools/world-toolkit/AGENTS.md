# AGENTS.md — GoXRealm 地图制作与转换 AI Agent 操作手册

本目录（`world-toolkit/`）面向 AI 编程助手（Antigravity / Claude Code / Codex / Cursor / Windsurf / Copilot 等），提供**从环境安装、3D 地图制作、格式转换、质量自检到服务端加载配置**的完整确定性工作流。

> **架构约定**：独立服务端（`vrm-server` / `vrm-server-ui`）已剥离全部格式转换能力，仅负责纯加载、分块加密（`VRMCHNK1`）与流式分发。所有地图转换与制作任务均在本目录内通过 CLI 工具链完成。

---

## 标准 5 步执行协议（务必按顺序执行）

### Step 1 — 环境体检（先看现状，绝不盲猜）
```bash
python scripts/check_env.py --json
```
重点查看返回 JSON 中的 `capabilities` 和 `next_steps`：
- `usd_to_glb`: 需要 Python 依赖（`usd-core` / `numpy` / `Pillow`），用于把 `.usdz/.usd` 转为 Godot 配套 `.glb`。
- `usd_to_bundle`: 需要 PICO `spatialbundle`（随 PICO Spatial Editor 安装），用于把含 ShaderGraph 或需纹理压缩的 `.usdz/.usd` 编译为 PICO `.bundle`。
- `spatial_editor_pack`: 需要 `@picoxr/pico-cli` + Spatial Editor，用于打包 `.spatialproject` 或调用 Spatial Editor MCP。
- `blender_export`: 可选，处理 `.blend/.fbx/.obj` 或从 `.glb` 反向导出 `.usdz` 时需要。

### Step 2 — 按需安装缺失环境（严格遵循官方指南）
详细说明见 `docs/01-env-setup.md`：
- **仅转换 Godot `.glb`（安装独立 Python `.venv`）**：
  - Windows：`powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1`
  - macOS/Linux：`bash scripts/setup_env.sh`
- **同时安装官方 PICO CLI 与 PICO Spatial Editor（含 `spatialbundle`）**：
  - Windows：`powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1 -WithPico -InstallEditor`
  - macOS/Linux：`bash scripts/setup_env.sh --with-pico --install-editor`
  - 如需将 PICO 开发知识库/插件接入当前 AI Agent Host，按官方文档运行 `pico-cli setup`（详见 `docs/01-env-setup.md`）。
- 安装完成后**再次运行** `python scripts/check_env.py --json` 确认就绪。

### Step 3 — 地图制作或源文件预处理（按输入形态分支）
详细决策树见 `docs/03-authoring-and-convert.md`，世界尺寸与坐标规范见 `docs/02-world-spec.md`：
- **用户已有 `.usdz/.usd/.bundle/.glb`**：直接进入 Step 4。
- **用户提供 `.blend/.fbx/.obj`**：优先确认单位为米（1 unit = 1m）、Y-Up、**所有网格物体（Mesh / Node）与贴图均使用英文命名**、**场景面数推荐 ≤ 5 万面（不建议超过 10 万面）**、出生区 `(0, 0, 0)` 附近地面高度在 `Y = 0` 且半径 `2m~3.5m` 内无遮挡碰撞；同时**建议对静态场景进行光影烘焙（光照/阴影/GI/AO）并将已烘焙光影的同材质静态网格尽量合并以减少 DrawCall，无透明通道贴图采用 `JPG 4:4:4`（`subsampling=0, quality=88..92`）压缩以减小世界模型大小**（透明贴图与敏感法线贴图保留 PNG），再交由 `build_world.py` 编译为启用 **ASTC 硬件纹理压缩** 的 `.bundle`（显存与带宽直降 4~6 倍）及同名 `.glb`。
- **用户希望 AI 从零创作地图**：
  - 可用 **Blender MCP** 或编写 headless Blender Python 脚本在 Blender 中建模/摆场、**执行 Cycles 静态光影烘焙、按材质合并静态网格减少 DrawCall 并以 `JPG 4:4:4` 压缩不透明贴图**后保存 `.blend` 或导出 `.glb` + `.usdz`；
  - 也可使用 `pico-cli editor start` / `pico-cli editor bootstrap` 接入 PICO Spatial Editor 制作空间场景，再执行 `build_world.py`。

### Step 4 — 一键构建双端地图产物
```bash
# 双端（PICO .bundle/.usdz + Godot 同名 .glb，默认）
python scripts/build_world.py <输入文件路径> --out-dir <输出目录> --name <地图英文名> --json

# 仅 Godot 桌面/PCVR 端（无 PICO SDK 时也可运行）
python scripts/build_world.py <输入文件路径> --out-dir <输出目录> --name <地图英文名> --target godot --max-tex 2048 --json

# 仅编译 PICO .bundle
python scripts/usd_to_bundle.py <input.usdz> <output.bundle> --json

# 仅将 USD/USDZ 转为 Godot .glb
python scripts/usdz_to_glb.py <input.usdz> <output.glb> --max-tex 2048
```

### Step 5 — 产物自检与接入服务端
1. 运行质检：
   ```bash
   python scripts/inspect_world.py <产物主文件> --json
   ```
   检查 `warnings`（特别是面数是否超过 5 万/10 万面、尺寸单位异常、ShaderGraph 材质警告、缺失同名 `.glb`、体积超 200 MB/2 GiB）。
2. 加载到服务端（二选一）：
   - **桌面管理端（推荐）**：打开 `vrm-server-ui`，新建/编辑房间 -> 世界类型选 `2: USD 模型` -> 选择 `<Name>.bundle`（或 `.usdz` / 纯 Godot 房间可直接选 `.glb`），服务端会**自动匹配同目录下的同名 `<Name>.glb`**。
   - **无头服务端 / 批量配置**：参考 `build_world.py` 生成的 `world_report.json` 中的 `rooms_json_template` 写入 `rooms.json`（格式见 `docs/02-world-spec.md`）。

---

## 硬性约束与注意事项
1. **双端命名绑定**：服务端自动发现 Godot 配套模型的规则是**同目录、同名不同后缀**（如 `Cafe.bundle` 自动匹配 `Cafe.glb`）。请保持主文件与 `.glb` 位于同一目录且文件名主干一致。
2. **英文（ASCII）命名要求（网格物体、贴图与文件名）**：场景内的**所有网格物体（Mesh / Object / Node / Prim）、材质名与贴图文件名/资源名必须使用英文**（仅限 ASCII 字母、数字、下划线 `_`），严禁使用中文或特殊符号，避免 USD / `spatialbundle` / glTF 解析异常或贴图丢失；最终地图主文件名也应使用英文（如 `SunsetCafe.bundle`、`SunsetCafe.glb`），便于 PICO 主场景名解析与跨平台同步。
3. **ShaderGraph 必须编 `.bundle`**：若 `inspect_world.py` 报 `shader_graph_materials > 0`，PICO 端直接加载 `.usdz` 会丢失材质，必须编译为 `.bundle`。
4. **光影烘焙、网格合并、ASTC `.bundle` 与 JPG 4:4:4 建议**：
   - 为兼顾移动端一体机帧率与高品质画面，建议在 DCC/Blender 阶段**将静态光影（GI、软阴影、AO）烘焙进贴图**，并**把已烘焙光影且共用材质的静态网格尽量合并以减少 DrawCall**（超大型室外场景按建筑区块分块合并）；
   - PICO 端强烈推荐通过 `build_world.py` / `usd_to_bundle.py` **打包为 `.bundle` 并启用 ASTC 硬件纹理压缩**（默认开启 `--compress-textures`，请勿禁用），可将运行时显存占用与纹理采样带宽直接降低 **4~6 倍**；
   - 所有不含 Alpha 透明通道的颜色/烘焙/LDR 天空贴图在源资产与 `.glb` 中**推荐使用 `JPG 4:4:4`（无色度子采样，如 Pillow `subsampling=0, quality=88..92`）压缩替代无损 PNG**，既保留锐利色彩细节又可将模型体积缩减 `60% ~ 85%`（带 Alpha 通道的透明贴图及易出断层的法线贴图保留 PNG）。
5. **切勿直接修改独立服务端 Go 源码来内嵌转换器**：所有格式转换、材质烘焙与环境安装均保持在 `world-toolkit/` 中独立演进。
