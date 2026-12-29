#!/usr/bin/env bash
set -euo pipefail

# Hardened zero-quarantine macOS installer for prebuilt AfterGlow Companion.app
# Does NOT require Xcode or an Apple Developer account when run via terminal / AI command.
# Usage:
#   AFTERGLOW_COMPANION_URL="https://.../AfterGlow-Companion-darwin-arm64.tar.gz" \
#   AFTERGLOW_COMPANION_SHA256="<64-hex-sha256>" \
#   bash scripts/install-companion.sh

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "error: AfterGlow Companion is only supported on macOS" >&2
  exit 1
fi

ALLOW_UNVERIFIED=false
for arg in "$@"; do
  case "$arg" in
    --allow-unverified) ALLOW_UNVERIFIED=true ;;
    *)
      echo "Unknown flag: $arg" >&2
      exit 2
      ;;
  esac
done

ARCH="$(uname -m)"
APP_NAME="AfterGlow Companion.app"
DOWNLOAD_URL="${AFTERGLOW_COMPANION_URL:-}"
EXPECTED_SHA256="${AFTERGLOW_COMPANION_SHA256:-}"

if [[ -z "$DOWNLOAD_URL" ]]; then
  echo "error: 请通过 AFTERGLOW_COMPANION_URL 指定预编译压缩包地址（AfterGlow-Companion-darwin-${ARCH}.tar.gz）" >&2
  exit 2
fi

# Strict URL parsing via python3 urllib.parse (blocks http://localhost.evil.com, userinfo, non-https schemes)
URL_CHECK="$(python3 - "$DOWNLOAD_URL" <<'PY'
import sys, urllib.parse
u = urllib.parse.urlparse(sys.argv[1].strip())
if u.username or u.password or not u.hostname:
    sys.exit(1)
host = u.hostname.lower()
if u.scheme == "https":
    print("https")
elif u.scheme == "http" and host in ("localhost", "127.0.0.1", "::1"):
    print("loopback")
else:
    sys.exit(1)
PY
)" || {
  echo "error: 下载地址必须为严格合法的 HTTPS（或本机 localhost / 127.0.0.1），且不得含用户名密码" >&2
  exit 2
}

# Normalize expected SHA-256 (accepts raw 64-hex or shasum output line)
EXPECTED_SHA256="$(printf '%s' "$EXPECTED_SHA256" | awk '{print tolower($1)}')"
if [[ -z "$EXPECTED_SHA256" ]]; then
  if ! $ALLOW_UNVERIFIED; then
    echo "error: 安全要求必须提供 AFTERGLOW_COMPANION_SHA256 校验值（仅本机开发测试可附加 --allow-unverified）" >&2
    exit 2
  fi
  echo "⚠ 警告：已显式跳过 SHA-256 完整性校验（仅限本机开发测试）"
elif [[ ! "$EXPECTED_SHA256" =~ ^[0-9a-f]{64}$ ]]; then
  echo "error: AFTERGLOW_COMPANION_SHA256 必须是 64 位十六进制 SHA-256 摘要" >&2
  exit 2
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
ARCHIVE="$TMP_DIR/companion.tar.gz"

echo "==> 1/4 正在下载 AfterGlow Companion (${ARCH})..."
if [[ "$URL_CHECK" == "https" ]]; then
  curl -fsSL --proto '=https' --proto-redir '=https' --max-redirs 5 --max-filesize 209715200 "$DOWNLOAD_URL" -o "$ARCHIVE"
else
  curl -fsSL --proto '=http,https' --proto-redir '=http,https' --max-redirs 3 --max-filesize 209715200 "$DOWNLOAD_URL" -o "$ARCHIVE"
fi

if [[ -n "$EXPECTED_SHA256" ]]; then
  ACTUAL_SHA256="$(shasum -a 256 "$ARCHIVE" | awk '{print tolower($1)}')"
  if [[ "$ACTUAL_SHA256" != "$EXPECTED_SHA256" ]]; then
    echo "error: SHA-256 校验失败！期望=$EXPECTED_SHA256 实际=$ACTUAL_SHA256" >&2
    exit 1
  fi
  echo "✓ SHA-256 完整性校验通过"
fi

echo "==> 2/4 正在审计压缩包成员（防路径穿越与符号链接攻击）..."
python3 - "$ARCHIVE" "$APP_NAME" <<'PY'
import sys, tarfile, posixpath
archive_path, app_name = sys.argv[1], sys.argv[2]
with tarfile.open(archive_path, "r:gz") as tf:
    members = tf.getmembers()
    if not members or len(members) > 512:
        sys.exit("invalid archive member count")
    for m in members:
        name = m.name
        if name.startswith("/") or name.startswith("\\") or ".." in name.split("/"):
            sys.exit(f"unsafe archive path: {name}")
        norm = posixpath.normpath(name)
        if norm != app_name and not norm.startswith(app_name + "/"):
            sys.exit(f"unexpected top-level entry: {name}")
        if m.issym() or m.islnk() or m.isdev() or m.isfifo():
            sys.exit(f"disallowed special/link entry in archive: {name}")
PY

echo "==> 3/4 正在安全解压并校验应用签名..."
EXTRACT_DIR="$TMP_DIR/extracted"
mkdir -p "$EXTRACT_DIR"
tar --no-same-owner -xzf "$ARCHIVE" -C "$EXTRACT_DIR"

SRC_APP="$EXTRACT_DIR/$APP_NAME"
if [[ ! -d "$SRC_APP" || -L "$SRC_APP" ]]; then
  echo "error: 解压后未找到合法的 $APP_NAME 目录" >&2
  exit 1
fi
codesign --verify --deep --strict "$SRC_APP"

echo "==> 4/4 正在原子替换安装..."
TARGET_DIR="/Applications"
if [[ ! -w "$TARGET_DIR" ]]; then
  TARGET_DIR="$HOME/Applications"
  mkdir -p "$TARGET_DIR"
fi
TARGET_APP="$TARGET_DIR/$APP_NAME"
STAGED_APP="$TARGET_DIR/.AfterGlowCompanion.staging.$$.app"
BACKUP_APP="$TARGET_DIR/.AfterGlowCompanion.backup.$$.app"

pkill -f "AfterGlow Companion.app/Contents/MacOS/AfterGlowCompanion" >/dev/null 2>&1 || true
rm -rf "$STAGED_APP" "$BACKUP_APP"
ditto "$SRC_APP" "$STAGED_APP"
xattr -dr com.apple.quarantine "$STAGED_APP" 2>/dev/null || true

if [[ -e "$TARGET_APP" ]]; then
  mv "$TARGET_APP" "$BACKUP_APP"
fi
if mv "$STAGED_APP" "$TARGET_APP"; then
  rm -rf "$BACKUP_APP"
else
  [[ -e "$BACKUP_APP" ]] && mv "$BACKUP_APP" "$TARGET_APP" || true
  rm -rf "$STAGED_APP"
  exit 1
fi

echo "✓ 已安装至 $TARGET_APP"
open "$TARGET_APP"
