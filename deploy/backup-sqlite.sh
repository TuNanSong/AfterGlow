#!/usr/bin/env bash
set -euo pipefail

# AfterGlow 一致性在线 AEAD 认证加密热备脚本
# 安全设计：
# 1. 口令优先从宿主机独立 0600 文件（AFTERGLOW_BACKUP_PASSPHRASE_FILE，默认 /etc/afterglow-backup.pass 或 deploy/.backup.pass）读取，
#    绝不放入 deploy/.env（不注入长期运行的容器环境），容器模式通过 stdin 传入（不经 docker exec -e 暴露到 ps 参数）
# 2. 容器模式在每次独立的 /data/.backup-tmp-<ts>-<pid> 目录完成一致性热备与 Argon2id+AES-256-GCM AEAD 认证加密
# 3. 拒绝将加密备份写入 Git 仓库目录内；仅在加密、SHA-256 校验与可选异地上传全部成功后，原子写入 .last-backup.json 标记
# 4. 灾备提示：请同时安全备份 /data/afterglow.db.token.key（或固定 AFTERGLOW_TOKEN_ENC_KEY），以便异机恢复后旧一次性链接继续有效

umask 077

check_pass_file_mode() {
  local f="$1"
  local mode=""
  if stat -c '%a' "$f" >/dev/null 2>&1; then
    mode="$(stat -c '%a' "$f")"
  elif stat -f '%Lp' "$f" >/dev/null 2>&1; then
    mode="$(stat -f '%Lp' "$f")"
  fi
  if [ "$mode" != "600" ] && [ "$mode" != "400" ]; then
    echo "✗ 安全拦截：口令文件 ${f} 权限为 ${mode}（必须为 600 或 400），请先执行 chmod 600 ${f}" >&2
    exit 1
  fi
}

PASS_FILE="${AFTERGLOW_BACKUP_PASSPHRASE_FILE:-}"
if [ -z "$PASS_FILE" ]; then
  if [ -f "/etc/afterglow-backup.pass" ]; then
    PASS_FILE="/etc/afterglow-backup.pass"
  elif [ -f "deploy/.backup.pass" ]; then
    PASS_FILE="deploy/.backup.pass"
  fi
fi

PASSPHRASE="${AFTERGLOW_BACKUP_PASSPHRASE:-}"
if [ -z "$PASSPHRASE" ] && [ -n "$PASS_FILE" ] && [ -f "$PASS_FILE" ]; then
  check_pass_file_mode "$PASS_FILE"
  PASSPHRASE="$(tr -d '\r\n' < "$PASS_FILE")"
fi

if [ -z "$PASSPHRASE" ] || [ "${#PASSPHRASE}" -lt 16 ]; then
  echo "✗ 请在宿主机独立 0600 文件（如 /etc/afterglow-backup.pass 或 deploy/.backup.pass）或环境变量 AFTERGLOW_BACKUP_PASSPHRASE 中提供至少 16 位高熵口令。" >&2
  exit 1
fi

CONTAINER="${AFTERGLOW_CONTAINER:-afterglow}"
CUSTOM_DEST="${BACKUP_DIR:-}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/afterglow}"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-14}"
TAG="$(printf '%s' "${BACKUP_TAG:-scheduled}" | tr -cd 'A-Za-z0-9_-')"
TAG="${TAG:-scheduled}"
EXTRA_FLAGS=()
if [ "${ALLOW_UNINITIALIZED_BACKUP:-false}" = "true" ]; then
  EXTRA_FLAGS+=(--allow-uninitialized)
fi

if ! mkdir -p "$BACKUP_DIR" 2>/dev/null; then
  if [ -n "$CUSTOM_DEST" ]; then
    echo "无法创建指定备份目录" >&2
    exit 1
  fi
  FALLBACK_DIR="${HOME}/afterglow-backups"
  echo "⚠ 无法创建 ${BACKUP_DIR}，改用仓库外目录 ${FALLBACK_DIR}（可通过 BACKUP_DIR 自定义）" >&2
  BACKUP_DIR="$FALLBACK_DIR"
  mkdir -p "$BACKUP_DIR"
fi
if [ "${ALLOW_REPO_BACKUP_DIR:-false}" != "true" ] && [ -d ".git" ]; then
  REPO_ABS="$(cd . && pwd -P)"
  BACKUP_ABS="$(cd "$BACKUP_DIR" && pwd -P)"
  case "$BACKUP_ABS" in
    "$REPO_ABS"|"$REPO_ABS"/*)
      echo "✗ 安全拦截：拒绝将备份写入 Git 仓库目录内（${BACKUP_ABS}），请指定仓库外路径（如 /var/backups/afterglow）。" >&2
      exit 1
      ;;
  esac
fi

if [ -L "$BACKUP_DIR" ] || [ "$(cd "$BACKUP_DIR" && pwd -P)" = "/" ]; then
  echo "请使用独立的备份目录" >&2
  exit 1
fi
chmod 700 "$BACKUP_DIR"
TS="$(date -u +%Y%m%dT%H%M%SZ)"
BASE_NAME="afterglow-${TAG}-${TS}"
ENC_FILE="${BACKUP_DIR}/${BASE_NAME}.agbak"
ENC_TMP="${ENC_FILE}.tmp.$$"
SHA_FILE="${BACKUP_DIR}/${BASE_NAME}.agbak.sha256"

DOCKER_CMD="docker"
MODE="local"
case "$CONTAINER" in
  none) ;;
  afterglow|afterglow-*)
    if command -v docker >/dev/null 2>&1; then
      if ! docker version --format '{{.Server.Version}}' >/dev/null 2>&1 && sudo -n docker version --format '{{.Server.Version}}' >/dev/null 2>&1; then
        DOCKER_CMD="sudo -n docker"
      fi
      if [ "$($DOCKER_CMD inspect --type container --format '{{.State.Running}}' "$CONTAINER" 2>/dev/null || true)" = true ]; then
        MODE="docker"
      fi
    fi
    ;;
  *) echo "仅可指定 AfterGlow 实例，本机模式用 AFTERGLOW_CONTAINER=none。" >&2; exit 1 ;;
esac
if [ "$MODE" != "docker" ] && [ "${AFTERGLOW_REQUIRE_CONTAINER:-false}" = "true" ]; then
  echo "指定的 AfterGlow 容器未运行，未备份其他数据库。" >&2
  exit 1
fi
if [ -e "$ENC_FILE" ] || [ -e "$SHA_FILE" ]; then
  echo "本次备份文件已存在，请稍后重试" >&2
  exit 1
fi
if [ "$MODE" = "docker" ]; then
  echo "→ 容器模式：对运行中容器 ${CONTAINER} 执行在线一致性 AEAD 加密热备（口令经 stdin 传入，零 ps 暴露）..."
  CONT_TMP_DIR="/data/.backup-tmp-${TS}-$$"
  CONT_OUT="${CONT_TMP_DIR}/${BASE_NAME}.agbak"
  cleanup_cont() {
    rm -f "$ENC_TMP" >/dev/null 2>&1 || true
    $DOCKER_CMD exec "$CONTAINER" rm -rf "$CONT_TMP_DIR" >/dev/null 2>&1 || true
  }
  trap cleanup_cont EXIT
  printf '%s' "$PASSPHRASE" | $DOCKER_CMD exec -i "$CONTAINER" \
    /usr/local/bin/afterglow --passphrase-stdin ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} --backup-encrypted-to "$CONT_OUT"
  $DOCKER_CMD cp "${CONTAINER}:${CONT_OUT}" "$ENC_TMP"
  chmod 600 "$ENC_TMP"
  mv "$ENC_TMP" "$ENC_FILE"
  cleanup_cont
  trap - EXIT
else
  LOCAL_DB="${AFTERGLOW_DB_PATH:-./data/afterglow.db}"
  LOCAL_BIN="${AFTERGLOW_BIN:-./backend/bin/afterglow}"
  if [ ! -f "$LOCAL_DB" ]; then
    echo "✗ 未找到运行中容器 ${CONTAINER}，且本地数据库 ${LOCAL_DB} 不存在" >&2
    exit 1
  fi
  if [ ! -x "$LOCAL_BIN" ]; then
    echo "✗ 本地二进制 ${LOCAL_BIN} 不存在或不可执行，请先编译 afterglow" >&2
    exit 1
  fi
  echo "→ 本地模式：对 ${LOCAL_DB} 执行在线一致性 AEAD 加密热备..."
  cleanup_local() {
    rm -f "$ENC_TMP" >/dev/null 2>&1 || true
  }
  trap cleanup_local EXIT
  printf '%s' "$PASSPHRASE" | AFTERGLOW_DB_PATH="$LOCAL_DB" \
    "$LOCAL_BIN" --passphrase-stdin ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} --backup-encrypted-to "$ENC_TMP"
  chmod 600 "$ENC_TMP"
  mv "$ENC_TMP" "$ENC_FILE"
  trap - EXIT
fi

chmod 600 "$ENC_FILE"

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$BACKUP_DIR" && sha256sum "$(basename "$ENC_FILE")" > "$(basename "$SHA_FILE")")
  FILE_SHA="$(awk '{print $1}' "$SHA_FILE")"
else
  (cd "$BACKUP_DIR" && shasum -a 256 "$(basename "$ENC_FILE")" > "$(basename "$SHA_FILE")")
  FILE_SHA="$(awk '{print $1}' "$SHA_FILE")"
fi
chmod 600 "$SHA_FILE"
FILE_SIZE="$(wc -c < "$ENC_FILE" | tr -d ' ')"

if [ -n "${BACKUP_UPLOAD_CMD:-}" ]; then
  echo "→ 执行异地上传钩子（仅上传 AEAD 密文）..."
  export BACKUP_ENC_FILE="$ENC_FILE"
  export BACKUP_SHA_FILE="$SHA_FILE"
  bash -c "$BACKUP_UPLOAD_CMD"
  echo "✓ 异地密文上传完成"
fi

CREATED_UTC="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
MARKER_JSON="{\"created_utc\":\"${CREATED_UTC}\",\"encrypted\":true,\"aead\":\"argon2id-aes-256-gcm\",\"tag\":\"${TAG}\",\"file\":\"${BASE_NAME}.agbak\",\"size_bytes\":${FILE_SIZE},\"sha256\":\"${FILE_SHA}\"}"

if [ "$MODE" = "docker" ]; then
  $DOCKER_CMD exec -i "$CONTAINER" sh -c 'cat > /data/.last-backup.json.tmp && chmod 600 /data/.last-backup.json.tmp && mv /data/.last-backup.json.tmp /data/.last-backup.json' <<< "$MARKER_JSON"
else
  MARKER_DIR="$(dirname "${AFTERGLOW_DB_PATH:-./data/afterglow.db}")"
  printf '%s\n' "$MARKER_JSON" > "${MARKER_DIR}/.last-backup.json.tmp"
  chmod 600 "${MARKER_DIR}/.last-backup.json.tmp"
  mv "${MARKER_DIR}/.last-backup.json.tmp" "${MARKER_DIR}/.last-backup.json"
fi

echo "✓ AEAD 认证加密备份完成：${ENC_FILE} (${FILE_SIZE} bytes)"
echo "  SHA-256 清单：${SHA_FILE}"

if [ "${BACKUP_PRUNE:-true}" = "true" ]; then
find "$BACKUP_DIR" -maxdepth 1 -type f \( -name 'afterglow-*.agbak' -o -name 'afterglow-*.agbak.sha256' \) -mtime +"$RETENTION_DAYS" -delete 2>/dev/null || true
echo "✓ 已完成本地保留策略清理（保留 ${RETENTION_DAYS} 天）"
fi
