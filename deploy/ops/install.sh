#!/bin/sh
# TSL哨兵云 运维套件安装脚本（幂等，可在盒子/镜像里直接跑）
#   1. tsf-stage-gc       台阶缓存上限 2GiB + 超期清理（每 10 分钟）
#   2. tsf-space-fallback 进程外兜底清理（每分钟，XFS 余量低于 max(8GiB,5%) 才动手）
#   3. tsf-trim           车机离线窗口的虚拟盘 TRIM（每 30 分钟探一次窗口）
#   4. tsf-blackbox       3 秒一次运行状态采样 → eMMC（硬重启后仍可回溯最后时刻）
#   5. tsf-kmsg-persist   内核日志实时落盘 eMMC（逐行 fsync）
#   6. tsf-journal-persist 用户态 journal 镜像到 eMMC
#   7. tsf-usb-guard      掉盘自愈：摘 LUN → 复位 HUB → 重新挂载 → 挂回 LUN → 拉起服务
#   8. tsf-usb-power      关闭 USB 运行时自动挂起
#   9. tsf-pstore-save    开机保存上次崩溃的 pstore/ramoops
set -eu
D="$(cd "$(dirname "$0")" && pwd)"

install -m755 "$D/tsf-stage-gc.sh" /usr/local/bin/tsf-stage-gc.sh
install -m755 "$D/tsf-space-fallback.sh" /usr/local/bin/tsf-space-fallback.sh
install -m755 "$D/tsf-trim.sh" /usr/local/bin/tsf-trim.sh
install -m755 "$D/tsf-blackbox.sh" /usr/local/bin/tsf-blackbox.sh
install -m755 "$D/tsf-kmsg-persist.py" /usr/local/bin/tsf-kmsg-persist.py
install -m755 "$D/tsf-journal-persist.py" /usr/local/bin/tsf-journal-persist.py
install -m755 "$D/tsf-usb-guard.sh" /usr/local/bin/tsf-usb-guard.sh

for u in tsf-stage-gc.service tsf-stage-gc.timer \
         tsf-space-fallback.service tsf-space-fallback.timer \
         tsf-trim.service tsf-trim.timer \
         tsf-blackbox.service tsf-kmsg-persist.service tsf-journal-persist.service \
         tsf-usb-guard.service tsf-usb-guard.timer tsf-usb-power.service tsf-pstore-save.service; do
  install -m644 "$D/$u" "/etc/systemd/system/$u"
done

install -m644 "$D/99-tsf-stability.conf" /etc/sysctl.d/99-tsf-stability.conf
install -d /etc/systemd/journald.conf.d
install -m644 "$D/90-tsf-journald.conf" /etc/systemd/journald.conf.d/90-tsf-journald.conf
mkdir -p /var/log.hdd/journal

sysctl --system >/dev/null 2>&1 || true
systemctl daemon-reload
systemctl enable --now tsf-stage-gc.timer tsf-space-fallback.timer tsf-trim.timer \
  tsf-blackbox.service tsf-kmsg-persist.service tsf-journal-persist.service \
  tsf-usb-guard.timer tsf-usb-power.service
systemctl enable tsf-pstore-save.service >/dev/null 2>&1 || true
systemctl restart systemd-journald || true

systemctl list-timers --no-pager | grep -E 'tsf-(stage-gc|space-fallback|trim|usb-guard)' || true
