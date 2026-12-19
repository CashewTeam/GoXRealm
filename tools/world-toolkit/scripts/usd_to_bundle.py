#!/usr/bin/env python3
"""Compile a USD/USDZ file or PICO Spatial Editor project into a PICO `.bundle`.

Ports the ASCII staging workaround and AssetInfo.json protobuf scene parser
so non-ASCII Windows paths never break `spatialbundle`, and automatically
locates `spatialbundle` via PICO_SPATIALBUNDLE_BIN / pico-cli / PICO_HOME / PATH.

Usage:
    python usd_to_bundle.py <input.usdz> [output.bundle] [--json]
    python usd_to_bundle.py --project <path.spatialproject> --output <output.bundle> [--json]
"""

from __future__ import annotations

import argparse
import glob
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import zipfile
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple


SUPPORTED_USD_EXTS = {".usdz", ".usd", ".usda", ".usdc"}
ENV_IBL_HELPER_SCENE = "zzz_goxrealm_ibl"
ENV_IBL_EXT_PRIORITY = {".exr": 5, ".hdr": 4, ".ktx": 3, ".png": 2, ".jpg": 1, ".jpeg": 1}
ENV_IBL_EXACT_STEMS = ("env_ibl", "sky_ibl", "world_env")
ENV_IBL_FALLBACK_KEYWORDS = ("sky_hdri", "skybox", "skydome", "sky_dome", "sky_")
ENV_IBL_EXCLUDE_KEYWORDS = (
    "glass",
    "window",
    "cloud",
    "normal",
    "rough",
    "metal",
    "mask",
    "alpha",
    "backgroundgradient",
    "lightmap",
    "ao",
)


def _score_env_ibl_candidate(entry_name: str, has_cubemap_picometa: bool = False) -> int:
    """Return >0 priority score if entry_name looks like a skybox/IBL environment texture."""
    norm = entry_name.replace("\\", "/").strip()
    low = norm.lower()
    if low.endswith(".picometa") or "/." in low or low.startswith("."):
        return 0
    ext = Path(low).suffix
    ext_rank = ENV_IBL_EXT_PRIORITY.get(ext, 0)
    if ext_rank <= 0:
        return 0
    stem = Path(low).stem
    if stem in ENV_IBL_EXACT_STEMS:
        return 1000 + ext_rank * 10 + (50 if has_cubemap_picometa else 0)
    if any(ex in low for ex in ENV_IBL_EXCLUDE_KEYWORDS):
        return 0
    if stem == "sky" or any(kw in stem for kw in ENV_IBL_FALLBACK_KEYWORDS):
        dup_penalty = -5 if re.search(r"_\d+$", stem) else 0
        return 200 + ext_rank * 10 + (80 if has_cubemap_picometa else 0) + dup_penalty
    return 0


def _build_ibl_picometa(source_meta: Optional[Dict[str, Any]] = None) -> Dict[str, Any]:
    meta: Dict[str, Any] = {
        "authoredConfig": True,
        "authoredConfig__origin": False,
        "textureConverter": {
            "anisotropy": 1,
            "anisotropy__origin": 1,
            "col": 1,
            "col__origin": 1,
            "compressionQuality": 0,
            "compressionQuality__origin": 0,
            "cubemapMode": 0,
            "cubemapMode__origin": 0,
            "externalMipmapOffsets": [],
            "externalMipmapOffsets__origin": None,
            "externalMipmapSizes": [],
            "externalMipmapSizes__origin": None,
            "generateMipmap": True,
            "generateMipmap__origin": True,
            "maxSize": 128,
            "maxSize__origin": 1024,
            "mipmapFilter": 1,
            "mipmapFilter__origin": 1,
            "mipmapMode": 1,
            "mipmapMode__origin": 0,
            "resizeFilter": 2,
            "resizeFilter__origin": 2,
            "row": 1,
            "row__origin": 1,
            "samplesPerPixel": 256,
            "samplesPerPixel__origin": 1024,
            "sharpPercentSlope": 20,
            "sharpPercentSlope__origin": 20,
            "sharpPercentStart": 50,
            "sharpPercentStart__origin": 50,
            "sharpRadius": 1,
            "sharpRadius__origin": 1,
            "sharpThreshold": 2,
            "sharpThreshold__origin": 2,
            "sharpnessLevel": 0,
            "sharpnessLevel__origin": 0,
            "sourceColorSpace": 17,
            "sourceColorSpace__origin": 17,
            "targetColorSpace": 273,
            "targetColorSpace__origin": 273,
            "textureFilterMode": 3,
            "textureFilterMode__origin": 3,
            "textureFormat": 29,
            "textureFormat__origin": 30,
            "textureShape": 2,
            "textureShape__origin": 0,
            "textureType": 0,
            "textureType__origin": 0,
            "textureWrapMode": 1,
            "textureWrapMode__origin": 1,
            "useExternalMipmapData": False,
            "useExternalMipmapData__origin": False,
            "yFlip": False,
            "yFlip__origin": False,
        },
    }
    if isinstance(source_meta, dict):
        src_tc = source_meta.get("textureConverter")
        if isinstance(src_tc, dict):
            tc = meta["textureConverter"]
            for k in ("sourceColorSpace", "targetColorSpace", "yFlip"):
                if k in src_tc:
                    tc[k] = src_tc[k]
    return meta


def _source_has_authored_stage_env_ibl(src_path: str) -> bool:
    """Return True if the input USD/USDZ already embeds a StageEnvironmentLightingComponent."""
    needle = b"StageEnvironmentLightingComponent"
    try:
        if src_path.lower().endswith(".usdz"):
            with zipfile.ZipFile(src_path, "r") as zf:
                for info in zf.infolist():
                    low = info.filename.lower()
                    if not low.endswith((".usda", ".usd", ".usdc")):
                        continue
                    if info.file_size <= 0 or info.file_size > 32 * 1024 * 1024:
                        continue
                    if needle in zf.read(info.filename):
                        return True
            return False
        if os.path.getsize(src_path) <= 32 * 1024 * 1024:
            with open(src_path, "rb") as f:
                return needle in f.read()
    except Exception:
        return False
    return False


def _build_ibl_holder_usda(rel_tex_path: str, ext: str, max_size: int = 128) -> str:
    """Generate a tiny companion USDA scene that forces `spatialbundle` to prefilter
    the skybox texture into a real `TEXTURE_CUBEMAP` (`R11F_G11F_B10F`, `ENV_LIGHTING`).
    Note: `spatialbundle --texture-dir` ignores `.picometa` and always emits `TEXTURE_2D`,
    which PICO's `StageEnvironmentLightingComponent` rejects at runtime.
    """
    is_ldr = ext.lower() in (".png", ".jpg", ".jpeg", ".webp")
    src_cs = "SRGB_REC709" if is_ldr else "LINEAR_REC709"
    dst_cs = "SRGB_DISPLAY_P3" if is_ldr else "LINEAR_DISPLAY_P3"
    return (
        '#usda 1.0\n'
        'def Xform "GoXRealmEnvIblHolder"\n'
        '{\n'
        '    def SpatialComponent "StageEnvironmentLightingComponent"\n'
        '    {\n'
        '        uniform token info:id = "StageEnvironmentLightingComponent"\n'
        '        uint64 info:typeId = 8323998322427533274\n'
        '        float mIntensityExponent = 8.26\n'
        '        token mMode = "SINGLE"\n'
        '        float mSystemIBLScale = 0\n'
        '\n'
        '        def SpatialStruct "mIblTextureOne"\n'
        '        {\n'
        '            bool generateMipmap = 1\n'
        '            uint64 info:typeId = 7057009229666234536\n'
        f'            token maxSize = "MAXSIZE_{max_size}"\n'
        '            token mipmapMode = "ENV_LIGHTING"\n'
        f'            token sourceColorSpace = "{src_cs}"\n'
        f'            token targetColorSpace = "{dst_cs}"\n'
        '            token textureFormat = "R11F_G11F_B10F"\n'
        f'            asset texturePath = @{rel_tex_path}@\n'
        '            token textureShape = "TEXTURE_CUBEMAP"\n'
        '            token textureType = "DEFAULT"\n'
        '        }\n'
        '    }\n'
        '}\n'
    )


def find_env_ibl_in_usdz(usdz_path: str) -> Optional[Tuple[str, bytes, Optional[Dict[str, Any]]]]:
    """Find and read the highest-priority skybox/IBL texture inside a .usdz ZIP."""
    try:
        with zipfile.ZipFile(usdz_path, "r") as zf:
            names = [info.filename for info in zf.infolist() if info.file_size > 0]
            name_set = set(names)
            best_score = 0
            best_name: Optional[str] = None
            best_meta: Optional[Dict[str, Any]] = None
            for nm in names:
                meta_obj: Optional[Dict[str, Any]] = None
                has_cubemap = False
                meta_name = nm + ".picometa"
                if meta_name in name_set:
                    try:
                        meta_obj = json.loads(zf.read(meta_name).decode("utf-8", "replace"))
                        tc = meta_obj.get("textureConverter") if isinstance(meta_obj, dict) else None
                        has_cubemap = isinstance(tc, dict) and tc.get("textureShape") == 2
                    except Exception:
                        meta_obj = None
                sc = _score_env_ibl_candidate(nm, has_cubemap_picometa=has_cubemap)
                if sc > best_score:
                    best_score = sc
                    best_name = nm
                    best_meta = meta_obj
            if best_name is None:
                return None
            return best_name, zf.read(best_name), best_meta
    except Exception:
        return None


def find_env_ibl_in_dir(dir_path: str) -> Optional[str]:
    """Find the highest-priority skybox/IBL texture file in a directory (depth <= 2)."""
    root = Path(dir_path)
    if not root.is_dir():
        return None
    best_score = 0
    best_file: Optional[str] = None
    for p in root.rglob("*"):
        if not p.is_file():
            continue
        try:
            rel = p.relative_to(root)
            if len(rel.parts) > 3:
                continue
        except ValueError:
            continue
        sc = _score_env_ibl_candidate(str(rel))
        if sc > best_score:
            best_score = sc
            best_file = str(p)
    return best_file


def inspect_bundle_env_ibl(bundle_path: str) -> str:
    """Return the embedded /textures/env_ibl.* path inside a compiled .bundle, if present."""
    raw: bytes = b""
    try:
        with zipfile.ZipFile(bundle_path, "r") as zf:
            if "AssetInfo.json" in zf.namelist():
                try:
                    raw = zf.read("AssetInfo.json")
                except Exception:
                    raw = b""
    except Exception:
        return ""
    if not raw:
        tar_bin = shutil.which("tar")
        if tar_bin:
            try:
                proc = subprocess.run([tar_bin, "-xOf", bundle_path, "AssetInfo.json"], capture_output=True, timeout=15)
                if proc.returncode == 0:
                    raw = proc.stdout
            except Exception:
                raw = b""
    if not raw:
        return ""
    for m in re.finditer(rb"(/?textures/(?:env_ibl|sky_ibl|world_env)\.(?:exr|hdr|ktx|png|jpe?g))", raw, re.IGNORECASE):
        cand = m.group(1).decode("ascii", "ignore")
        if not cand.lower().endswith(".raw"):
            return cand
    return ""


def _is_ascii(text: str) -> bool:
    try:
        text.encode("ascii")
        return True
    except UnicodeEncodeError:
        return False


def _sanitize_ascii_stem(stem: str) -> str:
    cleaned = re.sub(r"[/\\]", "_", stem)
    cleaned = "".join(ch for ch in cleaned if ch.isascii() and (ch.isalnum() or ch in "_-. "))
    cleaned = cleaned.strip()
    return cleaned or "Scene"


def _create_ascii_staging_dir() -> str:
    d = tempfile.mkdtemp(prefix="goxrealm-sb-")
    if _is_ascii(d):
        return d
    shutil.rmtree(d, ignore_errors=True)
    if os.name == "nt":
        for base in (r"C:\Temp", r"E:\Temp", "C:\\", "E:\\"):
            if os.path.isdir(base):
                try:
                    alt = tempfile.mkdtemp(prefix="goxrealm-sb-", dir=base)
                    if _is_ascii(alt):
                        return alt
                    shutil.rmtree(alt, ignore_errors=True)
                except OSError:
                    continue
    return tempfile.mkdtemp(prefix="goxrealm-sb-")


def _read_uvarint(buf: bytes, pos: int) -> Tuple[int, int]:
    result = 0
    shift = 0
    start = pos
    while pos < len(buf) and shift < 64:
        b = buf[pos]
        pos += 1
        result |= (b & 0x7F) << shift
        if (b & 0x80) == 0:
            return result, pos - start
        shift += 7
    return 0, 0


def parse_asset_info_scenes(raw: bytes) -> List[str]:
    """Extract ordered unique scene names from AssetInfo.json protobuf records."""
    sig = b"\x0a\x05scene\x10"
    seen = set()
    scenes: List[str] = []
    pos = 0
    while pos < len(raw):
        rel = raw.find(sig, pos)
        if rel < 0:
            break
        cursor = rel + len(sig)
        pos = cursor

        _, n = _read_uvarint(raw, cursor)
        if n <= 0:
            continue
        cursor += n

        if cursor >= len(raw) or raw[cursor] != 0x1A:
            continue
        cursor += 1
        name_len, n = _read_uvarint(raw, cursor)
        if n <= 0 or name_len <= 0 or name_len > 512 or cursor + n + name_len > len(raw):
            continue
        cursor += n
        try:
            scene_name = raw[cursor:cursor + name_len].decode("utf-8").strip()
        except UnicodeDecodeError:
            continue
        cursor += name_len

        if cursor < len(raw) and raw[cursor] == 0x22:
            cursor += 1
            path_len, n2 = _read_uvarint(raw, cursor)
            if n2 > 0 and 0 < path_len <= 512 and cursor + n2 + path_len <= len(raw):
                cursor += n2
                try:
                    trimmed_path = raw[cursor:cursor + path_len].decode("utf-8").strip().lstrip("/")
                    if trimmed_path:
                        scene_name = trimmed_path
                except UnicodeDecodeError:
                    pass

        if scene_name and scene_name.lower() != ENV_IBL_HELPER_SCENE and scene_name not in seen:
            seen.add(scene_name)
            scenes.append(scene_name)
    return scenes


def is_spatial_bundle_file(path: str) -> bool:
    if not path or not os.path.isfile(path):
        return False
    if path.lower().endswith(".bundle"):
        return True
    try:
        with zipfile.ZipFile(path, "r") as zf:
            for name in zf.namelist():
                norm = name.replace("\\", "/").strip()
                if norm in ("BundleInfo.json", "AssetInfo.json") or norm.endswith(".scene.data"):
                    return True
    except Exception:
        return False
    return False


def inspect_bundle_scenes(bundle_path: str) -> List[str]:
    try:
        with zipfile.ZipFile(bundle_path, "r") as zf:
            names = [n.replace("\\", "/").strip() for n in zf.namelist()]
            if "AssetInfo.json" not in names:
                return []
            # Try Python zipfile first; fall back to system `tar -xOf` for Zstd entries.
            try:
                raw = zf.read("AssetInfo.json")
                if raw:
                    return parse_asset_info_scenes(raw)
            except Exception:
                pass
    except Exception:
        return []

    tar_bin = shutil.which("tar")
    if not tar_bin:
        return []
    try:
        proc = subprocess.run([tar_bin, "-xOf", bundle_path, "AssetInfo.json"], capture_output=True, timeout=15)
        if proc.returncode == 0 and proc.stdout:
            return parse_asset_info_scenes(proc.stdout)
    except Exception:
        pass
    return []


def find_spatialbundle_cli() -> Optional[str]:
    candidates: List[str] = []
    env_bin = os.environ.get("PICO_SPATIALBUNDLE_BIN", "").strip()
    if env_bin:
        candidates.append(env_bin)

    exe_names = ["spatialbundle.exe", "spatialbundle"] if os.name == "nt" else ["spatialbundle"]

    # Check pico-cli managed Spatial Editor installations first
    pico_cli = shutil.which("pico-cli")
    if pico_cli:
        try:
            proc = subprocess.run(
                [pico_cli, "editor", "doctor", "--format", "json"],
                capture_output=True,
                text=True,
                timeout=15,
                encoding="utf-8",
                errors="replace",
            )
            raw = proc.stdout.strip() or proc.stderr.strip()
            if raw:
                doc = json.loads(raw)
                for inst in (doc.get("data") or {}).get("installations") or []:
                    for k in ("appBundlePath", "installRoot"):
                        base = str(inst.get(k) or "").strip()
                        if base:
                            for nm in exe_names:
                                candidates.append(os.path.join(base, nm))
                                candidates.append(os.path.join(base, "SpatialEditor", nm))
        except Exception:
            pass

    pico_home = os.environ.get("PICO_HOME", "").strip()
    if pico_home:
        for nm in exe_names:
            candidates.append(os.path.join(pico_home, "6.3", "editor", nm))
            candidates.append(os.path.join(pico_home, "6.3", "editor", "SpatialEditor", nm))
        for pat in (
            os.path.join(pico_home, "*", "editor", "spatialbundle*"),
            os.path.join(pico_home, "*", "editor", "SpatialEditor", "spatialbundle*"),
        ):
            candidates.extend(sorted(glob.glob(pat), reverse=True))

    if os.name == "nt":
        candidates.extend([
            r"E:\AndroidSDK\PICO\6.3\editor\spatialbundle.exe",
            r"C:\AndroidSDK\PICO\6.3\editor\spatialbundle.exe",
            r"E:\AndroidSDK\PICO\6.3\editor\SpatialEditor\spatialbundle.exe",
            r"C:\AndroidSDK\PICO\6.3\editor\SpatialEditor\spatialbundle.exe",
        ])

    for nm in exe_names:
        w = shutil.which(nm)
        if w:
            candidates.append(w)

    for cand in candidates:
        if cand and os.path.isfile(cand):
            return os.path.normpath(cand)
    return None


def compile_usd_to_bundle(
    input_path: str,
    output_path: Optional[str] = None,
    compress_textures: bool = True,
    timeout_sec: int = 300,
    env_map_path: Optional[str] = None,
) -> Dict[str, Any]:
    t0 = time.time()
    cli = find_spatialbundle_cli()
    if not cli:
        raise RuntimeError(
            "未找到 PICO spatialbundle 工具。请先按 docs/01-env-setup.md 安装 @picoxr/pico-cli "
            "并执行 `pico-cli editor install -y`，或设置 PICO_HOME / PICO_SPATIALBUNDLE_BIN。"
        )

    src = os.path.abspath(input_path)
    if not os.path.isfile(src):
        raise FileNotFoundError(f"输入文件不存在: {src}")
    ext = Path(src).suffix.lower()
    if ext not in SUPPORTED_USD_EXTS:
        raise ValueError(f"仅支持将 .usdz / .usd / .usda / .usdc 编译为 .bundle，收到: {ext}")

    fmt_arg = ext.lstrip(".")
    orig_stem = Path(src).stem
    out_target = os.path.abspath(output_path) if output_path else str(Path(src).with_suffix(".bundle"))

    stage_dir = _create_ascii_staging_dir()
    try:
        in_dir = os.path.join(stage_dir, "in")
        os.makedirs(in_dir, exist_ok=True)
        ascii_stem = _sanitize_ascii_stem(orig_stem)
        staged_in = os.path.join(in_dir, f"{ascii_stem}{ext}")
        shutil.copy2(src, staged_in)

        # Resolve optional skybox/IBL texture to prefilter natively into the .bundle as TEXTURE_CUBEMAP.
        # Skip synthetic injection when the source USD/USDZ already embeds StageEnvironmentLightingComponent
        # (unless the caller explicitly overrides via --env-map).
        has_ibl_holder = False
        env_ibl_source: str = ""
        staged_env_ext: str = ""
        staged_env_bytes: Optional[bytes] = None
        staged_env_meta: Optional[Dict[str, Any]] = None

        if env_map_path and os.path.isfile(env_map_path):
            env_ibl_source = os.path.abspath(env_map_path)
            staged_env_ext = Path(env_map_path).suffix.lower() or ".png"
            staged_env_bytes = Path(env_map_path).read_bytes()
        elif not _source_has_authored_stage_env_ibl(src):
            if ext == ".usdz":
                found = find_env_ibl_in_usdz(src)
                if found is not None:
                    env_ibl_source, staged_env_bytes, staged_env_meta = found
                    staged_env_ext = Path(env_ibl_source).suffix.lower() or ".png"
            else:
                found_file = find_env_ibl_in_dir(os.path.dirname(src))
                if found_file:
                    env_ibl_source = found_file
                    staged_env_ext = Path(found_file).suffix.lower() or ".png"
                    staged_env_bytes = Path(found_file).read_bytes()

        if staged_env_bytes and staged_env_ext in ENV_IBL_EXT_PRIORITY:
            ibl_tex_dir = os.path.join(in_dir, "textures")
            os.makedirs(ibl_tex_dir, exist_ok=True)
            norm_ext = ".jpg" if staged_env_ext == ".jpeg" else staged_env_ext
            staged_tex = os.path.join(ibl_tex_dir, f"env_ibl{norm_ext}")
            Path(staged_tex).write_bytes(staged_env_bytes)
            if norm_ext != ".ktx":
                meta_out = _build_ibl_picometa(staged_env_meta)
                Path(staged_tex + ".picometa").write_text(
                    json.dumps(meta_out, indent=2) + "\n", encoding="utf-8"
                )
            holder_usda = os.path.join(in_dir, f"{ENV_IBL_HELPER_SCENE}.usda")
            Path(holder_usda).write_text(
                _build_ibl_holder_usda(f"./textures/env_ibl{norm_ext}", norm_ext, max_size=128),
                encoding="utf-8",
            )
            has_ibl_holder = True

        tmp_out = os.path.join(stage_dir, f"{ascii_stem}.bundle")
        formats = [fmt_arg]
        if has_ibl_holder and "usda" not in formats:
            formats.append("usda")
        cmd = [
            cli,
            "pack",
            "-s",
            in_dir,
            "-o",
            tmp_out,
            "--formats",
            *formats,
            "--override-output",
        ]
        if compress_textures:
            cmd.append("--compress-textures")

        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=timeout_sec,
            encoding="utf-8",
            errors="replace",
        )
        if proc.returncode != 0:
            tail = (proc.stderr or proc.stdout or "").strip()[-600:]
            raise RuntimeError(f"spatialbundle 编译失败 (exit={proc.returncode}): {tail}")

        if not is_spatial_bundle_file(tmp_out):
            raise RuntimeError("spatialbundle 未生成有效的 .bundle 文件")

        scenes = inspect_bundle_scenes(tmp_out)
        primary_scene = scenes[0] if scenes else ascii_stem
        env_ibl_asset = inspect_bundle_env_ibl(tmp_out)

        os.makedirs(os.path.dirname(out_target), exist_ok=True)
        out_tmp = out_target + ".tmp"
        shutil.copy2(tmp_out, out_tmp)
        os.replace(out_tmp, out_target)

        return {
            "ok": True,
            "input": src,
            "output": out_target,
            "bytes": os.path.getsize(out_target),
            "primary_scene": primary_scene,
            "scenes": scenes,
            "env_ibl": env_ibl_asset,
            "env_ibl_source": env_ibl_source,
            "spatialbundle_cli": cli,
            "elapsed_sec": round(time.time() - t0, 2),
        }
    finally:
        shutil.rmtree(stage_dir, ignore_errors=True)


def pack_spatial_project(
    project_path: str,
    output_path: str,
    bundle_name: Optional[str] = None,
    timeout_sec: int = 300,
) -> Dict[str, Any]:
    t0 = time.time()
    pico_cli = shutil.which("pico-cli")
    if not pico_cli:
        raise RuntimeError("未找到 pico-cli，请先执行 `npm install -g @picoxr/pico-cli` 并运行 `pico-cli editor install -y`")

    proj = os.path.abspath(project_path)
    out_abs = os.path.abspath(output_path)
    os.makedirs(os.path.dirname(out_abs), exist_ok=True)
    bname = bundle_name or Path(out_abs).stem
    cmd = [
        pico_cli,
        "editor",
        "pack",
        "--project",
        proj,
        "--output-path",
        out_abs,
        "--bundle-name",
        bname,
        "--pack-timeout",
        str(timeout_sec),
        "--format",
        "json",
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout_sec + 30, encoding="utf-8", errors="replace")
    if proc.returncode != 0:
        raise RuntimeError(f"pico-cli editor pack 失败 (exit={proc.returncode}): {(proc.stderr or proc.stdout).strip()[-600:]}")

    final_bundle = out_abs if out_abs.lower().endswith(".bundle") else os.path.join(out_abs, f"{bname}.bundle")
    scenes = inspect_bundle_scenes(final_bundle) if os.path.isfile(final_bundle) else []
    return {
        "ok": os.path.isfile(final_bundle),
        "project": proj,
        "output": final_bundle,
        "bytes": os.path.getsize(final_bundle) if os.path.isfile(final_bundle) else 0,
        "primary_scene": scenes[0] if scenes else bname,
        "scenes": scenes,
        "elapsed_sec": round(time.time() - t0, 2),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Compile USD/USDZ or PICO Spatial Editor project into .bundle")
    parser.add_argument("input", nargs="?", help="Input .usdz/.usd/.usda/.usdc file")
    parser.add_argument("output", nargs="?", help="Output .bundle file path (defaults to sibling <stem>.bundle)")
    parser.add_argument("--project", help="Package an existing PICO Spatial Editor .spatialproject via pico-cli")
    parser.add_argument("--bundle-name", help="Bundle base name when using --project")
    parser.add_argument("--no-compress-textures", action="store_true", help="Disable --compress-textures on spatialbundle")
    parser.add_argument("--env-map", help="Optional 2:1 equirectangular sky/IBL texture (.exr/.hdr/.png/.jpg/.ktx) to embed as /textures/env_ibl.*")
    parser.add_argument("--timeout", type=int, default=300, help="Compile timeout in seconds (default 300)")
    parser.add_argument("--json", action="store_true", help="Print structured JSON output")
    args = parser.parse_args()

    try:
        if args.project:
            if not args.output:
                raise ValueError("使用 --project 时必须指定 output 路径")
            res = pack_spatial_project(args.project, args.output, bundle_name=args.bundle_name, timeout_sec=args.timeout)
        else:
            if not args.input:
                parser.error("请提供输入 .usdz/.usd 文件路径，或使用 --project")
            res = compile_usd_to_bundle(
                args.input,
                args.output,
                compress_textures=not args.no_compress_textures,
                timeout_sec=args.timeout,
                env_map_path=args.env_map,
            )
        if args.json:
            print(json.dumps(res, ensure_ascii=False, indent=2))
        else:
            print(f"OK: {res['output']} ({res['bytes'] / (1024 * 1024):.2f} MB, scene={res['primary_scene']}, {res['elapsed_sec']}s)")
        return 0
    except Exception as exc:
        if args.json:
            print(json.dumps({"ok": False, "error": str(exc)}, ensure_ascii=False, indent=2), file=sys.stderr)
        else:
            print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
