#!/usr/bin/env bash
set -euo pipefail

# AfterGlow 干净环境 AEAD 备份恢复演练脚本
# 流程：
# 1. 强制校验 .agbak.sha256（缺失或校验不通过立即终止，fail-closed）
# 2. 校验独立口令文件权限（必须 0600/0400）
# 3. 在最小权限隔离环境中执行 Argon2id + AES-256-GCM AEAD 认证解密（容器分支 --network none --cap-drop ALL --read-only）
# 4. 执行真只读（mode=ro / query_only=1）SQLite 完整性、schema 版本、非空初始化状态与审计链全链验真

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

ENC_FILE="${1:-}"
if [ -z "$ENC_FILE" ] || [ ! -f "$ENC_FILE" ]; then
  echo "用法：bash deploy/restore-drill.sh <AEAD加密备份文件.agbak>" >&2
  exit 1
fi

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
  echo "✗ 请通过宿主机独立 0600 文件或环境变量 AFTERGLOW_BACKUP_PASSPHRASE 提供至少 16 位解密口令" >&2
  exit 1
fi

SHA_FILE="${ENC_FILE}.sha256"
if [ ! -f "$SHA_FILE" ]; then
  echo "✗ 缺少 SHA-256 校验清单文件：${SHA_FILE}（拒绝跳过完整性校验）" >&2
  exit 1
fi

echo "→ 强制校验 SHA-256 完整性..."
EXPECTED_SHA="$(awk 'NR==1{print $1}' "$SHA_FILE")"
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL_SHA="$(sha256sum < "$ENC_FILE" | awk '{print $1}')"
else
  ACTUAL_SHA="$(shasum -a 256 < "$ENC_FILE" | awk '{print $1}')"
fi
if ! [[ "$EXPECTED_SHA" =~ ^[0-9a-f]{64}$ ]] || [ "$EXPECTED_SHA" != "$ACTUAL_SHA" ]; then
  echo "备份内容与校验清单不符，已停止。" >&2
  exit 1
fi

EXTRA_FLAGS=()
if [ "${ALLOW_UNINITIALIZED_BACKUP:-false}" = "true" ]; then
  EXTRA_FLAGS+=(--allow-uninitialized)
fi

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT
chmod 700 "$TMP_DIR"

RESTORED_DB="${TMP_DIR}/afterglow.db"
LOCAL_BIN="${AFTERGLOW_BIN:-./backend/bin/afterglow}"
IMAGE="${AFTERGLOW_IMAGE:-afterglow:local}"

DOCKER_CMD="docker"
if [ ! -x "$LOCAL_BIN" ] && command -v docker >/dev/null 2>&1; then
  if ! docker version --format '{{.Server.Version}}' >/dev/null 2>&1 && sudo -n docker version --format '{{.Server.Version}}' >/dev/null 2>&1; then
    DOCKER_CMD="sudo -n docker"
  fi
fi

if [ -x "$LOCAL_BIN" ]; then
  echo "→ 使用本机 afterglow 执行 AEAD 认证解密（严格 0600 权限）..."
  printf '%s' "$PASSPHRASE" | "$LOCAL_BIN" --passphrase-stdin --decrypt-backup "$ENC_FILE" --out "$RESTORED_DB"
  chmod 600 "$RESTORED_DB"
  echo "→ 运行真只读 SQLite 完整性、Schema 与审计链全链验真..."
  VERIFY_OUT="$("$LOCAL_BIN" ${EXTRA_FLAGS[@]+"${EXTRA_FLAGS[@]}"} --verify-db "$RESTORED_DB")"
  echo "  验真结果：${VERIFY_OUT}"
elif command -v docker >/dev/null 2>&1 && $DOCKER_CMD image inspect "$IMAGE" >/dev/null 2>&1; then
  echo "→ 在隔离容器（UID 10001、无网络、drop ALL、stdin 流式传入密文）中执行 AEAD 解密与真只读验真..."
  FLAG_STR=""
  if [ "${ALLOW_UNINITIALIZED_BACKUP:-false}" = "true" ]; then
    FLAG_STR="--allow-uninitialized"
  fi
  # Pass the secret on stdin, never through Docker's configuration or argv.
  VERIFY_OUT="$( { printf '%s\n' "$PASSPHRASE"; cat "$ENC_FILE"; } | $DOCKER_CMD run --rm -i --read-only \
    --network none \
    --cap-drop ALL \
    --security-opt no-new-privileges:true \
    --tmpfs /tmp:noexec,nosuid,size=256m \
    --pids-limit 32 --cpus 0.5 --memory 512m \
    --entrypoint /bin/sh \
    "$IMAGE" -c 'set -eu
      IFS= read -r AFTERGLOW_BACKUP_PASSPHRASE
      export AFTERGLOW_BACKUP_PASSPHRASE
      /usr/local/bin/afterglow --decrypt-backup - --out /tmp/drill.db >/dev/null
      unset AFTERGLOW_BACKUP_PASSPHRASE
      /usr/local/bin/afterglow ${1:+"$1"} --verify-db /tmp/drill.db' sh "$FLAG_STR")"
  echo "  验真结果：${VERIFY_OUT}"
else
  echo "✗ 未找到可执行文件 ${LOCAL_BIN} 或容器镜像 ${IMAGE}，无法执行恢复演练" >&2
  exit 1
fi

echo "✓ 干净环境 AEAD 恢复演练全部通过！备份文件可可靠还原且未修改源数据。"
