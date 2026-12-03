---
name: tsl-sentry-settings
description: TSL哨兵云 / TeslaBox 全功能设置助手。回答“某个功能怎么配、在哪配、参数怎么填”，并通过 Web API 查看/修改所有可改项：画质与播放、性能与并发、行车锁、缓存与存储、USB/虚拟磁盘、网络、推送通知、APP、品牌与皮肤、语言、地图、更新、日志回传、系统体检。当用户问 TSL哨兵云设置、想改盒子配置、或要把一套配置批量应用时使用。
---

# TSL哨兵云 全量配置

## 先做三件事（缺一不可）

1. 拿到盒子地址和网页账号：`--box http://<IP> --user <账号> --pass <密码>`（默认 `admin/admin123`，随盒子不同）。
2. 跑一次现状审计，禁止盲改：

   ```sh
   sh scripts/tsf-audit.sh --box http://<IP> --user <账号> --pass <密码>
   ```

3. 按用户原话定位功能，查 `references/settings.md` 的“界面路径 / 接口 / 键名”三列，再决定用接口还是让用户在界面点（UI-only 项必须说明无法代改）。

## 改配置的两种方式

- **界面**（推荐给最终用户）：个性化 → 对应页签（个人信息 / 推送 / APP 设置 / 车辆个性化 / 虚拟磁盘 / 网络设置 / 系统体检 / 设置）。
- **接口**（适合批量、远程、无浏览器）：

  ```sh
  # 读
  sh scripts/tsf-api.sh --box http://<IP> --user u --pass p get /api/settings
  # 写普通设置（自动按类型转换 bool/number/array）
  sh scripts/tsf-api.sh ... settings open_view=all preview_sec=30 old_car=true
  # 写性能/行车锁
  sh scripts/tsf-api.sh ... post /api/drive_lock '{"guard":true,"cpu_cores":"0-3","q_slots":4}'
  ```

## 回答用户时按这个结构

1. 一句话结论：这个功能在哪、默认值是什么。
2. 操作路径：界面点哪里（页签名 + 区块名），或给一条可复制的接口命令。
3. 参数与影响：取值范围、默认、改了会怎样（性能/存储/车机写入优先级）。
4. 复核：给出验证命令或让用户看哪个状态。

## 硬约束

- 改之前先 `get` 原值，改完再 `get` 复核；不要直接编辑 `settings.json`，也不要重启 `tslsentryd`（保存接口会热生效）。
- 涉及 `storage/format`、`storage/rebuild/start`、`ota/apply`、`brand/reset`、`auth/pass` 这类破坏性或不可逆操作，必须先向用户确认，再做。
- 车机正在写入时不动 USB 挂载、不做存储重建；`drive_lock` 保持开启是默认安全姿态。
- 日志回传、掉盘取证等专项，见 `tsl-logship-setup` Skill。

## 常用问答速查

| 用户说 | 去哪 | 关键项 |
| --- | --- | --- |
| 默认打开几路 / 自动播放 | 设置 → 界面与播放 | `open_view`、`open_autoplay` |
| 车机老款只有四路 | 设置 → 界面与播放 | `old_car` |
| 点播卡、转码慢 | 设置 → 性能与并发 | `drive_lock` POST 的 `guard/play_unlimited/cpu_cores/q_slots/car_slots/enc_threads/bitrate_pct/ramp/comp_preheat` |
| 行车中别读我 U 盘 | 设置 → 性能与并发 | `drive_lock` 的 `on` |
| 缓存写入太猛 | 设置 → 性能与并发 | `drive_lock` 的 `pace` |
| 预览几秒、保留几天 | 设置 → 界面与播放 / 缓存 | `preview_sec`、`archive_retention_days`、`archive_low_water_pct` |
| 改名 / 换 Logo / 换皮肤 | 设置 → 品牌 / 网页背景 | `/api/brand/name`、`/api/upload/brand-logo`、`/api/skin/activate` |
| 语言 | 设置 → 语言 | `/api/skin` 旁的语言列表，或界面切换 |
| 地图反查街道 | 设置 → 地图与地点 | `amap_key`（或 `/api/amap/key`） |
| 更新渠道 / 自动更新 | 设置 → 更新 | `update_channel`、`auto_update`、`/api/ota/check` |
| 推送到飞书/微信 | 推送 | `/api/notify`、`/api/notify/save`、`/api/notify/test` |
| 手机 APP 配对 | APP 设置 | `/api/app/overview`、`/api/app/token/rotate` |
| 网络/WiFi/热点/蓝牙 | 网络设置 | `/api/net`、`/api/net/wifi`、`/api/net/ap`、`/api/net/bt` |
| U 盘连接/断开 | 虚拟磁盘 | `/api/usb`、`/api/usb/attach`、`/api/usb/detach` |
| 存储用量 / 重建 / 格式化 | 虚拟磁盘 | `/api/storage/status`、`/api/storage/rebuild/*`、`/api/storage/format`（危险） |
| 体检 / 历史 | 系统体检 | `/api/doctor`、`/api/doctor/history` |
| 日志回传 | 设置 → 个性化系统优化 | `/api/logs/ship` |

完整键名、默认值、取值范围和全部接口见 `references/settings.md` 与 `references/api.md`。
