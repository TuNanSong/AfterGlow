#!/usr/bin/env bash
set -euo pipefail
umask 077

# AfterGlow 云服务器一键部署脚本（腾讯云轻量应用服务器 / CVM / 任意 Linux VPS，Docker + Caddy 自动 HTTPS）
# 建议在仓库根目录下运行：bash deploy/tencent-cloud-deploy.sh

if [ ! -f "deploy/docker-compose.yml" ]; then
  echo "请在 AfterGlow 仓库根目录下运行本脚本（未找到 deploy/docker-compose.yml）" >&2
  exit 1
fi

if [ ! -f "deploy/.env" ] || [ -L "deploy/.env" ]; then
  echo "未找到 deploy/.env，请先在 AfterGlow 控制台「服务器部署」页生成或复制 deploy/.env.example" >&2
  exit 1
fi

if ! chmod 600 deploy/.env 2>/dev/null && ! sudo -n chmod 600 deploy/.env 2>/dev/null; then
  echo "✗ 无法收紧 deploy/.env 权限至 0600，已中止部署以防 SMTP 凭据泄露，请先手动执行 chmod 600 deploy/.env" >&2
  exit 1
fi

# 安全提取 .env 中的值，不执行 shell source（避免 AFTERGLOW_SMTP_FROM 含 < > 时语法报错）
read_env_var() {
  local key="$1"
  grep -E "^[[:space:]]*${key}=" deploy/.env 2>/dev/null \
    | tail -n 1 \
    | cut -d= -f2- \
    | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"
}

AFTERGLOW_DOMAIN="$(read_env_var AFTERGLOW_DOMAIN || true)"
AFTERGLOW_HOST_PORT="$(read_env_var AFTERGLOW_HOST_PORT || true)"
AFTERGLOW_TRUST_PROXY="$(read_env_var AFTERGLOW_TRUST_PROXY || true)"
AFTERGLOW_SMTP_HOST="$(read_env_var AFTERGLOW_SMTP_HOST || true)"
AFTERGLOW_SMTP_USER="$(read_env_var AFTERGLOW_SMTP_USER || true)"
AFTERGLOW_SMTP_PASS="$(read_env_var AFTERGLOW_SMTP_PASS || true)"
AFTERGLOW_SMTP_FROM="$(read_env_var AFTERGLOW_SMTP_FROM || true)"

# 严禁将备份口令放在 deploy/.env（会被 compose env_file 注入长期容器）；必须使用独立宿主机 0600 文件
if grep -Eq "^[[:space:]]*AFTERGLOW_BACKUP_PASSPHRASE=" deploy/.env 2>/dev/null; then
  echo "✗ 安全拦截：检测到 AFTERGLOW_BACKUP_PASSPHRASE 写在 deploy/.env 中。请移至宿主机独立 0600 文件（/etc/afterglow-backup.pass 或 deploy/.backup.pass），避免注入运行中容器。" >&2
  exit 1
fi

# 严格校验域名格式（符合 RFC 1035 标签规则，禁止 ..、前导/尾随 - 或空白注入 Caddyfile）
if [ -n "${AFTERGLOW_DOMAIN:-}" ] && [[ ! "$AFTERGLOW_DOMAIN" =~ ^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}$ ]]; then
  echo "✗ AFTERGLOW_DOMAIN 格式非法（${AFTERGLOW_DOMAIN}），请填写合法域名（不含协议与斜杠）" >&2
  exit 1
fi

# 生产环境强制校验 SMTP 必填与防占位符（避免启动后 crash-loop 或死后无法发信）
if [ -z "${AFTERGLOW_SMTP_HOST:-}" ] || [ -z "${AFTERGLOW_SMTP_USER:-}" ] || [ -z "${AFTERGLOW_SMTP_PASS:-}" ] || [ -z "${AFTERGLOW_SMTP_FROM:-}" ]; then
  echo "✗ deploy/.env 缺少必填的 SMTP 发信配置（AFTERGLOW_SMTP_HOST / AFTERGLOW_SMTP_USER / AFTERGLOW_SMTP_PASS / AFTERGLOW_SMTP_FROM）。" >&2
  exit 1
fi
if [[ "${AFTERGLOW_SMTP_HOST:-}" == *"example.com"* ]] || [[ "${AFTERGLOW_SMTP_FROM:-}" == *"example.com"* ]] || [[ "${AFTERGLOW_SMTP_PASS:-}" == *"replace-with"* ]]; then
  echo "✗ 检测到 deploy/.env 中仍包含模板占位符（example.com / replace-with），请填写真实 SMTP 配置后再部署。" >&2
  exit 1
fi


fail() { printf '%s\n' "$*" >&2; exit 1; }
command -v docker >/dev/null || fail "请先安装 Docker Engine 与 Compose v2 插件。"
command -v curl >/dev/null || fail "缺少 curl，无法完成就绪检查。"
if grep -Eiq '^[[:space:]]*(AFTERGLOW_ALLOW_MOCK_SMTP|AFTERGLOW_DEBUG_WORKBENCH)=[[:space:]]*[^fF0]' deploy/.env; then
  fail "生产配置不可启用模拟邮箱或调试工作台。"
fi

AFTERGLOW_HOST_PORT="${AFTERGLOW_HOST_PORT:-8080}"
[[ "$AFTERGLOW_HOST_PORT" =~ ^[1-9][0-9]{0,4}$ ]] && (( AFTERGLOW_HOST_PORT <= 65535 )) || fail "请核对回环端口。"
PUBLIC="$(read_env_var AFTERGLOW_PUBLIC_BASE_URL || true)"
PUBLIC="${PUBLIC%/}"
if [ -n "$PUBLIC" ] && ! [[ "$PUBLIC" =~ ^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]]; then
  fail "请填写 HTTPS 站点根地址，不带路径。"
fi
if [ -n "$AFTERGLOW_DOMAIN" ] && [ -n "$PUBLIC" ] && [ "$PUBLIC" != "https://$AFTERGLOW_DOMAIN" ]; then
  fail "自动 HTTPS 的域名与公开地址不一致。"
fi
DOCKER=(docker)
if ! docker version --format '{{.Server.Version}}' >/dev/null 2>&1; then
  sudo -n docker version --format '{{.Server.Version}}' >/dev/null 2>&1 || fail "当前用户无法使用 Docker 服务。"
  DOCKER=(sudo -n docker)
fi
dock() { "${DOCKER[@]}" "$@"; }
dock compose version >/dev/null 2>&1 || fail "需要 Docker Compose v2 插件。"
FILES=(-f deploy/docker-compose.yml)
if [ -n "$AFTERGLOW_DOMAIN" ]; then
  FILES+=(-f deploy/docker-compose.caddy.yml)
  BASE="https://$AFTERGLOW_DOMAIN"
else
  BASE="http://127.0.0.1:$AFTERGLOW_HOST_PORT"
fi
# Compose interpolation must use .env even if the operator has a different
# project, domain or port set in the shell. Do not print resolved secrets.
compose() {
  env -u AFTERGLOW_HOST_PORT -u AFTERGLOW_DOMAIN -u COMPOSE_PROFILES -u COMPOSE_FILE -u COMPOSE_PROJECT_NAME \
    "${DOCKER[@]}" compose -p afterglow --env-file deploy/.env "${FILES[@]}" "$@"
}
compose config --quiet || fail "Compose 配置校验失败。"

# Inspect only the exact AfterGlow target. A stopped container, orphaned
# volume or old native DB needs a deliberate restore, never a blank install.
old="$(dock container ls -aq --filter 'name=^/afterglow$')"
if [ -n "$old" ]; then
  meta="$(dock inspect --type container --format '{{.State.Running}}|{{index .Config.Labels "com.docker.compose.project"}}|{{index .Config.Labels "com.docker.compose.service"}}|{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' afterglow)"
  [ "$meta" = "true|afterglow|afterglow|afterglow_afterglow_data" ] || fail "现有实例已停止或数据卷不匹配，请核对后再升级。"
  if [ -z "$AFTERGLOW_DOMAIN" ] && [ -n "$(dock container ls -aq --filter 'name=^/afterglow-caddy$')" ]; then
    fail "现有 AfterGlow 使用独立 Caddy，请保留现有代理配置。"
  fi
  echo "升级前备份 AfterGlow 数据卷"
  AFTERGLOW_CONTAINER=afterglow AFTERGLOW_REQUIRE_CONTAINER=true BACKUP_PRUNE=false BACKUP_TAG=pre-upgrade bash deploy/backup-sqlite.sh
  oldimage="$(dock inspect --type container --format '{{.Image}}' afterglow)"
  rollback="afterglow:rollback-$(date -u +%Y%m%dT%H%M%SZ)"
  dock image tag "$oldimage" "$rollback"
  echo "已保留原镜像 $rollback"
else
  [ -z "$(dock volume ls -q --filter 'name=^afterglow_afterglow_data$')" ] || fail "发现已有数据卷，请先核对原部署与备份。"
  [ ! -e data/afterglow.db ] && [ ! -e backend/data/afterglow.db ] || fail "检测到原生数据库，请先迁移数据库及同目录令牌密钥。"
fi

version="$(awk -F= '/^ARG VERSION=/{print $2;exit}' deploy/Dockerfile)"
[ -n "$version" ] || fail "镜像缺少版本号。"
compose build afterglow
compose up -d --no-deps --no-build --pull never afterglow
if [ -n "$AFTERGLOW_DOMAIN" ]; then
  compose up -d --no-deps caddy
fi

# Reject 3xx, generic HTML error pages, older instances and mismatched proxies.
probe() {
  local code
  code="$(curl -sS --max-time 4 -o "$checkfile" -w '%{http_code}' "$1")" || return 1
  [ "$code" = 200 ] && grep -Fq "$2" "$checkfile"
}
ready() {
  probe "$1/healthz" '"status":"alive"' &&
  probe "$1/readyz" '"ready":true' &&
  probe "$1/api/v1/system/bootstrap" "\"version\":\"$version\"" &&
  probe "$1/practice" '/assets/practice-'
}
checkfile="$(mktemp)"
trap 'rm -f "$checkfile"' EXIT
for attempt in {1..20}; do
  if ready "$BASE" && { [ -z "$PUBLIC" ] || [ "$PUBLIC" = "$BASE" ] || ready "$PUBLIC"; }; then
    echo "AfterGlow $version 版本、样信与就绪检查通过 ${PUBLIC:-$BASE}"
    echo "首次开通请使用自设开通码。未设置时，仅由管理员在受保护的启动日志查看随机码。"
    exit 0
  fi
  sleep 3
done
fail "未通过完整就绪检查。请检查域名、HTTPS、代理和 AfterGlow 状态。保留原数据卷及备份。"
