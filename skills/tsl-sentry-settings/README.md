# TSL哨兵云 全量配置 Skill（分享版）

这套文件是给**别的 AI 助手**看的说明书 + 可直接跑的脚本。别人拿到文件夹，交给任意支持 Skill / 长文档的 AI，就能查、能改 TSL哨兵云盒子的所有常用设置。

## 适用对象

- 盒子固件：TSL哨兵云 **v3.2.330 及以上**（更低版本缺少 `log_ship` 等接口，脚本仍可用，相关项会返回 404）。
- 能访问盒子网页：`http://<盒子IP>/`，账号默认 `admin / admin123`（以盒子 `auth.conf` 为准）。

## 三种用法

1. **只想知道怎么配**：把 `SKILL.md` + `references/settings.md` 发给 AI，问“XX 功能怎么设置”，它会按“界面路径 → 接口 → 参数 → 影响”回答。
2. **让 AI 远程改**：把整个文件夹（或单文件版）发给 AI，并给它盒子地址和账号，它会先跑审计、再按需调用接口。
3. **自己手动改**：看 `references/settings.md`，按界面路径点，或用 `scripts/tsf-api.sh` 复制命令执行。

## 目录

```
tsl-sentry-settings/
├── SKILL.md                      # AI 入口：流程、约束、速查表
├── README.md                     # 本文件（给人看）
├── references/
│   ├── settings.md               # 全部设置项：界面/键名/范围/默认/影响
│   └── api.md                    # 全部配置类接口
└── scripts/
    ├── tsf-api.sh                # 登录 + get/post/settings 一条命令搞定
    └── tsf-audit.sh              # 一次性读出全部现状，改前改后对照
```

## 最短上手

```sh
# 1. 看现状
sh scripts/tsf-audit.sh --box http://192.168.70.185 --user admin --pass admin123

# 2. 改一项（例：默认视角改成四路、预览 60 秒）
sh scripts/tsf-api.sh --box http://192.168.70.185 --user admin --pass admin123 \
  settings open_view=quad preview_sec=60

# 3. 性能/行车锁
sh scripts/tsf-api.sh --box http://192.168.70.185 --user admin --pass admin123 \
  post /api/drive_lock '{"guard":true,"q_slots":3,"car_slots":3,"enc_threads":3,"bitrate_pct":100}'
```

## 安全说明

- 改前先 `GET` 原值，改后 `GET` 复核；不要手改 `settings.json`，不要重启服务。
- 破坏性操作（`storage/format`、`storage/rebuild/start`、`ota/apply`、`ota/rollback`、`brand/reset`、`auth/pass`）必须先确认。
- `GET /api/notify` 会返回 `app_token`、`webhook`、`receive_id` 等敏感值；分享截图或日志前先打码。
- 车机正在写入时不要动 USB 挂载和存储重建；`drive_lock` 默认保持开启。

## 版本

- 适配：TSL哨兵云 v3.2.330+（2026-12）
- 已实机验证：`SY910-01CD07`（3.2.330），审计与 `settings` 写入均返回 `{"ok":true}`。
