#!/usr/bin/env bash
# Exercise the upgrade guardrails in a disposable tree. No network or Docker daemon.
set -euo pipefail
umask 077
BASE="$(cd "$(dirname "$0")/.." && pwd)"
TESTROOT="$(mktemp -d)"
trap 'rm -rf "$TESTROOT"' EXIT
mkdir -p "$TESTROOT"/{bin,deploy}
cp "$BASE"/deploy/{tencent-cloud-deploy.sh,Dockerfile,docker-compose*.yml} "$TESTROOT/deploy/"
cd "$TESTROOT"
export PATH="$TESTROOT/bin:/usr/bin:/bin"
cat > deploy/.env <<'ENV'
AFTERGLOW_HOST_PORT=8088
AFTERGLOW_TRUST_PROXY=true
AFTERGLOW_SMTP_HOST=local.invalid
AFTERGLOW_SMTP_USER=owner
AFTERGLOW_SMTP_PASS=fake-for-test-only
AFTERGLOW_SMTP_FROM=owner@local.invalid
ENV
cat > bin/docker <<'FAKE'
#!/usr/bin/env bash
set -eu
echo "$*" >> actions
case "$*" in
  "version "*|"compose version") exit 0;;
  "container ls -aq --filter name=^/afterglow$") if [[ "$SCENARIO" = existing* ]];then echo 'afterglow-fixture'; fi;;
  "container ls -aq --filter name=^/afterglow-caddy$") if [[ "$SCENARIO" = existing-proxy ]];then echo 'caddy-fixture';fi;;
  "volume ls -q --filter name=^afterglow_afterglow_data$") if [[ "$SCENARIO" = orphan ]];then echo 'afterglow_afterglow_data';fi;;
  "inspect --type container --format {{.Image}} afterglow") echo 'sha256:fixture';;
  "inspect --type container --format "*" afterglow")
    case "$SCENARIO" in
     existing-stopped) echo 'false|afterglow|afterglow|afterglow_afterglow_data';;
     existing-volume) echo 'true|afterglow|afterglow|other_data';;
     existing-other) echo 'true|other|other|afterglow_afterglow_data';;
     *) echo 'true|afterglow|afterglow|afterglow_afterglow_data';;
    esac;;
  "compose -p afterglow "*|"image tag sha256:fixture afterglow:rollback-"*) exit 0;;
  *) echo "unexpected docker command" >&2; exit 93;;
esac
FAKE
cat > deploy/backup-sqlite.sh <<'FAKE'
#!/usr/bin/env bash
set -eu
[ "$AFTERGLOW_CONTAINER" = afterglow ]
[ "$AFTERGLOW_REQUIRE_CONTAINER" = true ]
echo backup >>actions
if [ "$SCENARIO" = existing-backup-failed ];then exit 4;fi
FAKE
cat > bin/curl <<'FAKE'
#!/usr/bin/env bash
set -eu
while [ "$#" -gt 1 ];do
  if [ "$1" = -o ];then dest="$2"; shift;fi;shift
done
echo "GET $1" >> actions
case "$1" in
 */healthz) echo '{"ok":true,"status":"alive"}' > "$dest";;
 */readyz) echo '{"data":{"ready":true}}' > "$dest";;
 */api/v1/system/bootstrap) echo '{"data":{"version":"'"$AG_FIXTURE_VERSION"'"}}' > "$dest";;
 */practice) echo '/assets/practice-fixture.js' > "$dest";;
 *) exit 33;;
esac
if [ "$SCENARIO" = stale ];then echo 'old entry' > "$dest";fi
if [ "$SCENARIO" = redirect ];then printf 302;else printf 200;fi
FAKE
printf '#!/bin/sh\nexit 0\n' > bin/sleep
chmod +x bin/*
export AG_FIXTURE_VERSION="$(awk -F= '/^ARG VERSION=/{print $2;exit}' deploy/Dockerfile)"
for SCENARIO in orphan existing-stopped existing-volume existing-other existing-proxy existing-backup-failed stale redirect existing-ok new caddy;do
  export SCENARIO
  : > actions
  if [ "$SCENARIO" = caddy ];then echo "AFTERGLOW_DOMAIN=site.invalid" >> deploy/.env;fi
  result=0
  bash deploy/tencent-cloud-deploy.sh >check.log 2>&1 || result=$?
  if grep -qE 'fake-for-test-only|AGBOOT-|docker logs' check.log;then exit 1;fi
  case "$SCENARIO" in
    new|existing-ok|caddy)
      [ "$result" = 0 ] && grep -q 'up -d --no-deps --no-build --pull never afterglow' actions || exit 1
      grep -q '/practice' actions
      if [ "$SCENARIO" = existing-ok ]; then
        awk '/^backup$/{n=1} / build afterglow/{if(n!=1)exit 1}' actions
      fi
      if [ "$SCENARIO" = caddy ];then grep -q 'up -d --no-deps caddy' actions;else grep -q '127.0.0.1:8088/readyz' actions;fi;;
    stale|redirect) [ "$result" != 0 ]; grep -q '未通过完整就绪检查' check.log;;
    *) [ "$result" != 0 ]; if grep -qE ' build | up ' actions;then exit 1;fi;;
  esac
  echo "PASS $SCENARIO"
done
