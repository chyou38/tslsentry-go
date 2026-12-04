---
name: tsl-logship-setup
description: 在 TSL哨兵云 / TeslaBox 类盒子上开启“运行日志实时回传”，并在用户自己的服务器上部署日志收集端、验证链路与排障。当用户提到日志回传、日志上传到服务器、掉盘/重启取证、远程看盒子日志、TSL哨兵云日志收集端时使用。支持 v3.2.330 及以上的内置接口，也给出旧固件的独立推送兜底方案。
---

# TSL哨兵云 日志回传配置

目标：盒子按秒级把运行日志推送到用户自己的服务器并落盘，掉盘/硬重启后仍能追溯现场。

## 先确认三件事

1. 盒子版本：`curl -s http://<盒子地址>/api/ver` 返回 `v >= 3.2.330` 才走内置接口；低于此版本用 `scripts/box-push-standalone.py`（3.2.329 的队列会重复补发，不要用）。
2. 服务器地址：优先用 Tailscale/WireGuard 内网 IP（如 `100.x.x.x`），不要直接暴露公网。
3. 端口：默认 `8642`，只需服务器放行该端口；盒子只主动外连，不需要开端口。

## 三步配置

### 1. 服务器：部署收集端（`scripts/install-receiver.sh`）

```sh
# root：装成系统服务（推荐）
sudo sh scripts/install-receiver.sh --port 8642 --bind 0.0.0.0
# 普通用户：装到 ~/bin 并自启（无 systemd 用户实例时用 nohup 自愈循环）
sh scripts/install-receiver.sh --user --port 8642
```

验证：`curl http://127.0.0.1:8642/health` 返回 `{"ok": true, ...}`。
落盘位置默认 `~/tsl-log-ship/<盒子主机名>/YYYY-MM-DD.jsonl`，按天分文件、保留 30 天。

可选：设 `TSF_LOG_TOKEN=<随机串>` 后，盒子侧要带同样的 token，收集端会校验 `Authorization: Bearer`。

### 2. 盒子：开启回传（`scripts/box-enable.sh`）

```sh
sh scripts/box-enable.sh \
  --box http://<盒子地址> --user <网页账号> --pass <网页密码> \
  --receiver http://<服务器IP>:8642/logs --interval 5
```

脚本会登录盒子的 Web（`u/p` 表单字段）、写入 `settings.json` 的 `log_ship_*`、立即试推一次并回读状态。
等价的界面路径：个性化 → 设置 → 个性化系统优化 → 打开“实时日志回传”、填地址、选间隔、保存。

后端接口（均需登录 Cookie）：

| 接口 | 用途 |
| --- | --- |
| `GET /api/logs/stream?n=100` | SSE 实时日志流 |
| `GET /api/logs/tail?n=200` | 最近 N 行（内存环，最多 1200） |
| `GET/POST /api/logs/ship` | 读/写开关、地址、间隔、token |
| `POST /api/logs/test` | 立即试推一次 |

回传队列上限 1200 行，服务器离线只积压不阻塞车机写入，恢复后自动补发。

### 3. 验证链路

```sh
# 盒子侧状态：last_ok 有时间、dropped=0
curl -s -b cookie.txt http://<盒子地址>/api/logs/ship
# 服务器侧：文件在增长
tail -2 ~/tsl-log-ship/<盒子主机名>/$(date +%F).jsonl
```

## 旧固件兜底（版本 < 3.2.330）

在盒子上跑 `scripts/box-push-standalone.py`：

```sh
TSF_RECEIVER=http://<服务器IP>:8642/logs TSF_INTERVAL=5 \
  python3 scripts/box-push-standalone.py
```

它用 `journalctl -f` 采集、批量 POST，同样带主机名与时间戳；用 `nohup`/systemd 常驻即可。

## 排障

| 现象 | 处理 |
| --- | --- |
| `/api/logs/ship` 返回 401 | 先登录拿 Cookie；登录字段是 `u` / `p`，不是 `user`/`pass` |
| `last_err` 为 connection refused / timeout | 检查服务器进程、端口、防火墙、Tailscale 是否互 ping |
| 返回 404 | 盒子版本低于 3.2.330，改用独立推送脚本 |
| `queued` 只涨不降 | 收集端没回 2xx；看收集端日志与 token 是否一致 |
| 想减少噪声 | 收集端按关键词过滤（NetworkManager 等），或盒子侧间隔调到 15/60 秒 |

## 边界

- 只推给用户自己的服务器，不要写入第三方地址。
- journal 可能含位置、URL 参数等运行信息，收集端不要公开到公网。
- 回传不落盒子存储盘、不碰车机镜像与录像，开启期间不影响车机写入优先级。
