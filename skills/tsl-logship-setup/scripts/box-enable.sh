#!/bin/sh
# 在“盒子”的 Web 上开启日志回传（TSL哨兵云 v3.2.329+），并做一次试推
#   sh box-enable.sh --box http://192.168.1.50 --user admin --pass **** \
#                    --receiver http://100.x.x.x:8642/logs [--interval 5] [--token t]
# 也可用环境变量：TSF_BOX_URL TSF_BOX_USER TSF_BOX_PASS TSF_RECEIVER TSF_TOKEN
set -eu

BOX="${TSF_BOX_URL:-}"
USER_="${TSF_BOX_USER:-}"
PASS="${TSF_BOX_PASS:-}"
RECV="${TSF_RECEIVER:-}"
INT="${TSF_INTERVAL:-5}"
TOKEN="${TSF_TOKEN:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --box) BOX="$2"; shift 2 ;;
    --user) USER_="$2"; shift 2 ;;
    --pass) PASS="$2"; shift 2 ;;
    --receiver) RECV="$2"; shift 2 ;;
    --interval) INT="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
done

[ -n "$BOX" ] && [ -n "$RECV" ] || { echo "需要 --box 与 --receiver" >&2; exit 2; }
[ -n "$USER_" ] && [ -n "$PASS" ] || { echo "需要 --user 与 --pass（网页登录凭据）" >&2; exit 2; }
command -v curl >/dev/null || { echo "缺少 curl" >&2; exit 2; }

JAR="$(mktemp)"
trap 'rm -f "$JAR"' EXIT

echo "== 登录"
curl -s -c "$JAR" -o /dev/null -w "   HTTP %{http_code}\n" -d "u=$USER_&p=$PASS" "$BOX/login"

echo "== 检查版本"
VER="$(curl -s -b "$JAR" "$BOX/api/ver" | sed -n 's/.*"v":"\([^"]*\)".*/\1/p')"
echo "   版本 ${VER:-未知}（需 >= 3.2.329）"
CODE="$(curl -s -b "$JAR" -o /dev/null -w '%{http_code}' "$BOX/api/logs/ship")"
if [ "$CODE" = "404" ]; then
  echo "   该版本没有 /api/logs/* 接口，改用 box-push-standalone.sh" >&2
  exit 3
fi
[ "$CODE" = "200" ] || { echo "   读配置返回 HTTP $CODE（登录失败或未授权）" >&2; exit 3; }

echo "== 写入回传配置"
BODY="{\"enabled\":true,\"url\":\"$RECV\",\"interval_sec\":$INT"
[ -n "$TOKEN" ] && BODY="$BODY,\"token\":\"$TOKEN\""
BODY="$BODY}"
curl -s -b "$JAR" -X POST "$BOX/api/logs/ship" -H 'Content-Type: application/json' -d "$BODY"
echo

echo "== 试推"
curl -s -b "$JAR" -X POST "$BOX/api/logs/test"; echo

sleep 3
echo "== 状态"
curl -s -b "$JAR" "$BOX/api/logs/ship"; echo
echo "看 last_ok 是否有时间、dropped 是否为 0；再到收集端确认文件在增长。"
