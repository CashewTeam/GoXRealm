# GoXRealm 地图制作与转换工具包（`world-toolkit`）

从当前版本起，独立服务端（`vrm-server` / `vrm-server-ui`）**只负责地图加载、加密缓存与分发**，不再内置 Python / PICO SDK 转换依赖。

本目录提供了一套**面向 AI 助手（Antigravity / Claude Code / Cursor / Codex 等）与命令行用户**的地图制作、转换、质检和环境安装工具包。

---

## 最快上手方式：直接交给 AI 助手

用任意 AI 编程助手打开本文件夹（或将文件夹路径发给 AI），直接复制下面对应的话术发送即可：

### 场景 1：一键安装转换环境（Python + 官方 PICO CLI）
> 请阅读 `world-toolkit/AGENTS.md` 和 `docs/01-env-setup.md`，先帮我检查本机环境，然后安装转换 Godot `.glb` 所需的 Python 依赖，以及官方 PICO CLI（`@picoxr/pico-cli`）和 PICO Spatial Editor。

### 场景 2：把已有模型转成双端可用地图（`.usdz` / `.fbx` / `.obj` / `.glb` / `.blend`）
> 请阅读 `world-toolkit/AGENTS.md`，把 `D:\Models\MyCafe.usdz` 转换为 GoXRealm 双端（PICO + Godot）地图，输出到 `D:\Worlds\MyCafe`，并运行质检报告告诉我如何加载进服务端。

### 场景 3：让 AI 借助 Blender 从零生成一张地图
> 请阅读 `world-toolkit/AGENTS.md` 和 `docs/02-world-spec.md`，用 Blender 帮我制作一个 12m × 10m 的温馨日式咖啡厅室内地图（原点留出 3 米直径的座位活动区，烘焙静态光影并使用 JPG 4:4:4 压缩贴图），并自动导出转换成 GoXRealm 双端可用的 `.bundle` 和 `.glb`。

### 场景 4：我只用 Godot 桌面端 / PCVR，不接 PICO 一体机
> 请阅读 `world-toolkit/AGENTS.md`，帮我把 `D:\Models\Scene.usdz` 仅转换为 Godot `.glb`（`--target godot`），或者帮我检查我手头的 `.glb` 是否符合 GoXRealm 地图规范。

---

## 命令行快速参考（手动使用）

```powershell
# 1. 环境体检
python scripts/check_env.py

# 2. Windows 一键安装 Python 独立环境（仅转 Godot .glb）
powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1

# 2b. 同时安装官方 PICO CLI 与 PICO Spatial Editor（支持编译 PICO .bundle）
powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1 -WithPico -InstallEditor

# 3. 一键转换地图（自动产出 <Name>.bundle + 同名 <Name>.glb + world_report.json）
python scripts/build_world.py "D:\Models\MyScene.usdz" --out-dir "D:\Worlds\MyScene" --name MyScene

# 4. 校验地图产物是否双端就绪
python scripts/inspect_world.py "D:\Worlds\MyScene\MyScene.bundle"
```

---

## 贴图、打包与性能最佳实践摘要
- **PICO 端优先打包 `.bundle` 并启用 ASTC 硬件纹理压缩**：使用 `build_world.py` / `usd_to_bundle.py` 编译 `.bundle`（默认开启 `spatialbundle --compress-textures` ASTC 压缩），相比直接加载 `.usdz`，可将运行时**显存占用与纹理带宽直接降低 4~6 倍**，显著提升大场景帧率。
- **建议烘焙静态光影并合并网格减少 DrawCall**：在 Blender / DCC 阶段将静态光照、软阴影、全局光照（GI）与环境光遮蔽（AO）烘焙到贴图中，同时**将已烘焙光影且共享材质的静态网格尽量合并以减少 DrawCall**（超大型室外地图按建筑区块分块合并），无需增加实时渲染负担即可兼顾高画质与高帧率。
- **推荐使用 `JPG 4:4:4` 压缩源贴图与 `.glb`**：对不含 Alpha 透明通道的颜色贴图、烘焙贴图与 LDR 天空贴图，推荐使用 **`JPG 4:4:4`**（无色度抽样，例如 Pillow `format="JPEG", quality=88..92, subsampling=0`）替代无损 PNG——既能避免普通 `4:2:0` JPEG 的彩边发糊，又能将世界模型下载体积缩减 **`60% ~ 85%`**（含透明通道贴图与敏感法线贴图请保留 PNG）。

---

## 文档索引
- [AGENTS.md](AGENTS.md) — AI Agent 标准操作手册
- [SKILL.md](SKILL.md) — 标准 Agent Skill 定义文件
- [docs/01-env-setup.md](docs/01-env-setup.md) — Python、官方 PICO CLI（`@picoxr/pico-cli`）、Spatial Editor 与 Blender 安装指南
- [docs/02-world-spec.md](docs/02-world-spec.md) — GoXRealm 地图规范、双端配对规则与 `rooms.json` 格式
- [docs/03-authoring-and-convert.md](docs/03-authoring-and-convert.md) — 多格式转换决策树与 AI 辅助建模工作流
- [docs/04-troubleshooting.md](docs/04-troubleshooting.md) — 常见报错与画质/朝向/材质排障指南
