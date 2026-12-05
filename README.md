# TSL哨兵云（Go 版）

面向特斯拉车机与盒子的哨兵 / 行车记录服务端，单个二进制 + 一组 systemd 单元即可在设备上跑完整站：车机虚拟 U 盘、六路录像浏览、准实时预览、遥测、存储管理与远程更新。本仓库是 **TSL哨兵云** 的 Go 实现，基于上游 TeslaBox（`wen-ryon/teslabox`）改造，针对 SY910 一类 ARM64 智慧盒做了存储与 USB Gadget 适配。

- 前端：单页 Web（`internal/sentry/web/assets`），登录后访问设备 `:80`
- 后端：`cmd/tslsentryd`（主服务）、`cmd/tslsentryd-storage-init`（数据盘/虚拟盘初始化，网页按钮触发，不重启整机）
- 车机侧：USB Gadget 暴露 0 偏移裸 exFAT（卷标 `TESLACAM`）虚拟盘，无 MBR/分区表，车机照常写入 TeslaCam 目录
- 数据盘：MBR 单分区 + ext4（卷标 `TSLDATA`），镜像文件全量预分配；索引、状态目录都在数据盘上

## 主要能力

- 哨兵总览 / 行车记录 / 手动保存 / 哨兵告警分类浏览，六路封面、首分钟抽帧、事件卡片
- 六路合成播放（服务端 ffmpeg 合成、缓存复用）、单路回放、倍速、截屏、导出
- 准实时预览：取最新分钟片段，六路全景 / 四路全景 / 单路切换
- 遥测面板：有 SEI 遥测才显示，无遥测整块隐藏
- 存储管理：数据盘与虚拟盘占用、系统状态（温度 / CPU / 内存 / 转码 / IO / 硬转）、网页内初始化与重建
- 无快照功能：媒体直接从车机裸 exFAT 镜像只读扫描，不再复制写时快照，也不为快照预留数据盘空间
- 网络管理：只走官方 `teslaboxctl` 通道（WiFi 扫描 / 连接 / 自动连接、AP 开关）
- 推送与 WebToApp、作品库、音频 / 皮肤 / 品牌资源、系统体检
- OTA：读取发布仓库 `version.json`，`main` 为稳定版、`beta` 为测试版；发布源落后时明确提示

## 构建

需要 Go 1.26.x（`go.mod` 内已声明 toolchain）。

```sh
# 本机调试
go build ./...
go test ./...

# 设备交付（ARM64 静态二进制）
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags '-s -w' -o bin/tslsentryd-arm64 ./cmd/tslsentryd
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags '-s -w' -o bin/tslsentryd-storage-init-arm64 ./cmd/tslsentryd-storage-init
```

`internal/sentry/web/server.go` 的 `var Version` 与根目录 `version.json` 必须同步递增，OTA 与页面版本显示都以这两处为准。

## 部署（概要）

1. 数据盘挂载到 `/mnt/tsf-storage`（systemd 单元加 `RequiresMountsFor`，开机等盘）。
2. 首次用网页「存储与系统状态 → 初始化」生成 `images/teslacam.img`（默认 450G 裸 exFAT 整卷，无卷尾保留区；数据盘另留 5%/8G 安全区），或直接调用 `tslsentryd-storage-init`。
3. `tslsentryd` 监听 `:80`，通过 USB Gadget 把镜像作为 LUN 交给车机；服务重启不影响车机侧已枚举的 LUN。
4. 车机开始写入后，后台任务（索引、抽帧、合成、巡检）一律让路，不得干扰车机写 U 盘。

设备相关的 unit、gadget 脚本示例在 `deploy/sentry/`；不同盒子请按实际 UDC、盘符和挂载点调整。

## 分支与发布

- `main`：稳定版，只放验证过的提交，OTA 稳定渠道读取它
- `beta`：测试版，日常开发提交先落这里，验证通过后再同步到 `main`
- 版本号单调递增（如 `3.2.268`），`version.json` 同时给出 `version`、`sha256`、`size`、`date`、`notes`

### 一键发布（推荐）

```sh
GH_TB_TOKEN=<你的 PAT> ./scripts/release.sh 3.2.268 beta "修复 xxx"
GH_TB_TOKEN=<你的 PAT> ./scripts/release.sh 3.2.268 stable "3.2.268 转正"
```

脚本做四件事：构建 ARM64 二进制 → 写回 `version.json` 的版本/哈希/大小/日期 → 提交并推送对应分支 → 建 Release 并挂同名资产 `tslsentryd-arm64`。设备端 OTA 只需看到分支上的 `version.json` 变化即可升级。

### OTA 更新链路

1. 清单读取：优先 `api.github.com` Contents API（分支最新内容，不受 CDN 缓存影响），失败再回退 `ghfast.top` / `jsdelivr` / `raw.githubusercontent.com`
2. 资产下载：`https://github.com/<repo>/releases/download/v<ver>[-beta]/tslsentryd-arm64`
3. 校验：sha256 + 体积下限 + ELF 头，任一不符直接放弃，原程序不动
4. 替换：原子 rename，重启服务；旧版本留在 `tslsentryd.prev`，可回滚

发布源版本低于本机版本时，页面显示「源版本落后（属正常）」，不会误触发升级。

## 目录结构

```
cmd/tslsentryd                主服务入口
cmd/tslsentryd-storage-init   数据盘 / 虚拟盘初始化
internal/sentry               哨兵业务（web / media / clips / imgsrc / storagejob / gadget ...）
internal/sentry/web/assets    前端页面与脚本
deploy/sentry                 systemd 单元与 gadget 脚本
docs/zh-CN                    迁移与集成说明
experiment/carplay-demo       上游 CarPlay 实验模块（独立 go.mod，不参与主模块构建）
```

## 安全

- 全站登录，密码可用 `TSF_AUTH_USER` / `TSF_AUTH_PASS` / `TSF_AUTH_SHA256` / `TSF_AUTH_SECRET` / `TSF_AUTH_TTL` 配置；会话令牌 HMAC 签名
- 媒体接口默认仅回环地址免登录；文件管理与格式化接口有路径与系统目录保护
- 仓库不包含设备密钥、账号、VIN、真实域名或回调地址；部署时请自行生成凭据

## 许可与上游声明

自有代码按 GNU GPL 3.0（`GPL-3.0-only`）发布，见 [LICENSE](LICENSE) 与 [NOTICE.md](NOTICE.md)。项目源自上游 TeslaBox，保留其版权与许可声明；`experiment/carplay-demo` 的第三方来源与许可状态见 [docs/OPEN_SOURCE_REVIEW.md](docs/OPEN_SOURCE_REVIEW.md)。媒体工具、驱动与固件可能有独立许可，分发时请一并保留。
