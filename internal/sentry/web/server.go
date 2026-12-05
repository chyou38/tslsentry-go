// Package web 是 TSL哨兵云 Go 版的 HTTP 层：UI 托管、事件索引、原片/缩略图/合成取流、
// 设置与 USB configfs 状态。路由与 Python 版同名同参数，前端一行不用改。
//
// 尚未迁移的业务接口统一返回 501 JSON（带接口名），避免前端拿到 HTML 当成成功。
package web

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/chyou38/tslsentry-go/internal/deviceadmin"
	"github.com/chyou38/tslsentry-go/internal/fancontrol"
	"github.com/chyou38/tslsentry-go/internal/maintenanceguard"
	"github.com/chyou38/tslsentry-go/internal/sentry/clips"
	sentryconfig "github.com/chyou38/tslsentry-go/internal/sentry/config"
	"github.com/chyou38/tslsentry-go/internal/sentry/gadget"
	"github.com/chyou38/tslsentry-go/internal/sentry/imgsrc"
	"github.com/chyou38/tslsentry-go/internal/sentry/media"
	"github.com/chyou38/tslsentry-go/internal/system"
)

//go:embed assets/*
var assets embed.FS

// Version 由 -ldflags 注入；开发构建显示 dev。
var Version = "3.2.374"

// captiveProbe 是手机/电脑连上盒子热点后，系统用来判断"这个 WiFi 要不要登录"的探测路径。
// iOS 的 CNA、Android 的 generate_204、Windows 的 connecttest 都会打这些地址；
// 以前 Go 版把它们当未知接口回 501 JSON，手机上只看到一坨 {"ok":false}，弹不出登录页。
var captiveProbe = map[string]bool{
	"/redirect":                  true,
	"/hotspot-detect.html":       true,
	"/library/test/success.html": true,
	"/hotspot-detect":            true,
	"/success.txt":               true,
	"/generate_204":              true,
	"/gen_204":                   true,
	"/connecttest.txt":           true,
	"/ncsi.txt":                  true,
	"/canonical.html":            true,
}

// Server 持有配置、扫描器与合成器。
type Server struct {
	Cfg      sentryconfig.Config
	Settings *sentryconfig.SettingsStore
	Scanner  *clips.Scanner
	Comp     *media.Composite
	Thumbs   *media.Thumbs

	imgMu sync.Mutex
	img   *imgsrc.Source

	// carMu 缓存车机在线/写盘状态 2 秒：原片限速器在每次 Read 都会查询，
	// 不能每 32KB 都去读一遍 configfs 和 stat 镜像。
	carMu      sync.Mutex
	carAt      time.Time
	carOnlineV bool
	carWriteV  bool

	auth *authState

	selfBase string
	maint    *maintenanceguard.Guard
	mu       sync.Mutex
	lastNote string

	jobsMu sync.Mutex
	jobs   map[string]*exportJob
	admin  *deviceadmin.Manager
	fan    *fancontrol.Manager

	// 3.2.367：OTG 链路卡在 addressed 时软重挂自愈。
	gadgetWatch *gadget.Watchdog

	wsMu      sync.Mutex
	wsClients map[*wsClient]bool

	// spaceGuard 只被空间护栏 goroutine读写，pub 是给 HTTP 侧读的无锁快照。
	spaceGuard spaceGuardState
	pub        pubSpace

	// logs 是运行日志环形缓冲 + 回传队列（个性化系统优化）
	logs *logShip
}

// New 组装服务；addr 只用于给 ffmpeg 生成镜像片段的本地 http 源。
func New(cfg sentryconfig.Config, addr string) *Server {
	s := &Server{
		Cfg:      cfg,
		Settings: sentryconfig.NewSettingsStore(cfg.SettingsFile),
		Thumbs:   media.NewThumbs(cfg.ThumbsDir(), cfg.FFmpeg, 4),
		auth:     loadAuth(cfg.AuthFile),
		selfBase: "http://127.0.0.1" + addr,
	}
	// 缩略图目录跟随数据盘挂载状态实时解析（挂在数据盘 cache/derived，不在时回退 eMMC）。
	s.Thumbs.DirFn = func() string { return s.Cfg.ThumbsDir() }
	if g, err := maintenanceguard.New(filepath.Join(cfg.RuntimeDir, "maintenance.lock"), filepath.Join(cfg.RuntimeDir, "maintenance-state.json")); err == nil {
		s.maint = g
		if st, exists, err := g.RecoverInterrupted(); err == nil && exists {
			log.Printf("维护守卫恢复中断状态: %s %s", st.Operation, st.State)
		}
	}
	s.Scanner = clips.NewScanner(cfg.CacheDir, cfg.IndexDir, s.imgSrc)
	s.admin = deviceadmin.New(system.NewOSRunner(), nil)
	s.initFanControl()
	go s.applyBootWiFi()
	s.Comp = media.NewComposite(cfg.CellWidth, cfg.FFmpeg, cfg.FFprobe, cfg.VPUFFmpeg,
		cfg.CompCacheDir, cfg.CompEvDir, cfg.CompPartDir)
	// 3.2.332：直读免拷贝——合成输入用回环 HTTP URL 只读镜像，缓存键由镜像元数据给出。
	s.Comp.Stat = s.mediaStat
	// 3.2.358：车机在线时，合成/缩略图只吃剩余 I/O；派生转码与预合成直接暂停。
	s.Comp.Busy = s.carBusy
	s.Thumbs.Busy = s.carBusy
	s.Thumbs.SkipWhenBusy = s.carBusy
	// 3.2.331：抽帧缩略图也走 VPU 硬解（探测失败自动退回软解）。
	s.Thumbs.HWBin = cfg.VPUFFmpeg
	s.Thumbs.HWOK = s.Comp.HW
	s.startIndexer()
	s.startSpaceGuard()
	s.startCompositePreheat()
	s.startSentryPush()
	s.startLogShip()
	s.startGadgetWatch()
	// 3.2.366：CarPlay 证书申请组件随二进制补齐，OTA 后不再依赖手工装脚本。
	s.ensureCarplayHelpersAsync()
	return s
}

func (s *Server) startGadgetWatch() {
	w := &gadget.Watchdog{Dir: s.Cfg.RuntimeDir}
	s.gadgetWatch = w
	go w.Run()
}

func (s *Server) gadgetRecoveries() int {
	if s.gadgetWatch == nil {
		return 0
	}
	return s.gadgetWatch.Recoveries()
}

func (s *Server) imgSrc() *imgsrc.Source {
	s.imgMu.Lock()
	defer s.imgMu.Unlock()
	if s.img != nil {
		return s.img
	}
	src, err := imgsrc.Shared(s.Cfg.ImgPath, time.Duration(s.Cfg.ImgSrcTTL)*time.Second)
	if err != nil {
		return nil
	}
	// 车机在线时原片直读全局限速 4MiB/s：车机写入实测会突发到 20MB/s，
	// 同一块 USB 盘再叠加网页读流，车机侧就会超时报 I/O 错误。
	src.StreamBPS = func() int64 {
		if s.carOnline() {
			return 4 << 20
		}
		return 0
	}
	s.img = src
	return src
}

func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.route) }

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	// 热点登录探测：未登录也要能回，手机才会弹"登录到网络"并落到后台。
	if captiveProbe[path] {
		s.captivePortal(w, r)
		return
	}
	// 登录页/PWA 需要未登录也能拿到静态品牌资源，否则浏览器控制台会报 manifest/sw/logo 401 或语法错误。
	public := path == "/manifest.webmanifest" || path == "/icon-192.png" || path == "/icon-512.png" ||
		path == "/favicon.ico" || path == "/sw.js" || path == "/api/brand/logo" ||
		strings.HasPrefix(path, "/sei-hud/") // 仪表模块/图标/字体, 无隐私, 免登录加载
	if s.auth.on && !public && !s.authed(r) && !((path == "/api/app/poll" || path == "/api/app/ws") && s.appTokenOK(r)) &&
		!(strings.HasPrefix(path, "/media/") && net.ParseIP(clientIP(r)).IsLoopback()) {
		switch {
		case path == "/login" && r.Method == http.MethodPost:
			s.doLogin(w, r)
		case path == "/login":
			s.loginPage(w, r, "", 200)
		case strings.HasPrefix(path, "/api/"):
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "msg": "未登录"})
		default:
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		}
		return
	}
	if path == "/logout" {
		http.SetCookie(w, &http.Cookie{Name: "tsf_sess", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if path == "/login" {
		if !s.auth.on {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if r.Method == http.MethodPost {
			s.doLogin(w, r)
			return
		}
		s.loginPage(w, r, "", 200)
		return
	}

	switch {
	case path == "/" || path == "/index.html":
		s.index(w, r)
	case path == "/s.css":
		s.asset(w, r, "assets/app.css", "text/css; charset=utf-8")
	case path == "/s.js":
		s.js(w, r)
	case strings.HasPrefix(path, "/sei-hud/"):
		s.seiHudAsset(w, r, strings.TrimPrefix(path, "/sei-hud/"))
	case path == "/sw.js":
		s.sw(w, r)
	case path == "/manifest.webmanifest":
		s.manifest(w, r)
	case path == "/icon-192.png" || path == "/icon-512.png" || path == "/favicon.ico":
		s.icon(w, r)
	case path == "/api/ver":
		writeJSON(w, 200, map[string]string{"v": Version})
	case path == "/api/health":
		writeJSON(w, 200, map[string]any{"ok": true, "version": Version, "runtime": s.Cfg.RuntimeDir, "cache": s.Cfg.CacheDir})
	case path == "/api/events":
		writeJSON(w, 200, s.Scanner.Events(r.URL.Query().Get("refresh") == "1"))
	case path == "/api/events_meta":
		d := s.Scanner.Events(false)
		counts := map[string]int{}
		for k, v := range d {
			counts[k] = len(v)
		}
		writeJSON(w, 200, map[string]any{"sig": clips.Sig(d), "counts": counts, "ts": time.Now().Unix()})
	case strings.HasPrefix(path, "/media/"):
		s.serveMedia(w, r, strings.TrimPrefix(path, "/media/"))
	case strings.HasPrefix(path, "/thumb/"):
		s.serveThumb(w, r, strings.TrimPrefix(path, "/thumb/"))
	case path == "/dl":
		s.download(w, r)
	case path == "/api/file":
		s.fileOp(w, r)
	case path == "/api/comp_meta":
		s.compMeta(w, r)
	case path == "/api/composite/stream":
		s.compositeStream(w, r)
	case path == "/api/fan":
		s.fanAPI(w, r)
	case path == "/api/settings":
		s.settingsAPI(w, r)
	case path == "/api/carplay/cert":
		s.carplayCertAPI(w, r)
	case path == "/api/carplay":
		s.carplayAPI(w, r)
	case path == "/api/logs/tail" || path == "/api/logs/stream" || path == "/api/logs/ship" || path == "/api/logs/test":
		s.logsAPI(w, r)
	case path == "/api/drive_lock":
		s.driveLock(w, r)
	case path == "/api/ui/style":
		s.uiStyle(w, r)
	case path == "/api/brand/name":
		s.brandName(w, r)
	case path == "/api/brand/logo":
		s.brandLogo(w, r)
	case path == "/api/brand/reset":
		s.brandReset(w, r)
	case path == "/api/ota/channel":
		s.otaChannel(w, r)
	case path == "/api/storage/status":
		s.storageStatus(w, r)
	case path == "/api/storage/rebuild/info":
		s.storageRebuildInfo(w, r)
	case path == "/api/storage/rebuild/progress":
		s.storageRebuildProgress(w, r)
	case path == "/api/storage/rebuild/tools/progress":
		s.storageToolsProgress(w, r)
	case path == "/api/usb" || path == "/api/usb/guard":
		s.usbGuard(w, r)
	case path == "/api/usb/attach" && r.Method == http.MethodPost:
		s.usbAttach(w, r)
	case path == "/api/usb/detach" && r.Method == http.MethodPost:
		s.usbDetach(w, r)
	case path == "/api/usbnet" && r.Method == http.MethodPost:
		s.usbNetSet(w, r)
	case path == "/api/usbnet":
		s.usbNetGet(w, r)
	case path == "/api/net_kind":
		writeJSON(w, 200, s.netKind(r))
	case path == "/api/net":
		writeJSON(w, 200, s.netStatus())
	case path == "/api/live/status":
		writeJSON(w, 200, s.liveStatus())
	case path == "/api/live":
		writeJSON(w, 200, s.liveState())
	case path == "/api/ovthumb":
		s.ovThumb(w, r)
	case path == "/api/camthumb":
		s.serveCamThumb(w, r)
	case path == "/api/skins":
		s.skins(w, r)
	case path == "/api/skin":
		s.skinActive(w, r)
	case strings.HasPrefix(path, "/api/skin/") && r.Method == http.MethodDelete:
		s.skinDelete(w, r)
	case strings.HasPrefix(path, "/api/skin/") && r.Method == http.MethodGet:
		s.skinActive(w, r)
	case strings.HasPrefix(path, "/skin-media/"):
		s.skinMedia(w, r)
	case path == "/api/font":
		s.fontInfo(w, r)
	case path == "/api/audio":
		s.audioAPI(w, r)
	case strings.HasPrefix(path, "/api/audio/") && r.Method == http.MethodDelete:
		s.audioDelete(w, r)
	case path == "/api/ota/check":
		s.otaCheck(w, r)
	case path == "/api/ota/progress":
		s.otaProgressAPI(w, r)
	case path == "/api/ota/apply" && r.Method == http.MethodPost:
		s.otaApply(w, r)
	case path == "/api/ota/auto" && r.Method == http.MethodPost:
		s.otaAuto(w, r)
	case path == "/api/ota/rollback" && r.Method == http.MethodPost:
		s.otaRollback(w, r)
	case path == "/api/doctor/history":
		s.doctorHistoryFull(w, r)
	case path == "/api/doctor/history/download":
		s.doctorHistoryDownload(w, r)
	case path == "/api/doctor/history/clear" && r.Method == http.MethodPost:
		s.doctorClear(w, r)
	case path == "/api/doctor/history/entry/download":
		s.doctorDownloadEntry(w, r)
	case path == "/api/push/upload" && r.Method == http.MethodPost:
		s.pushUpload(w, r)
	case path == "/api/library":
		s.libAPI(w, r)
	case path == "/api/library/dl":
		s.libDL(w, r)
	case path == "/api/library/thumb":
		s.libThumb(w, r)
	case path == "/api/browse":
		s.browse(w, r)
	case path == "/api/storage/init/progress":
		s.storageInitProgress(w, r)
	case path == "/api/usb/browse":
		s.usbBrowse(w, r)
	case path == "/api/notify":
		s.notifyAPI(w, r)
	case path == "/api/app/poll":
		s.appPoll(w, r)
	case path == "/api/app/ws":
		s.appWS(w, r)
	case path == "/api/telemetry":
		s.telemetry(w, r)
	case path == "/api/speedtest":
		s.speedtest(w, r)
	case path == "/api/uptest":
		s.uptest(w, r)
	case path == "/api/stitch/status":
		s.stitchStatus(w, r)
	case path == "/api/stitch/stream":
		s.stitchStream(w, r)
	case path == "/api/stitch/thumb":
		s.stitchThumb(w, r)
	case path == "/api/stitch/dl":
		s.stitchDL(w, r)
	case path == "/api/export/burn/dl" && r.Method == http.MethodGet:
		s.stitchDL(w, r)
	case strings.HasPrefix(path, "/api/export/") && r.Method == http.MethodGet:
		s.exportStream(w, r)
	case path == "/api/doctor":
		s.doctor(w, r)
	case path == "/api/auth/info":
		writeJSON(w, 200, map[string]any{"user": s.auth.user, "on": s.auth.on})
	case path == "/api/playback/beat" || path == "/api/playback/lookahead" || path == "/api/playback/leave":
		writeJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/kick":
		s.kickVariants(w, r)
	case path == "/api/variant_state":
		s.variantState(w, r)
	case path == "/api/amap/key" && r.Method == http.MethodPost:
		s.amapKey(w, r)
	case path == "/api/open/prefs" && r.Method == http.MethodPost:
		s.openPrefs(w, r)
	case path == "/api/auth/user" && r.Method == http.MethodPost:
		s.authUser(w, r)
	case path == "/api/auth/pass" && r.Method == http.MethodPost:
		s.authPass(w, r)
	case path == "/api/notify/save" && r.Method == http.MethodPost:
		s.notifySaveAPI(w, r)
	case path == "/api/notify/test" && r.Method == http.MethodPost:
		s.notifyTest(w, r)
	case path == "/api/app/overview" && r.Method == http.MethodGet:
		s.appOverview(w, r)
	case path == "/api/app/prepare" && r.Method == http.MethodGet:
		s.appPrepare(w, r)
	case path == "/api/app/notifications" && r.Method == http.MethodGet:
		s.appNotifications(w, r)
	case path == "/api/app/ack" && r.Method == http.MethodPost:
		s.appAck(w, r)
	case path == "/api/app/test" && r.Method == http.MethodPost:
		s.appTest(w, r)
	case path == "/api/app/token/rotate" && r.Method == http.MethodPost:
		s.appTokenRotate(w, r)
	case path == "/api/font/dl" && r.Method == http.MethodPost:
		s.fontDownload(w, r)
	case path == "/api/font/upload" && r.Method == http.MethodPost:
		s.fontUpload(w, r)
	case path == "/api/skin/activate" && r.Method == http.MethodPost:
		s.skinActivate(w, r)
	case path == "/api/audio/setlockchime" && r.Method == http.MethodPost:
		s.audioSetLock(w, r)
	case path == "/api/upload/audio" && r.Method == http.MethodPost:
		s.uploadAudio(w, r)
	case path == "/api/upload/skin" && r.Method == http.MethodPost:
		s.uploadSkin(w, r)
	case path == "/api/upload/brand-logo" && r.Method == http.MethodPost:
		s.uploadBrandLogo(w, r)
	case path == "/api/brand/preview" && r.Method == http.MethodPost:
		s.brandPreview(w, r)
	case path == "/api/upload/file" && r.Method == http.MethodPost:
		s.uploadFile(w, r)
	case path == "/api/upload/usb" && r.Method == http.MethodPost:
		s.uploadUSB(w, r)
	case path == "/api/library/del" && r.Method == http.MethodPost:
		s.libDel(w, r)
	case path == "/api/library/ttl" && r.Method == http.MethodPost:
		s.libTTL(w, r)
	case path == "/api/library/push" && r.Method == http.MethodPost:
		s.libPush(w, r)
	case path == "/api/fm" && r.Method == http.MethodPost:
		s.fmAction(w, r)
	case path == "/api/notify/sim-alert" && r.Method == http.MethodPost:
		s.notifySimAlert(w, r)
	case path == "/api/export/burn" && r.Method == http.MethodPost:
		s.exportBurn(w, r)
	case path == "/api/stitch" && r.Method == http.MethodPost:
		s.stitch(w, r)
	case path == "/api/share/build" && r.Method == http.MethodPost:
		s.shareBuild(w, r)
	case path == "/api/storage/rebuild/start" && r.Method == http.MethodPost:
		s.storageRebuildStart(w, r)
	case path == "/api/storage/rebuild/tools/install" && r.Method == http.MethodPost:
		s.storageToolsInstall(w, r)
	case path == "/api/storage/init" && r.Method == http.MethodPost:
		s.storageInit(w, r)
	case path == "/api/storage/format" && r.Method == http.MethodPost:
		s.storageFormat(w, r)
	case path == "/api/storage/use" && r.Method == http.MethodPost:
		s.storageUse(w, r)
	case path == "/api/net/wired" && r.Method == http.MethodPost:
		s.netWired(w, r)
	case path == "/api/net/wifi" && r.Method == http.MethodPost:
		s.netWiFi(w, r)
	case path == "/api/net/wifi/scan" && r.Method == http.MethodPost:
		s.netWiFiScan(w, r)
	case path == "/api/net/wifi/save" && r.Method == http.MethodPost:
		s.netWiFiSave(w, r)
	case path == "/api/net/wifi/forget" && r.Method == http.MethodPost:
		s.netWiFiForget(w, r)
	case path == "/api/net/wifi/auto" && r.Method == http.MethodPost:
		s.netWiFiAuto(w, r)
	case path == "/api/net/ap" && r.Method == http.MethodPost:
		s.netAP(w, r)
	case path == "/api/net/confirm" && r.Method == http.MethodPost:
		s.netConfirm(w, r)
	case path == "/api/net/bt" && r.Method == http.MethodPost:
		s.netBT(w, r)
	case path == "/api/net/bt/scan" && r.Method == http.MethodPost:
		s.netBTScan(w, r)
	case path == "/api/net/bt/pair" && r.Method == http.MethodPost:
		s.netBTPair(w, r)
	case path == "/api/net/bt/remove" && r.Method == http.MethodPost:
		s.netBTRemove(w, r)
	case path == "/api/net/bt/pan" && r.Method == http.MethodPost:
		s.netBTPAN(w, r)
	case path == "/api/usb" && r.Method == http.MethodDelete:
		if err := s.usbDeletePath(r.URL.Query().Get("path")); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "msg": "已删除"})
	default:
		// 浏览器点到不存在的页面（旧书签、旧版链接）：带回首页，别把 JSON 接口提示糊到脸上。
		if !strings.HasPrefix(path, "/api/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "msg": "该接口在 Go 版尚未迁移：" + path,
		})
	}
}

// ---------- UI ----------

// captivePortal 给系统探测返回一个"能点进后台"的欢迎页。
// 关键是不能回 204/纯文本，否则手机认为这个 WiFi 可以直接上网，不会弹登录页。
func (s *Server) captivePortal(w http.ResponseWriter, r *http.Request) {
	// 已登录还回到探测路径（登录时 next 指过来的）就别再让点一次，直接进后台。
	if s.auth.on && s.authed(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	page := `<!doctype html><html lang="zh"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>TSL哨兵云</title>
<style>body{margin:0;background:#0e0f13;color:#e8eaef;font:16px/1.7 -apple-system,BlinkMacSystemFont,"PingFang SC",sans-serif;
display:flex;min-height:100vh;align-items:center;justify-content:center;padding:24px;box-sizing:border-box}
.card{max-width:420px;width:100%;background:#171922;border:1px solid #262a36;border-radius:16px;padding:24px;text-align:center}
h1{font-size:20px;margin:0 0 6px}p{color:#9aa3b5;margin:8px 0}
a.btn{display:block;text-align:center;margin-top:18px;background:#e5484d;color:#fff;text-decoration:none;
padding:14px;border-radius:12px;font-weight:600}</style></head><body><div class="card">
<h1>TSL哨兵云</h1>
<p>盒子已就绪，点下面按钮进入后台管理。</p>
<a class="btn" href="/">进入后台管理</a>
</div></body></html>`
	io.WriteString(w, page)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	data, err := assets.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, "UI 资源缺失", 500)
		return
	}
	html := strings.ReplaceAll(string(data), "__APP_VER__", Version)
	st := s.Settings.Load()
	if st.UIStyle != "" && st.UIStyle != "default" {
		html = strings.Replace(html, `<html lang="zh">`, `<html lang="zh" data-style="`+st.UIStyle+`">`, 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	_, _ = io.WriteString(w, html)
}

func (s *Server) asset(w http.ResponseWriter, r *http.Request, name, ctype string) {
	data, err := assets.ReadFile(name)
	if err != nil {
		http.Error(w, "资源缺失", 500)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	http.ServeContent(w, r, filepath.Base(name), time.Time{}, strings.NewReader(string(data)))
}

// seiHudAsset 服务 SEI 仪表模块与随附素材（tesla-hud.mjs / tesla-sei.mjs / live-assets/*）。
// 前端播放器、截图和导出共用同一份模块，保证三处样式与字段一致。
func (s *Server) seiHudAsset(w http.ResponseWriter, r *http.Request, name string) {
	// 只允许固定白名单，避免 ../ 把路径带出资源目录
	if !strings.HasPrefix(name, "live-assets/") && (name != "tesla-hud.mjs" && name != "tesla-sei.mjs") {
		http.NotFound(w, r)
		return
	}
	if strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	ctype := "application/octet-stream"
	switch {
	case strings.HasSuffix(name, ".mjs"):
		ctype = "application/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".png"):
		ctype = "image/png"
	case strings.HasSuffix(name, ".woff2"):
		ctype = "font/woff2"
	case strings.HasSuffix(name, ".txt"):
		ctype = "text/plain; charset=utf-8"
	}
	data, err := assets.ReadFile("assets/sei-hud/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	http.ServeContent(w, r, filepath.Base(name), time.Time{}, bytes.NewReader(data))
}

func (s *Server) js(w http.ResponseWriter, r *http.Request) {
	body, err := assets.ReadFile("assets/app.js")
	if err != nil {
		http.Error(w, "资源缺失", 500)
		return
	}
	i18n, _ := assets.ReadFile("assets/i18n.json")
	langs, _ := assets.ReadFile("assets/langs.json")
	cats, _ := assets.ReadFile("assets/cat_names.json")
	st := s.Settings.Load()
	js := "window.__I18N=" + string(i18n) + ";window.__LANGS=" + string(langs) + ";\n" + string(body)
	js = strings.ReplaceAll(js, "__CAT_NAMES__", string(cats))
	js = strings.ReplaceAll(js, "__PREVIEW_SEC__", strconv.Itoa(st.PreviewSec))
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	_, _ = io.WriteString(w, js)
}

func (s *Server) sw(w http.ResponseWriter, r *http.Request) {
	body, err := assets.ReadFile("assets/sw.js")
	if err != nil {
		http.Error(w, "资源缺失", 500)
		return
	}
	js := strings.ReplaceAll(string(body), "__APP_VER__", Version)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	_, _ = io.WriteString(w, js)
}

func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.Load()
	name := st.BrandName
	if name == "" {
		name = "TSL哨兵云"
	}
	writeJSONContent(w, "application/manifest+json; charset=utf-8", map[string]any{
		"name": name, "short_name": name, "start_url": "/", "scope": "/", "display": "standalone",
		"background_color": "#0d1219", "theme_color": "#0d1219",
		"icons": []map[string]any{
			{"src": "/icon-192.png", "sizes": "192x192", "type": "image/png", "purpose": "any"},
			{"src": "/icon-512.png", "sizes": "512x512", "type": "image/png", "purpose": "any maskable"},
		},
	})
}

func (s *Server) icon(w http.ResponseWriter, r *http.Request) {
	size := 192
	if strings.Contains(r.URL.Path, "512") || r.URL.Path == "/favicon.ico" {
		size = 512
	}
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	bg := color.RGBA{13, 18, 25, 255}
	accent := color.RGBA{64, 158, 255, 255}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			c := bg
			if x > size/6 && x < size*5/6 && y > size/6 && y < size*5/6 {
				c = accent
			}
			img.Set(x, y, c)
		}
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_ = png.Encode(w, img)
}

// ---------- 媒体 ----------

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request, rel string) {
	cat, name, fn, ok := splitMedia(rel)
	if !ok {
		http.NotFound(w, r)
		return
	}
	/* 非原画档位: 有派生档直接吃派生档, 没有就回原画并排队后台转码 */
	if q := normVariantQ(r.URL.Query().Get("q")); q != "" {
		preview := 0
		if p, _ := strconv.Atoi(r.URL.Query().Get("preview")); p > 0 && p <= 120 {
			preview = p
		}
		if s.serveVariantIfReady(w, r, cat, name, fn, q, preview) {
			return
		}
	}
	local, imgRel := s.resolve(cat, name, fn)
	if local != "" {
		_ = media.ServeLocal(w, r, local, "video/mp4")
		return
	}
	if imgRel != "" {
		src := s.imgSrc()
		if src == nil {
			http.Error(w, "镜像不可用", 503)
			return
		}
		rd, err := src.Open(imgRel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, fn, time.Unix(rd.ModTime(), 0), rd)
		return
	}
	http.NotFound(w, r)
}

var placeholderOnce sync.Once
var placeholderBytes []byte

// placeholderThumbPNG 生成一张中性灰占位封面（无 ffmpeg），用于缺车机 thumb.png 的事件。
func placeholderThumbPNG() []byte {
	placeholderOnce.Do(func() {
		img := image.NewRGBA(image.Rect(0, 0, 480, 270))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 0x26, 0x2d, 0x33, 0xff
		}
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		placeholderBytes = buf.Bytes()
	})
	return placeholderBytes
}

// tryCarThumb 直接读镜像里车机写的 thumb.png 并以 png 返回，同时按内容指纹缓存到数据盘。
// RecentClips 的 thumb.png 会被车机反复覆盖，故缓存键含内容 sha256，避免命中旧图。
func (s *Server) tryCarThumb(w http.ResponseWriter, r *http.Request, cat, name string) bool {
	src := s.imgSrc()
	if src == nil {
		return false
	}
	rel := cat + "/" + name + "/thumb.png"
	if cat == "RecentClips" {
		rel = "RecentClips/thumb.png"
	}
	e := src.Entry(rel)
	if e == nil || e.IsDir || e.Size <= 0 || e.Size > 4<<20 {
		return false
	}
	data, err := src.ReadRange(rel, 0, int64(e.Size))
	if err != nil || len(data) == 0 {
		return false
	}
	fp := sha256.Sum256(data)
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d|%x", rel, e.Size, e.MTime, fp)))
	out := filepath.Join(s.Cfg.ThumbsDir(), hex.EncodeToString(sum[:])+".png")
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		_ = os.MkdirAll(s.Cfg.ThumbsDir(), 0o755)
		_ = os.WriteFile(out, data, 0o644)
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=604800")
	http.ServeContent(w, r, filepath.Base(out), time.Unix(e.MTime, 0), bytes.NewReader(data))
	return true
}

func (s *Server) serveThumb(w http.ResponseWriter, r *http.Request, rel string) {
	cat, name, _, ok := splitMedia(rel)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// 封面优先车机 thumb.png；哨兵/手动保存缺车机图时回退该事件前视首分钟抽帧。
	if s.tryCarThumb(w, r, cat, name) {
		return
	}
	if cat != "RecentClips" {
		if p, err := s.camThumbPath(cat, name, "front"); err == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "max-age=86400")
			http.ServeFile(w, r, p)
			return
		}
	}
	// 行车记录仪无车机图 / 抽帧失败: 中性占位图，避免页面破图。
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=300")
	_, _ = w.Write(placeholderThumbPNG())
}

// camThumbPath 返回某事件某机位的封面路径：只抽该事件"第一分钟"的首帧并缓存，
// 不遍历后续分钟。行车记录仪(RecentClips)不走这里（直接读车机单张 thumb.png）。
func (s *Server) camThumbPath(cat, name, cam string) (string, error) {
	src := s.imgSrc()
	if src == nil {
		return "", fmt.Errorf("镜像不可用")
	}
	suffix := "-" + cam + ".mp4"
	first := ""
	for _, n := range src.List(cat + "/" + name) {
		if strings.HasSuffix(n, suffix) && (first == "" || n < first) {
			first = n
		}
	}
	if first == "" {
		return "", fmt.Errorf("无该机位片段")
	}
	inp, err := s.mediaInput(cat + "/" + name + "/" + first)
	if err != nil {
		return "", err
	}
	sz, mt, _ := s.mediaStat(inp)
	return s.Thumbs.Get(inp, "", "cam:"+cat+"/"+name+"/"+cam, sz, mt, 0)
}

func (s *Server) serveCamThumb(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cat, name, cam := q.Get("cat"), q.Get("name"), q.Get("cam")
	if cat == "" || name == "" || cam == "" {
		http.NotFound(w, r)
		return
	}
	if cat == "RecentClips" {
		if s.tryCarThumb(w, r, cat, name) {
			return
		}
	} else if p, err := s.camThumbPath(cat, name, cam); err == nil {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "max-age=86400")
		http.ServeFile(w, r, p)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=300")
	_, _ = w.Write(placeholderThumbPNG())
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	cat, name, fn, ok := parseMediaURL(p)
	if !ok {
		http.NotFound(w, r)
		return
	}
	local, imgRel := s.resolve(cat, name, fn)
	if local != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+fn+`"`)
		_ = media.ServeLocal(w, r, local, "video/mp4")
		return
	}
	if imgRel != "" {
		src := s.imgSrc()
		if src == nil {
			http.NotFound(w, r)
			return
		}
		rd, err := src.Open(imgRel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(fn)+`"`)
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, fn, time.Unix(rd.ModTime(), 0), rd)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) fileOp(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	rel := strings.TrimPrefix(p, "/archive/")
	rel = strings.TrimPrefix(rel, "/")
	if strings.Contains(rel, "..") {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "非法路径"})
		return
	}
	full := filepath.Join(s.Cfg.DataDir, filepath.FromSlash(rel))
	if protectedDataPath(full) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "系统管理目录，禁止操作"})
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if err := os.Remove(full); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		if err := media.ServeLocal(w, r, full, "application/octet-stream"); err != nil {
			writeJSON(w, 404, map[string]any{"ok": false, "msg": "文件不存在"})
		}
	}
}

func (s *Server) compMeta(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	paths := s.resolveMany(q["p"])
	if len(paths) < 2 {
		writeJSON(w, 200, map[string]any{"cached": false, "offset": 0.0, "dur": 0.0})
		return
	}
	qv := q.Get("q")
	if qv == "" {
		qv = "360p"
	}
	req := media.CompRequest{Paths: paths, Quality: qv, Codec: s.videoCodec()}
	cached, offset, dur := s.Comp.Meta(req)
	writeJSON(w, 200, map[string]any{"cached": cached, "offset": offset, "dur": dur})
}

func (s *Server) compositeStream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	raw := q["p"]
	if len(raw) == 0 || len(raw) > 6 {
		writeJSON(w, 400, map[string]any{"error": "paths 1..6"})
		return
	}
	paths := make([]string, 0, len(raw))
	for _, p := range raw {
		fp, err := s.mediaInput(p)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": "bad path"})
			return
		}
		paths = append(paths, fp)
	}
	qv := q.Get("q")
	switch qv {
	case "360p", "480p", "720p", "1080p", "orig":
	default:
		qv = "360p"
	}
	if len(paths) >= 2 && (qv == "1080p" || qv == "orig") {
		qv = "480p"
	}
	tail, _ := strconv.ParseFloat(q.Get("tail"), 64)
	off, _ := strconv.ParseFloat(q.Get("off"), 64)
	req := media.CompRequest{Paths: paths, Quality: qv, Tail: tail, Offset: off,
		Prefetch: q.Get("prefetch") == "1", Codec: s.videoCodec()}
	s.Comp.Stream(r.Context(), w, r, req)
}

func (s *Server) resolveMany(list []string) []string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		if cat, name, fn, ok := parseMediaURL(p); ok {
			if local, _ := s.resolve(cat, name, fn); local != "" {
				out = append(out, local)
			}
		}
	}
	return out
}

// materializeTo 把镜像里的片段落到指定目录，供 ffmpeg 当普通可 seek 文件读。
// 文件名按（相对路径 + 大小 + mtime）哈希，重复请求直接复用。
// 硬件 ffmpeg（rkmpp 定制构建）只支持 file/pipe 协议、无 http，故合成输入必须是
// 可 seek 的本地文件；3.2.332 把该目录指向 tmpfs（RAM），数据盘零二次写入。
func (s *Server) materializeTo(dir, mediaPath string) (string, error) {
	cat, name, fn, ok := parseMediaURL(mediaPath)
	if !ok {
		return "", fmt.Errorf("bad path")
	}
	if local, _ := s.resolve(cat, name, fn); local != "" {
		return local, nil
	}
	imgRel := cat + "/" + name + "/" + fn
	src := s.imgSrc()
	if src == nil {
		return "", fmt.Errorf("镜像不可用")
	}
	rd, err := src.Open(imgRel)
	if err != nil {
		// 行车记录在镜像里可能平铺。
		if cat == "RecentClips" {
			imgRel = cat + "/" + fn
			rd, err = src.Open(imgRel)
		}
		if err != nil {
			return "", err
		}
	}
	size, mtime := rd.Size(), rd.ModTime()
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", imgRel, size, mtime)))
	out := filepath.Join(dir, hex.EncodeToString(h[:])[:20]+".mp4")
	if st, err := os.Stat(out); err == nil && st.Size() == size {
		return out, nil
	}
	_ = os.MkdirAll(dir, 0o755)
	// 并发请求同一片段时各自写各自的临时文件，最后 rename 覆盖，
	// 避免两个 io.Copy 抢同一个 .part 写坏缓存。
	tmp, err := os.CreateTemp(dir, hex.EncodeToString(h[:])[:16]+"-*.part")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, rd); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, out); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return out, nil
}

// materialize 落到数据盘 stage（仅导出/遥测等偶发、需长期复用的场景）。
func (s *Server) materialize(mediaPath string) (string, error) {
	return s.materializeTo(s.Cfg.StageDir, mediaPath)
}

// ramStageDir 是 tmpfs（RAM）上的合成输入暂存目录：ffmpeg 读可 seek 本地文件，
// 但写入只发生在内存，数据盘零二次写，彻底避开与车机写入抢盘。
func (s *Server) ramStageDir() string {
	return "/tmp/tsl-stage"
}

// gcRamStage 限制 RAM 暂存总量，超出按最旧优先 unlink。Linux 下 unlink 已打开的
// 文件不影响正在读它的 ffmpeg（fd 持有数据到关闭），故可安全即时回收。
func (s *Server) gcRamStage(dir string, capBytes int64) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fi struct {
		name string
		size int64
		mod  time.Time
	}
	var files []fi
	var total int64
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".mp4") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fi{e.Name(), info.Size(), info.ModTime()})
		total += info.Size()
	}
	if total <= capBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= capBytes {
			break
		}
		if os.Remove(filepath.Join(dir, f.name)) == nil {
			total -= f.size
		}
	}
}

// ---------- 设置 ----------

func (s *Server) settingsAPI(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.Load()
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"ok": true, "auto_update": st.AutoUpdate, "update_channel": st.UpdateChannel,
			"ui_style": st.UIStyle, "brand_name": st.BrandName, "brand_default": "TSL哨兵云",
			"brand_logo": st.BrandLogo, "brand_logo_v": brandLogoVer(s.Cfg.BrandDir, st.BrandLogo),
			"amap_key": st.AmapKey, "amap_key_custom": st.AmapKey != "",
			"open_view": st.OpenView, "open_autoplay": st.OpenAutoplay, "old_car": st.OldCar,
			"preview_sec": st.PreviewSec, "archive_retention_days": st.ArchiveRetentionDays,
			"archive_low_water_pct": st.ArchiveLowWaterPct,
			"preview_low_water_pct": st.PreviewLowWaterPct,
			"archive_interval_min":  st.ArchiveIntervalMin,
			"prewarm_resume_min":    st.PrewarmResumeMin, "prewarm_qs": st.PrewarmQs,
			"play_unlimited": st.PlayUnlimited, "drive_lock": st.DriveLock,
			"video_codec":  normCodec(st.VideoCodec),
			"auto_checked": 0, "auto_msg": "",
		})
	case http.MethodPost:
		var raw map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&raw); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
			return
		}
		s.savePatch(raw)
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) savePatch(raw map[string]any) {
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) {
		if v, ok := raw["auto_update"].(bool); ok {
			st.AutoUpdate = v
		}
		if v, ok := raw["ui_style"].(string); ok {
			st.UIStyle = v
		}
		if v, ok := raw["brand_name"].(string); ok {
			st.BrandName = v
		}
		if v, ok := raw["open_view"].(string); ok {
			st.OpenView = v
		}
		if v, ok := raw["open_autoplay"].(bool); ok {
			st.OpenAutoplay = v
		}
		if v, ok := raw["old_car"].(bool); ok {
			st.OldCar = v
		}
		if v, ok := raw["amap_key"].(string); ok {
			st.AmapKey = v
		}
		if v, ok := raw["open_autoplay"].(bool); ok {
			st.OpenAutoplay = v
		}
		if v, ok := num(raw["preview_sec"]); ok {
			st.PreviewSec = int(v)
		}
		if v, ok := num(raw["prewarm_resume_min"]); ok {
			st.PrewarmResumeMin = int(v)
		}
		if v, ok := num(raw["archive_retention_days"]); ok {
			st.ArchiveRetentionDays = int(v)
		}
		if v, ok := num(raw["archive_low_water_pct"]); ok {
			st.ArchiveLowWaterPct = int(v)
		}
		if v, ok := num(raw["archive_interval_min"]); ok {
			st.ArchiveIntervalMin = int(v)
		}
		if v, ok := raw["prewarm_qs"].([]any); ok {
			qs := make([]string, 0, len(v))
			for _, x := range v {
				if s, ok := x.(string); ok {
					qs = append(qs, s)
				}
			}
			st.PrewarmQs = qs
		}
		if v, ok := raw["update_channel"].(string); ok {
			st.UpdateChannel = v
		}
	})
}

// normCodec 归一化视频编码取值：只有 hevc 才是 H.265，其余一律 H.264。
func normCodec(c string) string {
	if c == "hevc" {
		return "hevc"
	}
	return "h264"
}

// videoCodec 返回当前全局视频编码（播放合成/预热/导出统一使用）。
func (s *Server) videoCodec() string { return normCodec(s.Settings.Load().VideoCodec) }

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case int:
		return float64(x), true
	}
	return 0, false
}

func (s *Server) driveLock(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.Load()
	if r.Method == http.MethodPost {
		var raw map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&raw); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
			return
		}
		_, _ = s.Settings.Save(func(x *sentryconfig.Settings) {
			if v, ok := raw["on"].(bool); ok {
				x.DriveLock = v
			}
			if v, ok := raw["pace"].(bool); ok {
				x.ArchivePace = v
			}
			if v, ok := raw["guard"].(bool); ok {
				x.PerfGuard = v
				x.DrivePerf = !v
			}
			if v, ok := raw["play_unlimited"].(bool); ok {
				x.PlayUnlimited = v
			}
			if v, ok := raw["cpu_cores"].(string); ok {
				x.CPUCores = v
			}
			if v, ok := raw["ramp"].(bool); ok {
				x.Ramp = v
			}
			if v, ok := raw["comp_preheat"].(bool); ok {
				x.CompPreheat = v
			}
			if v, ok := raw["video_codec"].(string); ok {
				if v == "hevc" {
					x.VideoCodec = "hevc"
				} else {
					x.VideoCodec = "h264"
				}
			}
			for key, dst := range map[string]*int{
				"q_slots": &x.QSlots, "car_slots": &x.CarSlots, "enc_threads": &x.EncThreads,
				"bitrate_pct": &x.BitratePct, "nice": &x.Nice,
			} {
				if v, ok := num(raw[key]); ok {
					*dst = int(v)
				}
			}
		})
		st = s.Settings.Load()
		writeJSON(w, 200, map[string]any{"ok": true, "on": st.DriveLock, "pace": st.ArchivePace,
			"guard": st.PerfGuard, "perf": !st.PerfGuard, "locked": s.carWriting()})
		return
	}
	writeJSON(w, 200, s.driveLockState(st))
}

func (s *Server) driveLockState(st sentryconfig.Settings) map[string]any {
	carWriting := s.carWriting()
	return map[string]any{
		"on": st.DriveLock, "pace": st.ArchivePace, "perf": !st.PerfGuard, "guard": st.PerfGuard,
		"play_unlimited": st.PlayUnlimited, "cpu_cores": st.CPUCores, "q_slots": st.QSlots,
		"car_slots": st.CarSlots, "enc_threads": st.EncThreads, "bitrate_pct": st.BitratePct,
		"ramp": st.Ramp, "comp_preheat": st.CompPreheat, "locked": carWriting && st.DriveLock,
		"video_codec": normCodec(st.VideoCodec),
		"limits": map[string]any{"q": st.QSlots, "car": st.CarSlots, "cpu": st.CPUCores,
			"ramp": st.Ramp, "enc": st.EncThreads, "nice": st.Nice, "bitrate": st.BitratePct},
		"car_writing": carWriting, "sentry_writing": false, "parked_recording": false,
		"driving": nil, "recent": true, "sentry": false, "attached": gadget.ReadStatus("").LUNBacked,
		"car_age": s.usbImgAge(),
	}
}

func (s *Server) uiStyle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Style string `json:"style"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) { st.UIStyle = body.Style })
	writeJSON(w, 200, map[string]any{"ok": true, "style": body.Style})
}

func (s *Server) brandName(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) { st.BrandName = body.Name })
	writeJSON(w, 200, map[string]any{"ok": true, "name": body.Name})
}

func (s *Server) brandLogo(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.Load()
	if st.BrandLogo == "" {
		// 没上传自定义 logo 时给一个内置 SVG，避免前端出现破图。
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = io.WriteString(w, defaultLogoSVG)
		return
	}
	p := filepath.Join(s.Cfg.BrandDir, st.BrandLogo)
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
		http.ServeFile(w, r, p)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) brandReset(w http.ResponseWriter, r *http.Request) {
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) { st.BrandName, st.BrandLogo = "", "" })
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) otaChannel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Channel string `json:"channel"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	ch := body.Channel
	if ch != "beta" && ch != "stable" {
		ch = "stable"
	}
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) { st.UpdateChannel = ch })
	writeJSON(w, 200, map[string]any{"ok": true, "channel": ch})
}

func (s *Server) ovThumb(w http.ResponseWriter, r *http.Request) {
	cat := r.URL.Query().Get("cat")
	name := r.URL.Query().Get("name")
	// 行车记录仪: 覆盖式, 只用车机单张 thumb.png。
	if cat == "RecentClips" {
		if s.tryCarThumb(w, r, cat, name) {
			return
		}
		// 车机尚未落 thumb.png(刚开录/刚格式化)时给占位图, 不要 404 让前端整排封面破图。
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=60")
		_, _ = w.Write(placeholderThumbPNG())
		return
	}
	// 哨兵/手动保存: 六路各取首分钟封面, 拼 3x2 作为总览合成格占位。
	order := []string{"front", "left_repeater", "right_repeater", "back", "left_pillar", "right_pillar"}
	canvas := image.NewRGBA(image.Rect(0, 0, 480, 270))
	got := 0
	for i, cam := range order {
		p, err := s.camThumbPath(cat, name, cam)
		if err != nil {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		img, _, err := image.Decode(f)
		_ = f.Close()
		if err != nil {
			continue
		}
		cx, cy := (i%3)*160, (i/3)*135
		draw.Draw(canvas, image.Rect(cx, cy, cx+160, cy+135), img, img.Bounds().Min, draw.Src)
		got++
	}
	if got == 0 {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(placeholderThumbPNG())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "max-age=86400")
	_ = jpeg.Encode(w, canvas, &jpeg.Options{Quality: 80})
}

func (s *Server) liveState() map[string]any {
	folder := ""
	if d := s.Scanner.Events(false)["RecentClips"]; len(d) > 0 {
		folder = d[0].Name
	}
	return map[string]any{"ok": true, "running": true, "kind": "go", "clips": []any{},
		"folder": folder, "car_age": int(s.usbImgAge()),
		"disk": s.diskStats(), "sys": s.sysStats()}
}

// ---------- 存储 / USB ----------

func (s *Server) storageStatus(w http.ResponseWriter, r *http.Request) {
	g := gadget.ReadStatus("")
	var imgSize, imgUsed int64
	if st, err := os.Stat(s.Cfg.ImgPath); err == nil {
		imgSize = st.Size()
		imgUsed = st.Size()
		if stat, ok := st.Sys().(*syscall.Stat_t); ok {
			imgUsed = int64(stat.Blocks) * 512
		}
	}
	// 这里会被数据盘页 8 秒轮询一次：整盘一律用 statfs（毫秒级），
	// 只有小的导出/缩略图目录才走目录统计，且带 60 秒缓存。
	// 绝不能对 450G 镜像所在的数据盘做 filepath.Walk（会打断车机写盘）。
	storageReady := isXFSMount(s.Cfg.StorageMnt)
	var used, total, dataUsed, dataTotal int64
	if storageReady {
		used, total = blockUsage(s.Cfg.CacheDir)
		dataUsed, dataTotal = blockUsage(s.Cfg.DataDir)
	}
	derivedUsed, _ := cachedDirUsage(s.Cfg.DerivedDir)
	thumbUsed, _ := cachedDirUsage(s.Cfg.ThumbsDir())
	writeJSON(w, 200, map[string]any{
		"ok": true, "storage_ready": storageReady, "storage_mount": s.Cfg.StorageMnt,
		"data_root": s.Cfg.DataDir, "data_used": dataUsed, "data_total": dataTotal,
		// 数据盘「实际占用」：扣掉虚拟U盘镜像本身，只算作品/导出/索引等真实数据。
		// 分区容量仍是 statfs 得到的 XFS 总量，镜像再大也不该把数据盘显示成 92%。
		"data_file_used": max64(0, dataUsed-imgUsed), "data_img_used": imgUsed,
		"data_area_total": max64(0, dataTotal-imgUsed),
		"data_area_pct": func() float64 {
			if a := dataTotal - imgUsed; a > 0 {
				return float64(max64(0, dataUsed-imgUsed)) * 100 / float64(a)
			}
			return 0
		}(),
		"derived_used": derivedUsed, "thumb_used": thumbUsed,
		"udc": g.UDC, "state": g.State, "speed": g.Speed, "speed_text": g.SpeedText,
		"max_text": g.MaxText, "otg_kind": "configfs", "lun_backed": g.LUNBacked,
		"lun_name": g.LUNName, "host_connected": g.HostConnected, "attached": g.LUNBacked && g.UDC != "",
		"guard": s.spaceGuardSnapshot(),
		"img":   s.Cfg.ImgPath, "img_size": imgSize, "img_used": imgUsed, "img_configured": imgSize > 0,
		"gadget_serial": g.Serial, "volume_serial": "",
		"gadget_recoveries": s.gadgetRecoveries(),
		"archive":           s.Cfg.DataDir, "source": "", "disks": []any{},
		"cache_used": used, "cache_total": total,
	})
}

func (s *Server) usbGuard(w http.ResponseWriter, r *http.Request) {
	g := gadget.ReadStatus("")
	attached := g.LUNBacked && g.UDC != ""
	writeJSON(w, 200, map[string]any{"ok": true, "attached": attached,
		"otg_kind": "configfs", "host_connected": g.HostConnected,
		"lun_backed": g.LUNBacked, "guard": map[string]any{"enabled": true},
		"udc": g.UDC, "state": g.State})
}

func (s *Server) usbAttach(w http.ResponseWriter, r *http.Request) {
	// 车机正在写 U 盘时，任何管理动作都必须让路（最高优先级约束）。
	// 真要抢，只能在明确传 force=1 且接受本次写入可能中断时使用。
	if s.carWriting() && r.URL.Query().Get("force") != "1" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok": false, "msg": "车机正在写 U 盘，已拒绝弹出；请等写入结束再试", "car_writing": true,
		})
		return
	}
	// 进入管理模式：先断开 UDC，Linux 侧才能安全读取镜像。
	if err := gadget.Unbind(""); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if err := gadget.EjectLUN(""); err != nil {
		s.restoreCarExport()
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "弹出U盘失败，已恢复车机导出: " + err.Error()})
		return
	}
	// 镜像挂载后把待写入的锁车音一并落盘（队列文件写进根目录）。
	if err := s.usbMountManage(); err != nil {
		s.restoreCarExport()
		writeJSON(w, 200, map[string]any{"ok": false, "attached": true, "manage": false, "msg": "挂载镜像失败，已自动恢复车机导出: " + err.Error()})
		return
	}
	_, _ = s.usbFlushBoom()
	writeJSON(w, 200, map[string]any{"ok": true, "attached": false, "manage": true, "msg": "已连接：车机导出已断开，现在可写入U盘"})
}

// restoreCarExport 管理动作失败时把 U 盘还给车机（最高优先级：车机写入不能悬空）。
func (s *Server) restoreCarExport() {
	_ = usbUnmountManage()
	_ = gadget.Unbind("")
	_ = gadget.SetLUNFile("", s.Cfg.ImgPath)
	if err := gadget.Bind("", ""); err != nil {
		log.Printf("恢复车机导出失败: %v", err)
	}
}

func (s *Server) usbDetach(w http.ResponseWriter, r *http.Request) {
	if s.maint != nil {
		release, err := s.maint.AcquireGadgetStart(r.Context())
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "msg": "存储维护进行中，暂不恢复车机导出: " + err.Error()})
			return
		}
		defer release()
	}
	g := gadget.ReadStatus("")
	if g.LUNBacked && g.UDC != "" {
		writeJSON(w, 200, map[string]any{"ok": true, "attached": true, "msg": "车机导出已连接"})
		return
	}
	if err := usbUnmountManage(); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "U盘仍在写入/挂载中，暂不能恢复车机导出: " + err.Error()})
		return
	}
	if err := gadget.Unbind(""); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	// 卸载管理挂载后 loop 设备可能稍后才释放，立即写 LUN/绑定会偶发 EBUSY；
	// 重试几次，确保车机U盘一定能还回去。
	var lastErr error
	for i := 0; i < 5; i++ {
		if err := gadget.SetLUNFile("", s.Cfg.ImgPath); err != nil {
			lastErr = err
			time.Sleep(400 * time.Millisecond)
			continue
		}
		if err := gadget.Bind("", ""); err != nil {
			lastErr = err
			time.Sleep(400 * time.Millisecond)
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "恢复车机导出失败: " + lastErr.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "attached": true, "msg": "已恢复车机导出"})
}

func (s *Server) carState() (online, writing bool) {
	s.carMu.Lock()
	defer s.carMu.Unlock()
	if !s.carAt.IsZero() && time.Since(s.carAt) < 2*time.Second {
		return s.carOnlineV, s.carWriteV
	}
	g := gadget.ReadStatus("")
	online = g.UDC != "" && g.HostConnected && g.State != "not attached"
	if st, err := os.Stat(s.Cfg.ImgPath); err == nil {
		writing = time.Since(st.ModTime()) < 30*time.Second
	}
	s.carAt, s.carOnlineV, s.carWriteV = time.Now(), online, writing
	return online, writing
}

// carWriting 表示车机最近 30 秒内写过镜像；用于导出/缝合等互斥操作。
func (s *Server) carWriting() bool {
	_, w := s.carState()
	return w
}

// carOnline 表示车机/电脑已经枚举成 USB 主机（UDC 已绑定且不是 not attached）。
// 只要车机在线，后台派生转码、预合成、缩略图都应让路；不能只等“正在写”的 30 秒窗口。
func (s *Server) carOnline() bool {
	o, _ := s.carState()
	return o
}

func (s *Server) carBusy() bool {
	o, w := s.carState()
	return o || w
}

func (s *Server) usbImgAge() float64 {
	st, err := os.Stat(s.Cfg.ImgPath)
	if err != nil {
		return -1
	}
	return time.Since(st.ModTime()).Seconds()
}

func (s *Server) liveStatus() map[string]any {
	age := s.usbImgAge()
	folder := ""
	if d := s.Scanner.Events(false)["RecentClips"]; len(d) > 0 {
		folder = d[0].Name
	}
	return map[string]any{"ok": true, "folder": folder, "age": int(age), "car_age": int(age),
		"disk": s.diskStats(), "sys": s.sysStats()}
}

func netStatusBasic() map[string]any {
	var wired, wifi map[string]any
	wired = map[string]any{"present": false}
	wifi = map[string]any{"present": false, "networks": []any{}}
	ifs, _ := net.Interfaces()
	for _, f := range ifs {
		if f.Flags&net.FlagLoopback != 0 || f.Flags&net.FlagUp == 0 {
			continue
		}
		ips := []string{}
		addrs, _ := f.Addrs()
		for _, a := range addrs {
			if ipn, _, err := net.ParseCIDR(a.String()); err == nil && ipn.To4() != nil {
				ips = append(ips, ipn.String())
			}
		}
		_, err := os.Stat("/sys/class/net/" + f.Name + "/wireless")
		isWifi := err == nil || strings.HasPrefix(f.Name, "wlan") || strings.HasPrefix(f.Name, "wlp")
		link := "down"
		if b, err := os.ReadFile("/sys/class/net/" + f.Name + "/operstate"); err == nil && strings.TrimSpace(string(b)) == "up" {
			link = "up"
		}
		if isWifi {
			if !wifi["present"].(bool) {
				wifi = map[string]any{"present": true, "iface": f.Name, "link": link,
					"ipv4": ips, "ssid": "", "networks": []any{}}
			}
		} else if !wired["present"].(bool) {
			wired = map[string]any{"present": true, "iface": f.Name, "bus": "",
				"link": link, "ipv4": ips, "dhcp": false, "gw": "", "dns": []any{},
				"cfg_ip": first(ips), "cfg_prefix": "24", "cfg_gw": "", "cfg_dns": []any{}}
		}
	}
	return map[string]any{"ok": true, "wired": wired, "wifi": wifi,
		"ap": map[string]any{"mode": "0", "ssid": "", "psk": "", "band": "auto",
			"ch_mode": "auto", "ch_manual": 0, "channel": 0, "up": false, "clients": 0, "hw_mode": ""},
		"bt": map[string]any{"powered": false, "discoverable": false, "name": "", "devices": []any{}, "pan": map[string]any{}},
	}
}

func first(list []string) string {
	if len(list) > 0 {
		return list[0]
	}
	return ""
}

func (s *Server) netKind(r *http.Request) map[string]any {
	ip := clientIP(r)
	kind := "public"
	if a := net.ParseIP(ip); a != nil {
		if a.IsLoopback() || a.IsPrivate() {
			kind = "lan"
		}
		if strings.HasPrefix(ip, "100.") {
			kind = "tailscale"
		}
	}
	return map[string]any{"ip": ip, "kind": kind, "lan": kind == "lan"}
}

func clientIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// ---------- 工具 ----------

// mediaInput 返回供 ffmpeg/ffprobe 合成的输入：
//  1. 本地已有缓存 → 直接用；
//  2. 定制 ffmpeg 带 http 协议（3.2.333 全功能构建）→ 直接喂回环 /media URL，
//     serveMedia 支持 Range，镜像裸流边读边解，数据盘与 tmpfs 都不落副本（真零拷贝）；
//  3. 老 file/pipe 版 ffmpeg → 退回 RAM(tmpfs) 暂存，绝不写数据盘。
func (s *Server) mediaInput(mediaPath string) (string, error) {
	cat, name, fn, ok := parseMediaURL(mediaPath)
	if !ok {
		return "", fmt.Errorf("bad path")
	}
	if local, imgRel := s.resolve(cat, name, fn); local != "" {
		return local, nil
	} else if imgRel != "" && s.selfBase != "" && s.Comp != nil && s.Comp.ProtoOK() {
		return s.selfBase + "/media/" + cat + "/" + name + "/" + fn, nil
	}
	dir := s.ramStageDir()
	p, err := s.materializeTo(dir, mediaPath)
	if err != nil {
		return "", err
	}
	s.gcRamStage(dir, 384<<20) // RAM 暂存上限 384MB，超出最旧优先回收
	return p, nil
}

// mediaStat 给合成缓存键提供源的大小/mtime：URL 走镜像元数据，本地路径走 os.Stat。
func (s *Server) mediaStat(path string) (int64, int64, bool) {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		rel := strings.TrimPrefix(path, s.selfBase)
		rel = strings.TrimPrefix(rel, "/media/")
		cat, name, fn, ok := splitMedia(rel)
		if !ok {
			return 0, 0, false
		}
		_, imgRel := s.resolve(cat, name, fn)
		if imgRel == "" {
			return 0, 0, false
		}
		if src := s.imgSrc(); src != nil {
			return src.Stat(imgRel)
		}
		return 0, 0, false
	}
	if st, err := os.Stat(path); err == nil {
		return st.Size(), st.ModTime().Unix(), true
	}
	return 0, 0, false
}

func splitMedia(rel string) (cat, name, fn string, ok bool) {
	parts := strings.Split(rel, "/")
	if len(parts) != 3 {
		return "", "", "", false
	}
	cat, name, fn = parts[0], parts[1], parts[2]
	// 拒绝 "."/".."/空段，避免 ../ 把路径带出缓存目录（图片与视频都走这里）。
	for _, p := range parts[1:] {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `\`) ||
			strings.Contains(p, "..") {
			return "", "", "", false
		}
	}
	for _, c := range clips.Cats {
		if c == cat {
			return cat, name, fn, true
		}
	}
	return "", "", "", false
}

func parseMediaURL(p string) (cat, name, fn string, ok bool) {
	p = strings.SplitN(p, "?", 2)[0]
	p = strings.TrimPrefix(p, "/media/")
	p = strings.TrimPrefix(p, "/archive/")
	parts := strings.Split(p, "/")
	if len(parts) != 3 {
		return "", "", "", false
	}
	return splitMedia(parts[0] + "/" + parts[1] + "/" + parts[2])
}

func (s *Server) resolve(cat, name, fn string) (local, imgRel string) {
	local = filepath.Join(s.Cfg.CacheDir, cat, name, fn)
	if st, err := os.Stat(local); err == nil && st.Mode().IsRegular() {
		return local, ""
	}
	img := s.imgSrc()
	if img == nil {
		return "", ""
	}
	cands := []string{cat + "/" + name + "/" + fn}
	if cat == "RecentClips" {
		cands = append(cands, cat+"/"+fn)
	}
	for _, c := range cands {
		if img.Exists(c) {
			return "", c
		}
	}
	return "", ""
}

const defaultLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">
<rect width="64" height="64" rx="14" fill="#0d1219"/>
<path d="M32 8l18 7v17c0 12-8 20-18 24-10-4-18-12-18-24V15l18-7z" fill="#2f6ee0"/>
<path d="M32 15l11 4.3v13c0 8-4.6 13.4-11 16.6-6.4-3.2-11-8.6-11-16.6V19.3L32 15z" fill="#0d1219" opacity=".28"/>
<text x="32" y="41" text-anchor="middle" font-family="Arial,Helvetica,sans-serif" font-size="19" font-weight="700" fill="#fff">S</text>
</svg>`

func brandLogoVer(dir, name string) string {
	if name == "" {
		return ""
	}
	if st, err := os.Stat(filepath.Join(dir, name)); err == nil {
		return strconv.FormatInt(st.ModTime().Unix(), 10)
	}
	return ""
}

func dirUsage(path string) (used, total int64) {
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			used += info.Size()
		}
		return nil
	})
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err == nil {
		total = int64(st.Blocks) * int64(st.Bsize)
	}
	return
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONContent(w http.ResponseWriter, ctype string, v any) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(v)
}

// ---------- 认证 ----------

type authState struct {
	on     bool
	user   string
	pass   string
	sha256 string
	secret string
	ttl    time.Duration
}

func loadAuth(path string) *authState {
	a := &authState{user: "admin", ttl: 30 * 24 * time.Hour}
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		data, _ := io.ReadAll(io.LimitReader(f, 1<<20))
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
				continue
			}
			k, v, _ := strings.Cut(line, "=")
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "user":
				a.user = strings.TrimSpace(v)
			case "pass":
				a.pass = strings.TrimSpace(v)
			case "sha256":
				a.sha256 = strings.ToLower(strings.TrimSpace(v))
			case "secret":
				a.secret = strings.TrimSpace(v)
			case "ttl":
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
					a.ttl = time.Duration(n) * time.Second
				}
			}
		}
	}
	if v := os.Getenv("TSF_AUTH_USER"); v != "" {
		a.user = v
	}
	if v := os.Getenv("TSF_AUTH_PASS"); v != "" {
		a.pass = v
	}
	if v := os.Getenv("TSF_AUTH_SHA256"); v != "" {
		a.sha256 = strings.ToLower(v)
	}
	if v := os.Getenv("TSF_AUTH_SECRET"); v != "" {
		a.secret = v
	}
	a.on = a.sha256 != "" || a.pass != ""
	if a.on && a.secret == "" {
		a.secret = "tsf-v1|" + a.sha256 + a.pass
	}
	return a
}

func (a *authState) pwOK(pw string) bool {
	if a.sha256 != "" {
		sum := sha256.Sum256([]byte(pw))
		return hmac.Equal([]byte(hex.EncodeToString(sum[:])), []byte(a.sha256))
	}
	return hmac.Equal([]byte(pw), []byte(a.pass))
}

func (a *authState) token(exp int64) string {
	raw := fmt.Sprintf("%s|%d", a.user, exp)
	mac := hmac.New(sha256.New, []byte(a.secret))
	_, _ = mac.Write([]byte(raw))
	return fmt.Sprintf("%d.%s", exp, hex.EncodeToString(mac.Sum(nil))[:32])
}

func (a *authState) valid(tok string) bool {
	parts := strings.SplitN(tok, ".", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || exp < time.Now().Unix() {
		return false
	}
	return hmac.Equal([]byte(tok), []byte(a.token(exp)))
}

func (s *Server) authed(r *http.Request) bool {
	if !s.auth.on {
		return true
	}
	if c, err := r.Cookie("tsf_sess"); err == nil && s.auth.valid(c.Value) {
		return true
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
		if err == nil {
			u, p, _ := strings.Cut(string(raw), ":")
			return u == s.auth.user && s.auth.pwOK(p)
		}
	}
	return false
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request, msg string, code int) {
	if !s.auth.on {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	body, err := assets.ReadFile("assets/login.html")
	if err != nil {
		http.Error(w, "登录页缺失", 500)
		return
	}
	nxt := r.URL.Query().Get("next")
	if nxt == "" {
		nxt = "/"
	}
	if !strings.HasPrefix(nxt, "/") || strings.HasPrefix(nxt, "//") || captiveProbe[strings.SplitN(nxt, "?", 2)[0]] {
		nxt = "/"
	}
	brand := s.Settings.Load().BrandName
	if brand == "" {
		brand = "TSL哨兵云"
	}
	html := strings.ReplaceAll(string(body), "__USER__", s.auth.user)
	html = strings.ReplaceAll(html, "__NEXT__", strings.ReplaceAll(nxt, `"`, "&quot;"))
	html = strings.ReplaceAll(html, "__MSG__", msg)
	html = strings.ReplaceAll(html, "__L_BRAND__", brand)
	html = strings.ReplaceAll(html, "__L_USER__", "用户名")
	html = strings.ReplaceAll(html, "__L_PASS__", "密码")
	html = strings.ReplaceAll(html, "__L_LOGIN__", "登录")
	html = strings.ReplaceAll(html, "__L_FOOT__", "仅限本人访问 · 登录状态保留 30 天")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, html)
}

func (s *Server) doLogin(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	nxt := r.FormValue("next")
	if !strings.HasPrefix(nxt, "/") || strings.HasPrefix(nxt, "//") || captiveProbe[strings.SplitN(nxt, "?", 2)[0]] {
		nxt = "/"
	}
	if r.FormValue("u") == s.auth.user && s.auth.pwOK(r.FormValue("p")) {
		exp := time.Now().Add(s.auth.ttl).Unix()
		if exp > 1<<62 {
			exp = 1<<62 - 1
		}
		http.SetCookie(w, &http.Cookie{Name: "tsf_sess", Value: s.auth.token(exp),
			Path: "/", MaxAge: int(s.auth.ttl.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, nxt, http.StatusFound)
		return
	}
	s.loginPage(w, r, "用户名或密码不对", http.StatusUnauthorized)
}

// protectedDataPath 保护数据盘上由系统管理的目录/镜像，禁止文件管理误删。
// safeName 去掉文件名里能破坏响应头的字符（CR/LF/引号/反斜杠）。
func safeName(fn string) string {
	fn = filepath.Base(strings.TrimSpace(fn))
	r := strings.NewReplacer("\r", "", "\n", "", `"`, "_", "\\", "_")
	fn = r.Replace(fn)
	if fn == "" || fn == "." || fn == ".." {
		return "file"
	}
	return fn
}

func protectedDataPath(p string) bool {
	clean := filepath.Clean(p)
	base := filepath.Base(clean)
	// 镜像、索引、状态目录属于系统管理范围：网页端只允许看，不允许删改。
	for _, name := range []string{"images", "index", "state"} {
		if base == name ||
			strings.Contains(clean, string(os.PathSeparator)+name+string(os.PathSeparator)) ||
			strings.HasSuffix(clean, string(os.PathSeparator)+name) {
			return true
		}
	}
	return false
}
