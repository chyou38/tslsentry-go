#!/bin/sh
# TSL哨兵云 配置读写小工具
#   sh tsf-api.sh --box http://IP --user u --pass p get /api/settings
#   sh tsf-api.sh --box ... settings open_view=all preview_sec=30 old_car=true
#   sh tsf-api.sh --box ... post /api/drive_lock '{"guard":true,"q_slots":4}'
#   sh tsf-api.sh --box ... raw POST /api/notify/test
# 凭据也可用环境变量：TSF_BOX / TSF_USER / TSF_PASS
set -eu

BOX="${TSF_BOX:-}"
USER_="${TSF_USER:-}"
PASS="${TSF_PASS:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --box) BOX="$2"; shift 2 ;;
    --user) USER_="$2"; shift 2 ;;
    --pass) PASS="$2"; shift 2 ;;
    *) break ;;
  esac
done

CMD="${1:-}"; shift || true
[ -n "$BOX" ] && [ -n "$USER_" ] && [ -n "$PASS" ] || { echo "需要 --box/--user/--pass" >&2; exit 2; }
command -v curl >/dev/null || { echo "缺少 curl" >&2; exit 2; }

JAR="/tmp/tsf-api-$(printf '%s' "$BOX" | tr -c 'a-zA-Z0-9' '_').cookie"

login() {
  curl -s -c "$JAR" -o /dev/null -d "u=$USER_&p=$PASS" "$BOX/login"
}

ensure_login() {
  [ -s "$JAR" ] || login
  CODE="$(curl -s -b "$JAR" -o /dev/null -w '%{http_code}' "$BOX/api/settings")"
  if [ "$CODE" = "401" ]; then login; fi
}

get_json() {
  ensure_login
  curl -s -b "$JAR" "$BOX$1"
}

case "$CMD" in
  login)
    login; echo "cookie: $JAR"
    ;;
  get)
    [ -n "${1:-}" ] || { echo "用法: get /api/xxx" >&2; exit 2; }
    get_json "$1"; echo
    ;;
  post)
    [ -n "${1:-}" ] && [ -n "${2:-}" ] || { echo "用法: post /api/xxx '{json}'" >&2; exit 2; }
    ensure_login
    curl -s -b "$JAR" -X POST "$BOX$1" -H 'Content-Type: application/json' -d "$2"; echo
    ;;
  raw)
    M="${1:?method}"; P="${2:?path}"
    ensure_login
    curl -s -b "$JAR" -X "$M" "$BOX$P"; echo
    ;;
  settings)
    [ $# -gt 0 ] || { echo "用法: settings key=value ..." >&2; exit 2; }
    BODY="$(python3 - "$@" <<'PY'
import json, sys
out = {}
for kv in sys.argv[1:]:
    k, _, v = kv.partition('=')
    if not _: sys.exit(f"缺少 =: {kv}")
    if v.lower() in ('true', 'false'):
        out[k] = v.lower() == 'true'
    elif v.startswith('['):
        out[k] = json.loads(v)
    else:
        try:
            out[k] = int(v) if v.lstrip('-').isdigit() else float(v)
        except ValueError:
            out[k] = v
print(json.dumps(out, ensure_ascii=False))
PY
)"
    ensure_login
    curl -s -b "$JAR" -X POST "$BOX/api/settings" -H 'Content-Type: application/json' -d "$BODY"; echo
    ;;
  *)
    echo "用法: get|post|raw|login|settings" >&2
    exit 2
    ;;
esac
