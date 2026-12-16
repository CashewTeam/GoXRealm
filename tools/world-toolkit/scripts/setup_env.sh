#!/usr/bin/env bash
set -euo pipefail

# Install Python conversion environment and (optionally) official PICO CLI & Spatial Editor on macOS/Linux.
# Usage:
#   bash scripts/setup_env.sh
#   bash scripts/setup_env.sh --with-pico --install-editor

WITH_PICO=0
INSTALL_EDITOR=0
SKIP_PYTHON=0

for arg in "$@"; do
  case "$arg" in
    --with-pico) WITH_PICO=1 ;;
    --install-editor) INSTALL_EDITOR=1; WITH_PICO=1 ;;
    --skip-python) SKIP_PYTHON=1 ;;
    -h|--help)
      echo "Usage: bash scripts/setup_env.sh [--with-pico] [--install-editor] [--skip-python]"
      exit 0
      ;;
  esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TOOLKIT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
VENV_DIR="$TOOLKIT_ROOT/.venv"
REQ_FILE="$TOOLKIT_ROOT/requirements.txt"

echo "=== GoXRealm World Toolkit Setup ($(uname -s)) ==="
echo "Toolkit root: $TOOLKIT_ROOT"

if [ "$SKIP_PYTHON" -eq 0 ]; then
  if command -v uv >/dev/null 2>&1; then
    echo ""
    echo "[1/2] Creating/updating isolated Python venv with uv..."
    [ -x "$VENV_DIR/bin/python" ] || uv venv "$VENV_DIR"
    uv pip install --python "$VENV_DIR/bin/python" -r "$REQ_FILE"
  elif command -v python3 >/dev/null 2>&1; then
    echo ""
    echo "[1/2] Creating/updating isolated Python venv with python3 -m venv..."
    [ -x "$VENV_DIR/bin/python" ] || python3 -m venv "$VENV_DIR"
    "$VENV_DIR/bin/python" -m pip install --upgrade pip
    "$VENV_DIR/bin/python" -m pip install -r "$REQ_FILE"
  else
    echo "Error: python3 or uv not found. Please install Python 3.10~3.12 first." >&2
    exit 1
  fi
  echo "Python USD->GLB dependencies installed in $VENV_DIR"
fi

if [ "$WITH_PICO" -eq 1 ]; then
  echo ""
  echo "[2/2] Installing official PICO CLI (@picoxr/pico-cli)..."
  if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
    echo "Error: Official PICO CLI requires Node.js >= 20 (with npm)." >&2
    exit 1
  fi
  NODE_MAJOR="$(node -p "process.versions.node.split('.')[0]")"
  if [ "$NODE_MAJOR" -lt 20 ]; then
    echo "Error: Node.js >= 20 is required (found $(node --version))." >&2
    exit 1
  fi
  if ! command -v git >/dev/null 2>&1; then
    echo "Warning: git not found; official PICO CLI recommends installing git." >&2
  fi

  npm install -g @picoxr/pico-cli
  pico-cli --version

  if [ "$INSTALL_EDITOR" -eq 1 ]; then
    echo ""
    echo "Installing PICO Spatial Editor (includes spatialbundle)..."
    pico-cli editor install -y
    pico-cli editor doctor --format plain || true
  else
    echo ""
    echo "Tip: to compile PICO .bundle files, next run:"
    echo "  pico-cli setup"
    echo "  pico-cli editor install -y"
  fi
fi

echo ""
echo "=== Running check_env.py ==="
CHECK_PY="$VENV_DIR/bin/python"
[ -x "$CHECK_PY" ] || CHECK_PY="python3"
"$CHECK_PY" "$SCRIPT_DIR/check_env.py"
