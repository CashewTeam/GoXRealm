# 04. 排障速查表

---

## 1. Windows 下 `spatialbundle` 报错或找不到文件（中文路径问题）
- **现象**：输入文件或 Windows 用户名含中文/非 ASCII 字符时，直接调用 `spatialbundle.exe` 容易报错退出。
- **解决**：不要手动裸跑 `spatialbundle.exe`，请始终使用 `scripts/usd_to_bundle.py` 或 `scripts/build_world.py`——脚本会自动创建纯 ASCII 临时 staging 目录完成编译，再原子写回目标路径。

## 2. `check_env.py` 提示找不到 `spatialbundle`
- 排查顺序：
  1. 是否已安装官方 PICO CLI：`npm install -g @picoxr/pico-cli`
  2. 是否已安装 Spatial Editor：`pico-cli editor install -y`
  3. 运行 `pico-cli editor doctor --format json` 查看安装目录（注意 PICO `6.3` Windows 扁平目录为 `<PICO_HOME>\6.3\editor\spatialbundle.exe`，旧版在 `SpatialEditor\` 子目录下，脚本已同时兼容）。
  4. 若安装路径非常规，可手动设置环境变量 `PICO_SPATIALBUNDLE_BIN=<spatialbundle.exe 完整路径>` 或 `PICO_HOME=<PICO SDK 根目录>`。

## 3. PICO 端加载 `.usdz` 地图一片白/材质丢失
- **原因**：该 `.usdz` 包含 Spatial Editor / Reality Composer Pro 的 `SHADER_GRAPH` 材质（可用 `python scripts/inspect_world.py xxx.usdz` 核查 `shader_graph_materials` 字段）。
- **解决**：用 `usd_to_bundle.py` 或 `build_world.py` 编译成 `.bundle`，并在服务端将主世界文件改为 `.bundle`。

## 4. Godot 端进房后提示“格式不支持”或看不到地图
- **原因**：Godot 端无法直接解析 `.bundle` / `.usdz`，必须依赖同目录同名 `.glb`（或房间显式配置的 `GLBPath`）。
- **解决**：
  1. 运行 `python scripts/inspect_world.py <主文件>` 检查 `client_readiness.godot` 是否为 `true`。
  2. 若缺失，用 `python scripts/usdz_to_glb.py <源.usdz> <同目录同名.glb>` 生成配套 `.glb`，再在服务端重新保存房间配置（触发服务端加密索引该 `.glb`）。

## 5. `usdz_to_glb.py` 报错 `No module named 'pxr'` / `'PIL'` / `'numpy'`
- **原因**：当前 Python 未安装 `usd-core` / `Pillow` / `numpy`，或未激活 `world-toolkit/.venv`。
- **解决**：
  - 运行 `scripts/setup_env.ps1`（Windows）或 `scripts/setup_env.sh`（macOS/Linux）。
  - 直接运行 `build_world.py` 会自动优先调用 `.venv` 中的 Python；如手动调用 `usdz_to_glb.py`，请显式用 `.venv\Scripts\python.exe scripts\usdz_to_glb.py ...`。

## 6. 地图进房后巨大无比（或小如玩具）
- **原因**：FBX / OBJ 源文件导出单位是厘米（cm）或毫米（mm），而非米（m）。
- **解决**：先运行 `inspect_world.py <xxx.glb>` 查看 `world_bounds_size`；若室内高度显示为 `300.0`（实际是 300cm = 3m），重跑 `build_world.py` 并加上 `--scale 0.01`（毫米则 `--scale 0.001`）。

## 7. 地图进房后侧翻 90° 或朝向反了
- **快速方案**：无需重新转换，在服务端 `vrm-server-ui` 房间编辑页的「绕世界原点旋转矫正」直接点击 `X -90°` / `X +90°` / `Y 180°` 保存即可实时同步给所有客户端。
- **根治方案**：在 Blender 中应用全部变换（`Ctrl+A -> All Transforms`）并确认 Y-Up 导出后重新运行 `build_world.py`。

## 8. 服务端 `.bundle` 无法解析场景名
- `.bundle` 内部 `AssetInfo.json` 使用 Zstd 压缩条目，需要宿主机具备 `tar`（Windows 10/11 与 macOS/Linux 默认自带 `bsdtar`/`tar`）。若环境无 `tar`，服务端与脚本会自动回退使用 `.bundle` 文件名主干作为场景名——因此请尽量保持 `.bundle` 文件名与场景名一致。

## 9. 地图文件体积过大（上百 MB）或进房后画面平淡缺乏光影立体感
- **画面缺乏层次感**：在 Blender（Cycles Bake）或 Spatial Editor 中将静态光照、软阴影、全局光照（GI）与环境光遮蔽（AO）提前烘焙进贴图，可在不增加移动端实时光照负担的情况下大幅改善视觉效果。
- **贴图导致模型包过大**：检查包内是否包含大量 2K/4K 无损 PNG 不透明贴图。将**不含 Alpha 透明通道**的漫反射/烘焙贴图转换为 **`JPG 4:4:4`**（无色度抽样，如 Pillow `format="JPEG", quality=88..92, subsampling=0, optimize=True`，参考 `scripts/pack_demo_world.py`），在保持色彩边缘清晰的同时通常可将世界模型体积减小 `60% ~ 85%`（带透明通道的贴图及易出现断层的法线贴图继续保留 PNG）。
