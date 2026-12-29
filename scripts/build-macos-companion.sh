#!/usr/bin/env bash
set -euo pipefail

# Signing instructions: https://developer.apple.com/documentation/xcode/creating-distribution-signed-code-for-the-mac/
# Notarization is intentionally separate. This script never submits an app to Apple.
usage() {
  cat <<'USAGE'
Usage: bash scripts/build-macos-companion.sh [--package] [--install] [--developer-id]
  Default           Build and verify an ad-hoc signed app for local testing.
  --package         Also create a .tar.gz (local) or .zip (Developer ID) and a portable SHA-256 sidecar.
  --install         Install the newly built app after verification. Quit the existing app first.
  --developer-id    Use AFTERGLOW_DEVELOPER_ID (full Developer ID Application certificate name),
                    Hardened Runtime and the Apple timestamp service. Does not notarize or publish.
USAGE
}

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APP_NAME="AfterGlow Companion.app"
OUT_DIR="$ROOT_DIR/release"
SWIFT_PKG="$ROOT_DIR/macos/AfterGlowCompanion"
ARCH="$(uname -m)"

DO_INSTALL=false
DO_PACKAGE=false
DEVELOPER_ID=false
for arg in "$@"; do
  case "$arg" in
    --install) DO_INSTALL=true ;;
    --package) DO_PACKAGE=true ;;
    --developer-id) DEVELOPER_ID=true ;;
    --help|-h) usage; exit 0 ;;
    *) echo "Unknown flag: $arg" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ "$(uname -s)" != Darwin ]] || ! command -v codesign >/dev/null 2>&1; then
  echo "error: macOS with codesign is required" >&2
  exit 1
fi

SIGN_ARGS=(--force --sign -)
if $DEVELOPER_ID; then
  if [[ "${AFTERGLOW_DEVELOPER_ID:-}" != "Developer ID Application: "?* ]]; then
    echo "error: --developer-id requires the full Developer ID Application certificate name in AFTERGLOW_DEVELOPER_ID" >&2
    exit 2
  fi
  SIGN_ARGS=(--force --sign "$AFTERGLOW_DEVELOPER_ID" --timestamp --options runtime)
fi

NOTICES="$ROOT_DIR/docs/licenses/Go-NOTICES.txt"
if [[ ! -s "$NOTICES" ]]; then
  echo "warning: docs/licenses/Go-NOTICES.txt missing. Do not distribute this build." >&2
  if $DEVELOPER_ID; then exit 1; fi
fi

echo "==> 1/4 Building Go companion and MCP helpers..."
mkdir -p "$ROOT_DIR/backend/bin" "$OUT_DIR"
(
  cd "$ROOT_DIR/backend"
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow-companion ./cmd/afterglow-companion
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow-mcp ./cmd/afterglow-mcp
)

echo "==> 2/4 Building the SwiftUI menu bar app..."
(
  cd "$SWIFT_PKG"
  swift build -c release
)
SWIFT_BIN_DIR="$(cd "$SWIFT_PKG" && swift build -c release --show-bin-path)"

echo "==> 3/4 Assembling $APP_NAME..."
# Keep the previous working build intact through every compile and signing operation.
# Build and check the archive outside folders managed by a sync provider.
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/afterglow-companion.XXXXXXXX")"
APP_DIR="$STAGE/$APP_NAME"
cleanup_stage() {
  if [[ -e "$STAGE/previous.app" ]]; then
    echo "Previous build retained at $STAGE/previous.app" >&2
  else
    rm -rf "$STAGE"
  fi
}
trap cleanup_stage EXIT

mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Helpers" "$APP_DIR/Contents/Resources"
cp "$SWIFT_PKG/Resources/Info.plist" "$APP_DIR/Contents/Info.plist"
for resource in AppIcon.icns Fraunces-SemiBold.ttf Fraunces-OFL.txt; do
  cp "$SWIFT_PKG/Resources/$resource" "$APP_DIR/Contents/Resources/"
done
cp "$ROOT_DIR/LICENSE" "$APP_DIR/Contents/Resources/LICENSE.txt"
if [[ -s "$NOTICES" ]]; then cp "$NOTICES" "$APP_DIR/Contents/Resources/"; fi
printf 'APPL????' > "$APP_DIR/Contents/PkgInfo"

# Leave the Xcode build untouched. Discard debug paths before signing the package.
APP_EXECUTABLE="$SWIFT_BIN_DIR/AfterGlowCompanion"
if $DO_PACKAGE; then
  /usr/bin/strip -S -o "$STAGE/AfterGlowCompanion" "$APP_EXECUTABLE"
  APP_EXECUTABLE="$STAGE/AfterGlowCompanion"
fi
install -m 755 "$APP_EXECUTABLE" "$APP_DIR/Contents/MacOS/AfterGlowCompanion"
for helper in afterglow-companion afterglow-mcp; do
  install -m 755 "$ROOT_DIR/backend/bin/$helper" "$APP_DIR/Contents/Helpers/$helper"
done

# The shell wrapper is a sealed resource. Keep the existing Helpers path for the Go tools.
cat > "$APP_DIR/Contents/Resources/afterglow-reminders" <<'WRAPPER'
#!/bin/sh
set -eu
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
exec "$SCRIPT_DIR/../MacOS/AfterGlowCompanion" --reminders-cli "$@"
WRAPPER
chmod 755 "$APP_DIR/Contents/Resources/afterglow-reminders"
ln -s ../Resources/afterglow-reminders "$APP_DIR/Contents/Helpers/afterglow-reminders"

echo "==> 4/4 Signing helpers first and verifying the complete bundle..."
for helper in afterglow-companion afterglow-mcp; do
  codesign "${SIGN_ARGS[@]}" --identifier "io.afterglow.$helper" "$APP_DIR/Contents/Helpers/$helper"
  codesign --verify --strict "$APP_DIR/Contents/Helpers/$helper"
done
codesign "${SIGN_ARGS[@]}" "$APP_DIR"
codesign --verify --deep --strict "$APP_DIR"
if $DEVELOPER_ID; then
  for file in "$APP_DIR" "$APP_DIR/Contents/Helpers/afterglow-companion" "$APP_DIR/Contents/Helpers/afterglow-mcp"; do
    details="$(codesign --display --verbose=4 "$file" 2>&1)"
    if ! grep -q '^Authority=Developer ID Application: ' <<<"$details" ||
       ! grep -q '^Timestamp=' <<<"$details" || ! grep -q 'flags=.*runtime' <<<"$details"; then
      echo "error: expected Developer ID signature, secure timestamp and Hardened Runtime on $file" >&2
      exit 1
    fi
  done
  echo "Developer ID signatures verified. Notarization and Gatekeeper testing are still required."
else
  echo "Ad-hoc signature verified. This is a local test build, not a notarized distribution."
fi

if $DO_PACKAGE; then
  if $DEVELOPER_ID; then
    NAME="AfterGlow-Companion-darwin-${ARCH}-for-notarization.zip"
    ditto -c -k --keepParent --sequesterRsrc "$APP_DIR" "$STAGE/$NAME"
  else
    NAME="AfterGlow-Companion-darwin-${ARCH}.tar.gz"
    COPYFILE_DISABLE=1 tar --uid 0 --gid 0 --uname root --gname wheel -C "$STAGE" -czf "$STAGE/$NAME" "$APP_NAME"
  fi
  # Verify what a recipient extracts and keep the digest independent of this Mac's file paths.
  mkdir "$STAGE/extracted"
  if $DEVELOPER_ID; then
    ditto -x -k "$STAGE/$NAME" "$STAGE/extracted"
  else
    tar -C "$STAGE/extracted" -xzf "$STAGE/$NAME"
  fi
  codesign --verify --deep --strict "$STAGE/extracted/$APP_NAME"
  test -x "$STAGE/extracted/$APP_NAME/Contents/Helpers/afterglow-reminders"
  (cd "$STAGE" && shasum -a 256 "$NAME" > "$NAME.sha256")
  mv "$STAGE/$NAME" "$STAGE/$NAME.sha256" "$OUT_DIR/"
  (cd "$OUT_DIR" && shasum -a 256 -c "$NAME.sha256")
  echo "Packaged: $OUT_DIR/$NAME"
fi

if [[ -e "$OUT_DIR/$APP_NAME" ]]; then mv "$OUT_DIR/$APP_NAME" "$STAGE/previous.app"; fi
if ! mv "$APP_DIR" "$OUT_DIR/$APP_NAME"; then
  if [[ -e "$STAGE/previous.app" ]]; then mv "$STAGE/previous.app" "$OUT_DIR/$APP_NAME"; fi
  exit 1
fi
if [[ -e "$STAGE/previous.app" ]]; then rm -rf "$STAGE/previous.app"; fi
APP_DIR="$OUT_DIR/$APP_NAME"
echo "Built: $APP_DIR"

if $DO_INSTALL; then
  TARGET_DIR="/Applications"
  if [[ ! -w "$TARGET_DIR" ]]; then
    TARGET_DIR="$HOME/Applications"
    mkdir -p "$TARGET_DIR"
  fi
  TARGET_APP="$TARGET_DIR/$APP_NAME"
  if pgrep -f '/AfterGlow Companion[.]app/Contents/MacOS/AfterGlowCompanion($| )' >/dev/null; then
    echo "Quit AfterGlow Companion from the menu bar before replacing it." >&2
    exit 1
  fi
  INSTALL_STAGE="$(mktemp -d "$TARGET_DIR/.AfterGlowCompanion.XXXXXX")"
  STAGED_APP="$INSTALL_STAGE/$APP_NAME"
  BACKUP_APP="$INSTALL_STAGE/previous.app"
  ditto "$APP_DIR" "$STAGED_APP"
  codesign --verify --deep --strict "$STAGED_APP"
  if [[ -e "$TARGET_APP" ]]; then mv "$TARGET_APP" "$BACKUP_APP"; fi
  if ! mv "$STAGED_APP" "$TARGET_APP"; then
    if [[ -e "$BACKUP_APP" ]]; then mv "$BACKUP_APP" "$TARGET_APP"; fi
    exit 1
  fi
  if ! codesign --verify --deep --strict "$TARGET_APP"; then
    mv "$TARGET_APP" "$STAGED_APP"
    if [[ -e "$BACKUP_APP" ]]; then mv "$BACKUP_APP" "$TARGET_APP"; fi
    echo "Installation verification failed. Check $INSTALL_STAGE." >&2
    exit 1
  fi
  rm -rf "$INSTALL_STAGE"
  /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$TARGET_APP" >/dev/null 2>&1 || true
  echo "Installed and verified: $TARGET_APP"
fi
