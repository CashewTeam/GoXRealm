# 02. GoXRealm 地图规范与服务端加载规则

在制作或转换 GoXRealm 地图时，请遵循本规范以确保 **PICO XR 端** 与 **Godot 桌面 / PCVR 端** 表现一致。

---

## 一、双端文件格式与配对规则

GoXRealm 服务端支持以下 3D 世界文件格式（纯加载，不做运行时转换）：

| 文件后缀 | 适用客户端 | 说明 |
|---|---|---|
| `.bundle` | **PICO 端（强烈推荐）** | PICO Spatial Editor / `spatialbundle` 预编译产物，支持 MaterialX / `SHADER_GRAPH` 及 **ASTC 硬件纹理压缩（显存与采样带宽直降 4~6 倍）** |
| `.usdz` / `.usd` / `.usdc` / `.usda` | **PICO 端（标准 PBR）** | 仅含标准 `UsdPreviewSurface` 材质的 USDZ 可被 PICO 直接加载；若包含 `SHADER_GRAPH` 则必须编译为 `.bundle` |
| `.glb` / `.gltf` | **Godot 端（桌面 & PCVR）** | Godot 端优先下载房间关联的 `worldGlbHash`（`.glb`）；服务端也可在仅用 Godot 端时直接将 `.glb` 选作主世界文件 |

### 自动配对规则（核心）
在服务端房间设置中选择主世界文件 `<MapName>.bundle`（或 `<MapName>.usdz`）且「Godot 配套模型 (.glb)」留空时，服务端会自动查找**同目录下的同名 `<MapName>.glb`**：
```text
D:\Worlds\SunsetCafe\
├── SunsetCafe.bundle    # 主文件（供 PICO 端加载）
└── SunsetCafe.glb       # 同名配套文件（服务端自动发现并分发给 Godot 端）
```
- **仅 Godot 端房间**：可直接把 `SunsetCafe.glb` 填入主世界模型路径，服务端会自动将其同时索引为主资产与 Godot GLB（不会重复加密存储两份）。

---

## 二、坐标系、比例与出生点规范

1. **单位**：严格使用 **米制（1 单位 = 1 米）**。
   - 室内层高通常在 `2.6m ~ 5.0m`；单间大厅长宽建议 `8m ~ 40m`。
   - 避免导出成厘米/毫米（例如人物 1.65m 站在 300m 高的“房间”里，或房间缩小成 0.03m）。
2. **坐标轴**：**右手坐标系 Y-Up**（`+Y` 向上）。
   - 若第三方模型是 Z-Up 导致场景躺倒，优先在导出阶段勾选 Y-Up 修正；如已产出 `.bundle`/`.glb` 不便重导，也可在服务端房间配置中使用 `worldRotationDeg`（如 `[-90, 0, 0]`）做原点旋转矫正。
3. **原点与活动/座位区**：
   - 玩家默认出生在世界原点 `(0, 0, 0)` 附近：
     - **Round 圆环布局**：默认半径 `1.125m ~ 3.5m`，共 7 个围坐位 + 正北焦点位。
     - **Side by side 并排布局**：沿 X 轴每隔 `0.96m` 排布。
   - **最佳实践**：确保原点 `(0, 0, 0)` 处地面高度贴近 `Y = 0.0`，并在半径 `≥ 2.5m`、高度 `≥ 2.2m` 范围内留出开阔平坦的站立/落座空间，不要把柱子、桌子或墙体正放在 `(0, 0, 0)` 上。
4. **碰撞与落脚面**：
   - Godot 端会为加载的 `.glb` 静态网格自动生成 Jolt 物理碰撞体（`StaticBody3D` / 三角网格碰撞），因此请确保地板、楼梯、地面有实体闭合几何体，避免缺失地板面导致掉出地图（若发生极端坠落，客户端兜底安全面会接住玩家）。

---

## 三、体积、性能与材质建议

- **服务端单文件上限**：默认 `2 GiB`（超过将被拒绝索引）。
- **推荐体积**：单个 `.bundle` / `.glb` 控制在 **`15 MB ~ 150 MB`** 以内，局域网首次进房几秒即可完成下载并写入客户端本地缓存（后续按内容哈希秒开）。
- **场景面数（三角面预算）**：**推荐控制在 5 万面（50,000 三角面）以内，不建议超过 10 万面（100,000 三角面）**。过高面数会导致 PICO 一体机掉帧，并显著增加 Godot 端 Jolt 静态碰撞网格的生成耗时与内存占用（`inspect_world.py` 会自动统计 GLB 三角面数并在超限时告警）。
- **命名规范（网格物体与贴图必须使用英文）**：场景内所有的**网格物体（Mesh / Object / Node / Prim）名称、材质名以及贴图文件名/贴图资源名**必须使用**英文（仅限 ASCII 字母、数字、下划线 `_`）**，严禁包含中文、全角字符或特殊符号，避免 USD / `spatialbundle` / glTF 解析报错、贴图路径丢失或天空球/材质关键词识别失效。
- **贴图分辨率**：推荐 `--max-tex 2048`（移动端/轻量化场景可用 `--max-tex 1024`），避免单张 8K 无压缩 PNG 导致显存暴涨。
- **光影烘焙与静态网格合并建议（Baked Lighting + DrawCall 优化，强烈推荐）**：
  - 在导出 `.glb` / `.usdz` 前，强烈建议在 Blender（Cycles Bake）或其他 DCC 工具中将静态场景的**直接光照、软阴影、全局光照（GI / 间接反弹光）与环境光遮蔽（AO）提前烘焙进贴图**（可合并烘焙至 BaseColor / Albedo 贴图，或使用 `UV1` 独立 Lightmap 光照贴图）。
  - **按材质合并静态网格以减少 DrawCall**：完成光影烘焙后，尽量把**使用相同烘焙材质（或合图图集）的静态建筑、墙体、地面与固定家具合并网格**（如 Blender 按材质 `Join`），避免几百个零碎物体产生过多 DrawCall 拖累 PICO 一体机 CPU/GPU 帧率（若是 100m 级超大型室外校园，建议按建筑/区域分块合并，兼顾低 DrawCall 与共享空间盒外裁剪效率）。
  - **收益**：PICO 一体机受限于移动端算力与功耗，运行时不宜开启高开销实时全局光照与多光源软阴影；烘焙光影 + 网格合并可在**零运行时额外光照开销**下显著增强空间纵深、角落接触阴影与帧率表现，并让 PICO 端与 Godot 端的视觉表现高度一致。
- **PICO 端强烈推荐打包为 `.bundle` 并启用 ASTC 硬件纹理压缩**：
  - 原生 `.usdz` 中的 PNG/JPG 贴图在运行时会被解压为未压缩 RGBA8888 上传 GPU，多贴图场景极易吃满移动 GPU 显存与采样带宽；
  - 使用 `build_world.py` / `usd_to_bundle.py` 打包为 `.bundle` 时默认会自动传入 `spatialbundle --compress-textures` 启用 **ASTC 硬件纹理压缩**（请勿添加 `--no-compress-textures`），可将运行时的**显存占用与纹理带宽直接降低 4~6 倍**，大幅缓解掉帧与过热降频。
- **源文件与 Godot `.glb` 贴图压缩建议（推荐使用 JPG 4:4:4，大幅减小世界模型大小）**：
  - 对于**不含 Alpha 透明通道**的不透明颜色贴图（BaseColor / Albedo、烘焙光影合成贴图、独立 Lightmap、LDR 天空球贴图等），**推荐使用 `JPG 4:4:4`（无色度子采样 / No Chroma Subsampling）压缩替代无损 PNG**——例如在 Python Pillow 中使用 `rgb.save(buf, format="JPEG", quality=88, subsampling=0, optimize=True)`（品质建议 `88 ~ 92`），或在图像/DCC 软件导出 JPEG 时选择 `4:4:4`（`1x1, 1x1, 1x1` 采样，参考 `scripts/pack_demo_world.py`）。
  - **为什么选 `JPG 4:4:4`**：相比常规默认 `4:2:0` JPEG，`4:4:4` 完整保留全分辨率色度信息，可避免文字标牌、锐利色块边界与烘焙光影交界处出现彩边或色度溢色（Chroma Bleeding）；同时相比 2K 无损 PNG，通常可将贴图与最终 `.usdz` / `.bundle` / `.glb` 世界文件体积**缩减 `60% ~ 85%`**，显著加快局域网/远程首次进房下载与加载速度。
  - **通道与格式例外**：
    - **含 Alpha 透明通道的贴图**（树叶镂空、铁丝网、透明贴花/遮罩等）：**必须保留 `PNG`**（JPEG 不支持透明通道）。
    - **法线贴图（Normal）与金属度/粗糙度（Metallic-Roughness）数据贴图**：对有损块效应较敏感，若压缩后出现高光断层或法线噪点，**优先保留 `PNG`**。
    - **HDR 环境光贴图（`env_ibl` / `sky_ibl`）**：需保留高动态范围照明时继续使用 `.exr` / `.hdr`；若为 LDR 全景天空贴图则同样推荐 `JPG 4:4:4`。
- **材质规范**：
  - 跨端最稳妥材质：**金属度-粗糙度 PBR**（Blender `Principled BSDF` -> glTF PBR / `UsdPreviewSurface`）。
  - 含烘焙光照贴图（Lightmap）的 Spatial Editor / Reality Composer Pro `.usdz`（双 UV `st` + `UV1` + `SHADER_GRAPH`）已由 `usdz_to_glb.py` 支持自动烘焙为 Godot `.glb` 贴图，同时 PICO 端使用 `usd_to_bundle.py` 编译的 `.bundle`。
- **天空球与 IBL 环境光规范（双端自动染色）**：
  - 为了让 USD 世界内的场景模型与 VRM 角色（含 Cel / PBR 材质）获得与天空球一致的环境光颜色与反射，请遵循以下 2:1 等距柱状投影全景贴图命名规范：
    1. **首选标准文件名（不区分大小写，可放任意子目录）**：`env_ibl.(exr|hdr|png|jpg)`、`sky_ibl.(exr|hdr|png|jpg)` 或 `world_env.(exr|hdr|png|jpg)`（优先推荐 `.exr` / `.hdr`）。
    2. **自动兜底识别**：若未提供标准文件名，编译工具与客户端会自动识别包内天空球贴图（如 `Sky_HDRI.exr`、`Sky_*.png` 等，自动排除玻璃/云层/法线/光照贴图）。
  - **PICO 端读取机制**：
    - `.bundle`：`usd_to_bundle.py` / `build_world.py` 编译时会自动将上述天空贴图以 PICO IBL 立方体贴图格式（`textureShape=2, mipmapMode=1`）内嵌到包内 `/textures/env_ibl.<ext>`（也可用 `--env-map <path>` 手动指定）；PICO 端加载 `.bundle` 时直接通过 `AssetBundle.loadTextureResource("/textures/env_ibl.*")` 挂载到 `StageEnvironmentLightingComponent`，零运行时烘焙耗时。
    - `.usdz`：PICO 端直接从 `.usdz` ZIP 内提取约定天空贴图，通过 `TextureResource.load(..., ImageBasedLightingGenerationOption)` 生成 IBL 并挂载到 `StageEnvironmentLightingComponent`。
  - **Godot 端读取机制**：
    - 加载 `.glb` 时自动从天空球材质（`m_sky` / `Sky` / `Sky_Dome` 等）提取自发光/基础贴图，写入 `WorldEnvironment` 的 `PanoramaSkyMaterial`（启用天空环境光与反射）。

---

## 四、服务端 `rooms.json` 配置参考

当使用无头服务端（`vrm-server`）或让 AI 助手直接写入持久化房间配置时，`rooms.json` 单条房间结构如下（`build_world.py` 也会在 `world_report.json` 中自动生成对应模板）：

```json
{
  "version": 1,
  "rooms": [
    {
      "roomId": 1,
      "name": "SunsetCafe",
      "maxPlayers": 7,
      "layoutType": 0,
      "roundRadius": 1.5,
      "worldType": 2,
      "usdzPath": "D:\\Worlds\\SunsetCafe\\SunsetCafe.bundle",
      "glbPath": "D:\\Worlds\\SunsetCafe\\SunsetCafe.glb",
      "worldRotationDeg": [0, 0, 0],
      "coverPath": ""
    }
  ]
}
```

关键字段说明：
- `worldType`: `0` = 默认世界，`1` = XR 扫描空间，`2` = 自定义 3D 世界（USD/Bundle/GLB）。
- `layoutType`: `0` = Round 圆环，`1` = Side by side 平行并排。
- `usdzPath`: 主世界文件路径（支持 `.bundle` / `.usdz` / `.usd` / `.glb`）。
- `glbPath`: 可选；留空时服务端会自动匹配 `usdzPath` 同目录同名 `.glb`。
- `worldRotationDeg`: `[rx, ry, rz]` 绕原点旋转矫正角度（单位：度，范围 `-360 ~ 360`）。
- 修改 `rooms.json` 后重启服务端生效（或通过 `vrm-server-ui` 界面新建/编辑房间实时生效）。
