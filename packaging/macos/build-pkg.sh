#!/usr/bin/env bash
# Build (and optionally sign & notarize) a zero-terminal macOS .pkg installer for Nektar.
# Usage:
#   VERSION=0.8.0 BIN_PATH=dist/nektar OUT_PKG=nektar-macos.pkg ./packaging/macos/build-pkg.sh
set -euo pipefail

VERSION="${VERSION:-0.8.0}"
BIN_PATH="${BIN_PATH:-dist/nektar}"
OUT_PKG="${OUT_PKG:-nektar-${VERSION}-macos.pkg}"
IDENTIFIER="run.nektar.cli"

if [ ! -f "$BIN_PATH" ]; then
  echo "ERROR: binary not found at $BIN_PATH" >&2
  exit 1
fi

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

PAYLOAD_DIR="$WORK_DIR/payload/usr/local/bin"
SCRIPTS_DIR="$WORK_DIR/scripts"
mkdir -p "$PAYLOAD_DIR" "$SCRIPTS_DIR"

cp "$BIN_PATH" "$PAYLOAD_DIR/nektar"
chmod 755 "$PAYLOAD_DIR/nektar"

if [ -n "${APPLE_DEVELOPER_ID_APP:-}" ]; then
  codesign --force --options runtime --timestamp --sign "$APPLE_DEVELOPER_ID_APP" "$PAYLOAD_DIR/nektar"
fi

cat > "$SCRIPTS_DIR/postinstall" <<'EOF'
#!/bin/sh
set -eu

CONSOLE_USER="$(stat -f '%Su' /dev/console 2>/dev/null || true)"
if [ -n "$CONSOLE_USER" ] && [ "$CONSOLE_USER" != "root" ] && [ "$CONSOLE_USER" != "loginwindow" ]; then
  CONSOLE_UID="$(id -u "$CONSOLE_USER" 2>/dev/null || true)"
  if [ -n "$CONSOLE_UID" ]; then
    launchctl asuser "$CONSOLE_UID" sudo -u "$CONSOLE_USER" -H /usr/local/bin/nektar up --install-service >/dev/null 2>&1 || true
  fi
fi
exit 0
EOF
chmod 755 "$SCRIPTS_DIR/postinstall"

UNSIGNED_PKG="$WORK_DIR/nektar-component.pkg"
pkgbuild \
  --root "$WORK_DIR/payload" \
  --scripts "$SCRIPTS_DIR" \
  --identifier "$IDENTIFIER" \
  --version "$VERSION" \
  --install-location "/" \
  "$UNSIGNED_PKG"

if [ -n "${APPLE_DEVELOPER_ID_INSTALLER:-}" ]; then
  productbuild \
    --package "$UNSIGNED_PKG" \
    --sign "$APPLE_DEVELOPER_ID_INSTALLER" \
    --timestamp \
    "$OUT_PKG"
  if [ -n "${APPLE_NOTARY_PROFILE:-}" ]; then
    xcrun notarytool submit "$OUT_PKG" --keychain-profile "$APPLE_NOTARY_PROFILE" --wait
    xcrun stapler staple "$OUT_PKG"
  fi
else
  productbuild \
    --package "$UNSIGNED_PKG" \
    "$OUT_PKG"
fi

echo "Built macOS installer package: $OUT_PKG (v${VERSION})"
