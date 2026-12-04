#!/bin/sh
# TSL哨兵云 虚拟盘空间回收（安全窗口 TRIM）
# 背景: 车机在镜像内删片段只释放 exFAT 簇，外层 teslacam.img 实占不会自动缩水；
#       而 USB 大容量存储不支持 TRIM/UNMAP，所以外层只增不减。
# 做法: 仅在"车机离线窗口"把镜像 loop 挂上, 跑 fstrim, 让 discard 变成外层文件的打洞。
# 红线: 车机在线(UDC=configured)时绝不触碰；任何一步发现车机回来立即收手。
set -u

IMG="${TSF_IMG:-/mnt/tsf-storage/images/teslacam.img}"
G="${TSF_GADGET:-/sys/kernel/config/usb_gadget/sy910}"
UDCSYS=/sys/class/udc
LOG="${TSF_TRIM_LOG:-/var/log.hdd/tsf-trim.log}"
MNT=/mnt/.tsf-trim
STAMP=/var/lib/tsf-trim.last
FREE_MIN_MB="${TSF_TRIM_FREE_MIN_MB:-60000}"   # 外层剩余低于 60G 才需要回收
QUIET_SEC="${TSF_TRIM_QUIET_SEC:-120}"         # 镜像 120s 内无写入才动手
COOLDOWN_SEC="${TSF_TRIM_COOLDOWN_SEC:-21600}" # 6 小时内不重复跑

log() { printf '%s %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >> "$LOG"; }

# timer、开机任务与手动执行可能撞车：同一时刻只允许一个 trim 实例。
exec 8>/tmp/tsf-trim.lock
flock -n 8 || exit 0

# --- 前置条件 ---
[ -f "$IMG" ] || exit 0
udc=$(cat "$G/UDC" 2>/dev/null)
[ -z "$udc" ] || exit 0
st=$(cat "$UDCSYS"/*/state 2>/dev/null | head -1)
[ "$st" != "configured" ] || exit 0

# 车机是否在写（最近 mtime）
now=$(date +%s); mt=$(stat -c %Y "$IMG" 2>/dev/null || echo 0)
[ $((now-mt)) -ge "$QUIET_SEC" ] || exit 0

# 外层空间还够就不用折腾
avail_mb=$(df -m /mnt/tsf-storage 2>/dev/null | awk 'NR==2{print $4}')
[ "${avail_mb:-0}" -lt "$FREE_MIN_MB" ] || exit 0

# 冷却
last=$(cat "$STAMP" 2>/dev/null || echo 0)
[ $((now-last)) -ge "$COOLDOWN_SEC" ] || exit 0

# 有解码/合成在跑就先让路
pgrep -f 'ffmpeg' >/dev/null 2>&1 && { log "skip: ffmpeg running"; exit 0; }

before=$(du -B1 -s "$IMG" 2>/dev/null | awk '{print $1}')
mkdir -p "$MNT"

loopdev=$(losetup -fP --show "$IMG" 2>/dev/null) || { log "skip: losetup failed"; rmdir "$MNT" 2>/dev/null; exit 0; }
# 分区清点：期望 <loop>p1
part="${loopdev}p1"
[ -b "$part" ] || part="$loopdev"

# 挂载前只读体检：脏盘说明车机上次没正常收尾，此时不 trim，只记录。
if command -v fsck.exfat >/dev/null 2>&1; then
  if ! fsck.exfat -n "$part" >>"$LOG" 2>&1; then
    log "skip: fsck.exfat -n 报告需要修复（$part），本轮不 trim"
    losetup -d "$loopdev" 2>/dev/null; rmdir "$MNT" 2>/dev/null; exit 0
  fi
fi

if ! mount -t exfat -o rw,discard "$part" "$MNT" 2>>"$LOG"; then
  log "skip: mount failed ($part)"
  losetup -d "$loopdev" 2>/dev/null; rmdir "$MNT" 2>/dev/null; exit 0
fi

# 挂上之后再确认一次车机没回来
udc2=$(cat "$G/UDC" 2>/dev/null)
st2=$(cat "$UDCSYS"/*/state 2>/dev/null | head -1)
if [ -n "$udc2" ] || [ "$st2" = "configured" ]; then
  log "abort: car came back mid-mount"
  umount "$MNT" 2>/dev/null; losetup -d "$loopdev" 2>/dev/null; rmdir "$MNT" 2>/dev/null; exit 0
fi

timeout 900 fstrim -v "$MNT" >> "$LOG" 2>&1
rc=$?

# 收尾：先 umount 再解 loop
umount "$MNT" 2>/dev/null
losetup -d "$loopdev" 2>/dev/null
rmdir "$MNT" 2>/dev/null

after=$(du -B1 -s "$IMG" 2>/dev/null | awk '{print $1}')
reclaimed=$(( (before - after) / 1048576 ))
log "trim done rc=$rc outer_free=${avail_mb}MB reclaimed=${reclaimed}MB before=$((before/1048576))MB after=$((after/1048576))MB"
date +%s > "$STAMP"
exit 0
