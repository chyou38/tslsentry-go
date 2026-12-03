# API 一览（TSL哨兵云 v3.2.330+）

所有 `/api/*` 需登录（Cookie `tsf_sess`）；登录：`POST /login`，表单 `u` / `p`。

## 配置读写

- `GET /api/ver` 版本
- `GET /api/settings` / `POST /api/settings` 普通设置（见 settings.md）
- `GET /api/drive_lock` / `POST /api/drive_lock` 行车锁 + 性能限制
- `GET/POST /api/logs/ship`、`GET /api/logs/tail`、`GET /api/logs/stream`、`POST /api/logs/test`
- `GET /api/auth/info`、`POST /api/auth/user`、`POST /api/auth/pass`
- `GET /api/brand/logo`、`POST /api/brand/name`、`/api/brand/preview`、`/api/brand/reset`、`/api/upload/brand-logo`
- `GET /api/skins`、`GET /api/skin`、`POST /api/skin/activate`、`POST /api/upload/skin`、`DELETE /api/skin/{id}`
- `GET /api/ui/style`、`POST /api/ui/style`
- `GET /api/amap/key`、`POST /api/amap/key`
- `GET /api/ota/check`、`GET /api/ota/progress`、`POST /api/ota/channel`、`/api/ota/auto`、`/api/ota/apply`、`/api/ota/rollback`

## 通知与 APP

- `GET /api/notify`、`POST /api/notify/save`、`/api/notify/test`、`/api/notify/sim-alert`
- `GET /api/app/overview`、`/api/app/notifications`、`POST /api/app/ack`、`/api/app/test`、`/api/app/token/rotate`
- `GET /api/app/poll`、`GET /api/app/ws`、`GET /api/app/prepare`（APP 专用免登录 token）

## 网络

- `GET /api/net`、`GET /api/net_kind`
- `POST /api/net/wired`、`/api/net/wifi`、`/api/net/wifi/scan`、`/api/net/wifi/save`、`/api/net/wifi/auto`、`/api/net/wifi/forget`
- `POST /api/net/ap`、`/api/net/confirm`
- `POST /api/net/bt`、`/api/net/bt/scan`、`/api/net/bt/pair`、`/api/net/bt/pan`、`/api/net/bt/remove`

## USB / 存储

- `GET /api/usb`、`GET /api/usb/guard`、`DELETE /api/usb`
- `POST /api/usb/attach`、`/api/usb/detach`
- `GET /api/storage/status`、`/api/storage/rebuild/info`、`/api/storage/rebuild/progress`、`/api/storage/rebuild/tools/progress`、`/api/storage/init/progress`
- `POST /api/storage/use`、`/api/storage/init`、`/api/storage/format`、`/api/storage/rebuild/start`、`/api/storage/rebuild/tools/install`

## 内容 / 播放（了解即可，配置一般不碰）

`/api/events`、`/api/events_meta`、`/api/live`、`/api/live/status`、`/api/telemetry`、`/api/variant_state`、`/api/library*`、`/api/composite/stream`、`/api/stitch*`、`/api/export/burn`、`/api/download`、`/api/file`、`/api/fm`、`/api/browse`、`/api/usb/browse`、`/api/upload/*`、`/api/share/build`、`/api/push/upload`、`/api/speedtest`、`/api/uptest`、`/api/doctor*`

> 破坏性接口：`storage/format`、`storage/rebuild/start`、`ota/apply`、`ota/rollback`、`brand/reset`、`auth/pass`。调用前必须让用户明确确认。
