#!/usr/bin/env python3
"""
Pack and deduplicate SpringClassroom USDZ + GLB demo world assets.

1. Compresses all 50 textures from SpringClassroom.usdz to JPEG while keeping 2K resolution
   (PNGs -> JPEG 4:4:4 subsampling=0 quality=88 after verifying opaque alpha;
    JPGs -> JPEG quality=82).
2. Rewrites .png asset paths in SpringClassroom.usdc to .jpg and builds a spec-compliant
   ZIP_STORED SpringClassroom.usdz.
3. Repacks SpringClassroom.glb with non-image bufferViews first and the exact same 50 JPEGs
   at the tail, then strips the texture bytes to produce SpringClassroom.glb.shell +
   SpringClassroom.glb.manifest.json for byte-exact runtime reassembly.
4. Computes canonical VRMCHNK1 ciphertext SHA-256 hashes via Go vrmcrypto.
5. Generates 640x360 SpringClassroom.cover.jpg from Interior.png.
6. Verifies reassembly and copies outputs to VRMLanPICO and VRMLanGodot.
"""

import argparse
import hashlib
import io
import json
import os
import shutil
import struct
import subprocess
import tempfile
import zipfile
from pathlib import Path

from PIL import Image
from pxr import Sdf, Usd, UsdUtils

DEFAULT_SRC_DIR = r"C:\Users\Con11\Documents\Codex\2026-12-17\e-github-vrmlanserver-tools-world-toolkit\outputs\SmoothFloor"
DEFAULT_SERVER_REPO = r"E:\github\VRMLanServer"
DEFAULT_PICO_OUT = r"E:\github\VRMLanPICO\app\src\main\assets\worlds\spring_classroom"
DEFAULT_GODOT_OUT = r"E:\github\VRMLanGodot\assets\worlds\spring_classroom"

GLB_MAGIC = b"glTF"
GLB_CHUNK_JSON = 0x4E4F534A
GLB_CHUNK_BIN = 0x004E4942


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        while True:
            chunk = f.read(65536)
            if not chunk:
                break
            h.update(chunk)
    return h.hexdigest()


def compress_texture(entry_name: str, raw: bytes) -> tuple[str, bytes]:
    ext = os.path.splitext(entry_name)[1].lower()
    with Image.open(io.BytesIO(raw)) as im:
        im.load()
        if ext == ".png":
            if "A" in im.getbands():
                alpha = im.getchannel("A")
                min_a, max_a = alpha.getextrema()
                if min_a < 255:
                    raise RuntimeError(
                        f"PNG texture {entry_name} has non-opaque alpha (min={min_a}, max={max_a}); cannot lossy-JPEG without alpha channel"
                    )
            elif im.mode == "P" and "transparency" in im.info:
                rgba = im.convert("RGBA")
                min_a, max_a = rgba.getchannel("A").getextrema()
                if min_a < 255:
                    raise RuntimeError(
                        f"Palette PNG texture {entry_name} has non-opaque transparency (min={min_a})"
                    )
            rgb = im.convert("RGB")
            buf = io.BytesIO()
            rgb.save(buf, format="JPEG", quality=88, subsampling=0, optimize=True)
            new_name = os.path.splitext(entry_name)[0] + ".jpg"
            return new_name, buf.getvalue()
        elif ext in (".jpg", ".jpeg"):
            rgb = im.convert("RGB")
            buf = io.BytesIO()
            rgb.save(buf, format="JPEG", quality=82, optimize=True)
            return entry_name, buf.getvalue()
        else:
            raise RuntimeError(f"Unsupported texture extension in USDZ: {entry_name}")


def parse_glb(glb_bytes: bytes) -> tuple[dict, bytes]:
    if len(glb_bytes) < 20:
        raise RuntimeError("GLB too short")
    magic, version, total_len = struct.unpack_from("<4sII", glb_bytes, 0)
    if magic != GLB_MAGIC or version != 2:
        raise RuntimeError(f"Invalid GLB header: magic={magic!r}, version={version}")
    if total_len != len(glb_bytes):
        raise RuntimeError(f"GLB length mismatch: header={total_len}, actual={len(glb_bytes)}")

    offset = 12
    jlen, jtype = struct.unpack_from("<II", glb_bytes, offset)
    offset += 8
    if jtype != GLB_CHUNK_JSON:
        raise RuntimeError(f"Expected JSON chunk first, got {jtype:#x}")
    gltf = json.loads(glb_bytes[offset : offset + jlen].decode("utf-8"))
    offset += jlen

    blen, btype = struct.unpack_from("<II", glb_bytes, offset)
    offset += 8
    if btype != GLB_CHUNK_BIN:
        raise RuntimeError(f"Expected BIN chunk second, got {btype:#x}")
    bin_data = glb_bytes[offset : offset + blen]
    return gltf, bin_data


def rewrite_usdc_png_refs(usdc_path: Path, png_to_jpg_basenames: dict[str, str]) -> int:
    stage = Usd.Stage.Open(str(usdc_path))
    if stage is None:
        raise RuntimeError(f"Failed to open USD stage: {usdc_path}")
    rewritten = 0
    for prim in stage.TraverseAll():
        for attr in prim.GetAttributes():
            tname = attr.GetTypeName()
            if tname == Sdf.ValueTypeNames.Asset:
                val = attr.Get()
                if val and val.path:
                    p = val.path
                    if p.lower().endswith(".png"):
                        new_p = p[:-4] + ".jpg"
                        attr.Set(Sdf.AssetPath(new_p))
                        rewritten += 1
            elif tname == Sdf.ValueTypeNames.AssetArray:
                vals = attr.Get()
                if vals:
                    new_vals = []
                    changed = False
                    for val in vals:
                        if val and val.path and val.path.lower().endswith(".png"):
                            new_vals.append(Sdf.AssetPath(val.path[:-4] + ".jpg"))
                            changed = True
                            rewritten += 1
                        else:
                            new_vals.append(val)
                    if changed:
                        attr.Set(new_vals)
    stage.GetRootLayer().Save()
    return rewritten


def compute_vrmchnk1_hashes(server_repo: Path, files: list[Path]) -> dict[str, dict]:
    go_code = r'''package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	vrmcrypto "vrmlanserver/src/shared/crypto"
)

type hashResult struct {
	PlainSha256 string `json:"plainSha256"`
	PlainSize   int64  `json:"plainSize"`
	BlobSha256  string `json:"blobSha256"`
	CipherSize  int64  `json:"cipherSize"`
}

func main() {
	out := make(map[string]hashResult, len(os.Args)-1)
	for _, p := range os.Args[1:] {
		plainSum, plainSize, err := vrmcrypto.ComputeFileSHA256(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "hash %s: %v\n", p, err)
			os.Exit(1)
		}
		f, err := os.Open(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open %s: %v\n", p, err)
			os.Exit(1)
		}
		blobHex, cipherSize, err := vrmcrypto.EncryptStreamConvergent(f, plainSize, plainSum, io.Discard, vrmcrypto.DefaultChunkSize)
		_ = f.Close()
		if err != nil {
			fmt.Fprintf(os.Stderr, "encrypt %s: %v\n", p, err)
			os.Exit(1)
		}
		out[p] = hashResult{
			PlainSha256: fmt.Sprintf("%x", plainSum[:]),
			PlainSize:   plainSize,
			BlobSha256:  blobHex,
			CipherSize:  cipherSize,
		}
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}
'''
    tmp_go = server_repo / "tmp_pack_demo_hash_main.go"
    try:
        tmp_go.write_text(go_code, encoding="utf-8")
        cmd = ["go", "run", str(tmp_go)] + [str(p) for p in files]
        res = subprocess.run(
            cmd,
            cwd=str(server_repo),
            capture_output=True,
            text=True,
        )
        if res.returncode != 0:
            raise RuntimeError(f"go run failed ({res.returncode}):\nSTDOUT: {res.stdout}\nSTDERR: {res.stderr}")
        return json.loads(res.stdout.strip())
    finally:
        if tmp_go.exists():
            tmp_go.unlink()


def reassemble_glb(shell_path: Path, usdz_path: Path, manifest: dict, out_glb: Path) -> None:
    shell_bytes = shell_path.read_bytes()
    with zipfile.ZipFile(usdz_path, "r") as zf, out_glb.open("wb") as out:
        out.write(shell_bytes)
        for item in manifest["images"]:
            img_bytes = zf.read(item["usdzEntry"])
            if len(img_bytes) != int(item["byteLength"]):
                raise RuntimeError(
                    f"Length mismatch for {item['usdzEntry']}: got {len(img_bytes)}, want {item['byteLength']}"
                )
            out.write(img_bytes)
            pad = int(item["padBytes"])
            if pad > 0:
                out.write(b"\x00" * pad)


def write_godot_keep_import(asset_path: Path, res_uri: str) -> None:
    import_path = asset_path.with_name(asset_path.name + ".import")
    import_path.write_text(
        f'[remap]\n\nimporter="keep"\n\n[deps]\n\nsource_file="{res_uri}"\n\n[params]\n',
        encoding="utf-8",
    )


def main() -> None:
    parser = argparse.ArgumentParser(description="Pack deduplicated SpringClassroom demo world bundle")
    parser.add_argument("--src-dir", default=DEFAULT_SRC_DIR)
    parser.add_argument("--server-repo", default=DEFAULT_SERVER_REPO)
    parser.add_argument("--pico-out", default=DEFAULT_PICO_OUT)
    parser.add_argument("--godot-out", default=DEFAULT_GODOT_OUT)
    args = parser.parse_args()

    src_dir = Path(args.src_dir)
    server_repo = Path(args.server_repo)
    in_usdz = src_dir / "SpringClassroom.usdz"
    in_glb = src_dir / "SpringClassroom.glb"
    in_cover = src_dir / "Interior.png"

    for req in (in_usdz, in_glb, in_cover):
        if not req.is_file():
            raise FileNotFoundError(f"Missing source file: {req}")

    with tempfile.TemporaryDirectory(prefix="pack_demo_world_") as tmp_str:
        tmp_dir = Path(tmp_str)
        usdz_work = tmp_dir / "usdz_work"
        usdz_work.mkdir(parents=True, exist_ok=True)
        out_dir = tmp_dir / "bundle"
        out_dir.mkdir(parents=True, exist_ok=True)

        # 1. Extract USDZ and compress all 50 textures.
        tex_by_orig_sha: dict[str, tuple[str, bytes]] = {}
        orig_tex_total = 0
        new_tex_total = 0
        png_count = 0
        jpg_count = 0

        with zipfile.ZipFile(in_usdz, "r") as zf:
            entries = zf.namelist()
            usdc_entries = [e for e in entries if e.lower().endswith((".usdc", ".usd", ".usda"))]
            if len(usdc_entries) != 1:
                raise RuntimeError(f"Expected 1 root USD file in {in_usdz}, got {usdc_entries}")
            root_usdc_name = usdc_entries[0]
            root_usdc_path = usdz_work / root_usdc_name
            root_usdc_path.parent.mkdir(parents=True, exist_ok=True)
            root_usdc_path.write_bytes(zf.read(root_usdc_name))

            for entry in entries:
                if entry == root_usdc_name:
                    continue
                raw = zf.read(entry)
                orig_tex_total += len(raw)
                orig_sha = sha256_bytes(raw)
                new_entry, comp_bytes = compress_texture(entry, raw)
                if entry.lower().endswith(".png"):
                    png_count += 1
                else:
                    jpg_count += 1
                new_tex_total += len(comp_bytes)
                dest = usdz_work / new_entry
                dest.parent.mkdir(parents=True, exist_ok=True)
                dest.write_bytes(comp_bytes)
                if orig_sha in tex_by_orig_sha:
                    raise RuntimeError(f"Duplicate original texture SHA256 for {entry}")
                tex_by_orig_sha[orig_sha] = (new_entry, comp_bytes)

        print(
            f"Textures compressed: {png_count} PNG + {jpg_count} JPG -> 50 JPEG "
            f"({orig_tex_total / (1024*1024):.2f} MiB -> {new_tex_total / (1024*1024):.2f} MiB)"
        )

        # 2. Rewrite .png -> .jpg references inside SpringClassroom.usdc and pack USDZ.
        rewritten = rewrite_usdc_png_refs(root_usdc_path, {})
        print(f"Rewrote {rewritten} .png asset attributes to .jpg in {root_usdc_name}")

        out_usdz = out_dir / "SpringClassroom.usdz"
        ok = UsdUtils.CreateNewUsdzPackage(Sdf.AssetPath(str(root_usdc_path)), str(out_usdz))
        if not ok:
            raise RuntimeError("UsdUtils.CreateNewUsdzPackage returned False")

        # Validate USDZ ZIP_STORED & asset resolution
        with zipfile.ZipFile(out_usdz, "r") as zf:
            for info in zf.infolist():
                if info.compress_type != zipfile.ZIP_STORED:
                    raise RuntimeError(f"USDZ entry {info.filename} is compressed ({info.compress_type}), must be ZIP_STORED")
            usdz_names = set(zf.namelist())
            for _, (new_entry, comp_bytes) in tex_by_orig_sha.items():
                if new_entry not in usdz_names:
                    raise RuntimeError(f"Missing {new_entry} in output USDZ")
                if zf.read(new_entry) != comp_bytes:
                    raise RuntimeError(f"Byte mismatch for {new_entry} in output USDZ")

        check_stage = Usd.Stage.Open(str(out_usdz))
        if check_stage is None:
            raise RuntimeError(f"Failed to open output USDZ stage: {out_usdz}")
        unresolved_png = []
        for prim in check_stage.TraverseAll():
            for attr in prim.GetAttributes():
                if attr.GetTypeName() == Sdf.ValueTypeNames.Asset:
                    val = attr.Get()
                    if val and val.path and val.path.lower().endswith(".png"):
                        unresolved_png.append(val.path)
        if unresolved_png:
            raise RuntimeError(f"Unresolved .png asset refs remain in USDZ: {unresolved_png}")

        # 3. Rebuild GLB + .glb.shell
        orig_glb_bytes = in_glb.read_bytes()
        gltf, orig_bin = parse_glb(orig_glb_bytes)

        images = gltf.get("images", [])
        buffer_views = gltf.get("bufferViews", [])
        if len(images) != len(tex_by_orig_sha):
            raise RuntimeError(f"GLB image count {len(images)} != USDZ texture count {len(tex_by_orig_sha)}")

        img_bv_to_idx: dict[int, int] = {}
        for img_idx, img in enumerate(images):
            bv_idx = img["bufferView"]
            if bv_idx in img_bv_to_idx:
                raise RuntimeError(f"Duplicate image bufferView {bv_idx}")
            img_bv_to_idx[bv_idx] = img_idx

        geom_prefix = bytearray()
        for bv_idx, bv in enumerate(buffer_views):
            if bv_idx in img_bv_to_idx:
                continue
            old_off = int(bv.get("byteOffset", 0))
            old_len = int(bv["byteLength"])
            chunk = orig_bin[old_off : old_off + old_len]
            if len(chunk) != old_len:
                raise RuntimeError(f"Truncated non-image bufferView {bv_idx}")
            bv["byteOffset"] = len(geom_prefix)
            geom_prefix.extend(chunk)
            pad = (4 - (len(geom_prefix) % 4)) % 4
            if pad:
                geom_prefix.extend(b"\x00" * pad)

        geom_prefix_bytes = bytes(geom_prefix)
        manifest_images = []
        tail_blobs = bytearray()
        cur_bin_offset = len(geom_prefix_bytes)

        for img_idx, img in enumerate(images):
            bv_idx = img["bufferView"]
            bv = buffer_views[bv_idx]
            old_off = int(bv.get("byteOffset", 0))
            old_len = int(bv["byteLength"])
            orig_img_bytes = orig_bin[old_off : old_off + old_len]
            orig_sha = sha256_bytes(orig_img_bytes)
            if orig_sha not in tex_by_orig_sha:
                raise RuntimeError(
                    f"GLB image[{img_idx}] ({img.get('name')}) sha {orig_sha} did not match any USDZ texture"
                )
            usdz_entry, comp_bytes = tex_by_orig_sha[orig_sha]
            comp_len = len(comp_bytes)
            pad_bytes = (4 - (comp_len % 4)) % 4

            bv["byteOffset"] = cur_bin_offset
            bv["byteLength"] = comp_len
            img["mimeType"] = "image/jpeg"

            tail_blobs.extend(comp_bytes)
            if pad_bytes:
                tail_blobs.extend(b"\x00" * pad_bytes)

            manifest_images.append(
                {
                    "usdzEntry": usdz_entry,
                    "byteLength": comp_len,
                    "padBytes": pad_bytes,
                }
            )
            cur_bin_offset += comp_len + pad_bytes

        total_bin_len = cur_bin_offset
        if "buffers" in gltf and len(gltf["buffers"]) > 0:
            gltf["buffers"][0]["byteLength"] = total_bin_len

        json_raw = json.dumps(gltf, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
        json_pad = (4 - (len(json_raw) % 4)) % 4
        json_padded = json_raw + (b" " * json_pad)

        total_glb_len = 12 + 8 + len(json_padded) + 8 + total_bin_len
        glb_shell_bytes = (
            struct.pack("<4sII", GLB_MAGIC, 2, total_glb_len)
            + struct.pack("<II", len(json_padded), GLB_CHUNK_JSON)
            + json_padded
            + struct.pack("<II", total_bin_len, GLB_CHUNK_BIN)
            + geom_prefix_bytes
        )

        out_shell = out_dir / "SpringClassroom.glb.shell"
        out_shell.write_bytes(glb_shell_bytes)

        temp_full_glb = tmp_dir / "SpringClassroom.assembled.glb"
        temp_full_glb.write_bytes(glb_shell_bytes + bytes(tail_blobs))

        # 4. Canonical VRMCHNK1 hashes via Go
        hashes = compute_vrmchnk1_hashes(server_repo, [out_usdz, temp_full_glb])
        usdz_h = hashes[str(out_usdz)]
        glb_h = hashes[str(temp_full_glb)]

        # 5. Cover image (640x360 JPEG)
        out_cover = out_dir / "SpringClassroom.cover.jpg"
        with Image.open(in_cover) as im:
            cover_resized = im.convert("RGB").resize((640, 360), Image.Resampling.LANCZOS)
            cover_resized.save(out_cover, format="JPEG", quality=84, optimize=True)

        # 6. Manifest JSON
        manifest = {
            "version": 1,
            "id": "spring_classroom",
            "displayName": "春季教室 (演示)",
            "usdzFileName": "SpringClassroom.usdz",
            "glbFileName": "SpringClassroom.glb",
            "shellFileName": "SpringClassroom.glb.shell",
            "coverFileName": "SpringClassroom.cover.jpg",
            "usdzSize": usdz_h["plainSize"],
            "usdzPlainSha256": usdz_h["plainSha256"],
            "usdzBlobSha256": usdz_h["blobSha256"],
            "glbSize": glb_h["plainSize"],
            "glbPlainSha256": glb_h["plainSha256"],
            "glbBlobSha256": glb_h["blobSha256"],
            "shellSize": len(glb_shell_bytes),
            "images": manifest_images,
        }
        out_manifest = out_dir / "SpringClassroom.glb.manifest.json"
        out_manifest.write_text(json.dumps(manifest, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

        # 7. Reassembly self-verification
        reassembled_glb = tmp_dir / "SpringClassroom.verify.glb"
        reassemble_glb(out_shell, out_usdz, manifest, reassembled_glb)
        if reassembled_glb.stat().st_size != manifest["glbSize"]:
            raise RuntimeError("Reassembled GLB size mismatch!")
        if sha256_file(reassembled_glb) != manifest["glbPlainSha256"]:
            raise RuntimeError("Reassembled GLB SHA-256 mismatch!")

        # 8. Copy to PICO & Godot
        bundle_files = [
            "SpringClassroom.usdz",
            "SpringClassroom.glb.shell",
            "SpringClassroom.glb.manifest.json",
            "SpringClassroom.cover.jpg",
        ]
        for target_str in (args.pico_out, args.godot_out):
            target_dir = Path(target_str)
            target_dir.mkdir(parents=True, exist_ok=True)
            for fname in bundle_files:
                shutil.copy2(out_dir / fname, target_dir / fname)

        godot_cover = Path(args.godot_out) / "SpringClassroom.cover.jpg"
        write_godot_keep_import(godot_cover, "res://assets/worlds/spring_classroom/SpringClassroom.cover.jpg")

        orig_pair = in_usdz.stat().st_size + in_glb.stat().st_size
        new_bundle_total = sum((out_dir / f).stat().st_size for f in bundle_files)
        print("OK! Bundle summary:")
        print(f"  Original USDZ + GLB: {orig_pair:,} B ({orig_pair / (1024*1024):.2f} MiB)")
        print(f"  SpringClassroom.usdz: {out_usdz.stat().st_size:,} B ({out_usdz.stat().st_size / (1024*1024):.2f} MiB)")
        print(f"  SpringClassroom.glb (reassembled): {manifest['glbSize']:,} B ({manifest['glbSize'] / (1024*1024):.2f} MiB)")
        print(f"  SpringClassroom.glb.shell: {out_shell.stat().st_size:,} B ({out_shell.stat().st_size / (1024*1024):.2f} MiB)")
        print(f"  SpringClassroom.cover.jpg: {out_cover.stat().st_size:,} B")
        print(f"  Client bundle total (4 files): {new_bundle_total:,} B ({new_bundle_total / (1024*1024):.2f} MiB)")
        print(f"  usdzPlainSha256: {manifest['usdzPlainSha256']}")
        print(f"  usdzBlobSha256:  {manifest['usdzBlobSha256']}")
        print(f"  glbPlainSha256:  {manifest['glbPlainSha256']}")
        print(f"  glbBlobSha256:   {manifest['glbBlobSha256']}")


if __name__ == "__main__":
    main()
