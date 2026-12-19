---
name: goxrealm-world-toolkit
description: GoXRealm 3D 世界地图制作、格式转换（USD/USDZ/FBX/OBJ/Blend/GLB -> PICO .bundle + Godot .glb）、产物校验以及官方 PICO CLI / Python 转换环境安装的 AI Agent 工具技能。当用户需要制作 GoXRealm 地图、把 3D 模型转换为服务端可加载的世界文件、安装 pico-cli / Spatial Editor / usd-core、排查 ShaderGraph 丢材质或双端地图加载问题时使用本 skill。
---

# GoXRealm World Toolkit Skill

本 Skill 位于 `world-toolkit/`，用于协助用户在脱离服务端运行时耦合的前提下，完成 GoXRealm 地图的制作、转换、质检与服务端配置。

## 使用流程
1. **先读总协议**：遵循同目录 [AGENTS.md](AGENTS.md) 的 5 步执行协议。
2. **环境体检**：首先运行 `python scripts/check_env.py --json`，根据返回结果决定是否需要安装依赖。
3. **按需装环境**：参考 [docs/01-env-setup.md](docs/01-env-setup.md)，使用 `scripts/setup_env.ps1`（Windows）或 `scripts/setup_env.sh`（macOS/Linux）安装独立 Python `.venv`（`usd-core`、`numpy`、`Pillow`）与官方 `@picoxr/pico-cli` / PICO Spatial Editor。
4. **规范与制作**：制作新地图或检查现有模型时，核对 [docs/02-world-spec.md](docs/02-world-spec.md)（米制单位、Y-Up、网格物体与贴图必须使用英文命名、原点出生区、推荐面数 ≤ 5 万面 / 不建议超 10 万面、**建议烘焙静态光影（GI/阴影/AO）并将已烘焙光影的同材质静态网格尽量合并以减少 DrawCall**、**PICO 端强烈推荐打包成 `.bundle` 并启用 ASTC 硬件纹理压缩（显存与带宽直降 4~6 倍）**、**无透明通道贴图推荐使用 `JPG 4:4:4`（`subsampling=0`）压缩以减小世界模型体积**、2 GiB 限制、`rooms.json` 结构）和 [docs/03-authoring-and-convert.md](docs/03-authoring-and-convert.md)。
5. **一键构建与质检**：
   - 构建：`python scripts/build_world.py <input> --out-dir <out> --name <Name> --json`
   - 质检：`python scripts/inspect_world.py <output_primary> --json`
   - 排障：查阅 [docs/04-troubleshooting.md](docs/04-troubleshooting.md)

## 可调用核心脚本
- `scripts/check_env.py --json` — 环境体检（Python/pxr/Node/Git/pico-cli/spatialbundle/Blender）
- `scripts/setup_env.ps1` / `scripts/setup_env.sh` — 一键部署 Python `.venv` 与官方 PICO CLI
- `scripts/build_world.py` — 统一构建入口（自动产出 `.bundle`/`.usdz` + 同名 `.glb` + `world_report.json`）
- `scripts/usdz_to_glb.py` — USD/USDZ 转自包含 Godot `.glb`（支持 MaterialX/ShaderGraph 光照贴图烘焙、EXR 天空球）
- `scripts/usd_to_bundle.py` — USD/USDZ 或 `.spatialproject` 编译为 PICO `.bundle`（内置 ASCII staging 防中文路径报错）
- `scripts/blender_export_world.py` — Blender 无头导出 `.blend`/`.fbx`/`.obj` -> `.glb` / `.usdz`
- `scripts/inspect_world.py` — 地图体积、包围盒尺寸、ShaderGraph、场景名与双端配对质检
