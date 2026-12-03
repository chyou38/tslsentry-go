# TSL哨兵云 运维套件（deploy/ops）

一次性安装：

```sh
sudo sh deploy/ops/install.sh
```

## 套件清单

| 单元 | 周期 | 作用 |
| --- | --- | --- |
| `tsf-stage-gc` | 10 min | 台阶缓存上限 2GiB + TTL 清理 |
| `tsf-space-fallback` | 1 min | 进程外兜底清理，只在 XFS 余量低于 `max(8GiB,5%)` 时动手 |
| `tsf-trim` | 30 min | 车机离线窗口对 `teslacam.img` 做 TRIM |
| `tsf-blackbox` | 3 s | 运行状态采样（sda/挂载/UDC/服务/内存/余量）落 eMMC |
| `tsf-kmsg-persist` | 实时 | 内核日志写 `/var/log.hdd/kmsg.log`，逐行 fsync |
| `tsf-journal-persist` | 实时 | journal 镜像到 `/var/log.hdd/journal-tail.log` |
| `tsf-usb-guard` | 30 s | 连续两次异常才自愈：摘 LUN → HUB 复位 → 重挂 → 挂回 → 起服务 |
| `tsf-usb-power` | 开机 | 关闭 USB 运行时自动挂起，flash/hub 常供电 |
| `tsf-pstore-save` | 开机 | 复制 `/sys/fs/pstore` 到 `/var/log.hdd/pstore/` |

系统级配置：

- `/etc/sysctl.d/99-tsf-stability.conf`：`hung_task_panic=0`、`panic_on_oops=0`、`vm.panic_on_oom=0` —— 掉盘卡死时服务降级，不让整机重启断录。
- `/etc/systemd/journald.conf.d/90-tsf-journald.conf`：`Storage=persistent`、`SystemMaxUse=256M`。

## 掉盘取证顺序

1. `cat /var/log.hdd/blackbox.log | tail -30` —— 最后 90 秒的盘/挂载/服务状态。
2. `tail -60 /var/log.hdd/kmsg.log` —— 内核报错（`USB disconnect`、`I/O error`、`XFS`）。
3. `tail -60 /var/log.hdd/journal-tail.log` —— 服务重启、OOM、gadget 事件。
4. `ls /var/log.hdd/pstore/` —— 若有文件，说明上次是内核 panic，文件名带时间。
5. `cat /var/log.hdd/tsf-usb-guard.log` —— 自愈是否触发、第几次、结果。

## 约束

- `tsf-usb-guard` 只在盘已消失时动作，健康状态绝不碰盘、不碰 LUN。
- 自愈动作前先停 `tslsentryd`、摘 LUN，避免车机端继续对空盘发 I/O。
- 10 分钟内最多修一次，防止复位风暴。
