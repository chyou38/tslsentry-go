#!/usr/bin/env python3
"""TSL哨兵云 日志收集端（跑在用户服务器/本地虚拟机上）

盒子侧在 设置 → 个性化系统优化 → 实时日志回传 里填本服务地址，
默认 http://<本机Tailscale IP>:8642/logs。

POST /logs  body: {"v":"3.2.329","host":"SY910-01CD07","ts":"...","lines":[...],"state":{...}}
落盘：<root>/<host>/YYYY-MM-DD.jsonl，每行 {"ts","host","line"}，按天分文件，保留 30 天。
GET /health 返回存活与最近文件。

只用标准库，无第三方依赖。
"""
import json
import os
import sys
import time
import threading
from datetime import datetime, timedelta
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = os.environ.get("TSF_LOG_ROOT", os.path.expanduser("~/tsl-log-ship"))
BIND = os.environ.get("TSF_LOG_BIND", "0.0.0.0")
PORT = int(os.environ.get("TSF_LOG_PORT", "8642"))
TOKEN = os.environ.get("TSF_LOG_TOKEN", "")
KEEP_DAYS = int(os.environ.get("TSF_LOG_KEEP_DAYS", "30"))

_lock = threading.Lock()


def host_dir(host: str) -> str:
    safe = "".join(c for c in host if c.isalnum() or c in "-_.") or "unknown"
    d = os.path.join(ROOT, safe)
    os.makedirs(d, exist_ok=True)
    return d


def append(host: str, ts: str, lines):
    d = host_dir(host)
    day = (ts[:10] if len(ts) >= 10 else datetime.now().strftime("%Y-%m-%d"))
    path = os.path.join(d, day + ".jsonl")
    now = datetime.now().strftime("%Y-%m-%dT%H:%M:%S")
    with _lock, open(path, "a", encoding="utf-8") as fh:
        for line in lines:
            fh.write(json.dumps({"ts": ts or now, "host": host, "line": line}, ensure_ascii=False) + "\n")
        fh.flush()
        os.fsync(fh.fileno())


def prune():
    cutoff = datetime.now() - timedelta(days=KEEP_DAYS)
    for dirpath, _, files in os.walk(ROOT):
        for name in files:
            if not name.endswith(".jsonl"):
                continue
            p = os.path.join(dirpath, name)
            try:
                if datetime.fromtimestamp(os.path.getmtime(p)) < cutoff:
                    os.remove(p)
            except OSError:
                pass


class Handler(BaseHTTPRequestHandler):
    server_version = "TSFLogShip/1.0"

    def _json(self, code, obj):
        body = json.dumps(obj, ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.split("?")[0] != "/health":
            return self._json(404, {"ok": False})
        files = []
        for dirpath, _, names in os.walk(ROOT):
            for n in names:
                if n.endswith(".jsonl"):
                    p = os.path.join(dirpath, n)
                    files.append({"path": p, "size": os.path.getsize(p), "mtime": int(os.path.getmtime(p))})
        files.sort(key=lambda x: x["mtime"], reverse=True)
        self._json(200, {"ok": True, "root": ROOT, "files": files[:10]})

    def do_POST(self):
        if self.path.split("?")[0] != "/logs":
            return self._json(404, {"ok": False})
        if TOKEN and self.headers.get("Authorization", "") != "Bearer " + TOKEN:
            return self._json(401, {"ok": False, "msg": "token"})
        try:
            n = int(self.headers.get("Content-Length", "0"))
            payload = json.loads(self.rfile.read(n) or b"{}")
        except Exception as e:  # noqa: BLE001
            return self._json(400, {"ok": False, "msg": str(e)})
        lines = payload.get("lines") or []
        host = payload.get("host") or "unknown"
        ts = payload.get("ts") or ""
        if lines:
            append(host, ts, lines)
        self._json(200, {"ok": True, "saved": len(lines)})

    def log_message(self, fmt, *args):  # 静默，避免自己的访问日志刷屏
        return


def main():
    os.makedirs(ROOT, exist_ok=True)
    srv = ThreadingHTTPServer((BIND, PORT), Handler)
    print(f"TSF log receiver on {BIND}:{PORT}, root={ROOT}, keep={KEEP_DAYS}d", flush=True)
    threading.Thread(target=lambda: (time.sleep(3), prune()), daemon=True).start()
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
