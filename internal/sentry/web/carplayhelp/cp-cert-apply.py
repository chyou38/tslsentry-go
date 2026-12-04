#!/usr/bin/env python3
"""Save a DuckDNS name, let DashPlay issue the certificate, then restart once to load it.

DashPlay's own-domain worker installs state/tls/own/fullchain.pem but only boxnet
loads that certificate at startup.  This helper restarts dashplay first (so the
worker starts), waits for the certificate, restarts once more, and confirms
leaf.san.json points at the new certificate.
"""
import hashlib
import json
import pathlib
import subprocess
import sys
import time

STATE = pathlib.Path("/opt/dashplay/state")
STATUS = STATE / "own-domain.json"
CHAIN = STATE / "tls" / "own" / "fullchain.pem"
SAN = STATE / "tls" / "leaf.san.json"
IMAGE = pathlib.Path("/mnt/tsf-storage/images/teslacam.img")


def wait_car_idle(limit=60):
    """Car writes the USB image first; a DashPlay restart must not cut into a burst."""
    end = time.time() + limit
    while time.time() < end:
        try:
            if not IMAGE.exists() or time.time() - IMAGE.stat().st_mtime >= 20:
                return
        except OSError:
            return
        time.sleep(2)


def restart():
    wait_car_idle()
    subprocess.run(["systemctl", "restart", "dashplay"], check=False,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def phase():
    try:
        return str(json.loads(STATUS.read_text()).get("phase") or "")
    except (OSError, ValueError):
        return ""


def own_marker():
    try:
        return str(json.loads(SAN.read_text()).get("own") or "")
    except (OSError, ValueError):
        return ""


restart()
deadline = time.time() + 600
while time.time() < deadline:
    if phase() == "ready" and CHAIN.is_file() and CHAIN.stat().st_size > 0:
        break
    time.sleep(5)
else:
    print("certificate did not become ready in time", file=sys.stderr)
    sys.exit(3)

restart()
digest = hashlib.sha256(CHAIN.read_bytes()).hexdigest()[:16]
limit = time.time() + 60
while time.time() < limit:
    if own_marker() == digest:
        print("certificate active: " + digest)
        sys.exit(0)
    time.sleep(2)
print("certificate installed but not active yet: " + digest, file=sys.stderr)
sys.exit(4)
