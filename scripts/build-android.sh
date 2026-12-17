#!/usr/bin/env bash
set -euo pipefail

OUT_AAR=""
QUEST=0
TEST_BRIDGE=0
COPY_TO=""
ANDROID_API=26

while [ $# -gt 0 ]; do
  case "$1" in
    --quest)
      QUEST=1
      shift
      ;;
    --test-bridge)
      TEST_BRIDGE=1
      shift
      ;;
    --out)
      OUT_AAR="$2"
      shift 2
      ;;
    --copy-to)
      COPY_TO="$2"
      shift 2
      ;;
    --android-api)
      ANDROID_API="$2"
      shift 2
      ;;
    -h|--help)
      echo "Usage: $0 [--quest [--test-bridge]] [--out PATH] [--copy-to PATH] [--android-api API_LEVEL]"
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 1
      ;;
  esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: go not found in PATH." >&2
  exit 1
fi

GOPATH_DIR="$(go env GOPATH)"
if [ -n "$GOPATH_DIR" ] && [ -d "$GOPATH_DIR/bin" ]; then
  case ":$PATH:" in
    *":$GOPATH_DIR/bin:"*) ;;
    *) export PATH="$GOPATH_DIR/bin:$PATH" ;;
  esac
fi

if ! command -v gomobile >/dev/null 2>&1; then
  echo "Error: gomobile not found in PATH. Run: go install golang.org/x/mobile/cmd/gomobile@latest" >&2
  exit 1
fi
if ! command -v gobind >/dev/null 2>&1; then
  echo "Error: gobind not found in PATH. Run: go install golang.org/x/mobile/cmd/gobind@latest" >&2
  exit 1
fi

# Prefer JDK 21 or 17 if available because javac -source/-target 1.8 in gomobile fails on newer JDKs
if [ "$(uname -s)" = "Darwin" ] && [ -x /usr/libexec/java_home ]; then
  for ver in 21 17; do
    if jh="$(/usr/libexec/java_home -v "$ver" 2>/dev/null)"; then
      export JAVA_HOME="$jh"
      export PATH="$JAVA_HOME/bin:$PATH"
      break
    fi
  done
fi

if [ -z "${ANDROID_HOME:-}" ] || [ ! -d "${ANDROID_HOME:-}" ]; then
  for candidate in "$HOME/Library/Android/sdk" "$HOME/Android/Sdk"; do
    if [ -d "$candidate" ]; then
      export ANDROID_HOME="$candidate"
      break
    fi
  done
fi
if [ -z "${ANDROID_HOME:-}" ] || [ ! -d "${ANDROID_HOME:-}" ]; then
  echo "Error: ANDROID_HOME not found. Set ANDROID_HOME to your Android SDK directory." >&2
  exit 1
fi

if [ -z "${ANDROID_NDK_HOME:-}" ] || [ ! -d "${ANDROID_NDK_HOME:-}" ]; then
  NDK_ROOT="$ANDROID_HOME/ndk"
  if [ -d "$NDK_ROOT" ]; then
    LATEST_NDK="$(ls -1 "$NDK_ROOT" | sort -V | tail -n 1 || true)"
    if [ -n "$LATEST_NDK" ] && [ -d "$NDK_ROOT/$LATEST_NDK" ]; then
      export ANDROID_NDK_HOME="$NDK_ROOT/$LATEST_NDK"
    fi
  fi
fi
if [ -z "${ANDROID_NDK_HOME:-}" ] || [ ! -d "${ANDROID_NDK_HOME:-}" ]; then
  echo "Error: ANDROID_NDK_HOME not found under $ANDROID_HOME/ndk." >&2
  exit 1
fi

if [ "$QUEST" -eq 1 ]; then
  GO_PACKAGE="./src/client/questbridge"
  OUT_AAR="${OUT_AAR:-./bin/android/questbridge.aar}"
else
  if [ "$TEST_BRIDGE" -eq 1 ]; then
    echo "Error: --test-bridge requires --quest." >&2
    exit 1
  fi
  GO_PACKAGE="./src/client/mobile"
  OUT_AAR="${OUT_AAR:-./bin/android/vrmclient.aar}"
fi

case "$OUT_AAR" in
  /*) RESOLVED_OUT="$OUT_AAR" ;;
  *) RESOLVED_OUT="$ROOT_DIR/$OUT_AAR" ;;
esac
mkdir -p "$(dirname "$RESOLVED_OUT")"

echo "==> JAVA_HOME: ${JAVA_HOME:-<default>}"
echo "==> ANDROID_HOME: $ANDROID_HOME"
echo "==> ANDROID_NDK_HOME: $ANDROID_NDK_HOME"
echo "==> Building Android AAR ($RESOLVED_OUT)..."

pushd "$ROOT_DIR" >/dev/null
if [ "$TEST_BRIDGE" -eq 1 ]; then
  go test -count=1 -tags=headless_bridge -v "$GO_PACKAGE"
fi

BIND_ARGS=(-target=android/arm64 -androidapi "$ANDROID_API" -ldflags="-s -w" -o "$RESOLVED_OUT")
if [ "$QUEST" -eq 1 ]; then
  BIND_ARGS+=(-tags=headless_bridge)
fi
gomobile bind "${BIND_ARGS[@]}" "$GO_PACKAGE"
popd >/dev/null

if [ -n "$COPY_TO" ]; then
  mkdir -p "$(dirname "$COPY_TO")"
  cp -f "$RESOLVED_OUT" "$COPY_TO"
  echo "==> Copied AAR to: $COPY_TO"
fi

ls -lh "$RESOLVED_OUT"
