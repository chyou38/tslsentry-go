#!/bin/sh
# TSL哨兵云 外层空间兜底清理（独立于 tslsentryd 进程的第二道防线）
# 服务里的每秒护栏负责主路径；进程崩了/重启中/被 OOM 杀掉时，这里每分钟补一次。
# 只碰可再生缓存，绝不删除作品、快照、原始录像，也绝不触碰镜像与 Gadget。
set -u

MNT="${TSF_MNT_ROOT:-/mnt/tsf-storage}"
CACHE="${TSF_CACHE_DIR:-$MNT/cache}"
LOG="${TSF_SPACE_LOG:-/var/log.hdd/tsf-space-fallback.log}"
LOCK=/tmp/tsf-space-fallback.lock
RESERVE_MIN_MB=8192
GRACE_MIN="${TSF_FALLBACK_GRACE_MIN:-10}"

log() { printf '%s %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >> "$LOG"; }

# 同一时刻只允许一个实例（timer 与手动触发撞车时直接退出）
exec 9>"$LOCK"
flock -n 9 || exit 0

# 只认 XFS：掉盘后同一路径可能是别的挂载点，读了会误判成“还很空”
type=$(stat -f -c %T "$MNT" 2>/dev/null)
[ "$type" = "xfs" ] || { log "skip: $MNT 不是 xfs（当前 ${type:-不可读}），不做任何清理"; exit 0; }

free_mb=$(df -m "$MNT" 2>/dev/null | awk 'NR==2{print $4}')
total_mb=$(df -m "$MNT" 2>/dev/null | awk 'NR==2{print $2}')
[ -n "${free_mb:-}" ] && [ -n "${total_mb:-}" ] || { log "skip: df 读取失败"; exit 0; }

pct=$(( total_mb / 100 * 5 ))
reserve_mb=$pct
[ "$reserve_mb" -lt "$RESERVE_MIN_MB" ] && reserve_mb=$RESERVE_MIN_MB

[ "$free_mb" -lt "$reserve_mb" ] || exit 0

before=$(du -sm "$CACHE" 2>/dev/null | awk '{print $1}')
cleaned=0
for d in stage thumbs derived comp res-cache; do
  [ -d "$CACHE/$d" ] || continue
  n=$(find "$CACHE/$d" -type f -mmin +"$GRACE_MIN" -delete -print 2>/dev/null | wc -l)
  cleaned=$(( cleaned + n ))
done
after=$(du -sm "$CACHE" 2>/dev/null | awk '{print $1}')
freed=$(( ${before:-0} - ${after:-0} ))
log "free=${free_mb}MB/${total_mb}MB reserve=${reserve_mb}MB 清理 ${cleaned} 个文件 释放约 ${freed}MB"
exit 0
