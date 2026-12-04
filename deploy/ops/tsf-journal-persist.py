#!/usr/bin/python3
# TSL哨兵云 用户态日志落盘器
# /var/log 是 zram，journald 重启即丢；这里把 journal 实时镜像到 eMMC，逐行 fsync。
# 与 tsf-kmsg-persist 互补：那个记内核，这个记服务/系统事件（OOM、服务重启、掉盘报错）。
import os
import subprocess
import sys
import time

LOG = os.environ.get("TSF_JOURNAL_TAIL", "/var/log.hdd/journal-tail.log")
MAX_BYTES = int(os.environ.get("TSF_JOURNAL_TAIL_MAX_BYTES", str(64 * 1024 * 1024)))


def rotate_if_needed(path):
    try:
        if os.path.getsize(path) > MAX_BYTES:
            os.replace(path, path + ".1")
    except OSError:
        pass


def spawn():
    return subprocess.Popen(
        ["journalctl", "-f", "-n", "0", "-o", "short-precise"],
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
        bufsize=1,
    )


def main():
    rotate_if_needed(LOG)
    proc = spawn()
    with open(LOG, "a", buffering=1) as fh:
        while True:
            line = proc.stdout.readline()
            if not line:
                if proc.poll() is not None:
                    proc = spawn()
                time.sleep(1)
                continue
            fh.write(line if line.endswith("\n") else line + "\n")
            fh.flush()
            try:
                os.fsync(fh.fileno())
            except OSError:
                pass


if __name__ == "__main__":
    sys.exit(main())
