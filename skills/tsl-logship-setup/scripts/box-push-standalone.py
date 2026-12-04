#!/usr/bin/env python3
"""旧固件兜底：没有 /api/logs/* 的盒子也能把 journal 推到收集端。

用法：
  TSF_RECEIVER=http://<服务器>:8642/logs TSF_INTERVAL=5 \
  python3 box-push-standalone.py

依赖仅 python3 标准库；队列上限 1200 行，服务器离线只积压不阻塞。
"""
import json
import os
import socket
import subprocess
import sys
import threading
import time
import urllib.request

RECEIVER = os.environ.get("TSF_RECEIVER", "")
INTERVAL = int(os.environ.get("TSF_INTERVAL", "5"))
TOKEN = os.environ.get("TSF_LOG_TOKEN", "")
QUEUE_MAX = 1200
BATCH = 300
HOST = socket.gethostname() or "unknown"

if not RECEIVER:
    sys.exit("需要 TSF_RECEIVER=http://<服务器>:8642/logs")

lock = threading.Lock()
queue = []


def collect():
    while True:
        p = subprocess.Popen(
            ["journalctl", "-f", "-n", "0", "-o", "short-precise"],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, bufsize=1,
        )
        for line in p.stdout:
            line = line.rstrip("\n")
            if not line:
                continue
            with lock:
                queue.append(line)
                if len(queue) > QUEUE_MAX:
                    del queue[: len(queue) - QUEUE_MAX]
        time.sleep(2)


def push():
    with lock:
        batch = queue[:BATCH]
    if not batch:
        return
    body = json.dumps({
        "v": "standalone", "host": HOST,
        "ts": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "lines": batch,
    }).encode()
    req = urllib.request.Request(RECEIVER, data=body, headers={"Content-Type": "application/json"})
    if TOKEN:
        req.add_header("Authorization", "Bearer " + TOKEN)
    try:
        with urllib.request.urlopen(req, timeout=8) as r:
            if 200 <= r.status < 300:
                with lock:
                    del queue[: len(batch)]
    except Exception as e:  # noqa: BLE001
        print("push failed:", e, file=sys.stderr)


threading.Thread(target=collect, daemon=True).start()
while True:
    push()
    time.sleep(max(1, INTERVAL))
