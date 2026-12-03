# 设置项对照表

> 默认值来自 `DefaultSettings()`；范围来自 `normalizeSettings()`。
> “接口”列写 `settings` 表示 `POST /api/settings`（键名即 JSON key）；写具体路径表示专用接口。

## 界面与播放（设置 → 界面与播放）

| 项 | 键 | 范围/取值 | 默认 | 说明 |
| --- | --- | --- | --- | --- |
| 主界面显示系统状态与网速 | `set-topstat`（前端本地） | 开/关 | 开 | 只影响本机页面显示，不入 settings.json |
| 默认画质 | `qmode`（前端本地） | auto/orig/1080p/720p/480p | auto | 播放器默认档位 |
| 打开默认视角 | `open_view` | all/quad/front/back/left_pillar/right_pillar/left_repeater/right_repeater | all | 打开视频页默认视角 |
| 打开自动播放 | `open_autoplay` | true/false | true | 打开视频页是否自动播 |
| 老车模式（四路） | `old_car` | true/false | false | 仅显示前/左前翼/后/右前翼四路 |
| 预览时长（秒） | `preview_sec` | 5–120 | 30 | 首分钟封面/预览截取长度 |
| 播放不受并发限制 | `play_unlimited` | true/false | true | 点播跳过并发槽/核绑定/nice |
| 驾驶锁 | `drive_lock` | true/false | true | 车机写入时禁止读虚拟盘镜像 |

## 性能与并发（设置 → 性能与并发；`GET/POST /api/drive_lock`）

| 参数 | 范围 | 默认 | 说明 |
| --- | --- | --- | --- |
| `guard` | true/false | false | 总开关：开启后才应用下面的资源限制 |
| `play_unlimited` | true/false | true | 点播不受限 |
| `cpu_cores` | `0-3` 或 `0,1,2` | `0-3` | 允许使用的 CPU 核 |
| `q_slots` | 1–4 | 4 | 点播并发槽 |
| `car_slots` | 1–4 | 4 | 车机写盘并发 |
| `enc_threads` | 1–4 | 4 | 编码线程 |
| `bitrate_pct` | 50–200 | 100 | 码率百分比 |
| `ramp` | true/false | false | 启动爬坡（逐步加负载） |
| `comp_preheat` | true/false | true | 合成预热 |
| `pace` | true/false | false | 缓存写入限速（防抢车机 IO） |
| `on` | true/false | true | 行车锁开关 |

> `POST /api/drive_lock` 未带的键保持原值；只传 `{on:false}` 就只关行车锁。
> 表里是出厂默认；现场值可能已被调过（例如 `q_slots/car_slots/enc_threads` 可能是 3），改之前先 `GET /api/drive_lock` 看 `limits`。

## 缓存与归档（设置 → 缓存 / 虚拟磁盘）

| 项 | 键 | 范围 | 默认 | 说明 |
| --- | --- | --- | --- | --- |
| 归档保留天数 | `archive_retention_days` | 0–3650 | 0 | 0=不自动删 |
| 归档低水位 | `archive_low_water_pct` | 0–50 | 10 | 低于该百分比触发清理 |
| 预览低水位 | `preview_low_water_pct` | 5–30 | 10 | 预览缓存清理线 |
| 归档间隔（分钟） | `archive_interval_min` | 1–1440 | 10 | 归档任务周期 |
| 最近片段保留（分钟） | `recent_keep_min` | 60–10080 | 60 | RecentClips 保留 |
| 库保留天数 | `lib_ttl_days` | 1–180 | 7 | 作品库 TTL |
| 预热恢复间隔（分钟） | `prewarm_resume_min` | 1–1440 | 2 | 合成预热恢复 |
| 预热画质 | `prewarm_qs` | 字符串数组 | `["360p"]` | 预热档位 |

## 品牌 / 皮肤 / 语言

| 项 | 接口 | 参数 | 说明 |
| --- | --- | --- | --- |
| 品牌名 | `POST /api/brand/name` | `{"name":"..."}` | 空=默认 TSL哨兵云 |
| 品牌 Logo | `POST /api/upload/brand-logo` | 文件 | 也可 `GET /api/brand/logo` 读 |
| 品牌预览 | `POST /api/brand/preview` | `{"name","logo"}` | 不落盘预览 |
| 品牌重置 | `POST /api/brand/reset` | — | 恢复默认，需确认 |
| 网页背景/皮肤 | `GET /api/skins`、`POST /api/skin/activate`、`POST /api/upload/skin` | `{"id":...}` | 皮肤列表与启用 |
| 界面风格 | `settings` 的 `ui_style` | default/apple/claude/pixel | — |
| 语言 | `GET /api/skin` 返回语言项 + 界面切换 | — | 常用 zh/en |

## 地图 / 更新 / 认证

| 项 | 接口 | 说明 |
| --- | --- | --- |
| 高德 Key | `settings` 的 `amap_key` 或 `POST /api/amap/key` | 用于坐标反查街道 |
| 更新渠道 | `settings` 的 `update_channel` 或 `POST /api/ota/channel` | stable/beta/dev |
| 自动更新 | `settings` 的 `auto_update` | true/false |
| 检查更新 | `GET /api/ota/check`、`GET /api/ota/progress` | — |
| 执行更新/回滚 | `POST /api/ota/apply`、`POST /api/ota/rollback` | 破坏性，先确认 |
| 账号信息 | `GET /api/auth/info` | 不含密码 |
| 改用户名 | `POST /api/auth/user` | `{"user":"..."}` |
| 改密码 | `POST /api/auth/pass` | `{"old","new"}`；改完需重新登录 |

## 推送 / APP

| 项 | 接口 | 说明 |
| --- | --- | --- |
| 推送配置读取 | `GET /api/notify` | 渠道/地址/开关 |
| 保存推送 | `POST /api/notify/save` | JSON，字段同 GET |
| 测试推送 | `POST /api/notify/test` | 发一条测试 |
| 模拟告警 | `POST /api/notify/sim-alert` | 演示用 |
| APP 概览 | `GET /api/app/overview` | 设备/配对状态 |
| APP 通知 | `GET /api/app/notifications`、`POST /api/app/ack` | — |
| 轮换 APP Token | `POST /api/app/token/rotate` | 旧设备需重新配对 |

## 网络 / USB / 存储

| 项 | 接口 | 说明 |
| --- | --- | --- |
| 网络总览 | `GET /api/net`、`GET /api/net_kind` | 有线/无线/热点 |
| 有线设置 | `POST /api/net/wired` | dhcp/static |
| WiFi 扫描/连接/保存/自动/忘记 | `POST /api/net/wifi/scan`、`/api/net/wifi`、`/api/net/wifi/save`、`/api/net/wifi/auto`、`/api/net/wifi/forget` | — |
| 热点 | `POST /api/net/ap` | 开关/SSID/密码 |
| 蓝牙 | `POST /api/net/bt/scan`、`/api/net/bt`、`/api/net/bt/pair`、`/api/net/bt/pan`、`/api/net/bt/remove` | — |
| USB 状态 | `GET /api/usb`、`GET /api/usb/guard` | 连接/自愈狗 |
| 连接/断开 U 盘 | `POST /api/usb/attach`、`/api/usb/detach` | 会中断车机读取，需确认 |
| 存储状态 | `GET /api/storage/status` | 余量/镜像/护栏档位 |
| 存储重建信息/进度 | `GET /api/storage/rebuild/info`、`/api/storage/rebuild/progress` | — |
| 重建（危险） | `POST /api/storage/rebuild/start`、`/api/storage/rebuild/tools/install` | 先确认，会停 gadget |
| 格式化（危险） | `POST /api/storage/format` | 清空数据盘，必须二次确认 |

## 系统优化 / 日志 / 体检

| 项 | 接口 | 说明 |
| --- | --- | --- |
| 日志回传开关/地址/间隔 | `GET/POST /api/logs/ship` | 详见 `tsl-logship-setup` |
| 最近日志 | `GET /api/logs/tail?n=200` | 内存环 1200 行 |
| 实时日志 | `GET /api/logs/stream` | SSE |
| 系统体检 | `GET /api/doctor` | 只读检查 |
| 体检历史 | `GET /api/doctor/history` | — |
| 清空体检历史 | `POST /api/doctor/history/clear` | — |
| 版本 | `GET /api/ver` | 需登录 |
