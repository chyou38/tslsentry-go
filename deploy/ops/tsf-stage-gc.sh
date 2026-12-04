#!/bin/sh
# TSL哨兵云 台阶缓存自动清理: 超期清理 + 容量上限
# 只动 cache/stage 下的 *.mp4 与残留 *.part，绝不动镜像/导出/索引
# IO 以 idle 优先级运行，绝不与车机写盘抢带宽
set -u

STAGE="${TSF_STAGE:-/mnt/tsf-storage/cache/stage}"
LOG="${TSF_STAGE_GC_LOG:-/var/log.hdd/tsf-stage-gc.log}"
MAX_BYTES="${TSF_STAGE_MAX_BYTES:-2147483648}"   # 2 GiB 上限
TTL_MIN="${TSF_STAGE_TTL_MIN:-120}"               # 120 分钟过期
GRACE_MIN="${TSF_STAGE_GRACE_MIN:-10}"            # 最近 10 分钟内的文件一律不动

[ -d "$STAGE" ] || exit 0

before=$(du -sb "$STAGE" 2>/dev/null | awk '{print $1}')
before=${before:-0}

# 1) 残留临时文件（生成中断留下的 *.part）
find "$STAGE" -maxdepth 1 -type f -name '*.part' -mmin +30 -delete 2>/dev/null

# 2) 超期删除
find "$STAGE" -maxdepth 1 -type f ! -name '*.part' -mmin +"$TTL_MIN" -delete 2>/dev/null

# 3) 仍超容量则最旧优先删，直到回到上限以内
now=$(du -sb "$STAGE" 2>/dev/null | awk '{print $1}')
now=${now:-0}
if [ "$now" -gt "$MAX_BYTES" ]; then
  find "$STAGE" -maxdepth 1 -type f ! -name '*.part' -mmin +"$GRACE_MIN" \
       -printf '%T@ %s %p\n' 2>/dev/null \
    | sort -n \
    | awk -v max="$MAX_BYTES" -v cur="$now" '{ if (cur+0 > max+0) { print $3; cur -= $2 } }' \
    | while IFS= read -r f; do rm -f -- "$f"; done
fi

after=$(du -sb "$STAGE" 2>/dev/null | awk '{print $1}')
after=${after:-0}

if [ "$before" != "$after" ]; then
  printf '%s stage-gc before=%sMB after=%sMB files=%s\n' \
    "$(date '+%Y-%m-%d %H:%M:%S')" \
    "$((before/1048576))" "$((after/1048576))" "$(ls -1 "$STAGE" | wc -l)" >> "$LOG"
fi
exit 0
