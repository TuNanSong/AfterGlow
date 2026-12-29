#!/bin/sh
# 启动一次本地演示。与正式数据库、SMTP 设置和已绑定设备隔离。
set -eu
umask 077
here=$(CDPATH= cd -P "$(dirname "$0")" && pwd)
server="$here/afterglow"
if [ ! -x "$server" ]; then
  server="$here/../backend/bin/afterglow"
fi
if [ ! -x "$server" ]; then
  printf '%s\n' '未找到可执行的 afterglow。请完整解压，或在源码根目录运行 make build。' >&2
  exit 1
fi
port=${AFTERGLOW_DEMO_PORT:-18083}
case "$port" in
  ''|*[!0-9]*|0*|??????*) echo '请指定 1024 到 65535 之间的端口。' >&2; exit 2 ;;
esac
if [ "$port" -lt 1024 ] || [ "$port" -gt 65535 ]; then
  echo '请指定 1024 到 65535 之间的端口。' >&2
  exit 2
fi
demo=$(mktemp -d "${TMPDIR:-/tmp}/afterglow-demo.XXXXXXXX")
cd "$demo"
printf '\nAfterGlow · 本机演示\n打开 http://127.0.0.1:%s/\n' "$port"
printf '%s\n' '使用虚构内容，邮件只进模拟信箱。不要输入真实隐私资料。' '首次开通时，请使用下方打印的一次性开通码。' '按 Control+C 退出。每次启动均使用新的临时目录。'
printf '本次目录 %s\n\n' "$demo"
exec /usr/bin/env -i PATH=/usr/bin:/bin HOME="$demo" \
  AFTERGLOW_ADDR="127.0.0.1:$port" \
  AFTERGLOW_DB_PATH="$demo/demo.db" \
  AFTERGLOW_DEBUG_WORKBENCH=true "$server"
