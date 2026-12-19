# 03. 地图制作与多格式转换决策树

本文档面向 AI Agent 与创作者，说明如何把不同来源的 3D 场景统一转换为 GoXRealm 双端地图。

---

## 一、输入格式决策树

| 输入来源 | 推荐命令 / 路线 | 输出产物 |
|---|---|---|
| **PICO Spatial Editor / Reality Composer Pro `.usdz`**（可能含 `SHADER_GRAPH` 与烘焙光照） | `python scripts/build_world.py <in.usdz> --out-dir <out> --name <Name>` | `<Name>.bundle`（PICO）+ `<Name>.glb`（Godot） |
| **普通标准 PBR `.usdz` / `.usd` / `.usdc` / `.usda`** | 同上 `build_world.py`（若未装 PICO CLI 会自动降级输出 `.usdz` + `.glb`） | `<Name>.bundle`（或 `.usdz`）+ `<Name>.glb` |
| **PICO Spatial Editor 工程（`.spatialproject`）** | `python scripts/build_world.py <proj.spatialproject> --out-dir <out> --name <Name> --source-usd <scene.usdz>` | `<Name>.bundle` + `<Name>.glb` |
| **已有 `.glb` / `.gltf`（仅给 Godot 端）** | 直接在服务端选该 `.glb`，或跑 `python scripts/build_world.py <in.glb> --target godot --out-dir <out>` 做规范化与体检 | `<Name>.glb` |
| **已有 `.glb` / `.gltf`（同时给 PICO + Godot 双端）** | 安装 Blender 后运行 `python scripts/build_world.py <in.glb> --target both --out-dir <out>`（Blender 转出 `.usdz` -> `spatialbundle` 编 `.bundle`） | `<Name>.bundle` + `<Name>.glb` |
| **`.blend` / `.fbx` / `.obj` 源文件** | 安装 Blender 后运行 `python scripts/build_world.py <in.fbx> --out-dir <out> --name <Name>`（如需统一缩放可加 `--scale 0.01`） | `<Name>.bundle` + `<Name>.glb` |

---

## 二、AI Agent 辅助制作新地图的两条推荐路径

### 路径 A：Blender 建模 / 组装（最通用、双端效果最可控）
适用于“根据文字描述搭建室内场景”“整合 Sketchfab/PolyHaven/自有 FBX 资产拼地图”：
1. **方式 1（有 Blender MCP 时）**：直接通过 Blender MCP 建模、摆放家具、设置 PBR 材质与灯光（**所有网格物体、材质与贴图必须使用英文命名**）、把地面放在 `Z = 0`（Blender Z-Up，导出 GLB/USDZ 时会自动转为 Y-Up）、原点周围留出 `2.5m` 半径活动区，建议用 Cycles 将静态光照/阴影/GI/AO 烘焙进贴图、**将已烘焙光影且共享材质的静态网格尽量合并以减少 DrawCall**，并将无透明贴图导出为 **JPG 4:4:4**，保存 `.blend`。
2. **方式 2（无 MCP 时）**：编写一段独立 Blender Python 脚本并用 `blender --background --python make_map.py` 生成（含光照烘焙、静态网格合并与 `JPG 4:4:4` 贴图压缩的）`.blend`。
3. 调用统一构建入口（默认自动编译为启用 **ASTC 硬件纹理压缩** 的 `.bundle` + 同名 `.glb`）：
   ```bash
   python scripts/build_world.py MyMap.blend --out-dir ./out/MyMap --name MyMap --json
   ```
4. 调用质检：
   ```bash
   python scripts/inspect_world.py ./out/MyMap/MyMap.bundle --json
   ```

### 路径 B：PICO Spatial Editor 精修（追求 PICO 原生 ShaderGraph / 光照）
适用于需要精细调整 PICO Spatial Editor 材质、HDR 环境光、空间粒子或现成 `.spatialproject`：
1. 先确保已完成 `pico-cli editor install -y` 和 `pico-cli editor doctor`。
2. 可通过 `pico-cli editor start` / `pico-cli editor bootstrap` 启动 Spatial Editor 与其 MCP Server 进行场景编辑。
3. 使用 `build_world.py` 或 `usd_to_bundle.py --project` 编译 `.bundle`，并用导出的 `.usdz` 通过 `usdz_to_glb.py` 生成同目录同名 `.glb` 给 Godot 端。

---

## 三、面数、贴图与画质微调建议

- **命名规范（英文）**：导出或建模时确保场景内的**所有网格物体（Mesh / Object / Node）、材质与贴图文件均使用英文命名**（仅含 ASCII 字母、数字、下划线），避免中文命名导致转换、打包或跨端贴图引用失败。
- **场景面数预算**：**推荐控制在 5 万面（50,000 三角面）以内，不建议超过 10 万面（100,000 三角面）**；如导入的高模超限，可在 Blender 中对装饰件添加 `Decimate`（精简修改器）或减面后再导出。
- **贴图分辨率**：默认 `--max-tex 2048`（桌面与 PCVR 清晰度平衡）；低显存 / 追求更快进房加载可用 `--max-tex 1024`。
- **光影烘焙与网格合并（提升视觉与帧率，强烈推荐）**：
  - 建议在 Blender Cycles 或 DCC 工具中将静态光照、软阴影、全局光照（GI）与环境光遮蔽（AO）烘焙到贴图中（合并进 BaseColor 或使用 `UV1` Lightmap）。
  - **已烘焙光影的材质请尽量合并静态网格减少 DrawCall**：在 Blender 中把共用同一烘焙材质/图集的静态物件合并为更少的网格（超大型室外场景按建筑区块适度分块合并），可大幅降低 PICO 端 DrawCall 与 CPU/GPU 渲染开销。
- **PICO 端优先打包 `.bundle` 并启用 ASTC 硬件纹理压缩**：
  - `build_world.py` / `usd_to_bundle.py` 编译 `.bundle` 时默认启用 `spatialbundle --compress-textures`（ASTC 硬件纹理压缩，请勿关闭）。相比直接加载 `.usdz`（解压为 RGBA8888），**显存占用与纹理采样带宽可直接降低 4~6 倍**，是提升 PICO 一体机大场景帧率最关键的手段之一。
- **源贴图与 `.glb` 压缩（推荐 JPG 4:4:4，减少世界模型大小）**：
  - 对所有**无 Alpha 透明通道**的颜色贴图、烘焙光影贴图与 LDR 天空球贴图，推荐使用 **JPG 4:4:4**（无色度抽样，如 Pillow `format="JPEG", quality=88..92, subsampling=0, optimize=True`）替代无损 PNG。
  - `JPG 4:4:4` 可避免普通 `4:2:0` JPEG 的色块边缘发糊与溢色，同时通常能将 `.usdz` / `.bundle` / `.glb` 地图体积减少 **`60% ~ 85%`**，大幅缩短客户端下载耗时（注：带 Alpha 透明度的镂空/贴花贴图必须保留 PNG；法线/粗糙度贴图若出现有损断层也建议保留 PNG，详见 `scripts/pack_demo_world.py` 示例）。
- **保留原始 `.usdz` 便于后续再微调**：加上 `--keep-source`。
- **单步调试**：
  - 只测试 USD -> GLB 转换：`python scripts/usdz_to_glb.py input.usdz output.glb --max-tex 2048`
  - 只测试 USD -> PICO Bundle 编译：`python scripts/usd_to_bundle.py input.usdz output.bundle --json`
  - 只测试 Blender 导出：`blender --background --python scripts/blender_export_world.py -- --input scene.fbx --out-glb out.glb --out-usdz out.usdz`
