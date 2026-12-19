#!/usr/bin/env python3
"""Headless Blender export helper for GoXRealm World Toolkit.

Converts a `.blend`, `.fbx`, `.obj`, `.glb`, or `.gltf` scene into standardized
metric Y-Up `.glb` (for Godot) and/or `.usdz` (for PICO / spatialbundle).

Usage:
    blender --background --python blender_export_world.py -- \
        --input <file> [--out-glb <out.glb>] [--out-usdz <out.usdz>]
"""

from __future__ import annotations

import argparse
import os
import sys

import bpy  # type: ignore


def _parse_args() -> argparse.Namespace:
    argv = sys.argv
    if "--" in argv:
        argv = argv[argv.index("--") + 1:]
    else:
        argv = []
    parser = argparse.ArgumentParser(description="Export 3D scene from Blender to GLB / USDZ")
    parser.add_argument("--input", required=True, help="Input .blend / .fbx / .obj / .glb / .gltf file")
    parser.add_argument("--out-glb", default="", help="Optional output .glb path")
    parser.add_argument("--out-usdz", default="", help="Optional output .usdz path")
    parser.add_argument("--scale", type=float, default=1.0, help="Uniform scale multiplier before export (default 1.0)")
    return parser.parse_args(argv)


def _clear_scene() -> None:
    bpy.ops.wm.read_factory_settings(use_empty=True)


def _load_input(path: str) -> None:
    ext = os.path.splitext(path)[1].lower()
    if ext == ".blend":
        bpy.ops.wm.open_mainfile(filepath=path)
        return
    _clear_scene()
    if ext == ".fbx":
        bpy.ops.import_scene.fbx(filepath=path)
    elif ext == ".obj":
        if hasattr(bpy.ops.wm, "obj_import"):
            bpy.ops.wm.obj_import(filepath=path)
        else:
            bpy.ops.import_scene.obj(filepath=path)
    elif ext in (".glb", ".gltf"):
        bpy.ops.import_scene.gltf(filepath=path)
    elif ext in (".usdz", ".usd", ".usda", ".usdc"):
        bpy.ops.wm.usd_import(filepath=path)
    else:
        raise ValueError(f"Unsupported input format for Blender export: {ext}")


def _apply_uniform_scale(scale_factor: float) -> None:
    if abs(scale_factor - 1.0) <= 1e-6:
        return
    for obj in bpy.context.scene.objects:
        if obj.parent is None:
            obj.scale = (
                obj.scale[0] * scale_factor,
                obj.scale[1] * scale_factor,
                obj.scale[2] * scale_factor,
            )
    bpy.context.view_layer.update()


def main() -> int:
    args = _parse_args()
    src = os.path.abspath(args.input)
    if not os.path.isfile(src):
        print(f"ERROR: input file not found: {src}", file=sys.stderr)
        return 1

    _load_input(src)
    _apply_uniform_scale(args.scale)

    try:
        bpy.ops.file.pack_all()
    except Exception:
        pass

    if args.out_glb:
        out_glb = os.path.abspath(args.out_glb)
        os.makedirs(os.path.dirname(out_glb), exist_ok=True)
        bpy.ops.export_scene.gltf(
            filepath=out_glb,
            export_format="GLB",
            export_yup=True,
            export_apply=True,
            export_texcoords=True,
            export_normals=True,
            export_materials="EXPORT",
            export_lights=True,
        )
        print(f"EXPORTED_GLB={out_glb}")

    if args.out_usdz:
        out_usdz = os.path.abspath(args.out_usdz)
        os.makedirs(os.path.dirname(out_usdz), exist_ok=True)
        # Blender 5 replaced export_textures. Falling back to default options
        # silently writes a Z-up stage, even when the sibling GLB is Y-up.
        supported = bpy.ops.wm.usd_export.get_rna_type().properties
        options = {
            "export_materials": True,
            "export_textures": True,
            "export_textures_mode": "NEW",
            "generate_preview_surface": True,
            "convert_orientation": True,
            "export_global_forward_selection": "NEGATIVE_Z",
            "export_global_up_selection": "Y",
        }
        kwargs = {key: value for key, value in options.items() if key in supported}
        bpy.ops.wm.usd_export(filepath=out_usdz, **kwargs)
        print(f"EXPORTED_USDZ={out_usdz}")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
