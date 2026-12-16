#!/usr/bin/env python3
"""Inspect local environment readiness for GoXRealm World Toolkit.

Checks Python / toolkit .venv, usd-core (pxr), numpy, Pillow, Node.js (>=20),
npm, git, @picoxr/pico-cli, PICO Spatial Editor / spatialbundle, Blender, and tar.

Usage:
    python check_env.py [--json]
"""

from __future__ import annotations

import argparse
import glob
import json
import os
import platform
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple


TOOLKIT_ROOT = Path(__file__).resolve().parent.parent


def _run_cmd(cmd: List[str], timeout: int = 12) -> Tuple[int, str, str]:
    try:
        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=timeout,
            encoding="utf-8",
            errors="replace",
        )
        return proc.returncode, proc.stdout.strip(), proc.stderr.strip()
    except Exception as exc:
        return -1, "", str(exc)


def _find_toolkit_venv_python() -> Optional[str]:
    if os.name == "nt":
        cand = TOOLKIT_ROOT / ".venv" / "Scripts" / "python.exe"
    else:
        cand = TOOLKIT_ROOT / ".venv" / "bin" / "python"
    return str(cand) if cand.is_file() else None


def _probe_python_deps(py_exe: str) -> Dict[str, Any]:
    code = (
        "import json, sys\n"
        "res = {'version': sys.version.split()[0], 'executable': sys.executable, 'deps': {}}\n"
        "for mod in ('pxr', 'numpy', 'PIL'):\n"
        "    try:\n"
        "        m = __import__(mod)\n"
        "        res['deps'][mod] = {'ok': True, 'version': getattr(m, '__version__', 'ok')}\n"
        "    except Exception as e:\n"
        "        res['deps'][mod] = {'ok': False, 'error': str(e)}\n"
        "print(json.dumps(res))\n"
    )
    rc, out, err = _run_cmd([py_exe, "-c", code], timeout=15)
    if rc == 0 and out:
        try:
            data = json.loads(out.splitlines()[-1])
            deps = data.get("deps", {})
            data["all_deps_ok"] = all(bool(deps.get(k, {}).get("ok")) for k in ("pxr", "numpy", "PIL"))
            return data
        except Exception:
            pass
    return {
        "version": "",
        "executable": py_exe,
        "deps": {},
        "all_deps_ok": False,
        "error": err or out or f"exit={rc}",
    }


def _parse_major(ver_text: str) -> int:
    m = re.search(r"(\d+)\.(\d+)", ver_text or "")
    return int(m.group(1)) if m else 0


def _check_node_npm_git() -> Dict[str, Any]:
    out: Dict[str, Any] = {}
    for tool, args in [("node", ["--version"]), ("npm", ["--version"]), ("git", ["--version"]), ("uv", ["--version"]), ("tar", ["--version"])]:
        exe = shutil.which(tool)
        if not exe:
            out[tool] = {"ok": False, "path": "", "version": ""}
            continue
        rc, stdout, stderr = _run_cmd([exe, *args], timeout=10)
        ver = (stdout or stderr).splitlines()[0] if (stdout or stderr) else ""
        entry: Dict[str, Any] = {"ok": rc == 0, "path": exe, "version": ver}
        if tool == "node":
            major = _parse_major(ver)
            entry["major"] = major
            entry["meets_pico_cli_min"] = major >= 20
        out[tool] = entry
    return out


def _check_blender() -> Dict[str, Any]:
    candidates: List[str] = []
    env_bin = os.environ.get("BLENDER_BIN", "").strip()
    if env_bin:
        candidates.append(env_bin)
    found_in_path = shutil.which("blender")
    if found_in_path:
        candidates.append(found_in_path)
    if os.name == "nt":
        for pat in [
            r"C:\Program Files\Blender Foundation\Blender*\blender.exe",
            r"D:\Program Files\Blender Foundation\Blender*\blender.exe",
        ]:
            candidates.extend(sorted(glob.glob(pat), reverse=True))
    elif sys.platform == "darwin":
        candidates.append("/Applications/Blender.app/Contents/MacOS/Blender")

    for cand in candidates:
        if cand and os.path.isfile(cand):
            rc, stdout, stderr = _run_cmd([cand, "--version"], timeout=10)
            ver = (stdout or stderr).splitlines()[0] if (stdout or stderr) else ""
            return {"ok": rc == 0, "path": cand, "version": ver}
    return {"ok": False, "path": "", "version": ""}


def _find_spatialbundle(editor_installs: List[Dict[str, Any]]) -> Optional[str]:
    candidates: List[str] = []
    env_bin = os.environ.get("PICO_SPATIALBUNDLE_BIN", "").strip()
    if env_bin:
        candidates.append(env_bin)

    exe_names = ["spatialbundle.exe", "spatialbundle"] if os.name == "nt" else ["spatialbundle"]
    for inst in editor_installs:
        for key in ("appBundlePath", "installRoot"):
            base = str(inst.get(key) or "").strip()
            if base:
                for nm in exe_names:
                    candidates.append(os.path.join(base, nm))
                    candidates.append(os.path.join(base, "SpatialEditor", nm))

    pico_home = os.environ.get("PICO_HOME", "").strip()
    if pico_home:
        for nm in exe_names:
            candidates.append(os.path.join(pico_home, "6.3", "editor", nm))
            candidates.append(os.path.join(pico_home, "6.3", "editor", "SpatialEditor", nm))
        for m in sorted(glob.glob(os.path.join(pico_home, "*", "editor", "spatialbundle*")), reverse=True):
            candidates.append(m)
        for m in sorted(glob.glob(os.path.join(pico_home, "*", "editor", "SpatialEditor", "spatialbundle*")), reverse=True):
            candidates.append(m)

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


def _check_pico_toolchain() -> Dict[str, Any]:
    pico_cli = shutil.which("pico-cli")
    res: Dict[str, Any] = {
        "pico_home": os.environ.get("PICO_HOME", "").strip(),
        "pico_cli": {"ok": False, "path": "", "version": ""},
        "spatial_editor": {"ok": False, "installations": [], "summary": ""},
        "spatialbundle": {"ok": False, "path": ""},
    }
    installs: List[Dict[str, Any]] = []
    if pico_cli:
        rc, out, err = _run_cmd([pico_cli, "--version"], timeout=10)
        ver = (out or err).splitlines()[0] if (out or err) else ""
        res["pico_cli"] = {"ok": rc == 0, "path": pico_cli, "version": ver}

        rc_doc, out_doc, err_doc = _run_cmd([pico_cli, "editor", "doctor", "--format", "json"], timeout=20)
        raw_doc = out_doc or err_doc
        if raw_doc:
            try:
                doc = json.loads(raw_doc)
                data = doc.get("data", {}) if isinstance(doc, dict) else {}
                raw_insts = data.get("installations", []) if isinstance(data, dict) else []
                for inst in raw_insts:
                    if isinstance(inst, dict):
                        installs.append({
                            "version": inst.get("version", ""),
                            "slotVersion": inst.get("slotVersion", ""),
                            "installRoot": inst.get("installRoot", ""),
                            "appBundlePath": inst.get("appBundlePath", ""),
                            "editorPath": inst.get("editorPath", ""),
                            "usableForBootstrap": bool((inst.get("capabilities") or {}).get("usableForBootstrap", False)),
                        })
                res["spatial_editor"] = {
                    "ok": any(i.get("usableForBootstrap") for i in installs) or len(installs) > 0,
                    "doctor_status": doc.get("tool_status", ""),
                    "summary": doc.get("summary", ""),
                    "installations": installs,
                }
            except Exception as exc:
                res["spatial_editor"]["summary"] = f"doctor json parse error: {exc}"

    sb = _find_spatialbundle(installs)
    if sb:
        res["spatialbundle"] = {"ok": True, "path": sb}
    return res


def collect_report() -> Dict[str, Any]:
    venv_py = _find_toolkit_venv_python()
    current_py = _probe_python_deps(sys.executable)
    venv_info = _probe_python_deps(venv_py) if venv_py else None
    active_py = venv_info if (venv_info and venv_info.get("all_deps_ok")) else current_py

    tools = _check_node_npm_git()
    blender = _check_blender()
    pico = _check_pico_toolchain()

    godot_ready = bool(active_py.get("all_deps_ok"))
    pico_ready = bool(pico["spatialbundle"].get("ok")) or bool(pico["spatial_editor"].get("ok"))

    next_steps: List[str] = []
    if not godot_ready:
        if os.name == "nt":
            next_steps.append("运行 `powershell -ExecutionPolicy Bypass -File scripts/setup_env.ps1` 安装 Python 独立虚拟环境 (usd-core/numpy/Pillow)")
        else:
            next_steps.append("运行 `bash scripts/setup_env.sh` 安装 Python 独立虚拟环境 (usd-core/numpy/Pillow)")
    if not pico["pico_cli"].get("ok"):
        if not tools["node"].get("meets_pico_cli_min"):
            next_steps.append("安装 Node.js >= 20（含 npm）与 Git，参考 docs/01-env-setup.md")
        next_steps.append("执行 `npm install -g @picoxr/pico-cli` 并运行 `pico-cli setup`")
    if not pico["spatialbundle"].get("ok"):
        next_steps.append("执行 `pico-cli editor install -y` 安装 PICO Spatial Editor（内置 spatialbundle），或设置 PICO_HOME")

    return {
        "os": platform.system(),
        "arch": platform.machine(),
        "toolkit_root": str(TOOLKIT_ROOT),
        "python": {
            "active_executable": active_py.get("executable", sys.executable),
            "version": active_py.get("version", ""),
            "venv_path": venv_py or "",
            "deps": active_py.get("deps", {}),
            "all_deps_ok": godot_ready,
        },
        "system_tools": tools,
        "blender": blender,
        "pico": pico,
        "capabilities": {
            "usd_to_glb": godot_ready,
            "usd_to_bundle": bool(pico["spatialbundle"].get("ok")),
            "spatial_editor_pack": bool(pico["pico_cli"].get("ok")) and bool(pico["spatial_editor"].get("ok")),
            "blender_export": bool(blender.get("ok")),
            "both_targets_ready": godot_ready and pico_ready,
        },
        "next_steps": next_steps,
    }


def _print_human(rep: Dict[str, Any]) -> None:
    def mark(ok: bool) -> str:
        return "[OK]" if ok else "[MISSING]"

    print("=== GoXRealm World Toolkit Environment Check ===")
    print(f"Host: {rep['os']} ({rep['arch']})")
    print(f"Toolkit: {rep['toolkit_root']}")
    py = rep["python"]
    print(f"{mark(py['all_deps_ok'])} Python USD->GLB deps: {py['active_executable']} (v{py['version']})")
    for k, v in py.get("deps", {}).items():
        print(f"    - {k}: {'OK (' + str(v.get('version', '')) + ')' if v.get('ok') else 'MISSING'}")

    st = rep["system_tools"]
    node = st["node"]
    print(f"{mark(bool(node.get('meets_pico_cli_min')))} Node.js >= 20: {node.get('version') or 'not found'}")
    print(f"{mark(bool(st['git'].get('ok')))} Git: {st['git'].get('version') or 'not found'}")
    print(f"{mark(bool(st['tar'].get('ok')))} tar: {st['tar'].get('version') or 'not found'}")

    pico = rep["pico"]
    print(f"{mark(bool(pico['pico_cli'].get('ok')))} pico-cli: {pico['pico_cli'].get('version') or 'not found'}")
    print(f"{mark(bool(pico['spatialbundle'].get('ok')))} spatialbundle: {pico['spatialbundle'].get('path') or 'not found'}")
    print(f"{mark(bool(rep['blender'].get('ok')))} Blender (optional): {rep['blender'].get('version') or 'not found'}")

    caps = rep["capabilities"]
    print("\nCapabilities:")
    print(f"  - USD/USDZ -> Godot .glb : {'READY' if caps['usd_to_glb'] else 'NOT READY'}")
    print(f"  - USD/USDZ -> PICO .bundle: {'READY' if caps['usd_to_bundle'] else 'NOT READY'}")
    print(f"  - Blender (.blend/.fbx/.obj) export: {'READY' if caps['blender_export'] else 'OPTIONAL (not installed)'}")

    if rep["next_steps"]:
        print("\nRecommended next steps:")
        for idx, step in enumerate(rep["next_steps"], 1):
            print(f"  {idx}. {step}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Check environment for GoXRealm World Toolkit")
    parser.add_argument("--json", action="store_true", help="Output structured JSON report")
    args = parser.parse_args()
    rep = collect_report()
    if args.json:
        print(json.dumps(rep, ensure_ascii=False, indent=2))
    else:
        _print_human(rep)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
