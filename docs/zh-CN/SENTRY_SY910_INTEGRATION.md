# SY910 哨兵云 Go 版集成说明

**适用版本：** TSL哨兵云 3.2.220（`beta` 分支）
**目标：** 把 SY910 上原本由 `sentry-viewer.py` 承担的整站服务迁入 `tslsentry-go`，UI、设置项、存储目录和 USB OTG 行为保持与 Python 版一致。

## 1. 代码位置

```
cmd/tslsentryd/              入口，监听 TSF_PORT 或 -addr
internal/sentry/config/      tesla-sentry.conf + TSF_* 环境变量、settings.json
internal/sentry/imgsrc/      teslacam.img 的只读 exFAT 解析（不挂载镜像）
internal/sentry/clips/       clips.json 索引、事件聚合、RecentClips moov 过滤
internal/sentry/media/       原片 Range、缩略图、六路 fMP4 合成
internal/sentry/gadget/      Linux configfs USB Mass Storage（UDC/LUN）
internal/sentry/web/         HTTP 路由、登录、UI 静态资源
internal/sentry/web/assets/  从 Python 版原样抽取的 index.html/app.js/app.css 等
version.json                 3.2.220
```

构建：

```bash
export PATH=$HOME/go/bin:$PATH
export GOPROXY=https://goproxy.cn,direct
export GOTOOLCHAIN=auto
go build -o bin/tslsentryd ./cmd/tslsentryd
```

二进制可以直接替换 `sentry-viewer` 软链，systemd 服务名保持 `tesla-sentry.service` 不变。

## 2. UI 保留方式

- `index.html`、`app.js`、`app.css`、`login.html`、`sw.js` 全部来自 Python 版内嵌字符串，未重写布局或交互。
- 服务端在 `/s.js` 前注入 `window.__I18N`、`window.__LANGS`，并替换 `__CAT_NAMES__`、`__PREVIEW_SEC__`。
- `/index.html` 注入 `__APP_VER__`；`ui_style` 非默认时给 `<html>` 加 `data-style`。
- `settings.json` 键名、默认值和校验规则沿用 Python 版：`auto_update/update_channel/ui_style/brand_name/brand_logo/open_view/open_autoplay/amap_key/drive_lock/archive_pace/drive_perf/perf_guard/play_unlimited/cpu_cores/q_slots/car_slots/enc_threads/nice/bitrate_pct/ramp/comp_preheat/prewarm_resume_min/preview_sec/prewarm_qs/archive_interval_min/archive_retention_days/archive_low_water_pct/preview_low_water_pct/lib_ttl_days`。
- 未上传自定义图标时，`/api/brand/logo` 返回内置 SVG，避免前端破图；上传后仍读 `brand/` 目录原文件。

## 3. 存储设计原样内置

| Python 变量 | Go 字段 | 默认 |
|---|---|---|
| `TSF_CACHE` | `CacheDir` | `<runtime>/cache`，也是 `/archive` 虚拟前缀的真实根 |
| `TSF_IMG` | `ImgPath` | `/root/teslacam.img` |
| `TSF_STAGE` | `StageDir` | 默认跟随 `CacheDir`，用于把镜像片段物化给 ffmpeg |
| `IndexDir` | `IndexDir` | `<cache>/index`，读 `clips.json` |
| `DerivedDir` | `DerivedDir` | `<cache>/derived` |
| `ResDir` | `ResDir` | `<cache>/res-cache` |
| `ThumbDir` | `ThumbDir` | `<cache>/thumbs` |
| `TSF_PREVIEW_CACHE` | `PreviewDir` | `<runtime>/preview-cache` |
| 合成缓存 | `CompCacheDir` / `CompEvDir` | `<runtime>/fmp4-cache` 与 `ev/` |
| `TSF_COMP_PART_DIR` | `CompPartDir` | `/dev/shm/tsf-comp` |

关键约束：

1. `teslacam.img` 由 gadget 独占导出给车机，Linux 侧**不挂载**；Go 用 `imgsrc` 按 exFAT 结构只读解析（MBR/VBR、FAT 链、目录项、UTF-16 名、20 秒缓存），`Open` 返回 `io.ReadSeeker` 供 `http.ServeContent` 做 Range。
2. 缓存区真实文件优先；没有才回源镜像。URL 始终是 `/media/<分类>/<事件>/<文件>`。
3. `RecentClips` 最新 3 条按 Python `_src_tail_moov` 规则过滤：文件头或尾 256KB 内出现 `moov` 才算完成，避免点开报 `moov atom not found`。
4. 合成 key 仍按路径排序、size、mtime、路数、tail 做 sha1；单格 480 宽；Sentry/Saved 走事件池，浏览走普通池；输出 fMP4 边写边发，完成后 remux `+faststart` 并写 `.meta`。
5. 缩略图按来源身份、size、mtime、秒数哈希，`ffmpeg -ss t -frames:v 1 -vf scale=480:-2` 生成，镜像原片不整片落盘。

## 4. USB OTG / configfs

`internal/sentry/gadget` 全部通过标准 configfs 属性文件操作，不调用 `nmcli/iw`，也不格式化或挂载镜像：

- 发现：`TSF_GADGET` 优先；否则 `/sys/kernel/config/usb_gadget` 下找带 `configs` 的 gadget（兼容 `sy910`、`g1`）。
- 读取：`UDC`、`/sys/class/udc/<udc>/state|current_speed|maximum_speed`、`strings/0x409/serialnumber`、`functions/mass_storage.*/lun.0/file`。
- 弹出：向 `UDC` 写换行（0 字节写不会触发内核解绑），确认读回为空。
- 换介质：只写 `functions/mass_storage.*/lun.0/file`，要求 gadget 已解绑。
- 恢复导出：写回镜像路径后，把 UDC 名写回 `UDC`。

安全守卫（最高优先级）：

- `POST /api/usb/attach` 若检测到 `teslacam.img` 在 30 秒内被修改（车机正在写），直接返回 `409`，不碰 UDC；只有显式 `force=1` 才允许抢。
- 浏览/合成/缩略图对镜像只读，不会写回镜像，不影响车机追加。
- 恢复导出失败时保留 LUN 路径，前端可重试，不会删除 gadget 配置。

## 5. HTTP 路由

已按 Python 版同名路径实现（前端不用改）：

`/`、`/s.css`、`/s.js`、`/sw.js`、`/manifest.webmanifest`、`/icon-*.png`、`/login`、`/logout`

`/api/ver`、`/api/health`、`/api/events`、`/api/events_meta`、`/api/settings`、`/api/drive_lock`、`/api/ui/style`、`/api/brand/name|logo|reset`、`/api/ota/channel`、`/api/prewarm_policy`、`/api/prewarm_now`、`/api/prewarm_stats`、`/api/archive_retention`、`/api/archive_sched`、`/api/storage/status`、`/api/usb/guard|attach|detach|browse`、`/api/net_kind`、`/api/live`、`/api/live/status`、`/api/ovthumb`、`/api/comp_meta`、`/api/composite/stream`、`/api/thumb...`、`/media/...`、`/thumb/...`、`/dl`、`/api/file`、`/api/auth/info`、`/api/playback/*`、`/api/ota/check`（只读状态）。

尚未迁移的写操作（网络配置、OTA 应用、推送、皮肤/字体上传、作品库、格式化等）统一返回 `501 {"ok":false,"msg":"该接口在 Go 版尚未迁移：<path>"}`，不会返回 HTML 冒充成功。

## 6. 认证

- `auth.conf` 或 `TSF_AUTH_USER/PASS/SHA256/SECRET/TTL` 存在密码即全站开启；未配置则关闭。
- Cookie `tsf_sess=<exp>.<hmac 前 32 位>`；兼容 Basic Auth；登录页字段 `u/p/next`，占位符与 Python 版一致。
- 登录失败限速未在 Go 版实现，当前仅做恒定时间比较，后续补。

## 7. 本地 3344 演示实例

```bash
cd ~/tslusb/teslabox
TSF_DIR=/tmp/tsf-demo/rt \
TSF_CACHE=/tmp/tsf-demo/cache \
TSF_IMG=/tmp/tsf-demo/teslacam.img \
TSF_FFMPEG=$HOME/.local/bin/ffmpeg \
TSF_FFPROBE=$HOME/.local/bin/ffprobe \
./bin/tslsentryd -addr :3344
```

演示数据：`SentryClips` 六路 7 秒、`SavedClips` 四路 5 秒、`RecentClips` 六路 6 秒，`clips.json` 指向这些片段；已验证首页六路合成、缩略图、Range、设置面板与虚拟磁盘页面。

访问：`http://<设备局域网IP>:80` 或 `http://<Tailscale-IP>:80`。

## 8. 后续待补

- 120 条路由中剩余的网络管理、OTA 应用、推送/APP 配对、皮肤/字体、作品库导出、存储初始化/格式化、音频/FM。
- 多路 `tail` 的 epoch 对齐（当前按每路 `-ss` 近似）。
- 登录失败限速、审计日志。
- 前端未改，故 `ovinfo` 区域、SEI 遥测显示规则保持原样；遥测无数据时仍整块不显示。
