#!/usr/bin/env python3
"""Convert a USD/USDZ world file to a self-contained binary glTF 2.0 (.glb).

Supports both standard UsdPreviewSurface materials (e.g. Office.usdz) and
MaterialX / Reality Composer Pro SHADER_GRAPH materials with baked lightmaps
(e.g. Classroom.usdz), GeomSubsets, dual UVs (st + UV1), EXR sky textures,
alpha transparency, and DistantLight punctual lights.

Usage:
    python usdz_to_glb.py <input.usdz> <output.glb> [--max-tex 2048]
"""

from __future__ import annotations

import argparse
import io
import json
import math
import os
import struct
import sys
import time
import zlib
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple

import numpy as np
from PIL import Image
from pxr import Ar, Gf, Sdf, Usd, UsdGeom, UsdLux, UsdShade


# ---------------------------------------------------------------------------
# Texture decoding (PNG/JPG/etc. via Pillow + pure-Python OpenEXR scanline)
# ---------------------------------------------------------------------------

def _decode_exr_bytes(data: bytes, max_dim: int = 1024) -> Optional[Image.Image]:
    """Decode uncompressed / ZIPS / ZIP OpenEXR scanline image to tonemapped sRGB PIL Image."""
    if len(data) < 8 or data[:4] != b"\x76\x2f\x31\x01":
        return None
    pos = 8
    channels: List[Tuple[str, int]] = []  # (name, pixel_type: 0=uint,1=half,2=float)
    compression = 0
    width = height = 0
    x_min = y_min = 0

    while pos < len(data):
        end = data.find(b"\x00", pos)
        if end < 0:
            return None
        name = data[pos:end].decode("ascii", "replace")
        pos = end + 1
        if name == "":
            break
        end2 = data.find(b"\x00", pos)
        if end2 < 0:
            return None
        typ = data[pos:end2].decode("ascii", "replace")
        pos = end2 + 1
        sz = struct.unpack_from("<i", data, pos)[0]
        pos += 4
        val = data[pos:pos + sz]
        pos += sz
        if name == "compression" and len(val) >= 1:
            compression = val[0]
        elif name == "dataWindow" and len(val) >= 16:
            x_min, y_min, x_max, y_max = struct.unpack("<4i", val[:16])
            width = x_max - x_min + 1
            height = y_max - y_min + 1
        elif name == "channels":
            cpos = 0
            while cpos < len(val):
                cend = val.find(b"\x00", cpos)
                if cend < 0:
                    break
                cname = val[cpos:cend].decode("ascii", "replace")
                cpos = cend + 1
                if cname == "":
                    break
                ptype = struct.unpack_from("<i", val, cpos)[0]
                cpos += 16  # ptype(4) + pLinear(1) + reserved(3) + xSampling(4) + ySampling(4)
                channels.append((cname, ptype))

    if width <= 0 or height <= 0 or not channels:
        return None
    if compression not in (0, 2, 3):
        return None

    lines_per_block = 1 if compression in (0, 2) else 16
    num_chunks = (height + lines_per_block - 1) // lines_per_block
    if pos + num_chunks * 8 > len(data):
        return None
    offsets = struct.unpack_from(f"<{num_chunks}Q", data, pos)

    # Channel order in scanline payload is alphabetical by channel name (EXR spec guarantees chlist sorted).
    bytes_per_sample = {0: 4, 1: 2, 2: 4}
    dtype_map = {0: np.uint32, 1: np.float16, 2: np.float32}

    img_rgb = np.zeros((height, width, 3), dtype=np.float32)
    ch_names = [c[0] for c in channels]
    rgb_indices = [
        ch_names.index("R") if "R" in ch_names else 0,
        ch_names.index("G") if "G" in ch_names else (1 if len(ch_names) > 1 else 0),
        ch_names.index("B") if "B" in ch_names else (2 if len(ch_names) > 2 else 0),
    ]

    for off in offsets:
        y, packed_size = struct.unpack_from("<ii", data, off)
        row_start = y - y_min
        chunk_rows = min(lines_per_block, height - row_start)
        if chunk_rows <= 0:
            continue
        raw = data[off + 8:off + 8 + packed_size]
        if compression in (2, 3):
            raw = zlib.decompress(raw)
            # Undo EXR predictor + byte-shuffle
            b = np.frombuffer(raw, dtype=np.uint8).copy()
            if len(b) >= 2:
                # Predictor (delta decode starting at index 1)
                # Wait: OpenEXR applies byte-shuffle THEN delta predictor, so decode delta first then interleave.
                # Specifically in EXR: out[i] = t1[i] + p - 128 -> p = out[i]
                diffs = b[1:].astype(np.int32) - 128
                reconstructed = np.empty(len(b), dtype=np.uint8)
                reconstructed[0] = b[0]
                reconstructed[1:] = (b[0].astype(np.int32) + np.cumsum(diffs)) & 0xFF
                half = (len(reconstructed) + 1) // 2
                unshuffled = np.empty(len(reconstructed), dtype=np.uint8)
                unshuffled[0::2] = reconstructed[:half]
                unshuffled[1::2] = reconstructed[half:half + len(reconstructed) // 2]
                raw_bytes = bytes(unshuffled)
            else:
                raw_bytes = raw
        else:
            raw_bytes = raw

        line_stride = sum(width * bytes_per_sample.get(c[1], 4) for c in channels)
        if len(raw_bytes) < chunk_rows * line_stride:
            continue
        rpos = 0
        for r in range(chunk_rows):
            row_planes: List[np.ndarray] = []
            for _, ptype in channels:
                bps = bytes_per_sample.get(ptype, 4)
                dt = dtype_map.get(ptype, np.float32)
                nbytes = width * bps
                arr = np.frombuffer(raw_bytes[rpos:rpos + nbytes], dtype=dt).astype(np.float32)
                rpos += nbytes
                row_planes.append(arr)
            yy = row_start + r
            for c_idx, ch_i in enumerate(rgb_indices):
                img_rgb[yy, :, c_idx] = row_planes[ch_i]

    # Reinhard tone map HDR linear -> display sRGB uint8
    img_rgb = np.nan_to_num(img_rgb, nan=0.0, posinf=64.0, neginf=0.0)
    img_rgb = np.maximum(img_rgb, 0.0)
    mapped = img_rgb / (1.0 + img_rgb)
    srgb = np.power(np.clip(mapped, 0.0, 1.0), 1.0 / 2.2)
    pil_img = Image.fromarray((srgb * 255.0 + 0.5).astype(np.uint8), mode="RGB")
    if max(pil_img.size) > max_dim:
        pil_img.thumbnail((max_dim, max_dim), Image.Resampling.LANCZOS)
    return pil_img


class AssetLoader:
    """Resolves and caches images referenced by USD/USDZ asset paths."""

    def __init__(self, max_tex: int = 2048):
        self.resolver = Ar.GetResolver()
        self.max_tex = max_tex
        self.cache: Dict[str, Optional[Image.Image]] = {}

    def load_image(self, asset_path: Optional[Sdf.AssetPath]) -> Optional[Image.Image]:
        if asset_path is None:
            return None
        key = str(asset_path.resolvedPath or asset_path.path or "")
        if not key:
            return None
        if key in self.cache:
            return self.cache[key]

        resolved = self.resolver.Resolve(key)
        if not resolved and asset_path.path:
            resolved = self.resolver.Resolve(str(asset_path.path))
        asset = self.resolver.OpenAsset(resolved) if resolved else None
        if asset is None:
            self.cache[key] = None
            return None
        data = asset.GetBuffer()
        if not data:
            self.cache[key] = None
            return None

        img: Optional[Image.Image] = None
        if key.lower().endswith(".exr") or data[:4] == b"\x76\x2f\x31\x01":
            img = _decode_exr_bytes(data, max_dim=min(self.max_tex, 1024))
        else:
            try:
                with Image.open(io.BytesIO(data)) as im:
                    im.load()
                    if im.mode not in ("RGB", "RGBA", "L"):
                        im = im.convert("RGBA" if "A" in im.getbands() else "RGB")
                    else:
                        im = im.copy()
                    if max(im.size) > self.max_tex:
                        im.thumbnail((self.max_tex, self.max_tex), Image.Resampling.LANCZOS)
                    img = im
            except Exception:
                img = None

        self.cache[key] = img
        return img


# ---------------------------------------------------------------------------
# Shader graph evaluation & texture baking
# ---------------------------------------------------------------------------

@dataclass
class TextureSamplerRef:
    image: Image.Image
    tex_coord: int = 0
    channel: str = "rgb"  # r/g/b/a/rgb
    scale: Tuple[float, float] = (1.0, 1.0)
    rotation: float = 0.0
    translation: Tuple[float, float] = (0.0, 0.0)
    planar_xz_scale: Optional[Tuple[float, float]] = None


@dataclass
class MaterialSpec:
    name: str
    base_color_factor: Tuple[float, float, float, float] = (0.8, 0.8, 0.8, 1.0)
    base_color_tex: Optional[Tuple[Image.Image, int]] = None  # (PIL RGBA/RGB, texCoord)
    metallic_factor: float = 0.0
    roughness_factor: float = 0.5
    mr_tex: Optional[Tuple[Image.Image, int]] = None  # glTF metallicRoughness (G=roughness, B=metallic)
    normal_tex: Optional[Tuple[Image.Image, int]] = None
    emissive_factor: Tuple[float, float, float] = (0.0, 0.0, 0.0)
    emissive_tex: Optional[Tuple[Image.Image, int]] = None
    alpha_mode: str = "OPAQUE"  # OPAQUE | BLEND | MASK
    alpha_cutoff: float = 0.5
    double_sided: bool = False
    # Deferred UV0->UV1 lightmap bake recipe (when diffuse uses UV0 and lightmap uses UV1)
    bake_uv1_recipe: Optional[Dict[str, Any]] = None
    planar_xz_uv_scale: Optional[Tuple[float, float]] = None


def _as_vec3(val: Any, default: Tuple[float, float, float]) -> Tuple[float, float, float]:
    if val is None:
        return default
    if isinstance(val, (float, int)):
        f = float(val)
        return (f, f, f)
    try:
        return (float(val[0]), float(val[1]), float(val[2]))
    except Exception:
        return default


def _as_float(val: Any, default: float) -> float:
    if val is None:
        return default
    try:
        return float(val)
    except Exception:
        return default


def _read_texcoord_node(shader_prim: Usd.Prim) -> Tuple[int, Tuple[float, float], float, Tuple[float, float]]:
    """Follow texcoord/st -> optional UsdTransform2d -> primvar reader / ND_texcoord_vector2."""
    scale = (1.0, 1.0)
    rot = 0.0
    trans = (0.0, 0.0)
    cur = shader_prim
    visited = set()
    for _ in range(4):
        if not cur or cur.GetPath() in visited:
            break
        visited.add(cur.GetPath())
        sh = UsdShade.Shader(cur)
        sid = sh.GetShaderId()
        if sid == "UsdTransform2d":
            sc = sh.GetInput("scale")
            rt = sh.GetInput("rotation")
            tr = sh.GetInput("translation")
            if sc and sc.Get() is not None:
                v = sc.Get()
                scale = (float(v[0]), float(v[1]))
            if rt and rt.Get() is not None:
                rot = float(rt.Get())
            if tr and tr.Get() is not None:
                v = tr.Get()
                trans = (float(v[0]), float(v[1]))
            inp = sh.GetInput("in")
            if inp and inp.GetConnectedSource():
                cur = inp.GetConnectedSource()[0].GetPrim()
                continue
            break
        if sid == "ND_texcoord_vector2":
            idx_inp = sh.GetInput("index")
            idx = int(idx_inp.Get()) if (idx_inp and idx_inp.Get() is not None) else 0
            return (1 if idx == 1 else 0), scale, rot, trans
        if sid in ("UsdPrimvarReader_float2", "UsdPrimvarReader_float"):
            vn_inp = sh.GetInput("varname")
            vn = str(vn_inp.Get() or "st") if vn_inp else "st"
            idx = 1 if vn.lower() in ("uv1", "st1", "texcoord1", "uv_1") else 0
            return idx, scale, rot, trans
        break
    return 0, scale, rot, trans


def _eval_float_input(inp: Optional[UsdShade.Input], default: float = 0.0, depth: int = 0) -> float:
    if depth > 8 or not inp:
        return default
    cs = inp.GetConnectedSource()
    if not cs:
        return _as_float(inp.Get(), default)
    src_prim = cs[0].GetPrim()
    out_name = cs[1]
    if src_prim.IsA(UsdShade.NodeGraph) and cs[2] == UsdShade.AttributeType.Input:
        return _eval_float_input(UsdShade.NodeGraph(src_prim).GetInput(out_name), default, depth + 1)
    sh = UsdShade.Shader(src_prim)
    sid = sh.GetShaderId()
    if sid == "ND_time_float":
        return 0.0
    if sid == "ND_multiply_float":
        a = _eval_float_input(sh.GetInput("in1"), 1.0, depth + 1)
        b = _eval_float_input(sh.GetInput("in2"), 1.0, depth + 1)
        return a * b
    return _as_float(inp.Get(), default)


def _eval_vec2_input(inp: Optional[UsdShade.Input], default: Tuple[float, float] = (0.0, 0.0), depth: int = 0) -> Tuple[float, float]:
    if depth > 8 or not inp:
        return default
    cs = inp.GetConnectedSource()
    if not cs:
        val = inp.Get()
        if val is not None:
            try:
                return (float(val[0]), float(val[1]))
            except Exception:
                pass
        return default
    src_prim = cs[0].GetPrim()
    out_name = cs[1]
    if src_prim.IsA(UsdShade.NodeGraph) and cs[2] == UsdShade.AttributeType.Input:
        return _eval_vec2_input(UsdShade.NodeGraph(src_prim).GetInput(out_name), default, depth + 1)
    sh = UsdShade.Shader(src_prim)
    if sh.GetShaderId() == "ND_combine2_vector2":
        x = _eval_float_input(sh.GetInput("in1"), default[0], depth + 1)
        y = _eval_float_input(sh.GetInput("in2"), default[1], depth + 1)
        return (x, y)
    return default


def _detect_planar_xz_texcoord(shader_prim: Usd.Prim) -> bool:
    sh = UsdShade.Shader(shader_prim)
    if sh.GetShaderId() != "ND_combine2_vector2":
        return False
    in1 = sh.GetInput("in1")
    in2 = sh.GetInput("in2")
    if not (in1 and in1.GetConnectedSource() and in2 and in2.GetConnectedSource()):
        return False
    s1 = UsdShade.Shader(in1.GetConnectedSource()[0].GetPrim())
    s2 = UsdShade.Shader(in2.GetConnectedSource()[0].GetPrim())
    if s1.GetShaderId() != "ND_separate3_vector3" or s2.GetShaderId() != "ND_separate3_vector3":
        return False
    p_in = s1.GetInput("in")
    if p_in and p_in.GetConnectedSource():
        pos_sh = UsdShade.Shader(p_in.GetConnectedSource()[0].GetPrim())
        return pos_sh.GetShaderId() == "ND_position_vector3"
    return False


def _extract_image_sampler(shader_prim: Usd.Prim, out_name: str, loader: AssetLoader) -> Optional[TextureSamplerRef]:
    sh = UsdShade.Shader(shader_prim)
    sid = sh.GetShaderId()
    if sid not in (
        "ND_image_color3", "ND_image_float", "ND_image_vector3",
        "ND_tiledimage_color3", "ND_tiledimage_vector3", "UsdUVTexture",
    ):
        return None
    file_inp = sh.GetInput("file")
    if not file_inp:
        return None
    img = loader.load_image(file_inp.Get())
    if img is None:
        return None
    tc_inp = sh.GetInput("texcoord") or sh.GetInput("st")
    tc_idx = 0
    scale, rot, trans = (1.0, 1.0), 0.0, (0.0, 0.0)
    planar_xz: Optional[Tuple[float, float]] = None
    if tc_inp and tc_inp.GetConnectedSource():
        tc_prim = tc_inp.GetConnectedSource()[0].GetPrim()
        if _detect_planar_xz_texcoord(tc_prim):
            planar_xz = (1.0, 1.0)
        else:
            tc_idx, scale, rot, trans = _read_texcoord_node(tc_prim)
    if sid in ("ND_tiledimage_color3", "ND_tiledimage_vector3"):
        uv_tile = _eval_vec2_input(sh.GetInput("uvtiling"), (1.0, 1.0))
        uv_off = _eval_vec2_input(sh.GetInput("uvoffset"), (0.0, 0.0))
        scale = (scale[0] * uv_tile[0], scale[1] * uv_tile[1])
        trans = (trans[0] + uv_off[0], trans[1] + uv_off[1])
        if planar_xz is not None:
            planar_xz = scale
    ch = out_name.lower() if out_name.lower() in ("r", "g", "b", "a") else "rgb"
    return TextureSamplerRef(
        image=img,
        tex_coord=tc_idx,
        channel=ch,
        scale=scale,
        rotation=rot,
        translation=trans,
        planar_xz_scale=planar_xz,
    )


def _eval_color_expr(inp: UsdShade.Input, loader: AssetLoader, depth: int = 0) -> Any:
    """Evaluate a MaterialX or UsdPreviewSurface color input into an expression AST."""
    if depth > 14 or not inp:
        return ("const", np.array([1.0, 1.0, 1.0], dtype=np.float32))
    cs = inp.GetConnectedSource()
    if not cs:
        val = inp.Get()
        return ("const", np.array(_as_vec3(val, (1.0, 1.0, 1.0)), dtype=np.float32))

    src_prim = cs[0].GetPrim()
    out_name = cs[1]

    if src_prim.IsA(UsdShade.NodeGraph):
        ng = UsdShade.NodeGraph(src_prim)
        if cs[2] == UsdShade.AttributeType.Input:
            return _eval_color_expr(ng.GetInput(out_name), loader, depth + 1)
        ng_out = ng.GetOutput(out_name)
        if ng_out and ng_out.GetConnectedSource():
            return _eval_color_expr(ng_out, loader, depth + 1)

    sh = UsdShade.Shader(src_prim)
    sid = sh.GetShaderId()

    sampler = _extract_image_sampler(src_prim, out_name, loader)
    if sampler is not None:
        return ("tex", sampler)

    if sid == "ND_normal_map_decode":
        in_inp = sh.GetInput("in")
        return _eval_color_expr(in_inp, loader, depth + 1)

    if sid == "ND_screen_color3":
        bg = _eval_color_expr(sh.GetInput("bg"), loader, depth + 1)
        fg = _eval_color_expr(sh.GetInput("fg"), loader, depth + 1)
        mix = _as_float(sh.GetInput("mix").Get() if sh.GetInput("mix") else 1.0, 1.0)
        return ("screen", bg, fg, mix)

    if sid == "ND_multiply_color3":
        in1 = _eval_color_expr(sh.GetInput("in1"), loader, depth + 1)
        in2 = _eval_color_expr(sh.GetInput("in2"), loader, depth + 1)
        return ("mul", in1, in2)

    if sid == "ND_plus_color3":
        bg = _eval_color_expr(sh.GetInput("bg"), loader, depth + 1)
        fg_inp = sh.GetInput("fg")
        fg = _eval_color_expr(fg_inp, loader, depth + 1) if fg_inp else ("const", np.zeros(3, dtype=np.float32))
        mix = _as_float(sh.GetInput("mix").Get() if sh.GetInput("mix") else 1.0, 1.0)
        return ("plus", bg, fg, mix)

    if sid == "ND_remap_color3":
        in_e = _eval_color_expr(sh.GetInput("in"), loader, depth + 1)
        inlow = _eval_color_expr(sh.GetInput("inlow"), loader, depth + 1) if sh.GetInput("inlow") else ("const", np.zeros(3, dtype=np.float32))
        inhigh = _eval_color_expr(sh.GetInput("inhigh"), loader, depth + 1) if sh.GetInput("inhigh") else ("const", np.ones(3, dtype=np.float32))
        outlow = _eval_color_expr(sh.GetInput("outlow"), loader, depth + 1) if sh.GetInput("outlow") else ("const", np.zeros(3, dtype=np.float32))
        outhigh = _eval_color_expr(sh.GetInput("outhigh"), loader, depth + 1) if sh.GetInput("outhigh") else ("const", np.ones(3, dtype=np.float32))
        return ("remap", in_e, inlow, inhigh, outlow, outhigh)

    val = inp.Get()
    if val is not None:
        return ("const", np.array(_as_vec3(val, (0.5, 0.5, 0.5)), dtype=np.float32))
    return ("const", np.array([1.0, 1.0, 1.0], dtype=np.float32))


def _expr_uv_set(expr: Any) -> set:
    kind = expr[0]
    if kind == "tex":
        return {expr[1].tex_coord}
    if kind in ("screen", "mul", "plus"):
        return _expr_uv_set(expr[1]) | _expr_uv_set(expr[2])
    if kind == "remap":
        return _expr_uv_set(expr[1]) | _expr_uv_set(expr[2]) | _expr_uv_set(expr[3]) | _expr_uv_set(expr[4]) | _expr_uv_set(expr[5])
    return set()


def _expr_has_nonconstant_tex(expr: Any) -> bool:
    kind = expr[0]
    if kind == "tex":
        return True
    if kind in ("screen", "plus", "mul"):
        return _expr_has_nonconstant_tex(expr[1]) or _expr_has_nonconstant_tex(expr[2])
    if kind == "remap":
        return _expr_has_nonconstant_tex(expr[1])
    return False


def _expr_max_image_size(expr: Any) -> Tuple[int, int]:
    kind = expr[0]
    if kind == "tex":
        return expr[1].image.size
    if kind in ("screen", "mul", "plus"):
        w1, h1 = _expr_max_image_size(expr[1])
        w2, h2 = _expr_max_image_size(expr[2])
        return (max(w1, w2), max(h1, h2))
    if kind == "remap":
        return _expr_max_image_size(expr[1])
    return (0, 0)


def _expr_planar_xz_scale(expr: Any) -> Optional[Tuple[float, float]]:
    kind = expr[0]
    if kind == "tex":
        return expr[1].planar_xz_scale
    if kind in ("screen", "mul", "plus"):
        return _expr_planar_xz_scale(expr[1]) or _expr_planar_xz_scale(expr[2])
    if kind == "remap":
        return _expr_planar_xz_scale(expr[1])
    return None


def _srgb_to_linear(arr: np.ndarray) -> np.ndarray:
    a = np.clip(arr, 0.0, 1.0)
    return np.where(a <= 0.04045, a / 12.92, np.power((a + 0.055) / 1.055, 2.4)).astype(np.float32)


def _linear_to_srgb(arr: np.ndarray) -> np.ndarray:
    a = np.clip(arr, 0.0, 1.0)
    return np.where(a <= 0.0031308, a * 12.92, 1.055 * np.power(a, 1.0 / 2.4) - 0.055).astype(np.float32)


def _img_to_float_rgb(img: Image.Image, target_size: Tuple[int, int], linearize: bool = False) -> np.ndarray:
    im = img.convert("RGB")
    if im.size != target_size:
        im = im.resize(target_size, Image.Resampling.BILINEAR)
    arr = np.asarray(im, dtype=np.float32) / 255.0
    return _srgb_to_linear(arr) if linearize else arr


def _eval_expr_uniform_grid(expr: Any, size: Tuple[int, int]) -> np.ndarray:
    """Evaluate a linear-space expression whose textures share the same UV space onto (H, W, 3) float32."""
    w, h = size
    kind = expr[0]
    if kind == "const":
        arr = np.empty((h, w, 3), dtype=np.float32)
        arr[:, :, :] = expr[1]
        return arr
    if kind == "tex":
        return _img_to_float_rgb(expr[1].image, size, linearize=True)
    if kind == "screen":
        bg = _eval_expr_uniform_grid(expr[1], size)
        fg = _eval_expr_uniform_grid(expr[2], size)
        mix = float(expr[3])
        screened = 1.0 - (1.0 - bg) * (1.0 - fg)
        return bg * (1.0 - mix) + screened * mix
    if kind == "mul":
        a = _eval_expr_uniform_grid(expr[1], size)
        b = _eval_expr_uniform_grid(expr[2], size)
        return a * b
    if kind == "plus":
        bg = _eval_expr_uniform_grid(expr[1], size)
        fg = _eval_expr_uniform_grid(expr[2], size)
        mix = float(expr[3])
        return np.clip(bg + fg * mix, 0.0, 1.0)
    if kind == "remap":
        val = _eval_expr_uniform_grid(expr[1], size)
        inlow = _eval_expr_uniform_grid(expr[2], size)
        inhigh = _eval_expr_uniform_grid(expr[3], size)
        outlow = _eval_expr_uniform_grid(expr[4], size)
        outhigh = _eval_expr_uniform_grid(expr[5], size)
        t = np.clip((val - inlow) / np.maximum(inhigh - inlow, 1e-6), 0.0, 1.0)
        return outlow + t * (outhigh - outlow)
    return np.ones((h, w, 3), dtype=np.float32)


def _sample_image_uv(img: Image.Image, u: np.ndarray, v: np.ndarray, linearize: bool = False) -> np.ndarray:
    """Bilinear periodic sample (N,) USD UV coordinates (v bottom-left) from PIL Image."""
    rgb = np.asarray(img.convert("RGB"), dtype=np.float32) / 255.0
    if linearize:
        rgb = _srgb_to_linear(rgb)
    ih, iw, _ = rgb.shape
    uu = np.mod(u, 1.0) * iw - 0.5
    vv = np.mod(1.0 - v, 1.0) * ih - 0.5
    x0 = np.floor(uu).astype(np.int32)
    y0 = np.floor(vv).astype(np.int32)
    fx = (uu - x0)[:, None]
    fy = (vv - y0)[:, None]
    x0m = np.mod(x0, iw)
    x1m = np.mod(x0 + 1, iw)
    y0m = np.mod(y0, ih)
    y1m = np.mod(y0 + 1, ih)
    c00 = rgb[y0m, x0m]
    c10 = rgb[y0m, x1m]
    c01 = rgb[y1m, x0m]
    c11 = rgb[y1m, x1m]
    return (c00 * (1 - fx) + c10 * fx) * (1 - fy) + (c01 * (1 - fx) + c11 * fx) * fy


def _eval_expr_at_uvs(
    expr: Any,
    uv0_px: np.ndarray,
    uv1_px: np.ndarray,
    uv1_img_grid_cache: Dict[int, np.ndarray],
    target_w: int,
    target_h: int,
    py: np.ndarray,
    px: np.ndarray,
) -> np.ndarray:
    """Evaluate mixed-UV shader expression in linear space at rasterized UV1 pixel positions."""
    kind = expr[0]
    n = len(px)
    if kind == "const":
        out = np.empty((n, 3), dtype=np.float32)
        out[:] = expr[1]
        return out
    if kind == "tex":
        samp: TextureSamplerRef = expr[1]
        if samp.tex_coord == 1:
            cid = id(samp.image)
            if cid not in uv1_img_grid_cache:
                uv1_img_grid_cache[cid] = _img_to_float_rgb(samp.image, (target_w, target_h), linearize=True)
            return uv1_img_grid_cache[cid][py, px]
        # UV0 sample with optional UsdTransform2d scale/translation
        u = uv0_px[:, 0] * samp.scale[0] + samp.translation[0]
        v = uv0_px[:, 1] * samp.scale[1] + samp.translation[1]
        return _sample_image_uv(samp.image, u, v, linearize=True)
    if kind == "screen":
        bg = _eval_expr_at_uvs(expr[1], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        fg = _eval_expr_at_uvs(expr[2], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        mix = float(expr[3])
        return bg * (1.0 - mix) + (1.0 - (1.0 - bg) * (1.0 - fg)) * mix
    if kind == "mul":
        return (
            _eval_expr_at_uvs(expr[1], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
            * _eval_expr_at_uvs(expr[2], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        )
    if kind == "plus":
        bg = _eval_expr_at_uvs(expr[1], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        fg = _eval_expr_at_uvs(expr[2], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        return np.clip(bg + fg * float(expr[3]), 0.0, 1.0)
    if kind == "remap":
        val = _eval_expr_at_uvs(expr[1], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        inlow = _eval_expr_at_uvs(expr[2], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        inhigh = _eval_expr_at_uvs(expr[3], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        outlow = _eval_expr_at_uvs(expr[4], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        outhigh = _eval_expr_at_uvs(expr[5], uv0_px, uv1_px, uv1_img_grid_cache, target_w, target_h, py, px)
        t = np.clip((val - inlow) / np.maximum(inhigh - inlow, 1e-6), 0.0, 1.0)
        return outlow + t * (outhigh - outlow)
    return np.ones((n, 3), dtype=np.float32)


def _dilate_seams_to_image(out: np.ndarray, mask_grid: np.ndarray) -> Image.Image:
    """Apply 3-pass 4-neighbor seam dilation to float32 (H,W,3) canvas and convert to RGB Image."""
    h, w, _ = out.shape
    filled = mask_grid.copy()
    for _ in range(3):
        unfilled = ~filled
        if not np.any(unfilled):
            break
        acc = np.zeros_like(out)
        cnt = np.zeros((h, w), dtype=np.float32)
        for dy, dx in ((-1, 0), (1, 0), (0, -1), (0, 1)):
            sy0 = max(0, -dy)
            sy1 = min(h, h - dy)
            sx0 = max(0, -dx)
            sx1 = min(w, w - dx)
            ty0 = sy0 + dy
            ty1 = sy1 + dy
            tx0 = sx0 + dx
            tx1 = sx1 + dx
            src_m = filled[sy0:sy1, sx0:sx1]
            acc[ty0:ty1, tx0:tx1][src_m] += out[sy0:sy1, sx0:sx1][src_m]
            cnt[ty0:ty1, tx0:tx1][src_m] += 1.0
        grow = unfilled & (cnt > 0)
        if not np.any(grow):
            break
        out[grow] = acc[grow] / cnt[grow, None]
        filled[grow] = True
    return Image.fromarray((np.clip(out, 0.0, 1.0) * 255.0 + 0.5).astype(np.uint8), mode="RGB")


def bake_mixed_uv_texture(
    expr: Any,
    tri_uv0_list: List[np.ndarray],
    tri_uv1_list: List[np.ndarray],
    max_size: int = 2048,
    extra_uv0_maps: Optional[Dict[str, Image.Image]] = None,
    em_expr: Any = None,
) -> Tuple[Image.Image, Dict[str, Image.Image]]:
    """Rasterize mixed UV0+UV1 shader expression onto a UV1-mapped canvas and align extra UV0 maps."""
    mw, mh = _expr_max_image_size(expr)
    if mw <= 0 or mh <= 0:
        mw, mh = 1024, 1024
    w = min(mw, max_size)
    h = min(mh, max_size)

    all_uv0 = np.concatenate(tri_uv0_list, axis=0)  # (T, 3, 2) USD UV coords
    all_uv1 = np.concatenate(tri_uv1_list, axis=0)  # (T, 3, 2) USD UV coords

    # UV1 -> pixel coords (v bottom-left -> y top-down)
    p1 = np.empty_like(all_uv1)
    p1[:, :, 0] = all_uv1[:, :, 0] * w
    p1[:, :, 1] = (1.0 - all_uv1[:, :, 1]) * h

    # Fill UV0 lookup buffer for covered pixels
    uv0_grid = np.zeros((h, w, 2), dtype=np.float32)
    mask_grid = np.zeros((h, w), dtype=bool)

    for i in range(len(p1)):
        x0, y0 = p1[i, 0]
        x1, y1 = p1[i, 1]
        x2, y2 = p1[i, 2]
        minx = max(0, int(math.floor(min(x0, x1, x2))))
        maxx = min(w - 1, int(math.ceil(max(x0, x1, x2))))
        miny = max(0, int(math.floor(min(y0, y1, y2))))
        maxy = min(h - 1, int(math.ceil(max(y0, y1, y2))))
        if minx > maxx or miny > maxy:
            continue
        denom = (y1 - y2) * (x0 - x2) + (x2 - x1) * (y0 - y2)
        if abs(denom) < 1e-8:
            continue
        inv_d = 1.0 / denom
        xs = np.arange(minx, maxx + 1, dtype=np.float32) + 0.5
        ys = np.arange(miny, maxy + 1, dtype=np.float32) + 0.5
        gx, gy = np.meshgrid(xs, ys)
        l0 = ((y1 - y2) * (gx - x2) + (x2 - x1) * (gy - y2)) * inv_d
        l1 = ((y2 - y0) * (gx - x2) + (x0 - x2) * (gy - y2)) * inv_d
        l2 = 1.0 - l0 - l1
        inside = (l0 >= -0.02) & (l1 >= -0.02) & (l2 >= -0.02)
        if not np.any(inside):
            continue
        u0 = (
            l0[inside] * all_uv0[i, 0, 0]
            + l1[inside] * all_uv0[i, 1, 0]
            + l2[inside] * all_uv0[i, 2, 0]
        )
        v0 = (
            l0[inside] * all_uv0[i, 0, 1]
            + l1[inside] * all_uv0[i, 1, 1]
            + l2[inside] * all_uv0[i, 2, 1]
        )
        sub_mask = mask_grid[miny:maxy + 1, minx:maxx + 1]
        sub_uv0 = uv0_grid[miny:maxy + 1, minx:maxx + 1]
        sub_mask[inside] = True
        sub_uv0[inside, 0] = u0
        sub_uv0[inside, 1] = v0

    py, px = np.where(mask_grid)
    out = np.zeros((h, w, 3), dtype=np.float32)
    if len(py) > 0:
        img_cache: Dict[int, np.ndarray] = {}
        sampled = _eval_expr_at_uvs(
            expr,
            uv0_grid[py, px],
            np.stack([(px + 0.5) / w, 1.0 - (py + 0.5) / h], axis=1),
            img_cache,
            w,
            h,
            py,
            px,
        )
        out[py, px] = _linear_to_srgb(sampled)
    else:
        out[:, :, :] = 0.5

    base_img = _dilate_seams_to_image(out, mask_grid)
    resampled_extras: Dict[str, Image.Image] = {}
    if em_expr is not None:
        em_out = np.zeros((h, w, 3), dtype=np.float32)
        if len(py) > 0:
            em_cache = img_cache if len(py) > 0 else {}
            em_sampled = _eval_expr_at_uvs(
                em_expr,
                uv0_grid[py, px],
                np.stack([(px + 0.5) / w, 1.0 - (py + 0.5) / h], axis=1),
                em_cache,
                w,
                h,
                py,
                px,
            )
            em_out[py, px] = _linear_to_srgb(em_sampled)
        else:
            em_out[:, :, :] = 0.5
        resampled_extras["emissive_baked"] = _dilate_seams_to_image(em_out, mask_grid)
    if extra_uv0_maps:
        uv0_valid = uv0_grid[py, px] if len(py) > 0 else np.zeros((0, 2), dtype=np.float32)
        for key, extra_im in extra_uv0_maps.items():
            e_out = np.zeros((h, w, 3), dtype=np.float32)
            if len(py) > 0:
                e_out[py, px] = _sample_image_uv(extra_im, uv0_valid[:, 0], uv0_valid[:, 1])
            elif key == "normal":
                e_out[:, :, :] = np.array([0.5, 0.5, 1.0], dtype=np.float32)
            else:
                e_out[:, :, :] = 0.5
            resampled_extras[key] = _dilate_seams_to_image(e_out, mask_grid)

    return base_img, resampled_extras


def _build_metallic_roughness_tex(
    met_samp: Optional[TextureSamplerRef],
    met_factor: float,
    rgh_samp: Optional[TextureSamplerRef],
    rgh_factor: float,
) -> Tuple[Optional[Tuple[Image.Image, int]], float, float]:
    """Pack glTF metallicRoughness texture (G=roughness, B=metallic) preserving texCoord."""
    if met_samp is None and rgh_samp is None:
        return None, met_factor, rgh_factor

    # Determine target size & texCoord
    ref = rgh_samp or met_samp
    assert ref is not None
    w, h = ref.image.size
    tc = ref.tex_coord

    if rgh_samp is not None:
        ch_idx = {"r": 0, "g": 1, "b": 2}.get(rgh_samp.channel, 0)
        r_im = rgh_samp.image.convert("RGB").resize((w, h), Image.Resampling.BILINEAR)
        r_arr = np.asarray(r_im, dtype=np.uint8)[:, :, ch_idx]
        out_rgh_factor = 1.0
    else:
        r_arr = np.full((h, w), int(round(np.clip(rgh_factor, 0.0, 1.0) * 255.0)), dtype=np.uint8)
        out_rgh_factor = 1.0

    if met_samp is not None:
        ch_idx = {"r": 0, "g": 1, "b": 2}.get(met_samp.channel, 0)
        m_im = met_samp.image.convert("RGB").resize((w, h), Image.Resampling.BILINEAR)
        m_arr = np.asarray(m_im, dtype=np.uint8)[:, :, ch_idx]
        out_met_factor = 1.0
    else:
        m_arr = np.full((h, w), int(round(np.clip(met_factor, 0.0, 1.0) * 255.0)), dtype=np.uint8)
        out_met_factor = 1.0

    rgb = np.zeros((h, w, 3), dtype=np.uint8)
    rgb[:, :, 1] = r_arr
    rgb[:, :, 2] = m_arr
    return (Image.fromarray(rgb, mode="RGB"), tc), out_met_factor, out_rgh_factor


def _merge_opacity_into_rgba(base_img: Image.Image, opacity_samp: TextureSamplerRef) -> Image.Image:
    w, h = base_img.size
    rgba = base_img.convert("RGBA")
    arr = np.asarray(rgba, dtype=np.uint8).copy()
    op_im = opacity_samp.image
    if op_im.size != (w, h):
        op_im = op_im.resize((w, h), Image.Resampling.BILINEAR)
    if opacity_samp.channel == "a" and "A" in op_im.getbands():
        a_arr = np.asarray(op_im.getchannel("A"), dtype=np.uint8)
    else:
        ch = {"r": 0, "g": 1, "b": 2}.get(opacity_samp.channel, 0)
        a_arr = np.asarray(op_im.convert("RGB"), dtype=np.uint8)[:, :, ch]
    arr[:, :, 3] = a_arr
    return Image.fromarray(arr, mode="RGBA")


def build_material_spec(mat_prim: Optional[Usd.Prim], double_sided: bool, loader: AssetLoader, max_tex: int) -> MaterialSpec:
    if mat_prim is None:
        return MaterialSpec(name="default", double_sided=double_sided)

    mat = UsdShade.Material(mat_prim)
    surf_out = mat.GetOutput("mtlx:surface")
    surf_conn = surf_out.GetConnectedSource() if surf_out else None
    is_mtlx = True
    if not surf_conn:
        surf_out = mat.GetOutput("surface")
        surf_conn = surf_out.GetConnectedSource() if surf_out else None
        is_mtlx = False
    if not surf_conn:
        return MaterialSpec(name=mat_prim.GetName(), double_sided=double_sided)

    sh = UsdShade.Shader(surf_conn[0].GetPrim())
    spec = MaterialSpec(name=mat_prim.GetName(), double_sided=double_sided)

    # 1. diffuseColor -> baseColor
    dc_inp = sh.GetInput("diffuseColor")
    dc_expr = _eval_color_expr(dc_inp, loader) if dc_inp else ("const", np.array([0.8, 0.8, 0.8], dtype=np.float32))
    dc_uvs = _expr_uv_set(dc_expr)

    # 2. opacity
    op_inp = sh.GetInput("opacity")
    opacity_val = 1.0
    op_samp: Optional[TextureSamplerRef] = None
    if op_inp:
        if op_inp.GetConnectedSource():
            op_samp = _extract_image_sampler(op_inp.GetConnectedSource()[0].GetPrim(), op_inp.GetConnectedSource()[1], loader)
        elif op_inp.Get() is not None:
            opacity_val = _as_float(op_inp.Get(), 1.0)

    if op_samp is not None:
        spec.alpha_mode = "BLEND"
    elif opacity_val < 0.99:
        spec.alpha_mode = "BLEND"
        # Keep door glass faintly visible instead of completely invisible 0.0
        if opacity_val <= 0.01:
            opacity_val = 0.06

    if dc_expr[0] == "const":
        c = dc_expr[1]
        spec.base_color_factor = (float(c[0]), float(c[1]), float(c[2]), float(opacity_val))
        if op_samp is not None:
            rgb = Image.new("RGBA", op_samp.image.size, (int(c[0] * 255), int(c[1] * 255), int(c[2] * 255), 255))
            spec.base_color_tex = (_merge_opacity_into_rgba(rgb, op_samp), op_samp.tex_coord)
            spec.base_color_factor = (1.0, 1.0, 1.0, 1.0)
    elif len(dc_uvs) > 1:
        # Mixed UV0 + UV1 expression (e.g. Classroom lightmap * diffuse) -> defer raster bake per-material
        spec.bake_uv1_recipe = {"expr": dc_expr, "max_size": max_tex}
        spec.base_color_factor = (1.0, 1.0, 1.0, float(opacity_val))
    else:
        uv_idx = next(iter(dc_uvs)) if dc_uvs else 0
        if dc_expr[0] == "tex":
            img = dc_expr[1].image
        else:
            sz = _expr_max_image_size(dc_expr)
            if sz[0] <= 0:
                sz = (512, 512)
            arr = _linear_to_srgb(_eval_expr_uniform_grid(dc_expr, (min(sz[0], max_tex), min(sz[1], max_tex))))
            img = Image.fromarray((np.clip(arr, 0.0, 1.0) * 255.0 + 0.5).astype(np.uint8), mode="RGB")
        if op_samp is not None:
            img = _merge_opacity_into_rgba(img, op_samp)
        spec.base_color_tex = (img, uv_idx)
        spec.base_color_factor = (1.0, 1.0, 1.0, 1.0 if op_samp is not None else float(opacity_val))

    # 3. metallic & roughness
    met_inp = sh.GetInput("metallic")
    rgh_inp = sh.GetInput("roughness")
    met_samp = None
    rgh_samp = None
    met_f = 0.0
    rgh_f = 0.5
    if met_inp:
        if met_inp.GetConnectedSource():
            met_samp = _extract_image_sampler(met_inp.GetConnectedSource()[0].GetPrim(), met_inp.GetConnectedSource()[1], loader)
        elif met_inp.Get() is not None:
            met_f = _as_float(met_inp.Get(), 0.0)
    if rgh_inp:
        if rgh_inp.GetConnectedSource():
            rgh_samp = _extract_image_sampler(rgh_inp.GetConnectedSource()[0].GetPrim(), rgh_inp.GetConnectedSource()[1], loader)
        elif rgh_inp.Get() is not None:
            rgh_f = _as_float(rgh_inp.Get(), 0.5)
    mr_tex, spec.metallic_factor, spec.roughness_factor = _build_metallic_roughness_tex(met_samp, met_f, rgh_samp, rgh_f)
    spec.mr_tex = mr_tex

    # 4. normal
    nrm_inp = sh.GetInput("normal")
    if nrm_inp and nrm_inp.GetConnectedSource():
        n_expr = _eval_color_expr(nrm_inp, loader)
        if n_expr[0] == "tex":
            spec.normal_tex = (n_expr[1].image.convert("RGB"), n_expr[1].tex_coord)

    # 5. emissive
    em_inp = sh.GetInput("emissiveColor")
    if em_inp:
        em_expr = _eval_color_expr(em_inp, loader)
        if is_mtlx:
            em_uvs = _expr_uv_set(em_expr)
            if _expr_has_nonconstant_tex(em_expr):
                if len(em_uvs) <= 1:
                    uv_idx = next(iter(em_uvs), 0)
                    # Ceiling_Baked combines Multiply_1 + Emission into emissiveColor (while metallic=1.0).
                    # Side_Wall_Baked mirrors diffuseColor onto emissiveColor on single UV0.
                    if em_expr[0] != "plus" and spec.base_color_tex is not None and spec.base_color_tex[1] == uv_idx and len(dc_uvs) <= 1 and em_expr[0] == dc_expr[0]:
                        base_im = spec.base_color_tex[0]
                        spec.emissive_tex = (base_im if base_im.mode == "RGB" else base_im.convert("RGB"), uv_idx)
                    else:
                        sz = _expr_max_image_size(em_expr)
                        if sz[0] <= 0:
                            sz = (512, 512)
                        planar_xz = _expr_planar_xz_scale(em_expr)
                        cap_sz = min(max_tex, 1024) if planar_xz is not None else max_tex
                        arr = _linear_to_srgb(_eval_expr_uniform_grid(em_expr, (min(sz[0], cap_sz), min(sz[1], cap_sz))))
                        im = Image.fromarray((np.clip(arr, 0.0, 1.0) * 255.0 + 0.5).astype(np.uint8), mode="RGB")
                        spec.emissive_tex = (im, uv_idx)
                        if planar_xz is not None:
                            spec.planar_xz_uv_scale = planar_xz
                            c0 = spec.base_color_factor
                            spec.base_color_factor = (c0[0] * 0.45, c0[1] * 0.45, c0[2] * 0.45, c0[3])
                    fill = 0.85 if _expr_planar_xz_scale(em_expr) is not None else (0.95 if spec.metallic_factor >= 0.5 else (0.70 if em_expr[0] == "plus" else 0.65))
                    spec.emissive_factor = (fill, fill, fill)
                else:
                    # Mixed UV0+UV1 emissive (shares baked Pass 2 canvas unless em_expr adds extra waves/emission).
                    if spec.bake_uv1_recipe is not None and em_expr[0] == "plus":
                        spec.bake_uv1_recipe["em_expr"] = em_expr
                        spec.emissive_factor = (0.75, 0.75, 0.75)
                    else:
                        spec.emissive_factor = (0.65, 0.65, 0.65)
            elif em_expr[0] == "const":
                c = em_expr[1]
                if float(np.max(c)) > 1e-4:
                    spec.emissive_factor = (float(c[0]), float(c[1]), float(c[2]))
        else:
            if em_expr[0] == "const":
                c = em_expr[1]
                if float(np.max(c)) >= 0.95 and spec.base_color_tex is not None:
                    # Unlit/emissive sky dome (e.g. m_sky: diffuseColor=sky.png + emissiveColor=(1,1,1))
                    spec.emissive_tex = (spec.base_color_tex[0].convert("RGB"), spec.base_color_tex[1])
                    spec.emissive_factor = (float(c[0]), float(c[1]), float(c[2]))
                    spec.base_color_tex = None
                    spec.base_color_factor = (0.0, 0.0, 0.0, 1.0)
                elif float(np.max(c)) > 1e-4:
                    spec.emissive_factor = (float(c[0]), float(c[1]), float(c[2]))
            elif em_expr[0] == "tex":
                spec.emissive_tex = (em_expr[1].image.convert("RGB"), em_expr[1].tex_coord)
                spec.emissive_factor = (1.0, 1.0, 1.0)
            else:
                sz = _expr_max_image_size(em_expr)
                if sz[0] > 0:
                    arr = _linear_to_srgb(_eval_expr_uniform_grid(em_expr, (min(sz[0], max_tex), min(sz[1], max_tex))))
                    im = Image.fromarray((np.clip(arr, 0.0, 1.0) * 255.0 + 0.5).astype(np.uint8), mode="RGB")
                    spec.emissive_tex = (im, next(iter(_expr_uv_set(em_expr)), 0))
                    spec.emissive_factor = (1.0, 1.0, 1.0)

    return spec


# ---------------------------------------------------------------------------
# Geometry extraction & glTF 2.0 GLB assembly
# ---------------------------------------------------------------------------

def _read_primvar_per_corner(
    prim: Usd.Prim,
    names: Tuple[str, ...],
    face_counts: np.ndarray,
    face_vertex_indices: np.ndarray,
    num_points: int,
) -> Optional[np.ndarray]:
    """Return float32 (num_corners, 2) UV array indexed per USD face-vertex corner, or None."""
    api = UsdGeom.PrimvarsAPI(prim)
    pv = None
    for n in names:
        cand = api.GetPrimvar(n)
        if cand and cand.HasValue():
            pv = cand
            break
    if pv is None:
        return None
    vals = pv.Get()
    if vals is None or len(vals) == 0:
        return None
    arr = np.asarray(vals, dtype=np.float32)
    if arr.ndim != 2 or arr.shape[1] < 2:
        return None
    arr = arr[:, :2]
    if pv.IsIndexed():
        idx = np.asarray(pv.GetIndices(), dtype=np.int64)
        idx = np.clip(idx, 0, len(arr) - 1)
        arr = arr[idx]

    interp = pv.GetInterpolation()
    n_corners = len(face_vertex_indices)
    if interp == UsdGeom.Tokens.faceVarying and len(arr) >= n_corners:
        return arr[:n_corners]
    if interp in (UsdGeom.Tokens.vertex, UsdGeom.Tokens.varying) and len(arr) >= num_points:
        return arr[np.clip(face_vertex_indices, 0, len(arr) - 1)]
    if interp == UsdGeom.Tokens.uniform and len(arr) >= len(face_counts):
        return np.repeat(arr[:len(face_counts)], face_counts, axis=0)
    if interp == UsdGeom.Tokens.constant:
        return np.repeat(arr[:1], n_corners, axis=0)
    return None


def _read_normals_per_corner(
    mesh: UsdGeom.Mesh,
    face_counts: np.ndarray,
    face_vertex_indices: np.ndarray,
    points: np.ndarray,
) -> Optional[np.ndarray]:
    nvals = mesh.GetNormalsAttr().Get()
    if nvals is None or len(nvals) == 0:
        return None
    narr = np.asarray(nvals, dtype=np.float32)
    if narr.ndim != 2 or narr.shape[1] != 3:
        return None
    interp = mesh.GetNormalsInterpolation()
    n_corners = len(face_vertex_indices)
    if interp == UsdGeom.Tokens.faceVarying and len(narr) >= n_corners:
        return narr[:n_corners]
    if interp in (UsdGeom.Tokens.vertex, UsdGeom.Tokens.varying) and len(narr) >= len(points):
        return narr[np.clip(face_vertex_indices, 0, len(narr) - 1)]
    if interp == UsdGeom.Tokens.uniform and len(narr) >= len(face_counts):
        return np.repeat(narr[:len(face_counts)], face_counts, axis=0)
    if interp == UsdGeom.Tokens.constant:
        return np.repeat(narr[:1], n_corners, axis=0)
    return None


@dataclass
class ExtractedGroup:
    material_key: str
    positions: np.ndarray  # (V, 3)
    normals: np.ndarray    # (V, 3)
    uv0: Optional[np.ndarray]  # (V, 2) GLTF space (V flipped)
    uv1: Optional[np.ndarray]  # (V, 2) GLTF space (V flipped)
    indices: np.ndarray    # (I,) uint32
    raw_tri_uv0: Optional[np.ndarray]  # (T, 3, 2) USD UV coords for bake
    raw_tri_uv1: Optional[np.ndarray]  # (T, 3, 2) USD UV coords for bake


def extract_mesh_groups(
    prim: Usd.Prim,
    material_specs: Dict[str, MaterialSpec],
    loader: AssetLoader,
    max_tex: int,
) -> List[ExtractedGroup]:
    mesh = UsdGeom.Mesh(prim)
    pts_val = mesh.GetPointsAttr().Get()
    fvc_val = mesh.GetFaceVertexCountsAttr().Get()
    fvi_val = mesh.GetFaceVertexIndicesAttr().Get()
    if not pts_val or not fvc_val or not fvi_val:
        return []

    points = np.asarray(pts_val, dtype=np.float32)
    face_counts = np.asarray(fvc_val, dtype=np.int32)
    fvi = np.asarray(fvi_val, dtype=np.int32)
    double_sided = bool(mesh.GetDoubleSidedAttr().Get() or False)
    left_handed = mesh.GetOrientationAttr().Get() == UsdGeom.Tokens.leftHanded

    uv0_corners = _read_primvar_per_corner(prim, ("st", "UVMap", "uv"), face_counts, fvi, len(points))
    uv1_corners = _read_primvar_per_corner(prim, ("UV1", "st1", "uv1"), face_counts, fvi, len(points))
    nrm_corners = _read_normals_per_corner(mesh, face_counts, fvi, points)

    # Determine material binding per face
    default_mat, _ = UsdShade.MaterialBindingAPI(prim).ComputeBoundMaterial()
    default_mat_prim = default_mat.GetPrim() if default_mat else None
    face_mats: List[Optional[Usd.Prim]] = [default_mat_prim] * len(face_counts)

    for subset in UsdShade.MaterialBindingAPI(prim).GetMaterialBindSubsets():
        if subset.GetElementTypeAttr().Get() != UsdGeom.Tokens.face:
            continue
        sub_mat, _ = UsdShade.MaterialBindingAPI(subset.GetPrim()).ComputeBoundMaterial()
        sub_mat_prim = sub_mat.GetPrim() if sub_mat else default_mat_prim
        indices = subset.GetIndicesAttr().Get()
        if indices:
            for fi in indices:
                if 0 <= fi < len(face_mats):
                    face_mats[fi] = sub_mat_prim

    # Triangulate faces grouped by material key
    grouped_tris: Dict[str, List[Tuple[int, int, int]]] = {}
    corner_offset = 0
    for fi, cnt in enumerate(face_counts):
        if cnt >= 3:
            mp = face_mats[fi]
            mkey = f"{mp.GetPath() if mp else '__default__'}|{int(double_sided)}"
            if mkey not in material_specs:
                material_specs[mkey] = build_material_spec(mp, double_sided, loader, max_tex)
            tlist = grouped_tris.setdefault(mkey, [])
            c0 = corner_offset
            for k in range(1, cnt - 1):
                if left_handed:
                    tlist.append((c0, c0 + k + 1, c0 + k))
                else:
                    tlist.append((c0, c0 + k, c0 + k + 1))
        corner_offset += int(cnt)

    out_groups: List[ExtractedGroup] = []
    for mkey, tris in grouped_tris.items():
        if not tris:
            continue
        tri_c = np.asarray(tris, dtype=np.int32)  # (T, 3) corner indices
        flat_c = tri_c.reshape(-1)
        pos_idx = np.clip(fvi[flat_c], 0, len(points) - 1)
        pos = points[pos_idx]

        if nrm_corners is not None:
            nrm = nrm_corners[flat_c]
            lens = np.linalg.norm(nrm, axis=1, keepdims=True)
            nrm = np.where(lens > 1e-6, nrm / np.maximum(lens, 1e-6), np.array([0.0, 1.0, 0.0], dtype=np.float32))
        else:
            p_tri = pos.reshape(-1, 3, 3)
            e1 = p_tri[:, 1] - p_tri[:, 0]
            e2 = p_tri[:, 2] - p_tri[:, 0]
            fn = np.cross(e1, e2)
            fl = np.linalg.norm(fn, axis=1, keepdims=True)
            fn = np.where(fl > 1e-8, fn / np.maximum(fl, 1e-8), np.array([0.0, 1.0, 0.0], dtype=np.float32))
            nrm = np.repeat(fn, 3, axis=0)

        raw_t0 = None
        raw_t1 = None
        uv0_out = None
        uv1_out = None
        if uv0_corners is not None:
            raw0 = uv0_corners[flat_c]
            raw_t0 = raw0.reshape(-1, 3, 2)
            uv0_out = np.stack([raw0[:, 0], 1.0 - raw0[:, 1]], axis=1).astype(np.float32)
        if uv1_corners is not None:
            raw1 = uv1_corners[flat_c]
            raw_t1 = raw1.reshape(-1, 3, 2)
            uv1_out = np.stack([raw1[:, 0], 1.0 - raw1[:, 1]], axis=1).astype(np.float32)

        indices = np.arange(len(pos), dtype=np.uint32)
        out_groups.append(
            ExtractedGroup(
                material_key=mkey,
                positions=pos.astype(np.float32),
                normals=nrm.astype(np.float32),
                uv0=uv0_out,
                uv1=uv1_out,
                indices=indices,
                raw_tri_uv0=raw_t0,
                raw_tri_uv1=raw_t1,
            )
        )
    return out_groups


class GLBBuilder:
    def __init__(self) -> None:
        self.bin_buf = bytearray()
        self.buffer_views: List[Dict[str, Any]] = []
        self.accessors: List[Dict[str, Any]] = []
        self.images: List[Dict[str, Any]] = []
        self.samplers: List[Dict[str, Any]] = [{"magFilter": 9729, "minFilter": 9987, "wrapS": 10497, "wrapT": 10497}]
        self.textures: List[Dict[str, Any]] = []
        self.materials: List[Dict[str, Any]] = []
        self.meshes: List[Dict[str, Any]] = []
        self.nodes: List[Dict[str, Any]] = []
        self.lights: List[Dict[str, Any]] = []
        self._tex_cache: Dict[int, int] = {}

    def _pad4(self) -> None:
        rem = len(self.bin_buf) & 3
        if rem:
            self.bin_buf.extend(b"\x00" * (4 - rem))

    def add_buffer_view(self, data: bytes, target: Optional[int] = None) -> int:
        self._pad4()
        offset = len(self.bin_buf)
        self.bin_buf.extend(data)
        bv: Dict[str, Any] = {"buffer": 0, "byteOffset": offset, "byteLength": len(data)}
        if target is not None:
            bv["target"] = target
        idx = len(self.buffer_views)
        self.buffer_views.append(bv)
        return idx

    def add_accessor(
        self,
        arr: np.ndarray,
        acc_type: str,
        comp_type: int,
        target: int,
        with_minmax: bool = False,
    ) -> int:
        bv_idx = self.add_buffer_view(arr.tobytes(), target=target)
        acc: Dict[str, Any] = {
            "bufferView": bv_idx,
            "componentType": comp_type,
            "count": int(len(arr)),
            "type": acc_type,
        }
        if with_minmax and len(arr) > 0:
            acc["min"] = [float(x) for x in arr.min(axis=0)]
            acc["max"] = [float(x) for x in arr.max(axis=0)]
        idx = len(self.accessors)
        self.accessors.append(acc)
        return idx

    def add_texture(self, img: Image.Image) -> int:
        key = id(img)
        if key in self._tex_cache:
            return self._tex_cache[key]
        bio = io.BytesIO()
        has_alpha = img.mode == "RGBA"
        img.save(bio, format="PNG", compress_level=1)
        bv_idx = self.add_buffer_view(bio.getvalue())
        img_idx = len(self.images)
        self.images.append({
            "bufferView": bv_idx,
            "mimeType": "image/png" if has_alpha or True else "image/jpeg",
        })
        tex_idx = len(self.textures)
        self.textures.append({"sampler": 0, "source": img_idx})
        self._tex_cache[key] = tex_idx
        return tex_idx

    def add_material(self, spec: MaterialSpec) -> int:
        pbr: Dict[str, Any] = {
            "baseColorFactor": list(spec.base_color_factor),
            "metallicFactor": float(spec.metallic_factor),
            "roughnessFactor": float(spec.roughness_factor),
        }
        if spec.base_color_tex is not None:
            im, tc = spec.base_color_tex
            pbr["baseColorTexture"] = {"index": self.add_texture(im), "texCoord": tc}
        if spec.mr_tex is not None:
            im, tc = spec.mr_tex
            pbr["metallicRoughnessTexture"] = {"index": self.add_texture(im), "texCoord": tc}

        mat: Dict[str, Any] = {
            "name": spec.name,
            "pbrMetallicRoughness": pbr,
            "doubleSided": bool(spec.double_sided),
        }
        if spec.normal_tex is not None:
            im, tc = spec.normal_tex
            mat["normalTexture"] = {"index": self.add_texture(im), "texCoord": tc}
        if spec.emissive_tex is not None:
            im, tc = spec.emissive_tex
            mat["emissiveTexture"] = {"index": self.add_texture(im), "texCoord": tc}
            mat["emissiveFactor"] = list(spec.emissive_factor)
        elif max(spec.emissive_factor) > 1e-4:
            mat["emissiveFactor"] = list(spec.emissive_factor)
        if spec.alpha_mode != "OPAQUE":
            mat["alphaMode"] = spec.alpha_mode
            if spec.alpha_mode == "MASK":
                mat["alphaCutoff"] = spec.alpha_cutoff

        idx = len(self.materials)
        self.materials.append(mat)
        return idx

    def to_glb_bytes(self, root_nodes: List[int]) -> bytes:
        self._pad4()
        gltf: Dict[str, Any] = {
            "asset": {"version": "2.0", "generator": "VRMLanServer usdz_to_glb.py"},
            "scene": 0,
            "scenes": [{"nodes": root_nodes}],
            "nodes": self.nodes,
            "meshes": self.meshes,
            "materials": self.materials,
            "textures": self.textures,
            "images": self.images,
            "samplers": self.samplers,
            "accessors": self.accessors,
            "bufferViews": self.buffer_views,
            "buffers": [{"byteLength": len(self.bin_buf)}],
        }
        if self.lights:
            gltf["extensionsUsed"] = ["KHR_lights_punctual"]
            gltf["extensions"] = {"KHR_lights_punctual": {"lights": self.lights}}

        json_bytes = json.dumps(gltf, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
        while len(json_bytes) & 3:
            json_bytes += b" "

        total_len = 12 + 8 + len(json_bytes) + 8 + len(self.bin_buf)
        header = struct.pack("<III", 0x46546C67, 2, total_len)
        json_hdr = struct.pack("<II", len(json_bytes), 0x4E4F534A)
        bin_hdr = struct.pack("<II", len(self.bin_buf), 0x004E4942)
        return header + json_hdr + json_bytes + bin_hdr + bytes(self.bin_buf)


def convert_usdz_to_glb(input_path: str, output_path: str, max_tex: int = 2048) -> Dict[str, Any]:
    t0 = time.time()
    stage = Usd.Stage.Open(input_path)
    if stage is None:
        raise RuntimeError(f"failed to open USD stage: {input_path}")

    loader = AssetLoader(max_tex=max_tex)
    material_specs: Dict[str, MaterialSpec] = {}
    mesh_groups_by_prim: Dict[str, List[ExtractedGroup]] = {}
    bake_inputs: Dict[str, Tuple[List[np.ndarray], List[np.ndarray]]] = {}

    # Pass 1: Extract all mesh geometry & collect material specs
    for prim in stage.Traverse():
        if not prim.IsA(UsdGeom.Mesh):
            continue
        img_api = UsdGeom.Imageable(prim)
        if img_api.ComputeVisibility() == UsdGeom.Tokens.invisible:
            continue
        groups = extract_mesh_groups(prim, material_specs, loader, max_tex)
        if not groups:
            continue
        pstr = str(prim.GetPath())
        mesh_groups_by_prim[pstr] = groups
        for g in groups:
            spec = material_specs[g.material_key]
            if spec.bake_uv1_recipe is not None and g.raw_tri_uv0 is not None and g.raw_tri_uv1 is not None:
                uv0l, uv1l = bake_inputs.setdefault(g.material_key, ([], []))
                uv0l.append(g.raw_tri_uv0)
                uv1l.append(g.raw_tri_uv1)

    # Pass 2: Bake any deferred UV0+UV1 mixed shaders onto UV1 canvas (and align UV0 mr/normal/emissive maps)
    for mkey, spec in material_specs.items():
        if spec.bake_uv1_recipe is not None:
            expr = spec.bake_uv1_recipe["expr"]
            if mkey in bake_inputs and bake_inputs[mkey][0]:
                extras: Dict[str, Image.Image] = {}
                if spec.mr_tex is not None and spec.mr_tex[1] == 0:
                    extras["mr"] = spec.mr_tex[0]
                if spec.normal_tex is not None and spec.normal_tex[1] == 0:
                    extras["normal"] = spec.normal_tex[0]
                if spec.emissive_tex is not None and spec.emissive_tex[1] == 0:
                    extras["emissive"] = spec.emissive_tex[0]
                baked, resampled = bake_mixed_uv_texture(
                    expr,
                    bake_inputs[mkey][0],
                    bake_inputs[mkey][1],
                    max_size=max_tex,
                    extra_uv0_maps=extras,
                    em_expr=spec.bake_uv1_recipe.get("em_expr"),
                )
                spec.base_color_tex = (baked, 1)
                if "mr" in resampled:
                    spec.mr_tex = (resampled["mr"], 1)
                if "normal" in resampled:
                    spec.normal_tex = (resampled["normal"], 1)
                if "emissive_baked" in resampled:
                    spec.emissive_tex = (resampled["emissive_baked"], 1)
                elif "emissive" in resampled:
                    spec.emissive_tex = (resampled["emissive"], 1)
                elif max(spec.emissive_factor) > 1e-4 and spec.emissive_tex is None:
                    spec.emissive_tex = (baked, 1)
            spec.bake_uv1_recipe = None

    builder = GLBBuilder()
    mat_idx_map: Dict[str, int] = {}
    for mkey, spec in material_specs.items():
        mat_idx_map[mkey] = builder.add_material(spec)

    # Pass 3: Build glTF node hierarchy preserving local transforms
    xform_cache = UsdGeom.XformCache()

    def build_node(prim: Usd.Prim) -> Optional[int]:
        if prim.IsA(UsdGeom.Imageable) and UsdGeom.Imageable(prim).ComputeVisibility() == UsdGeom.Tokens.invisible:
            return None

        node: Dict[str, Any] = {"name": prim.GetName() or "Root"}
        if prim.GetPath() != Sdf.Path.absoluteRootPath and prim.IsA(UsdGeom.Xformable):
            local_m, _ = xform_cache.GetLocalTransformation(prim)
            # USD uses row-vector pre-multiplication; transpose yields column-major glTF matrix!
            flat_col = [float(local_m[r][c]) for r in range(4) for c in range(4)]
            # Only emit matrix if non-identity
            ident = [1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 0.0, 0.0, 0.0, 0.0, 1.0]
            if any(abs(a - b) > 1e-6 for a, b in zip(flat_col, ident)):
                node["matrix"] = flat_col

        pstr = str(prim.GetPath())
        if pstr in mesh_groups_by_prim:
            primitives: List[Dict[str, Any]] = []
            for g in mesh_groups_by_prim[pstr]:
                spec = material_specs[g.material_key]
                uv0_data = g.uv0
                if spec.planar_xz_uv_scale is not None:
                    sx, sz = spec.planar_xz_uv_scale
                    uv0_data = np.stack([g.positions[:, 0] * sx, 1.0 - g.positions[:, 2] * sz], axis=1).astype(np.float32)
                attrs: Dict[str, int] = {
                    "POSITION": builder.add_accessor(g.positions, "VEC3", 5126, 34962, with_minmax=True),
                    "NORMAL": builder.add_accessor(g.normals, "VEC3", 5126, 34962),
                }
                if uv0_data is not None:
                    attrs["TEXCOORD_0"] = builder.add_accessor(uv0_data, "VEC2", 5126, 34962)
                if g.uv1 is not None:
                    attrs["TEXCOORD_1"] = builder.add_accessor(g.uv1, "VEC2", 5126, 34962)

                if len(g.positions) <= 65535:
                    idx_acc = builder.add_accessor(g.indices.astype(np.uint16), "SCALAR", 5123, 34963)
                else:
                    idx_acc = builder.add_accessor(g.indices.astype(np.uint32), "SCALAR", 5125, 34963)

                primitives.append({
                    "attributes": attrs,
                    "indices": idx_acc,
                    "material": mat_idx_map[g.material_key],
                })
            mesh_idx = len(builder.meshes)
            builder.meshes.append({"name": prim.GetName(), "primitives": primitives})
            node["mesh"] = mesh_idx

        elif prim.GetTypeName() == "DistantLight":
            dl = UsdLux.DistantLight(prim)
            col = _as_vec3(dl.GetColorAttr().Get(), (1.0, 1.0, 1.0))
            intensity = _as_float(dl.GetIntensityAttr().Get(), 1.0)
            l_idx = len(builder.lights)
            builder.lights.append({
                "name": prim.GetName(),
                "type": "directional",
                "color": [float(col[0]), float(col[1]), float(col[2])],
                "intensity": float(intensity),
            })
            node["extensions"] = {"KHR_lights_punctual": {"light": l_idx}}

        child_ids: List[int] = []
        for ch in prim.GetChildren():
            cid = build_node(ch)
            if cid is not None:
                child_ids.append(cid)

        # Prune completely empty subtrees (no mesh, no light, no children)
        if "mesh" not in node and "extensions" not in node and not child_ids:
            return None
        if child_ids:
            node["children"] = child_ids
        nid = len(builder.nodes)
        builder.nodes.append(node)
        return nid

    root_children: List[int] = []
    for ch in stage.GetPseudoRoot().GetChildren():
        cid = build_node(ch)
        if cid is not None:
            root_children.append(cid)

    # Wrap stage metersPerUnit + upAxis normalization if needed
    meters_per_unit = float(UsdGeom.GetStageMetersPerUnit(stage) or 1.0)
    up_axis = UsdGeom.GetStageUpAxis(stage) or UsdGeom.Tokens.y
    needs_root_xf = abs(meters_per_unit - 1.0) > 1e-5 or up_axis == UsdGeom.Tokens.z
    if needs_root_xf and root_children:
        root_node: Dict[str, Any] = {
            "name": "USDStageRoot",
            "children": root_children,
        }
        if abs(meters_per_unit - 1.0) > 1e-5:
            root_node["scale"] = [meters_per_unit, meters_per_unit, meters_per_unit]
        if up_axis == UsdGeom.Tokens.z:
            # Rotate -90 deg around X: Z-up -> Y-up
            s2 = math.sqrt(0.5)
            root_node["rotation"] = [-s2, 0.0, 0.0, s2]
        rid = len(builder.nodes)
        builder.nodes.append(root_node)
        root_nodes = [rid]
    else:
        root_nodes = root_children

    glb_bytes = builder.to_glb_bytes(root_nodes)
    os.makedirs(os.path.dirname(os.path.abspath(output_path)), exist_ok=True)
    with open(output_path, "wb") as f:
        f.write(glb_bytes)

    return {
        "input": input_path,
        "output": output_path,
        "bytes": len(glb_bytes),
        "nodes": len(builder.nodes),
        "meshes": len(builder.meshes),
        "materials": len(builder.materials),
        "textures": len(builder.textures),
        "lights": len(builder.lights),
        "elapsed_sec": round(time.time() - t0, 2),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Convert USD/USDZ world to self-contained .glb")
    parser.add_argument("input", help="Path to input .usdz/.usd/.usda/.usdc file")
    parser.add_argument("output", help="Path to output .glb file")
    parser.add_argument("--max-tex", type=int, default=2048, help="Max texture dimension (default 2048)")
    args = parser.parse_args()

    try:
        stats = convert_usdz_to_glb(args.input, args.output, max_tex=args.max_tex)
        print(json.dumps(stats, ensure_ascii=False))
        return 0
    except Exception as exc:
        print(json.dumps({"error": str(exc)}, ensure_ascii=False), file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
