#!/usr/bin/env bash
set -euo pipefail

export CGO_ENABLED=0

MODE="all"
for arg in "$@"; do
  case "$arg" in
    --server-only)
      MODE="server"
      ;;
    --headless-only)
      MODE="headless"
      ;;
    -h|--help)
      cat <<'EOF'
Usage: ./scripts/build.sh [OPTION]

Options:
  (default)        Build frontend, standalone servers, and desktop clients
  --server-only    Build standalone servers (vrm-server + vrm-server-ui) and world-toolkit (no bun required)
  --headless-only  Build CLI headless server (vrm-server) and world-toolkit only (no bun/GUI required)
  -h, --help       Show this help message
EOF
      exit 0
      ;;
    *)
      echo "Error: unknown option '$arg' (use --help for usage)" >&2
      exit 1
      ;;
  esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
FRONTEND_DIR="$ROOT_DIR/src/client/desktop/frontend"
BIN_SERVER_DIR="$ROOT_DIR/bin/server"
BIN_CLIENT_DIR="$ROOT_DIR/bin/client"
TOOLKIT_SRC="$ROOT_DIR/tools/world-toolkit"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: go not found in PATH." >&2
  exit 1
fi

if [ "$MODE" = "all" ]; then
  if ! command -v bun >/dev/null 2>&1; then
    echo "Error: bun not found in PATH (use --server-only or --headless-only to build server without bun)." >&2
    exit 1
  fi

  echo "==> Building Desktop frontend..."
  pushd "$FRONTEND_DIR" >/dev/null
  if [ ! -d node_modules ]; then
    bun install --frozen-lockfile
  fi
  bun --bun run build
  popd >/dev/null
fi

mkdir -p "$BIN_SERVER_DIR"
if [ "$MODE" = "all" ]; then
  mkdir -p "$BIN_CLIENT_DIR"
fi

pushd "$ROOT_DIR" >/dev/null
echo "==> Building bin/server/vrm-server (CLI headless)..."
go build -o "$BIN_SERVER_DIR/vrm-server" ./src/server/cmd/headless

if [ "$MODE" = "all" ] || [ "$MODE" = "server" ]; then
  echo "==> Building bin/server/vrm-server-ui (MyGo Native UI)..."
  go build -o "$BIN_SERVER_DIR/vrm-server-ui" ./src/server/cmd/desktop
fi

if [ "$MODE" = "all" ]; then
  echo "==> Building bin/client/vrm-client-desktop (MyGo WebUI)..."
  go build -o "$BIN_CLIENT_DIR/vrm-client-desktop" ./src/client/cmd/desktop

  echo "==> Building bin/client/vrm-bot (Standalone AI Bot WebUI)..."
  go build -o "$BIN_CLIENT_DIR/vrm-bot" ./src/client/cmd/bot
fi
popd >/dev/null

copy_world_toolkit() {
  local dst="$1"
  if [ ! -d "$TOOLKIT_SRC" ]; then
    return 0
  fi
  rm -rf "$dst"
  mkdir -p "$dst"
  tar -C "$TOOLKIT_SRC" \
    --exclude=".venv" \
    --exclude="__pycache__" \
    --exclude=".pytest_cache" \
    --exclude="*.pyc" \
    --exclude="*.pyo" \
    -cf - . | tar -C "$dst" -xf -
}

if [ -d "$TOOLKIT_SRC" ]; then
  TOOLKIT_DST="$BIN_SERVER_DIR/world-toolkit"
  echo "==> Bundling world-toolkit into $TOOLKIT_DST..."
  copy_world_toolkit "$TOOLKIT_DST"
fi

package_macos_app() {
  local bin_path="$1"
  local app_dir="$2"
  local display_name="$3"
  local bundle_id="$4"
  local exe_name="$5"
  local needs_mic="$6"
  local include_toolkit="${7:-false}"

  local contents_dir="$app_dir/Contents"
  local macos_dir="$contents_dir/MacOS"
  local res_dir="$contents_dir/Resources"

  rm -rf "$app_dir"
  mkdir -p "$macos_dir" "$res_dir"
  cp "$bin_path" "$macos_dir/$exe_name"
  chmod +x "$macos_dir/$exe_name"

  local icon_plist=""
  if [ -f "$ROOT_DIR/src/shared/appicon/app_icon.icns" ]; then
    cp "$ROOT_DIR/src/shared/appicon/app_icon.icns" "$res_dir/AppIcon.icns"
    icon_plist=$'\t<key>CFBundleIconFile</key>\n\t<string>AppIcon</string>'
  fi

  if [ "$include_toolkit" = "true" ] && [ -d "$TOOLKIT_SRC" ]; then
    echo "==> Bundling world-toolkit into $res_dir/world-toolkit..."
    copy_world_toolkit "$res_dir/world-toolkit"
  fi

  local mic_plist=""
  local vrm_uti_plist=""
  if [ "$needs_mic" = "true" ]; then
    mic_plist=$(cat <<'EOF'
	<key>NSMicrophoneUsageDescription</key>
	<string>VRMLanServer 需要访问麦克风以进行房间实时语音通话与语音识别。</string>
EOF
)
    vrm_uti_plist=$(cat <<'EOF'
	<key>UTImportedTypeDeclarations</key>
	<array>
		<dict>
			<key>UTTypeIdentifier</key>
			<string>org.vrm.model</string>
			<key>UTTypeDescription</key>
			<string>VRM 3D Avatar Model</string>
			<key>UTTypeConformsTo</key>
			<array>
				<string>public.data</string>
			</array>
			<key>UTTypeTagSpecification</key>
			<dict>
				<key>public.filename-extension</key>
				<array>
					<string>vrm</string>
				</array>
			</dict>
		</dict>
	</array>
EOF
)
  fi

  cat >"$contents_dir/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>$display_name</string>
	<key>CFBundleDisplayName</key>
	<string>$display_name</string>
	<key>CFBundleIdentifier</key>
	<string>$bundle_id</string>
	<key>CFBundleVersion</key>
	<string>1.1.2</string>
	<key>CFBundleShortVersionString</key>
	<string>1.1.2</string>
	<key>CFBundleExecutable</key>
	<string>$exe_name</string>
$icon_plist
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>NSPrincipalClass</key>
	<string>NSApplication</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSSupportsAutomaticGraphicsSwitching</key>
	<true/>
	<key>NSLocalNetworkUsageDescription</key>
	<string>$display_name 需要访问本地网络以发现并连接局域网房间与服务端。</string>
$mic_plist
	<key>NSAppTransportSecurity</key>
	<dict>
		<key>NSAllowsLocalNetworking</key>
		<true/>
	</dict>
$vrm_uti_plist
</dict>
</plist>
EOF

  if command -v codesign >/dev/null 2>&1; then
    codesign --force --deep --sign - "$app_dir"
  fi
}

if [ "$(uname -s)" = "Darwin" ] && [ "$MODE" != "headless" ]; then
  echo "==> Packaging macOS .app bundles..."
  package_macos_app \
    "$BIN_SERVER_DIR/vrm-server-ui" \
    "$BIN_SERVER_DIR/GoXRealmServer.app" \
    "GoXRealm Server" \
    "com.vrmlanserver.server-ui" \
    "vrm-server-ui" \
    "false" \
    "true"

  if [ "$MODE" = "all" ]; then
    package_macos_app \
      "$BIN_CLIENT_DIR/vrm-client-desktop" \
      "$BIN_CLIENT_DIR/VRMLanClient.app" \
      "VRMLanClient" \
      "com.vrmlanserver.client" \
      "vrm-client-desktop" \
      "true" \
      "false"

    package_macos_app \
      "$BIN_CLIENT_DIR/vrm-bot" \
      "$BIN_CLIENT_DIR/VRMLanBot.app" \
      "VRMLanBot" \
      "com.vrmlanserver.bot" \
      "vrm-bot" \
      "true" \
      "false"
  fi
fi

echo "==> Build complete:"
if [ "$MODE" = "all" ]; then
  ls -lh "$BIN_SERVER_DIR" "$BIN_CLIENT_DIR"
else
  ls -lh "$BIN_SERVER_DIR"
fi
