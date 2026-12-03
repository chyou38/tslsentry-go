#!/bin/sh
# 在“服务器”上部署 TSL哨兵云 日志收集端（幂等）
#   root:  sudo sh install-receiver.sh [--port 8642] [--bind 0.0.0.0] [--root /path]
#   普通:  sh install-receiver.sh --user [--port 8642]
# 环境变量：TSF_LOG_TOKEN（可选，非空时收集端校验 Bearer）
set -eu

PORT=8642
BIND=0.0.0.0
ROOT=""
USER_MODE=0
AS_USER=""

while [ $# -gt 0 ]; do
  case "$1" in
    --port) PORT="$2"; shift 2 ;;
    --bind) BIND="$2"; shift 2 ;;
    --root) ROOT="$2"; shift 2 ;;
    --user) USER_MODE=1; shift ;;
    --as-user) AS_USER="$2"; shift 2 ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
done

D="$(cd "$(dirname "$0")" && pwd)"
PY="$(command -v python3 || true)"
[ -n "$PY" ] || { echo "缺少 python3" >&2; exit 2; }

if [ "$USER_MODE" = "1" ] || [ "$(id -u)" != "0" ]; then
  # ---------- 普通用户模式 ----------
  ROOT="${ROOT:-$HOME/tsl-log-ship}"
  mkdir -p "$HOME/bin" "$ROOT"
  install -m755 "$D/receiver.py" "$HOME/bin/tsf-log-receiver.py"
  cat > "$HOME/bin/tsf-log-receiver.sh" <<EOF
#!/bin/sh
export TSF_LOG_BIND="$BIND"
export TSF_LOG_PORT="$PORT"
export TSF_LOG_ROOT="$ROOT"
export TSF_LOG_TOKEN="\${TSF_LOG_TOKEN:-}"
export TSF_LOG_KEEP_DAYS="\${TSF_LOG_KEEP_DAYS:-30}"
while :; do
  $PY "\$HOME/bin/tsf-log-receiver.py" >> "$ROOT/receiver.out" 2>&1
  sleep 3
done
EOF
  chmod +x "$HOME/bin/tsf-log-receiver.sh"
  echo "已安装到 $HOME/bin；启动：setsid nohup $HOME/bin/tsf-log-receiver.sh >/dev/null 2>&1 &"
  echo "如需开机自启，可把上面这行加入 crontab 的 @reboot（crontab -e）。"
else
  # ---------- root / systemd 模式 ----------
  TARGET_USER="${AS_USER:-root}"
  ROOT="${ROOT:-/var/lib/tsl-log-ship}"
  install -d -m755 "$ROOT"
  install -m755 "$D/receiver.py" /usr/local/bin/tsf-log-receiver.py
  cat > /etc/systemd/system/tsf-log-receiver.service <<EOF
[Unit]
Description=TSL log receiver
After=network-online.target

[Service]
User=$TARGET_USER
Environment=TSF_LOG_BIND=$BIND
Environment=TSF_LOG_PORT=$PORT
Environment=TSF_LOG_ROOT=$ROOT
Environment=TSF_LOG_TOKEN=${TSF_LOG_TOKEN:-}
Environment=TSF_LOG_KEEP_DAYS=30
ExecStart=$PY /usr/local/bin/tsf-log-receiver.py
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF
  chown -R "$TARGET_USER" "$ROOT" 2>/dev/null || true
  systemctl daemon-reload
  systemctl enable --now tsf-log-receiver.service >/dev/null 2>&1
  systemctl is-active tsf-log-receiver.service
  echo "收集端已启动：http://$BIND:$PORT/logs，落盘 $ROOT"
fi
