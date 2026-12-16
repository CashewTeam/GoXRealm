#!/usr/bin/env python3
"""Inspect a GoXRealm world asset (.bundle / .usdz / .usd / .glb / .gltf).

Checks file format, size vs server 2 GiB limit, ShaderGraph materials in USDZ,
PICO AssetBundle scenes, GLB mesh/material/texture/bounding-box metrics, and
dual-client companion pairing (sibling .glb / .bundle).

Usage:
    python inspect_world.py <world_file> [--json]
"""

from __future__ import annotations

import argparse
import json
import os
import struct
import sys
import zipfile
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from usd_to_bundle import find_env_ibl_in_usdz, inspect_bundle_env_ibl, inspect_bundle_scenes, is_spatial_bundle_file


MAX_SERVER_WORLD_BYTES = 2 * 1024 * 1024 * 1024  # 2 GiB
SOFT_WARN_BYTES = 200 * 1024 * 1024  # 200 MiB
RECOMMENDED_MAX_TRIANGLES = 50_000
HARD_ADVISORY_TRIANGLES = 100_000


def detect_usdz_shader_graph(usdz_path: str) -> int:
    total = 0
    try:
        with zipfile.ZipFile(usdz_path, "r") as zf:
            for info in zf.infolist():
                if not info.filename.lower().endswith(".usda"):
                    continue
                if info.file_size > 16 * 1024 * 1024:
                    continue
                data = zf.read(info.filename)
                total += data.count(b'"SHADER_GRAPH"')
    except Exception:
        return 0
    return total


def inspect_glb(glb_path: str) -> Dict[str, Any]:
    with open(glb_path, "rb") as f:
        header = f.read(12)
        if len(header) < 12 or header[:4] != b"glTF":
            return {"valid": False, "error": "Invalid GLB magic header"}
        version, total_len = struct.unpack_from("<II", header, 4)
        chunk_hdr = f.read(8)
        if len(chunk_hdr) < 8:
            return {"valid": False, "error": "Truncated GLB JSON chunk header"}
        chunk_len, chunk_type = struct.unpack("<II", chunk_hdr)
        if chunk_type != 0x4E4F534A:  # 'JSON'
            return {"valid": False, "error": "First GLB chunk is not JSON"}
        raw_json = f.read(chunk_len)

    doc = json.loads(raw_json.decode("utf-8"))
    meshes = doc.get("meshes") or []
    materials = doc.get("materials") or []
    images = doc.get("images") or []
    nodes = doc.get("nodes") or []
    accessors = doc.get("accessors") or []

    # Compute effective scene-space AABB accounting for node scale/translation/matrix
    scenes_list = doc.get("scenes") or []
    scene_idx = int(doc.get("scene", 0)) if scenes_list else -1
    root_indices = (scenes_list[scene_idx].get("nodes") or []) if 0 <= scene_idx < len(scenes_list) else []

    def _mat4_mul(a: List[float], b: List[float]) -> List[float]:
        # Column-major 4x4 multiplication (glTF convention)
        out = [0.0] * 16
        for c in range(4):
            for r in range(4):
                out[c * 4 + r] = (
                    a[0 * 4 + r] * b[c * 4 + 0]
                    + a[1 * 4 + r] * b[c * 4 + 1]
                    + a[2 * 4 + r] * b[c * 4 + 2]
                    + a[3 * 4 + r] * b[c * 4 + 3]
                )
        return out

    def _node_local_mat(nd: Dict[str, Any]) -> List[float]:
        if isinstance(nd.get("matrix"), list) and len(nd["matrix"]) == 16:
            return [float(v) for v in nd["matrix"]]
        tx, ty, tz = [float(v) for v in (nd.get("translation") or [0.0, 0.0, 0.0])[:3]]
        qx, qy, qz, qw = [float(v) for v in (nd.get("rotation") or [0.0, 0.0, 0.0, 1.0])[:4]]
        sx, sy, sz = [float(v) for v in (nd.get("scale") or [1.0, 1.0, 1.0])[:3]]
        xx, yy, zz = qx * qx, qy * qy, qz * qz
        xy, xz, yz = qx * qy, qx * qz, qy * qz
        wx, wy, wz = qw * qx, qw * qy, qw * qz
        return [
            (1.0 - 2.0 * (yy + zz)) * sx, (2.0 * (xy + wz)) * sx, (2.0 * (xz - wy)) * sx, 0.0,
            (2.0 * (xy - wz)) * sy, (1.0 - 2.0 * (xx + zz)) * sy, (2.0 * (yz + wx)) * sy, 0.0,
            (2.0 * (xz + wy)) * sz, (2.0 * (yz - wx)) * sz, (1.0 - 2.0 * (xx + yy)) * sz, 0.0,
            tx, ty, tz, 1.0,
        ]

    def _xform_pt(m: List[float], x: float, y: float, z: float) -> Tuple[float, float, float]:
        return (
            m[0] * x + m[4] * y + m[8] * z + m[12],
            m[1] * x + m[5] * y + m[9] * z + m[13],
            m[2] * x + m[6] * y + m[10] * z + m[14],
        )

    bb_min: Optional[List[float]] = None
    bb_max: Optional[List[float]] = None
    total_triangles = 0
    ident = [1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 0.0, 0.0, 0.0, 0.0, 1.0]

    def _prim_triangles(prim: Dict[str, Any]) -> int:
        mode = int(prim.get("mode", 4))  # 4=TRIANGLES, 5=TRIANGLE_STRIP, 6=TRIANGLE_FAN
        if mode not in (4, 5, 6):
            return 0
        idx_acc = prim.get("indices")
        count = 0
        if idx_acc is not None and 0 <= int(idx_acc) < len(accessors):
            count = int(accessors[int(idx_acc)].get("count", 0))
        else:
            attrs = prim.get("attributes") or {}
            if "POSITION" in attrs and 0 <= int(attrs["POSITION"]) < len(accessors):
                count = int(accessors[int(attrs["POSITION"])].get("count", 0))
        if mode == 4:
            return count // 3
        return max(0, count - 2)

    def _visit(nid: int, parent_m: List[float], depth: int = 0) -> None:
        nonlocal bb_min, bb_max, total_triangles
        if depth > 64 or not (0 <= nid < len(nodes)):
            return
        nd = nodes[nid]
        cur_m = _mat4_mul(parent_m, _node_local_mat(nd))
        if "mesh" in nd and 0 <= int(nd["mesh"]) < len(meshes):
            mesh = meshes[int(nd["mesh"])]
            for prim in mesh.get("primitives") or []:
                total_triangles += _prim_triangles(prim)
                attrs = prim.get("attributes") or {}
                if "POSITION" not in attrs:
                    continue
                acc_idx = int(attrs["POSITION"])
                if not (0 <= acc_idx < len(accessors)):
                    continue
                acc = accessors[acc_idx]
                mn = acc.get("min")
                mx = acc.get("max")
                if not (isinstance(mn, list) and isinstance(mx, list) and len(mn) >= 3 and len(mx) >= 3):
                    continue
                xs = (float(mn[0]), float(mx[0]))
                ys = (float(mn[1]), float(mx[1]))
                zs = (float(mn[2]), float(mx[2]))
                for cx in xs:
                    for cy in ys:
                        for cz in zs:
                            px, py, pz = _xform_pt(cur_m, cx, cy, cz)
                            if bb_min is None:
                                bb_min = [px, py, pz]
                                bb_max = [px, py, pz]
                            else:
                                bb_min[0] = min(bb_min[0], px)
                                bb_min[1] = min(bb_min[1], py)
                                bb_min[2] = min(bb_min[2], pz)
                                bb_max[0] = max(bb_max[0], px)
                                bb_max[1] = max(bb_max[1], py)
                                bb_max[2] = max(bb_max[2], pz)
        for ch in nd.get("children") or []:
            _visit(int(ch), cur_m, depth + 1)

    for rn in root_indices:
        _visit(int(rn), ident)

    size_xyz = [round(bb_max[i] - bb_min[i], 3) for i in range(3)] if (bb_min and bb_max) else None
    return {
        "valid": True,
        "gltf_version": version,
        "declared_bytes": total_len,
        "nodes": len(nodes),
        "meshes": len(meshes),
        "triangles": total_triangles,
        "materials": len(materials),
        "images": len(images),
        "world_bounds_min": [round(v, 3) for v in bb_min] if bb_min else None,
        "world_bounds_max": [round(v, 3) for v in bb_max] if bb_max else None,
        "world_bounds_size": size_xyz,
        "extensions_used": doc.get("extensionsUsed") or [],
    }


def _inspect_glb_metrics(glb_path: str, details: Dict[str, Any], warnings: List[str]) -> None:
    glb_info = inspect_glb(glb_path)
    details["glb"] = glb_info
    if not glb_info.get("valid"):
        warnings.append(f"GLB 格式校验失败: {glb_info.get('error')}")
        return
    sz = glb_info.get("world_bounds_size")
    if sz and max(sz) > 400.0:
        warnings.append(f"模型世界包围盒尺寸很大 ({sz} m)，请确认是否导出成了厘米/毫米单位")
    elif sz and max(sz) < 0.5:
        warnings.append(f"模型世界包围盒尺寸极小 ({sz} m)，请确认缩放单位是否为米")
    tris = int(glb_info.get("triangles", 0))
    if tris > HARD_ADVISORY_TRIANGLES:
        warnings.append(f"场景三角面数过高 ({tris:,} 面)，不建议超过 10 万面（推荐控制在 5 万面以内），建议在 Blender 中精简面数")
    elif tris > RECOMMENDED_MAX_TRIANGLES:
        warnings.append(f"场景三角面数 ({tris:,} 面) 超过推荐值 5 万面（上限建议 10 万面以内），请留意一体机帧率与碰撞构建耗时")


def inspect_world(path: str) -> Dict[str, Any]:
    abs_path = os.path.abspath(path)
    if not os.path.isfile(abs_path):
        raise FileNotFoundError(f"文件不存在: {abs_path}")

    size_bytes = os.path.getsize(abs_path)
    p = Path(abs_path)
    ext = p.suffix.lower()
    warnings: List[str] = []

    if size_bytes <= 0:
        warnings.append("文件大小为 0 字节")
    if size_bytes > MAX_SERVER_WORLD_BYTES:
        warnings.append(f"文件体积超过服务端上限 2 GiB ({size_bytes / (1024**3):.2f} GiB)")
    elif size_bytes > SOFT_WARN_BYTES:
        warnings.append(f"文件体积较大 ({size_bytes / (1024**2):.1f} MB)，首次进房下载较慢，建议降低贴图分辨率 (--max-tex 1024)")

    kind = "unknown"
    details: Dict[str, Any] = {}
    if ext in (".glb", ".gltf"):
        kind = "glb"
        if ext == ".glb":
            _inspect_glb_metrics(abs_path, details, warnings)
    elif is_spatial_bundle_file(abs_path):
        kind = "bundle"
        scenes = inspect_bundle_scenes(abs_path)
        details["scenes"] = scenes
        details["primary_scene"] = scenes[0] if scenes else p.stem
        details["env_ibl"] = inspect_bundle_env_ibl(abs_path)
        if not scenes:
            warnings.append("未能从 AssetInfo.json 解析出主场景名（将回退使用文件名作为场景名）")
    elif ext in (".usdz", ".usd", ".usda", ".usdc"):
        kind = "usdz"
        sg_count = detect_usdz_shader_graph(abs_path) if ext == ".usdz" else 0
        details["shader_graph_materials"] = sg_count
        if ext == ".usdz":
            found_ibl = find_env_ibl_in_usdz(abs_path)
            details["env_ibl"] = found_ibl[0] if found_ibl else ""
        if sg_count > 0:
            warnings.append(
                f"检测到 {sg_count} 个 Spatial Editor ShaderGraph 材质，PICO 端直接加载 .usdz 会丢失材质，请运行 usd_to_bundle.py 或 build_world.py 编译为 .bundle"
            )
    else:
        warnings.append(f"非服务端直接加载格式 ({ext})，需先通过 Blender / build_world.py 转换")

    sibling_glb = p.with_suffix(".glb")
    sibling_bundle = p.with_suffix(".bundle")
    sibling_usdz = p.with_suffix(".usdz")
    has_sibling_glb = sibling_glb.is_file() and sibling_glb.stat().st_size > 0
    has_sibling_bundle = sibling_bundle.is_file() and sibling_bundle.stat().st_size > 0
    has_sibling_usdz = sibling_usdz.is_file() and sibling_usdz.stat().st_size > 0
    sibling_usdz_ok = has_sibling_usdz and detect_usdz_shader_graph(str(sibling_usdz)) == 0

    if kind in ("bundle", "usdz") and has_sibling_glb:
        _inspect_glb_metrics(str(sibling_glb), details, warnings)

    pico_ready = kind == "bundle" or (kind == "usdz" and details.get("shader_graph_materials", 0) == 0) or has_sibling_bundle or sibling_usdz_ok
    godot_ready = kind == "glb" or has_sibling_glb

    if kind in ("bundle", "usdz") and not has_sibling_glb:
        warnings.append("未找到同目录同名 .glb，Godot 桌面/PCVR 端将无法加载此世界；建议运行 usdz_to_glb.py / build_world.py 生成配套 .glb")
    if kind == "glb" and not has_sibling_bundle and not has_sibling_usdz:
        warnings.append("当前仅有 .glb（仅 Godot 端可用）；如需同时支持 PICO 端，请准备 .bundle 或 .usdz")

    return {
        "ok": size_bytes > 0 and size_bytes <= MAX_SERVER_WORLD_BYTES and kind in ("bundle", "usdz", "glb"),
        "path": abs_path,
        "name": p.name,
        "asset_kind": kind,
        "bytes": size_bytes,
        "size_mb": round(size_bytes / (1024 * 1024), 2),
        "sibling_glb": str(sibling_glb) if has_sibling_glb else "",
        "sibling_bundle": str(sibling_bundle) if has_sibling_bundle else "",
        "sibling_usdz": str(sibling_usdz) if has_sibling_usdz else "",
        "client_readiness": {
            "pico": pico_ready,
            "godot": godot_ready,
        },
        "details": details,
        "warnings": warnings,
    }


def _print_human(rep: Dict[str, Any]) -> None:
    print(f"=== World Inspection: {rep['name']} ===")
    print(f"Path      : {rep['path']}")
    print(f"Kind      : {rep['asset_kind']} ({rep['size_mb']} MB)")
    print(f"PICO Ready: {'YES' if rep['client_readiness']['pico'] else 'NO'}")
    print(f"GodotReady: {'YES' if rep['client_readiness']['godot'] else 'NO'}")
    if rep["sibling_glb"] and rep["sibling_glb"] != rep["path"]:
        print(f"SiblingGLB: {rep['sibling_glb']}")
    if rep["sibling_bundle"] and rep["sibling_bundle"] != rep["path"]:
        print(f"SiblingBdl: {rep['sibling_bundle']}")
    if rep["details"]:
        print("Details   :", json.dumps(rep["details"], ensure_ascii=False))
    if rep["warnings"]:
        print("Warnings  :")
        for w in rep["warnings"]:
            print(f"  - {w}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Inspect a GoXRealm world file (.bundle / .usdz / .glb)")
    parser.add_argument("path", help="Path to world file")
    parser.add_argument("--json", action="store_true", help="Output structured JSON")
    args = parser.parse_args()
    try:
        rep = inspect_world(args.path)
        if args.json:
            print(json.dumps(rep, ensure_ascii=False, indent=2))
        else:
            _print_human(rep)
        return 0 if rep["ok"] else 2
    except Exception as exc:
        if args.json:
            print(json.dumps({"ok": False, "error": str(exc)}, ensure_ascii=False, indent=2), file=sys.stderr)
        else:
            print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
