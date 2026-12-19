#!/usr/bin/env python3
"""
Pack a deduplicated built-in USDZ + GLB world bundle (4 files) and sync it to
Server (`src/server/builtinworlds/assets/<id>`), PICO (`assets/worlds/<id>`),
and Godot (`assets/worlds/<id>`).

For USDZ files whose textures are already JPEG (such as PrivateCinema.usdz),
the USDZ is preserved byte-for-byte (including any env_ibl.exr/hdr) while the
sibling GLB is repacked with non-image bufferViews first and exact USDZ JPEG
slices at the tail, stripped into `<Name>.glb.shell` + `<Name>.glb.manifest.json`.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import shutil
import struct
import subprocess
import tempfile
import zipfile
from pathlib import Path

from PIL import Image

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
    tmp_go = server_repo / "tmp_pack_builtin_hash_main.go"
    try:
        tmp_go.write_text(go_code, encoding="utf-8")
        cmd = ["go", "run", str(tmp_go)] + [str(p) for p in files]
        res = subprocess.run(cmd, cwd=str(server_repo), capture_output=True, text=True)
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
    parser = argparse.ArgumentParser(description="Pack a deduplicated built-in USDZ + GLB world bundle")
    parser.add_argument("--id", required=True, help="Directory/manifest id (e.g. private_cinema)")
    parser.add_argument("--world-id", required=True, help="Canonical server worldId (e.g. demo_private_cinema)")
    parser.add_argument("--stem", required=True, help="Asset filename stem (e.g. PrivateCinema)")
    parser.add_argument("--display-name", required=True, help="Display name (e.g. 私人影院)")
    parser.add_argument("--description", default="", help="World description")
    parser.add_argument("--default-layout", type=int, default=0, help="Default RoomLayoutType (0=Round, 1=SideBySide)")
    parser.add_argument("--usdz", required=True, help="Input ZIP_STORED .usdz path")
    parser.add_argument("--glb", required=True, help="Input sibling .glb path")
    parser.add_argument("--cover", required=True, help="Input cover image path")
    parser.add_argument("--server-repo", default=r"E:\github\VRMLanServer")
    parser.add_argument("--out-dir", action="append", default=[], help="Output target dir (repeatable)")
    parser.add_argument("--godot-out", default="", help="Godot target dir (also writes cover .import)")
    args = parser.parse_args()

    in_usdz = Path(args.usdz).resolve()
    in_glb = Path(args.glb).resolve()
    in_cover = Path(args.cover).resolve()
    server_repo = Path(args.server_repo).resolve()

    for req in (in_usdz, in_glb, in_cover):
        if not req.is_file():
            raise FileNotFoundError(f"Missing input file: {req}")

    with tempfile.TemporaryDirectory(prefix=f"pack_builtin_{args.id}_") as tmp_str:
        tmp_dir = Path(tmp_str)
        out_dir = tmp_dir / "bundle"
        out_dir.mkdir(parents=True, exist_ok=True)

        out_usdz = out_dir / f"{args.stem}.usdz"
        shutil.copy2(in_usdz, out_usdz)

        # Index all image entries in USDZ (verify ZIP_STORED)
        tex_by_sha: dict[str, tuple[str, bytes]] = {}
        with zipfile.ZipFile(out_usdz, "r") as zf:
            for info in zf.infolist():
                if info.compress_type != zipfile.ZIP_STORED:
                    raise RuntimeError(
                        f"USDZ entry {info.filename} is compressed ({info.compress_type}), must be ZIP_STORED"
                    )
                low = info.filename.lower()
                if low.endswith((".jpg", ".jpeg", ".png")):
                    data = zf.read(info.filename)
                    tex_by_sha[sha256_bytes(data)] = (info.filename, data)

        # Parse GLB and repack non-image bufferViews first, USDZ texture slices at tail
        gltf, orig_bin = parse_glb(in_glb.read_bytes())
        images = gltf.get("images", [])
        buffer_views = gltf.get("bufferViews", [])
        if not images:
            raise RuntimeError("GLB contains no images")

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
            if orig_sha not in tex_by_sha:
                raise RuntimeError(
                    f"GLB image[{img_idx}] ({img.get('name')}) sha {orig_sha} did not match any USDZ texture"
                )
            usdz_entry, tex_bytes = tex_by_sha[orig_sha]
            tex_len = len(tex_bytes)
            pad_bytes = (4 - (tex_len % 4)) % 4

            bv["byteOffset"] = cur_bin_offset
            bv["byteLength"] = tex_len
            if usdz_entry.lower().endswith((".jpg", ".jpeg")):
                img["mimeType"] = "image/jpeg"
            elif usdz_entry.lower().endswith(".png"):
                img["mimeType"] = "image/png"

            tail_blobs.extend(tex_bytes)
            if pad_bytes:
                tail_blobs.extend(b"\x00" * pad_bytes)

            manifest_images.append(
                {
                    "usdzEntry": usdz_entry,
                    "byteLength": tex_len,
                    "padBytes": pad_bytes,
                }
            )
            cur_bin_offset += tex_len + pad_bytes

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

        shell_name = f"{args.stem}.glb.shell"
        out_shell = out_dir / shell_name
        out_shell.write_bytes(glb_shell_bytes)

        temp_full_glb = tmp_dir / f"{args.stem}.assembled.glb"
        temp_full_glb.write_bytes(glb_shell_bytes + bytes(tail_blobs))

        # Canonical VRMCHNK1 hashes via Go
        hashes = compute_vrmchnk1_hashes(server_repo, [out_usdz, temp_full_glb])
        usdz_h = hashes[str(out_usdz)]
        glb_h = hashes[str(temp_full_glb)]

        # Cover image (640x360 JPEG)
        cover_name = f"{args.stem}.cover.jpg"
        out_cover = out_dir / cover_name
        with Image.open(in_cover) as im:
            cover_resized = im.convert("RGB").resize((640, 360), Image.Resampling.LANCZOS)
            cover_resized.save(out_cover, format="JPEG", quality=86, optimize=True)

        manifest_name = f"{args.stem}.glb.manifest.json"
        manifest = {
            "version": 1,
            "id": args.id,
            "worldId": args.world_id,
            "displayName": args.display_name,
            "description": args.description,
            "defaultLayoutType": int(args.default_layout),
            "usdzFileName": f"{args.stem}.usdz",
            "glbFileName": f"{args.stem}.glb",
            "shellFileName": shell_name,
            "coverFileName": cover_name,
            "usdzSize": usdz_h["plainSize"],
            "usdzPlainSha256": usdz_h["plainSha256"],
            "usdzBlobSha256": usdz_h["blobSha256"],
            "glbSize": glb_h["plainSize"],
            "glbPlainSha256": glb_h["plainSha256"],
            "glbBlobSha256": glb_h["blobSha256"],
            "shellSize": len(glb_shell_bytes),
            "images": manifest_images,
        }
        out_manifest = out_dir / manifest_name
        out_manifest.write_text(json.dumps(manifest, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

        # Self-verify byte-exact reassembly
        verify_glb = tmp_dir / f"{args.stem}.verify.glb"
        reassemble_glb(out_shell, out_usdz, manifest, verify_glb)
        if verify_glb.stat().st_size != manifest["glbSize"]:
            raise RuntimeError("Reassembled GLB size mismatch!")
        if sha256_file(verify_glb) != manifest["glbPlainSha256"]:
            raise RuntimeError("Reassembled GLB SHA-256 mismatch!")

        bundle_files = [
            f"{args.stem}.usdz",
            shell_name,
            manifest_name,
            cover_name,
        ]
        targets = list(args.out_dir)
        if args.godot_out:
            targets.append(args.godot_out)

        for target_str in targets:
            target_dir = Path(target_str)
            target_dir.mkdir(parents=True, exist_ok=True)
            for fname in bundle_files:
                shutil.copy2(out_dir / fname, target_dir / fname)

        if args.godot_out:
            godot_cover = Path(args.godot_out) / cover_name
            write_godot_keep_import(godot_cover, f"res://assets/worlds/{args.id}/{cover_name}")

        total_bytes = sum((out_dir / f).stat().st_size for f in bundle_files)
        print(f"OK! Packed built-in world '{args.id}' ({args.world_id}):")
        print(f"  {args.stem}.usdz: {out_usdz.stat().st_size:,} B ({out_usdz.stat().st_size / (1024*1024):.2f} MiB)")
        print(f"  {args.stem}.glb (reassembled): {manifest['glbSize']:,} B ({manifest['glbSize'] / (1024*1024):.2f} MiB)")
        print(f"  {shell_name}: {out_shell.stat().st_size:,} B ({out_shell.stat().st_size / (1024*1024):.2f} MiB)")
        print(f"  {cover_name}: {out_cover.stat().st_size:,} B")
        print(f"  Total bundled (4 files): {total_bytes:,} B ({total_bytes / (1024*1024):.2f} MiB)")
        print(f"  usdzPlainSha256: {manifest['usdzPlainSha256']}")
        print(f"  usdzBlobSha256:  {manifest['usdzBlobSha256']}")
        print(f"  glbPlainSha256:  {manifest['glbPlainSha256']}")
        print(f"  glbBlobSha256:   {manifest['glbBlobSha256']}")


if __name__ == "__main__":
    main()
