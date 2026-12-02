package web

// misc.go：OTA 检查/自动更新开关、体检历史清理、浏览器推送上传兜底。

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	sentryconfig "github.com/chyou38/tslsentry-go/internal/sentry/config"
	"github.com/chyou38/tslsentry-go/internal/sentry/gadget"
)

func versionTuple(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	main := strings.SplitN(v, "-", 2)[0]
	parts := strings.Split(main, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

func versionLess(a, b string) bool {
	x, y := versionTuple(a), versionTuple(b)
	for i := 0; i < len(x) || i < len(y); i++ {
		var xi, yi int
		if i < len(x) {
			xi = x[i]
		}
		if i < len(y) {
			yi = y[i]
		}
		if xi != yi {
			return xi < yi
		}
	}
	return false
}

func (s *Server) otaBranch() string {
	if s.Settings.Load().UpdateChannel == "beta" {
		return "beta"
	}
	return "main"
}

func (s *Server) otaManifest() (map[string]any, string, error) {
	branch := s.otaBranch()
	repo := os.Getenv("TSF_OTA_REPO")
	if repo == "" {
		repo = "chyou38/tslsentry-go"
	}
	srcs := []string{
		"https://ghfast.top/https://raw.githubusercontent.com/" + repo + "/" + branch + "/version.json",
		"https://fastly.jsdelivr.net/gh/" + repo + "@" + branch + "/version.json",
		"https://gcore.jsdelivr.net/gh/" + repo + "@" + branch + "/version.json",
		"https://raw.githubusercontent.com/" + repo + "/" + branch + "/version.json",
	}
	var lastErr error
	start := time.Now()
	for _, u := range srcs {
		// 每个源最多等 6s, 总预算 15s: 之前 4 个源各 20s 时, 面板会"检查中"卡 80 秒。
		if time.Since(start) > 15*time.Second {
			lastErr = fmt.Errorf("更新源响应超时")
			break
		}
		resp, err := (&http.Client{Timeout: 6 * time.Second}).Get(u)
		if err != nil {
			lastErr = err
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			lastErr = err
			continue
		}
		return m, u, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的更新源")
	}
	return nil, "", lastErr
}

func (s *Server) otaCheck(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.Load()
	out := map[string]any{"ok": true, "current": Version, "latest": Version, "date": "", "notes": []any{},
		"has_update": false, "source": "", "error": "", "rollback_ready": false,
		"channel": st.UpdateChannel, "channel_mismatch": false, "auto": st.AutoUpdate,
		"auto_checked": 0, "auto_msg": ""}
	m, base, err := s.otaManifest()
	if err != nil {
		out["ok"] = false
		out["error"] = err.Error()
		writeJSON(w, 200, out)
		return
	}
	latest := strVal(m["version"])
	out["latest"] = latest
	out["date"] = strVal(m["date"])
	if notes, ok := m["notes"].([]any); ok {
		out["notes"] = notes
	}
	out["has_update"] = versionLess(Version, latest)
	// 发布源还没跟上当前安装版本（比如本地已装 3.2.257，beta 的 version.json 仍是 3.2.214）：
	// 这不是"有更新"，也不能让界面显示成"最新版本比当前旧"而不解释。
	if latest != "" && latest != Version && !versionLess(Version, latest) {
		out["latest_note"] = "发布源仍是 v" + latest + "（低于当前安装版本，属正常）"
	}
	if u, err := urlParseHost(base); err == nil {
		out["source"] = u
	}
	writeJSON(w, 200, out)
}

func urlParseHost(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	return u.Host, nil
}

func (s *Server) otaApply(w http.ResponseWriter, r *http.Request) {
	// Go 版以单个静态二进制交付；升级必须替换 systemd 单元指向的文件并重启。
	// 清单没有 binary_url 时不能假装升级成功。
	m, _, err := s.otaManifest()
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "检查更新失败: " + err.Error()})
		return
	}
	url := strVal(m["binary_url"])
	if url == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "更新清单未提供 binary_url，Go 版请通过安装包/部署脚本升级"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": false, "msg": "自动替换 Go 二进制尚未启用；请用部署脚本安装 " + url})
}

func (s *Server) otaAuto(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On bool `json:"on"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if _, err := s.Settings.Save(func(st *sentryconfig.Settings) { st.AutoUpdate = body.On }); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) otaRollback(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": false, "msg": "Go 版暂无可回滚的二进制备份"})
}

func (s *Server) doctorHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "history": []any{}})
}

func (s *Server) doctorClear(w http.ResponseWriter, r *http.Request) {
	_ = os.Remove(s.rtFile("doctor-history.json"))
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "体检日志已清空"})
}

func (s *Server) doctorDownload(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 404, map[string]any{"ok": false, "msg": "记录不存在"})
}

// /api/push/upload 是旧版浏览器录制兜底；新版已改为设备端合成后进作品库。
func (s *Server) pushUpload(w http.ResponseWriter, r *http.Request) {
	n, err := io.Copy(io.Discard, io.LimitReader(r.Body, 100<<20))
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if n == 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "空文件"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": false, "msg": fmt.Sprintf("已接收 %d 字节；浏览器录制兜底已停用，请使用设备端合成/作品库推送", n)})
}

func (s *Server) ensureSettings() {
	_ = os.MkdirAll(filepath.Dir(s.Cfg.SettingsFile), 0o755)
}

type doctorHistoryEntry struct {
	ID      string           `json:"id"`
	At      string           `json:"at"`
	Pass    int              `json:"pass"`
	Warn    int              `json:"warn"`
	Fail    int              `json:"fail"`
	Trigger string           `json:"trigger"`
	Issues  string           `json:"issues"`
	MS      int64            `json:"ms"`
	Checks  []map[string]any `json:"checks,omitempty"`
}

func (s *Server) doctor(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	checks := []map[string]any{}
	add := func(id, group, title, level, detail string) {
		checks = append(checks, map[string]any{"id": id, "group": group, "title": title, "level": level, "detail": detail})
	}
	// 服务自身
	add("svc", "service", "TSL哨兵云服务", "pass", fmt.Sprintf("版本 %s，运行目录 %s", Version, s.Cfg.RuntimeDir))
	// 缓存目录可写
	if f, err := os.CreateTemp(s.Cfg.CacheDir, ".doctor-*"); err == nil {
		f.Close()
		_ = os.Remove(f.Name())
		add("cache", "storage", "缓存目录", "pass", s.Cfg.CacheDir)
	} else {
		add("cache", "storage", "缓存目录", "fail", "不可写: "+err.Error())
	}
	// 根分区剩余空间
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.Cfg.CacheDir, &st); err == nil {
		freeGB := float64(st.Bavail) * float64(st.Bsize) / (1 << 30)
		level := "pass"
		if freeGB < 1 {
			level = "warn"
		}
		add("disk", "storage", "缓存空间", level, fmt.Sprintf("剩余 %.1f GB", freeGB))
	}
	// ffmpeg
	for _, p := range []string{s.Cfg.FFmpeg, "ffmpeg"} {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			add("ffmpeg", "media", "FFmpeg", "pass", p)
			goto ffdone
		}
	}
	add("ffmpeg", "media", "FFmpeg", "fail", "未找到可执行文件，导出/缝合不可用")
ffdone:
	// USB gadget / LUN
	gs := gadget.ReadStatus("")
	if gs.UDC != "" {
		add("otg", "usb", "USB OTG", "pass", fmt.Sprintf("UDC %s，%s，LUN %s", gs.UDC, gs.State, gs.LUNName))
	} else {
		add("otg", "usb", "USB OTG", "warn", "未绑定 UDC（车机可能未连接）")
	}
	if gs.LUNBacked {
		add("usb_img", "usb", "虚拟 U 盘", "pass", gs.LUNName)
	} else {
		add("usb_img", "usb", "虚拟 U 盘", "warn", "未挂载镜像")
	}
	// 存储目录
	libDir := s.Cfg.LibDir
	if f, err := os.Stat(libDir); err == nil && f.IsDir() {
		add("lib", "storage", "作品库", "pass", libDir)
	} else {
		add("lib", "storage", "作品库", "warn", "作品库目录不可用: "+libDir)
	}
	// 网络
	if iface := firstUpIface(); iface != "" {
		add("net", "network", "默认网络", "pass", iface)
	} else {
		add("net", "network", "默认网络", "warn", "未找到默认网卡")
	}
	pass, warn, fail := 0, 0, 0
	issues := []string{}
	for _, c := range checks {
		switch c["level"] {
		case "pass":
			pass++
		case "warn":
			warn++
			issues = append(issues, fmt.Sprintf("%s: %s", c["title"], c["detail"]))
		case "fail":
			fail++
			issues = append(issues, fmt.Sprintf("%s: %s", c["title"], c["detail"]))
		}
	}
	entry := doctorHistoryEntry{
		ID: started.Format("20060102-150405"), At: started.Format("2006-01-02 15:04:05"),
		Pass: pass, Warn: warn, Fail: fail, Trigger: "manual", Issues: strings.Join(issues, " | "),
		MS: time.Since(started).Milliseconds(), Checks: checks,
	}
	hist := s.doctorHistoryLoad()
	hist = append([]doctorHistoryEntry{entry}, hist...)
	if len(hist) > 120 {
		hist = hist[:120]
	}
	s.doctorHistorySave(hist)
	writeJSON(w, 200, map[string]any{"ok": true, "at": entry.At, "checks": checks,
		"summary": map[string]any{"pass": pass, "warn": warn, "fail": fail}, "history": hist})
}

func (s *Server) doctorHistoryLoad() []doctorHistoryEntry {
	var h []doctorHistoryEntry
	if data, err := os.ReadFile(s.rtFile("doctor-history.json")); err == nil {
		_ = json.Unmarshal(data, &h)
	}
	if h == nil {
		h = []doctorHistoryEntry{}
	}
	return h
}

func (s *Server) doctorHistorySave(h []doctorHistoryEntry) {
	_ = os.MkdirAll(s.Cfg.RuntimeDir, 0o755)
	data, _ := json.Marshal(h)
	_ = os.WriteFile(s.rtFile("doctor-history.json"), data, 0o600)
}

func (s *Server) doctorHistoryFull(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "history": s.doctorHistoryLoad()})
}

func (s *Server) doctorDownloadEntry(w http.ResponseWriter, r *http.Request) {
	ident := r.URL.Query().Get("id")
	if ident == "" {
		ident = r.URL.Query().Get("at")
	}
	var found *doctorHistoryEntry
	for _, e := range s.doctorHistoryLoad() {
		if e.ID == ident || e.At == ident {
			x := e
			found = &x
			break
		}
	}
	if found == nil {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "记录不存在或已清空"})
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "TSL哨兵云 体检记录 %s\n", found.At)
	fmt.Fprintf(&b, "通过 %d · 注意 %d · 故障 %d · 耗时 %dms\n\n", found.Pass, found.Warn, found.Fail, found.MS)
	for _, c := range found.Checks {
		fmt.Fprintf(&b, "[%s] %s (%s): %s\n", strVal(c["level"]), strVal(c["title"]), strVal(c["group"]), strVal(c["detail"]))
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="tsf-doctor-`+found.ID+`.txt"`)
	_, _ = io.WriteString(w, b.String())
}

func firstUpIface() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, it := range ifs {
		if it.Flags&net.FlagUp != 0 && it.Flags&net.FlagLoopback == 0 {
			return it.Name
		}
	}
	return ""
}

func (s *Server) doctorHistoryDownload(w http.ResponseWriter, r *http.Request) {
	h := s.doctorHistoryLoad()
	var b strings.Builder
	for _, e := range h {
		fmt.Fprintf(&b, "===== %s =====\n", e.At)
		fmt.Fprintf(&b, "通过 %d · 注意 %d · 故障 %d · 耗时 %dms · %s\n", e.Pass, e.Warn, e.Fail, e.MS, e.Trigger)
		if e.Issues != "" {
			fmt.Fprintf(&b, "问题: %s\n", e.Issues)
		}
		for _, c := range e.Checks {
			fmt.Fprintf(&b, "  [%s] %s: %s\n", strVal(c["level"]), strVal(c["title"]), strVal(c["detail"]))
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		b.WriteString("TSL哨兵云 暂无体检记录\n")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="tsf-doctor-history-`+time.Now().Format("20060102-150405")+`.txt"`)
	_, _ = io.WriteString(w, b.String())
}
