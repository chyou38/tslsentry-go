#!/bin/sh
# TSL哨兵云 Go 版：在板级 sy910 gadget 上挂 mass_storage 并导出 TeslaCam 镜像。
set -eu
[ -f /etc/tesla-sentry.conf ] && . /etc/tesla-sentry.conf
GADGET="${TSF_GADGET:-/sys/kernel/config/usb_gadget/sy910}"
IMG="${TSF_IMG:-/mnt/tsf-storage/tsf-data/teslacam.img}"
UDC="$(ls /sys/class/udc 2>/dev/null | head -1)"
[ -n "$UDC" ] || { echo "no UDC"; exit 0; }
# 等数据盘挂载与镜像就绪，最多 120s（开机时挂载晚于本单元）
i=0
while [ ! -f "$IMG" ] && [ "$i" -lt 120 ]; do sleep 1; i=$((i+1)); done
if [ ! -f "$IMG" ]; then echo "image missing after wait: $IMG"; exit 1; fi

FUNC="$GADGET/functions/mass_storage.0"
# 先解绑；LUN 有 backing file 时属性会被内核锁住，必须先清空 file 再改 ro/cdrom 等。
printf '\n' > "$GADGET/UDC" 2>/dev/null || true
mkdir -p "$FUNC/lun.0"
printf '\n' > "$FUNC/lun.0/file" 2>/dev/null || true
rm -f "$GADGET/configs/c.1/massstorage" 2>/dev/null || true

printf '1\n' > "$FUNC/lun.0/removable"
printf '0\n' > "$FUNC/lun.0/ro"
printf '0\n' > "$FUNC/lun.0/cdrom"
printf '1\n' > "$FUNC/lun.0/nofua"
printf '%s\n' "$(readlink -f "$IMG")" > "$FUNC/lun.0/file"
ln -sf "$FUNC" "$GADGET/configs/c.1/massstorage"
printf '%s\n' "$UDC" > "$GADGET/UDC"
echo "gadget=$(cat "$GADGET/UDC" 2>/dev/null) state=$(cat /sys/class/udc/$UDC/state 2>/dev/null) lun=$(cat "$FUNC/lun.0/file" 2>/dev/null)"
