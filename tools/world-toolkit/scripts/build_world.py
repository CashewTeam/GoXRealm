#!/usr/bin/env python3
"""Unified world build & conversion pipeline for GoXRealm.

Converts USD/USDZ, PICO Spatial Editor projects, GLB/glTF, or Blender/FBX/OBJ
sources into ready-to-load GoXRealm world assets (`.bundle` / `.usdz` for
PICO + matching sibling `.glb` for Godot) and writes `world_report.json`.

Usage:
    python build_world.py <input> [--out-dir <dir>] [--name <WorldName>]
                          [--target both|pico|godot] [--max-tex 2048]
                          [--keep-source] [--json]
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from typing import Any, Dict, List, Optional


SCRIPT_DIR = Path(__file__).resolve().parent
TOOLKIT_ROOT = SCRIPT_DIR.parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from check_env import _check_blender, _find_toolkit_venv_python
from inspect_world import detect_usdz_shader_graph, inspect_world
from usd_to_bundle import compile_usd_to_bundle, find_spatialbundle_cli, is_spatial_bundle_file, pack_spatial_project


USD_EXTS = {".usdz", ".usd", ".usda", ".usdc"}
GLB_EXTS = {".glb", ".gltf"}
BLENDER_EXTS = {".blend", ".fbx", ".obj"}


def _pick_python_for_usd() -> str:
    venv_py = _find_toolkit_venv_python()
    if venv_py:
        return venv_py
    return sys.executable


def _run_usdz_to_glb(input_usd: str, out_glb: str, max_tex: int) -> Dict[str, Any]:
    py = _pick_python_for_usd()
    script = str(SCRIPT_DIR / "usdz_to_glb.py")
    cmd = [py, script, input_usd, out_glb, "--max-tex", str(max_tex)]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=600, encoding="utf-8", errors="replace")
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip()
        raise RuntimeError(
            f"usdz_to_glb.py 失败 (exit={proc.returncode}): {detail}\n"
            f"提示: 若缺少 pxr/numpy/PIL，请先运行 setup_env.ps1 / setup_env.sh 安装独立 Python 环境。"
        )
    raw = proc.stdout.strip().splitlines()[-1] if proc.stdout.strip() else "{}"
    return json.loads(raw)


def _run_blender_export(
    input_path: str,
    out_glb: str = "",
    out_usdz: str = "",
    scale: float = 1.0,
) -> Dict[str, Any]:
    bl = _check_blender()
    if not bl.get("ok"):
        raise RuntimeError("未检测到 Blender。处理 .blend/.fbx/.obj 或从 .glb 反向生成 .usdz 需要本机安装 Blender（或设置 BLENDER_BIN）。")
    helper = str(SCRIPT_DIR / "blender_export_world.py")
    cmd = [str(bl["path"]), "--background", "--python-exit-code", "1", "--python", helper, "--", "--input", input_path, "--scale", str(scale)]
    if out_glb:
        cmd.extend(["--out-glb", out_glb])
    if out_usdz:
        cmd.extend(["--out-usdz", out_usdz])
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=600, encoding="utf-8", errors="replace")
    if proc.returncode != 0:
        tail = (proc.stderr or proc.stdout or "").strip()[-800:]
        raise RuntimeError(f"Blender 导出失败 (exit={proc.returncode}): {tail}")
    return {"blender": bl["path"], "version": bl.get("version", ""), "glb": out_glb, "usdz": out_usdz}


def build_world(
    input_path: str,
    out_dir: Optional[str] = None,
    name: Optional[str] = None,
    target: str = "both",
    max_tex: int = 2048,
    scale: float = 1.0,
    keep_source: bool = False,
    source_usd: Optional[str] = None,
    env_map: Optional[str] = None,
) -> Dict[str, Any]:
    t0 = time.time()
    src = os.path.abspath(input_path)
    if not os.path.exists(src):
        raise FileNotFoundError(f"输入路径不存在: {src}")

    p = Path(src)
    ext = p.suffix.lower()
    world_name = (name or p.stem).strip()
    if not world_name:
        world_name = "World"

    dest_dir = Path(os.path.abspath(out_dir)) if out_dir else (p.parent / f"{world_name}_world")
    dest_dir.mkdir(parents=True, exist_ok=True)

    want_pico = target in ("both", "pico")
    want_godot = target in ("both", "godot")

    outputs: Dict[str, str] = {}
    steps: List[Dict[str, Any]] = []
    warnings: List[str] = []

    temp_dir = Path(tempfile.mkdtemp(prefix="goxrealm-world-build-"))
    try:
        usd_for_pipeline: Optional[str] = None

        # 1. PICO Spatial Editor project (.spatialproject)
        if ext == ".spatialproject" or (p.is_dir() and any(p.glob("*.spatialproject"))):
            if want_pico:
                out_bundle = str(dest_dir / f"{world_name}.bundle")
                pack_res = pack_spatial_project(src, out_bundle, bundle_name=world_name)
                outputs["bundle"] = pack_res["output"]
                steps.append({"step": "pico_editor_pack", "result": pack_res})
            if want_godot:
                if source_usd and os.path.isfile(source_usd):
                    usd_for_pipeline = os.path.abspath(source_usd)
                else:
                    warnings.append("Spatial Editor 工程已打包为 .bundle；若需同时生成 Godot 配套 .glb，请传入 --source-usd <scene.usdz> 或在 Spatial Editor 导出 USDZ。")

        # 2. Precompiled PICO AssetBundle (.bundle)
        elif is_spatial_bundle_file(src):
            out_bundle = str(dest_dir / f"{world_name}.bundle")
            if os.path.abspath(out_bundle) != src:
                shutil.copy2(src, out_bundle)
            outputs["bundle"] = out_bundle
            steps.append({"step": "copy_bundle", "output": out_bundle})
            if want_godot:
                if source_usd and os.path.isfile(source_usd):
                    usd_for_pipeline = os.path.abspath(source_usd)
                elif p.with_suffix(".glb").is_file():
                    out_glb = str(dest_dir / f"{world_name}.glb")
                    if os.path.abspath(out_glb) != str(p.with_suffix(".glb")):
                        shutil.copy2(str(p.with_suffix(".glb")), out_glb)
                    outputs["glb"] = out_glb
                    steps.append({"step": "copy_sibling_glb", "output": out_glb})
                elif p.with_suffix(".usdz").is_file():
                    usd_for_pipeline = str(p.with_suffix(".usdz"))
                else:
                    warnings.append("输入为已编译 .bundle 且同目录无同名 .glb/.usdz；如需生成 Godot .glb，请通过 --source-usd 提供原始 .usdz。")

        # 3. USD / USDZ source
        elif ext in USD_EXTS:
            usd_for_pipeline = src
            if keep_source:
                copied_src = str(dest_dir / f"{world_name}{ext}")
                if os.path.abspath(copied_src) != src:
                    shutil.copy2(src, copied_src)
                outputs["source_usd"] = copied_src

        # 4. GLB / glTF source
        elif ext in GLB_EXTS:
            if want_godot:
                out_glb = str(dest_dir / f"{world_name}.glb")
                if ext == ".glb" and abs(scale - 1.0) <= 1e-6:
                    if os.path.abspath(out_glb) != src:
                        shutil.copy2(src, out_glb)
                    steps.append({"step": "copy_glb", "output": out_glb})
                else:
                    bl_res = _run_blender_export(src, out_glb=out_glb, scale=scale)
                    steps.append({"step": "blender_normalize_glb", "result": bl_res})
                outputs["glb"] = out_glb
            if want_pico:
                bl = _check_blender()
                if bl.get("ok"):
                    tmp_usdz = str(temp_dir / f"{world_name}.usdz")
                    bl_res = _run_blender_export(src, out_usdz=tmp_usdz, scale=scale)
                    steps.append({"step": "blender_glb_to_usdz", "result": bl_res})
                    usd_for_pipeline = tmp_usdz
                else:
                    warnings.append("输入为 .glb 且未安装 Blender，已仅产出 Godot .glb（服务端可直接加载 .glb 供 Godot 端使用）；若需同时支持 PICO 端，请安装 Blender 后重跑。")

        # 5. Blender / FBX / OBJ authoring source
        elif ext in BLENDER_EXTS:
            out_glb = str(dest_dir / f"{world_name}.glb") if want_godot else ""
            tmp_usdz = str(temp_dir / f"{world_name}.usdz") if want_pico else ""
            bl_res = _run_blender_export(src, out_glb=out_glb, out_usdz=tmp_usdz, scale=scale)
            steps.append({"step": "blender_export", "result": bl_res})
            if out_glb and os.path.isfile(out_glb):
                outputs["glb"] = out_glb
            if tmp_usdz and os.path.isfile(tmp_usdz):
                usd_for_pipeline = tmp_usdz
                if keep_source:
                    kept_usdz = str(dest_dir / f"{world_name}.usdz")
                    shutil.copy2(tmp_usdz, kept_usdz)
                    outputs["source_usd"] = kept_usdz
        else:
            raise ValueError(f"不支持的输入格式: {ext}（支持 .usdz/.usd/.bundle/.glb/.gltf/.blend/.fbx/.obj/.spatialproject）")

        # Compile USD -> PICO .bundle (or fallback .usdz)
        if usd_for_pipeline and want_pico and "bundle" not in outputs:
            sg_count = detect_usdz_shader_graph(usd_for_pipeline) if usd_for_pipeline.lower().endswith(".usdz") else 0
            sb_cli = find_spatialbundle_cli()
            if sb_cli:
                out_bundle = str(dest_dir / f"{world_name}.bundle")
                b_res = compile_usd_to_bundle(usd_for_pipeline, out_bundle, env_map_path=env_map)
                outputs["bundle"] = b_res["output"]
                steps.append({"step": "usd_to_bundle", "result": b_res})
            else:
                out_usdz = str(dest_dir / f"{world_name}{Path(usd_for_pipeline).suffix.lower()}")
                if os.path.abspath(out_usdz) != os.path.abspath(usd_for_pipeline):
                    shutil.copy2(usd_for_pipeline, out_usdz)
                outputs["usdz"] = out_usdz
                steps.append({"step": "fallback_copy_usdz", "output": out_usdz})
                if sg_count > 0:
                    warnings.append(
                        f"检测到 {sg_count} 个 ShaderGraph 材质，但未检测到 PICO spatialbundle；已回退输出 .usdz（PICO 端将丢失材质）。请安装 PICO CLI 并运行 `pico-cli editor install -y` 后重新生成 .bundle。"
                    )
                else:
                    warnings.append("未检测到 PICO spatialbundle，已回退输出原始 .usdz（标准 PBR 材质可被 PICO 端直接加载）。")

        # Convert USD -> Godot companion .glb
        if usd_for_pipeline and want_godot and "glb" not in outputs:
            out_glb = str(dest_dir / f"{world_name}.glb")
            g_res = _run_usdz_to_glb(usd_for_pipeline, out_glb, max_tex=max_tex)
            outputs["glb"] = out_glb
            steps.append({"step": "usdz_to_glb", "result": g_res})

        primary_path = outputs.get("bundle") or outputs.get("usdz") or outputs.get("glb") or ""
        inspection = inspect_world(primary_path) if primary_path and os.path.isfile(primary_path) else {}

        # Generate ready-to-use GoXRealm rooms.json entry suggestion
        room_config_hint = {
            "name": world_name,
            "maxPlayers": 7,
            "layoutType": 0,
            "roundRadius": 1.5,
            "worldType": 2,
            "usdzPath": primary_path,
            "glbPath": outputs.get("glb", ""),
            "worldRotationDeg": [0, 0, 0],
        }

        report = {
            "ok": bool(primary_path),
            "world_name": world_name,
            "target": target,
            "input": src,
            "out_dir": str(dest_dir),
            "primary_world_file": primary_path,
            "outputs": outputs,
            "steps": steps,
            "inspection": inspection,
            "warnings": warnings + list(inspection.get("warnings") or []),
            "rooms_json_template": room_config_hint,
            "elapsed_sec": round(time.time() - t0, 2),
        }

        report_path = dest_dir / "world_report.json"
        report_path.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        report["report_path"] = str(report_path)
        return report
    finally:
        shutil.rmtree(temp_dir, ignore_errors=True)


def _print_human(rep: Dict[str, Any]) -> None:
    print(f"=== World Build Complete: {rep['world_name']} ({rep['elapsed_sec']}s) ===")
    print(f"Output Dir : {rep['out_dir']}")
    print(f"Primary    : {rep['primary_world_file']}")
    for k, v in rep["outputs"].items():
        sz = os.path.getsize(v) / (1024 * 1024) if os.path.isfile(v) else 0.0
        print(f"  - {k:<10}: {v} ({sz:.2f} MB)")
    print(f"Report     : {rep.get('report_path', '')}")
    if rep["warnings"]:
        print("Warnings:")
        for w in rep["warnings"]:
            print(f"  - {w}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Build ready-to-load GoXRealm world assets (.bundle/.usdz + .glb)")
    parser.add_argument("input", help="Input file (.usdz/.usd/.bundle/.glb/.gltf/.blend/.fbx/.obj/.spatialproject)")
    parser.add_argument("--out-dir", help="Output directory (defaults to <input_dir>/<name>_world)")
    parser.add_argument("--name", help="World base filename (defaults to input filename stem)")
    parser.add_argument("--target", choices=["both", "pico", "godot"], default="both", help="Target clients (default: both)")
    parser.add_argument("--max-tex", type=int, default=2048, help="Max texture dimension for Godot GLB (default: 2048)")
    parser.add_argument("--scale", type=float, default=1.0, help="Uniform scale multiplier when exporting via Blender (default: 1.0)")
    parser.add_argument("--source-usd", help="Original .usdz/.usd path when input is .bundle or .spatialproject")
    parser.add_argument("--env-map", help="Optional 2:1 equirectangular sky/IBL texture to prefilter into .bundle")
    parser.add_argument("--keep-source", action="store_true", help="Also keep a copy of source .usdz in output dir")
    parser.add_argument("--json", action="store_true", help="Print structured JSON output")
    args = parser.parse_args()

    try:
        rep = build_world(
            input_path=args.input,
            out_dir=args.out_dir,
            name=args.name,
            target=args.target,
            max_tex=args.max_tex,
            scale=args.scale,
            keep_source=args.keep_source,
            source_usd=args.source_usd,
            env_map=args.env_map,
        )
        if args.json:
            print(json.dumps(rep, ensure_ascii=False, indent=2))
        else:
            _print_human(rep)
        return 0
    except Exception as exc:
        if args.json:
            print(json.dumps({"ok": False, "error": str(exc)}, ensure_ascii=False, indent=2), file=sys.stderr)
        else:
            print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
