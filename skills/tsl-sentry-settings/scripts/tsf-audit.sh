#!/bin/sh
# 现状审计：一次把盒子关键配置读出来，改前改后都用它对照
#   sh tsf-audit.sh --box http://IP --user u --pass p
# 可用环境变量 TSF_BOX / TSF_USER / TSF_PASS
set -eu
DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
API="sh $DIR/tsf-api.sh"

sec() { printf '\n=== %s ===\n' "$1"; }
j() { python3 -m json.tool 2>/dev/null || cat; }

sec "版本"
$API "$@" get /api/ver | j

sec "普通设置"
$API "$@" get /api/settings | j

sec "行车锁 / 性能限制"
$API "$@" get /api/drive_lock | j

sec "日志回传"
$API "$@" get /api/logs/ship | j

sec "存储"
$API "$@" get /api/storage/status | j

sec "USB / 虚拟盘"
$API "$@" get /api/usb | j

sec "网络"
$API "$@" get /api/net | j

sec "推送"
$API "$@" get /api/notify | j

sec "APP（需 APP 令牌，Cookie 一般返回令牌无效）"
$API "$@" get /api/app/overview | j || true

printf '\n提示：1) 破坏性操作（format/rebuild/ota apply/rollback/brand reset/改密码）执行前必须先让用户确认。\n'
printf '      2) /api/notify 会带出 app_token、webhook、receive_id 等敏感值，截图或转发前先打码。\n'
