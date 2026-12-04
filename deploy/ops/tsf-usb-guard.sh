#!/bin/sh
# TSL哨兵云 USB 掉盘自愈
# 触发条件：sda1 不存在 / 挂载点丢失 / 挂载点不再是 XFS。
# 连续两次异常（约 60 秒）才动手，动作顺序：摘 LUN → 复位 HUB → 等盘 → 挂载 → 挂回 LUN → 重启服务。
# 硬约束：只在“盘已经掉了”时才动作，健康状态一律不碰；不写车机数据、不删任何文件。
set -u

MNT=/mnt/tsf-storage
IMG=/mnt/tsf-storage/images/teslacam.img
GADGET=/sys/kernel/config/usb_gadget/sy910
LUN=$GADGET/functions/mass_storage.0/lun.0/file
HUB_LED=/sys/class/leds/net-red/brightness
LOG=/var/log.hdd/tsf-usb-guard.log
CNT=/var/log.hdd/.tsf-usb-guard.cnt
LAST=/var/log.hdd/.tsf-usb-guard.last

log() { printf '%s %s\n' "$(date '+%F %T')" "$*" >> "$LOG"; tail -n 400 "$LOG" > "$LOG.tmp" 2>/dev/null && mv "$LOG.tmp" "$LOG"; }

health() {
    [ -b /dev/sda1 ] || return 1
    mountpoint -q "$MNT" || return 1
    [ "$(stat -f -c %T "$MNT" 2>/dev/null)" = "xfs" ] || return 1
    return 0
}

exec 9>/tmp/tsf-usb-guard.lock
flock -n 9 || exit 0

if health; then
    echo 0 > "$CNT" 2>/dev/null || true
    exit 0
fi

c=$(cat "$CNT" 2>/dev/null || echo 0)
c=$((c + 1))
echo "$c" > "$CNT"

sda=$([ -b /dev/sda ] && echo 1 || echo 0)
sda1=$([ -b /dev/sda1 ] && echo 1 || echo 0)
mnt=$(mountpoint -q "$MNT" && echo 1 || echo 0)
log "异常第 $c 次: sda=$sda sda1=$sda1 mount=$mnt type=$(stat -f -c %T "$MNT" 2>/dev/null || echo na)"

# 盘在但不是 XFS 数据盘（例如刚插上的 exFAT 车机 U 盘、未格式化的新盘）：
# 不做 HUB 复位，也不停网页服务；保持管理页可用，交给用户在页面里选择并初始化。
if [ "$sda1" = "1" ]; then
    fs=$(blkid -s TYPE -o value /dev/sda1 2>/dev/null || true)
    if [ "$fs" != "xfs" ]; then
        log "sda1 文件系统为 ${fs:-未识别}，不是 XFS 数据盘，保持网页服务"
        systemctl is-active --quiet tslsentryd || systemctl start tslsentryd 2>/dev/null
        exit 0
    fi
fi

[ "$c" -lt 2 ] && exit 0

# 两次异常确认，10 分钟内只修一次，避免反复复位
now=$(date +%s)
last=$(cat "$LAST" 2>/dev/null || echo 0)
if [ $((now - last)) -lt 600 ]; then
    log "10 分钟内已修过一次，暂不重复动作"
    exit 0
fi
echo "$now" > "$LAST"
echo 0 > "$CNT"

log "开始自愈: 摘 LUN / 复位 HUB / 重新挂载"
systemctl stop tslsentryd 2>/dev/null

# 1) 摘掉 LUN，避免车机端继续对已消失的盘发 I/O
if [ -w "$LUN" ]; then
    printf '' > "$LUN" 2>/dev/null && log "LUN 已摘除" || log "LUN 摘除失败（continue）"
fi

# 2) 清掉失效挂载，避免残留挂载点挡住重新挂载
mountpoint -q "$MNT" && umount -l "$MNT" 2>/dev/null && log "清理残留挂载"

# 3) 复位 GM8220S HUB（gpio4_13 低有效）
if [ -e "$HUB_LED" ]; then
    echo 0 > "$HUB_LED"
    sleep 2
    echo 1 > "$HUB_LED"
    log "HUB 复位完成，等待重新枚举"
else
    log "HUB 复位引脚不存在，跳过复位"
fi

# 4) 最多等 30 秒重新出现 sda1
n=0
while [ $n -lt 30 ]; do
    [ -b /dev/sda1 ] && break
    sleep 1
    n=$((n + 1))
done

if [ -b /dev/sda1 ]; then
    log "磁盘已重新枚举（等待 ${n}s）"
    if ! mountpoint -q "$MNT"; then
        mount "$MNT" 2>>"$LOG" && log "挂载成功" || log "挂载失败"
    fi
else
    log "等待 30s 后仍未出现 sda1"
fi

# 5) 挂回 LUN 并拉起服务
if mountpoint -q "$MNT" && [ -f "$IMG" ] && [ -w "$LUN" ]; then
    printf '%s' "$IMG" > "$LUN" 2>/dev/null && log "LUN 已挂回" || log "LUN 挂回失败"
fi
systemctl start tslsentryd 2>/dev/null
sleep 3
log "自愈结束: health=$(health && echo ok || echo bad) svc=$(systemctl is-active tslsentryd 2>/dev/null)"
