#!/bin/sh
# TSL哨兵云 黑匣子采样器
# 目的：盒子一旦硬重启（panic / 掉电 / 复位），RAM 里的 journal 会全部丢失。
# 这里每 3 秒把最关键的运行状态追加到 eMMC 上的 blackbox.log，保证重启后能看到“最后时刻”。
# 只读采样，不写存储盘、不碰车机数据、不参与任何清理动作。
set -u

LOG="${TSF_BLACKBOX_LOG:-/var/log.hdd/blackbox.log}"
MAX_LINES="${TSF_BLACKBOX_MAX_LINES:-40000}"
i=0

log_line() {
    up=$(cut -d. -f1 /proc/uptime 2>/dev/null)
    load=$(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)
    mem=$(awk '/MemAvailable/{print $2}' /proc/meminfo 2>/dev/null)
    sda=$([ -b /dev/sda ] && echo 1 || echo 0)
    sda1=$([ -b /dev/sda1 ] && echo 1 || echo 0)
    mnt=$(mountpoint -q /mnt/tsf-storage 2>/dev/null && echo 1 || echo 0)
    dtype=$(stat -f -c %T /mnt/tsf-storage 2>/dev/null || echo na)
    disk=$(df -Pm /mnt/tsf-storage 2>/dev/null | awk 'NR==2{print $4"MB/"$5}')
    udc=$(cat /sys/class/udc/*/state 2>/dev/null | head -1)
    svc=$(systemctl is-active tslsentryd 2>/dev/null)
    printf '%s up=%s load=%s memavail=%sK sda=%s sda1=%s mnt=%s type=%s free=%s udc=%s svc=%s\n' \
        "$(date '+%F %T')" "$up" "${load:-na}" "${mem:-na}" "$sda" "$sda1" "$mnt" "$dtype" "${disk:-na}" "${udc:-na}" "${svc:-na}" >> "$LOG"
}

while :; do
    log_line
    i=$((i + 1))
    if [ $((i % 5)) -eq 0 ]; then
        sync
    fi
    if [ $((i % 200)) -eq 0 ]; then
        lines=$(wc -l < "$LOG" 2>/dev/null || echo 0)
        if [ "$lines" -gt "$MAX_LINES" ]; then
            tail -n $((MAX_LINES / 2)) "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
        fi
    fi
    sleep 3
done
