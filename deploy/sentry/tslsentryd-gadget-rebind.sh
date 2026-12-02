#!/bin/sh
# 开机 25s 补一次 OTG 重绑: 车机在盒子重启后常保留旧状态、不主动重枚举。
# 若镜像 30s 内有写入(说明车机已经在写), 跳过, 避免打断车机写盘。
G=/sys/kernel/config/usb_gadget/sy910
UDC=fe500000.dwc3
IMG=${TSF_IMG:-/mnt/tsf-storage/images/teslacam.img}
sleep 25
[ -f "$IMG" ] || exit 0
[ -f "$G/functions/mass_storage.0/lun.0/file" ] || exit 0
now=$(date +%s); mt=$(stat -c %Y "$IMG" 2>/dev/null || echo 0)
if [ $((now-mt)) -lt 30 ]; then echo "rebind skip: car writing (mtime $((now-mt))s ago)"; exit 0; fi
echo "" > "$G/UDC"
sleep 2
echo "$UDC" > "$G/UDC"
echo "rebind done at $(date +%H:%M:%S)"
