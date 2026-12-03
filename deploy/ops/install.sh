#!/bin/sh
# TSL哨兵云 空间治理三件套安装脚本（幂等，可在盒子/镜像里直接跑）
#   1. tsf-stage-gc      台阶缓存上限 2GiB + 超期清理（每 10 分钟）
#   2. tsf-space-fallback 进程外兜底清理（每分钟，XFS 余量低于 max(8GiB,5%) 才动手）
#   3. tsf-trim          车机离线窗口的虚拟盘 TRIM（每 30 分钟探一次窗口）
set -eu
D="$(cd "$(dirname "$0")" && pwd)"

install -m755 "$D/tsf-stage-gc.sh" /usr/local/bin/tsf-stage-gc.sh
install -m755 "$D/tsf-space-fallback.sh" /usr/local/bin/tsf-space-fallback.sh
install -m755 "$D/tsf-trim.sh" /usr/local/bin/tsf-trim.sh

for u in tsf-stage-gc.service tsf-stage-gc.timer \
         tsf-space-fallback.service tsf-space-fallback.timer \
         tsf-trim.service tsf-trim.timer; do
  install -m644 "$D/$u" "/etc/systemd/system/$u"
done

systemctl daemon-reload
systemctl enable --now tsf-stage-gc.timer tsf-space-fallback.timer tsf-trim.timer
systemctl list-timers --no-pager | grep -E 'tsf-(stage-gc|space-fallback|trim)' || true
