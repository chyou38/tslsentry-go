package web

// misc.go：OTA 检查/自动更新开关、体检历史清理、浏览器推送上传兜底。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	// GitHub Contents API 最先：CDN 镜像按分支缓存, 刚发布的新版本会被旧缓存挡住;
	// api.github.com 每次都是分支最新内容, 实测设备侧可直连(0.6s)。
	if m, ok := fetchGitHubAPIManifest(repo, branch); ok {
		return m, "https://api.github.com/" + repo + "@" + branch, nil
	}
	srcs := []string{
		"https://raw.githubusercontent.com/" + repo + "/" + branch + "/version.json",
		"https://fastly.jsdelivr.net/gh/" + repo + "@" + branch + "/version.json",
		"https://gcore.jsdelivr.net/gh/" + repo + "@" + branch + "/version.json",
		"https://gh-proxy.com/https://raw.githubusercontent.com/" + repo + "/" + branch + "/version.json",
		"https://ghfast.top/https://raw.githubusercontent.com/" + repo + "/" + branch + "/version.json",
	}
	var lastErr error
	start := time.Now()
	for _, u := range srcs {
		// 每个源最多等 8s, 总预算 30s: 匿名 api 限流时慢镜像不能把预算耗光, 否则面板误报"检查失败"。
		if time.Since(start) > 30*time.Second {
			lastErr = fmt.Errorf("更新源响应超时")
			break
		}
		resp, err := (&http.Client{Timeout: 8 * time.Second}).Get(u)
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

// fetchGitHubAPIManifest 读 Contents API 的 base64 内容, 避免分支 CDN 缓存滞后。
func fetchGitHubAPIManifest(repo, branch string) (map[string]any, bool) {
	u := "https://api.github.com/repos/" + repo + "/contents/version.json?ref=" + url.QueryEscape(branch)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/vnd.github.raw")
	req.Header.Set("User-Agent", "tslsentry-ota")
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || len(data) == 0 {
		return nil, false
	}
	// Accept: raw 正常直接给文本; 若返回的是 JSON 包装则解 base64。
	var wrap struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if json.Unmarshal(data, &wrap) == nil && wrap.Content != "" && wrap.Encoding == "base64" {
		raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(wrap.Content, "\n", ""))
		if err != nil {
			return nil, false
		}
		data = raw
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, false
	}
	if strVal(m["version"]) == "" {
		return nil, false
	}
	return m, true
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

// otaApply 下载发布仓库里的静态二进制，校验后原子替换当前可执行文件并重启服务。
// 只替换二进制本身，配置/录像/索引都不动；失败时保留原文件，不会把设备升成砖。
func (s *Server) otaApply(w http.ResponseWriter, r *http.Request) {
	m, _, err := s.otaManifest()
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "检查更新失败: " + err.Error()})
		return
	}
	raw := strVal(m["binary_url"])
	if raw == "" {
		// 清单不写 URL 时按「仓库 + 版本 + 渠道」推导 Release 资产地址：
		// 稳定版 vX，测试版 vX-beta。两个分支共用同一份 version.json，发布时只打 tag、挂资产。
		repo := os.Getenv("TSF_OTA_REPO")
		if repo == "" {
			repo = "chyou38/tslsentry-go"
		}
		tag := "v" + strVal(m["version"])
		if s.Settings.Load().UpdateChannel == "beta" {
			tag += "-beta"
		}
		raw = "https://github.com/" + repo + "/releases/download/" + tag + "/tslsentryd-arm64"
	}
	sha := strings.ToLower(strings.TrimSpace(strVal(m["sha256"])))
	var msize int64
	if f, e := strconv.ParseFloat(strVal(m["size"]), 64); e == nil {
		msize = int64(f)
	}
	otaProgSet("starting", 0, msize)
	exe, err := os.Executable()
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "取当前程序路径失败: " + err.Error()})
		return
	}
	if p, e := filepath.EvalSymlinks(exe); e == nil {
		exe = p
	}
	tmp, err := s.otaDownload(raw, sha, filepath.Dir(exe))
	if err != nil {
		otaProgSet("error", 0, 0)
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "下载或校验失败: " + err.Error()})
		return
	}
	otaProgSet("installing", otaProgTotal(), otaProgTotal())
	prev := exe + ".prev"
	if data, e := os.ReadFile(exe); e == nil {
		_ = os.WriteFile(prev, data, 0o755) // 留一份升级前副本，供回滚
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = os.Remove(tmp)
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "设置权限失败: " + err.Error()})
		return
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "替换程序失败: " + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已替换为 v" + strVal(m["version"]) + "，服务重启中（约 5 秒）"})
	otaProgSet("restarting", otaProgTotal(), otaProgTotal())
	go s.otaRestart()
}

// otaDownload 依次尝试 API 资产通道、镜像源与直连下载，并校验 sha256（清单没给 sha256 时只校验大小与 ELF magic）。
// 国内多数宽带直连 github.com 超时，公共镜像限速且不稳；实测 api.github.com 与
// release-assets.githubusercontent.com 直连可达且能跑满带宽，故 GitHub 资产首选 API 通道。
func (s *Server) otaDownload(raw, sha, dir string) (string, error) {
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return "", fmt.Errorf("binary_url 非法")
	}
	// 清单里可能直接写了镜像前缀地址，先还原出原始 GitHub 地址再走 API 通道。
	orig := raw
	for _, p := range otaMirrorPrefixes {
		if strings.HasPrefix(orig, p) {
			orig = strings.TrimPrefix(orig, p)
			break
		}
	}
	var lastErr error
	if api := otaGitHubAssetAPI(orig); api != "" {
		p, err := otaFetchHdr(api, sha, dir, "application/octet-stream")
		if err == nil {
			return p, nil
		}
		lastErr = err
	}
	for _, u := range otaMirrors(orig) {
		p, err := otaFetchOne(u, sha, dir)
		if err == nil {
			return p, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的下载源")
	}
	return "", lastErr
}

// otaGitHubAssetAPI 把 github.com 的 release 下载地址换成 api.github.com 的资产接口地址。
// 下载时带 Accept: application/octet-stream，API 会 302 到 release-assets CDN，全程无需 github.com。
// 解析失败或接口不可达时返回空串，调用方回退镜像/直连。
func otaGitHubAssetAPI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host != "github.com" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	// {owner}/{repo}/releases/download/{tag}/{name...}
	if len(parts) < 6 || parts[2] != "releases" || parts[3] != "download" {
		return ""
	}
	owner, repo, tag := parts[0], parts[1], parts[4]
	name := strings.Join(parts[5:], "/")
	api := "https://api.github.com/repos/" + owner + "/" + repo + "/releases/tags/" + tag
	req, err := http.NewRequest(http.MethodGet, api, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "tslsentry-ota")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ""
	}
	var m struct {
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&m) != nil {
		return ""
	}
	for _, a := range m.Assets {
		if a.Name == name && strings.HasPrefix(a.URL, "https://api.github.com/") {
			return a.URL
		}
	}
	return ""
}

var otaMirrorPrefixes = []string{"https://gh-proxy.com/", "https://ghfast.top/", "https://ghproxy.net/"}

// otaMirrors 生成下载候选：镜像在前（国内直连 github.com 基本超时，放最后兜底）。
func otaMirrors(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		return []string{raw}
	}
	switch u.Host {
	case "github.com", "raw.githubusercontent.com", "objects.githubusercontent.com":
		out := make([]string, 0, len(otaMirrorPrefixes)+1)
		for _, p := range otaMirrorPrefixes {
			out = append(out, p+raw)
		}
		return append(out, raw)
	}
	return []string{raw}
}

func otaFetchOne(u, sha, dir string) (string, error) {
	return otaFetchHdr(u, sha, dir, "")
}

// otaProg 记录当前 OTA 下载进度，供 /api/ota/progress 轮询，前端显示百分比进度条。
var otaProg struct {
	sync.Mutex
	Stage string
	Done  int64
	Total int64
}

func otaProgSet(stage string, done, total int64) {
	otaProg.Lock()
	otaProg.Stage, otaProg.Done, otaProg.Total = stage, done, total
	otaProg.Unlock()
}

func otaProgTotal() int64 {
	otaProg.Lock()
	defer otaProg.Unlock()
	return otaProg.Total
}

// otaProgStartDownload 重置已下载字节；ContentLength 未知时保留清单给的总大小。
func otaProgStartDownload(cl int64) {
	otaProg.Lock()
	otaProg.Stage, otaProg.Done = "downloading", 0
	if cl > 0 {
		otaProg.Total = cl
	}
	otaProg.Unlock()
}

type otaProgressReader struct {
	r    io.Reader
	idle *time.Timer
}

func (p *otaProgressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		otaProg.Lock()
		otaProg.Done += int64(n)
		otaProg.Unlock()
		if p.idle != nil {
			p.idle.Reset(20 * time.Second)
		}
	}
	return n, err
}

func (s *Server) otaProgressAPI(w http.ResponseWriter, r *http.Request) {
	otaProg.Lock()
	defer otaProg.Unlock()
	writeJSON(w, 200, map[string]any{"stage": otaProg.Stage, "done": otaProg.Done, "total": otaProg.Total})
}

func otaFetchHdr(u, sha, dir, accept string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "tslsentry-ota")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	// 镜像实测约 160KB/s，9MB 需 60s 上下，45s 会拦腰截断，放宽到 150s。
	resp, err := (&http.Client{Timeout: 150 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.CreateTemp(dir, ".tslsentryd-upd-*")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	otaProgStartDownload(resp.ContentLength)
	// 空闲看门狗: 镜像卡死(20s 无字节)时主动断开换源, 避免进度条停住干等 150s。
	idle := time.AfterFunc(20*time.Second, func() { _ = resp.Body.Close() })
	defer idle.Stop()
	n, err := io.Copy(io.MultiWriter(f, h), &otaProgressReader{r: io.LimitReader(resp.Body, 256<<20), idle: idle})
	if err != nil {
		otaProgSet("error", 0, 0)
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", err
	}
	_ = f.Close()
	otaProgSet("verifying", n, otaProgTotal())
	if n < 1<<20 {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("文件过小（%d 字节）", n)
	}
	if sha != "" && hex.EncodeToString(h.Sum(nil)) != sha {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("sha256 不匹配")
	}
	if !shaIsELF(f.Name()) {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("下载内容不是可执行文件")
	}
	return f.Name(), nil
}

func shaIsELF(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [4]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return false
	}
	return b[0] == 0x7f && b[1] == 'E' && b[2] == 'L' && b[3] == 'F'
}

// otaRestart 通过 systemd 重启自身；systemd-run 不阻塞，避免请求还没返回进程就被杀。
func (s *Server) otaRestart() {
	time.Sleep(time.Second)
	unit := "tslsentryd-selfupdate-" + strconv.FormatInt(time.Now().Unix(), 10)
	if err := exec.Command("systemd-run", "--no-block", "--unit="+unit, "systemctl", "restart", "tslsentryd").Run(); err == nil {
		return
	}
	_ = exec.Command("systemctl", "restart", "tslsentryd").Run()
}

// otaRollback 用升级前副本覆盖回去并重启。
func (s *Server) otaRollback(w http.ResponseWriter, r *http.Request) {
	exe, err := os.Executable()
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if p, e := filepath.EvalSymlinks(exe); e == nil {
		exe = p
	}
	data, err := os.ReadFile(exe + ".prev")
	if err != nil || len(data) < 1<<20 {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "没有可回滚的备份（首次升级后会生成）"})
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".tslsentryd-rb-*")
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	_ = tmp.Close()
	if werr != nil {
		_ = os.Remove(name)
		writeJSON(w, 200, map[string]any{"ok": false, "msg": werr.Error()})
		return
	}
	_ = os.Chmod(name, 0o755)
	if err := os.Rename(name, exe); err != nil {
		_ = os.Remove(name)
		writeJSON(w, 200, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已回滚到升级前版本，服务重启中"})
	go s.otaRestart()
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
