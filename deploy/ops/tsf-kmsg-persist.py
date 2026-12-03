#!/usr/bin/python3
# TSL哨兵云 内核日志落盘器
# journald 在 zram 上，硬重启会丢；这里把内核环缓冲实时写到 eMMC，逐行 fsync。
# 只写内核消息（dmesg -w），不读存储盘，开销可忽略。
import os
import subprocess
import sys
import time

LOG = os.environ.get("TSF_KMSG_LOG", "/var/log.hdd/kmsg.log")
MAX_BYTES = int(os.environ.get("TSF_KMSG_MAX_BYTES", str(64 * 1024 * 1024)))


def rotate_if_needed(path):
    try:
        if os.path.getsize(path) > MAX_BYTES:
            os.replace(path, path + ".1")
    except OSError:
        pass


def main():
    rotate_if_needed(LOG)
    proc = subprocess.Popen(
        ["dmesg", "-w", "--time-format=iso"],
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
        bufsize=1,
    )
    with open(LOG, "a", buffering=1) as fh:
        while True:
            line = proc.stdout.readline()
            if not line:
                time.sleep(1)
                if proc.poll() is not None:
                    proc = subprocess.Popen(
                        ["dmesg", "-w", "--time-format=iso"],
                        stdout=subprocess.PIPE,
                        stderr=subprocess.DEVNULL,
                        text=True,
                        bufsize=1,
                    )
                    if proc.stdout is None:
                        return 1
                    continue
                continue
            fh.write(line if line.endswith("\n") else line + "\n")
            fh.flush()
            try:
                os.fsync(fh.fileno())
            except OSError:
                pass


if __name__ == "__main__":
    sys.exit(main())
