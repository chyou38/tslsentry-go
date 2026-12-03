package web

// mediaextra.go：作品库、导出/缝合任务、文件浏览、皮肤、字体、音频与清理。
// 导出任务真实调用 ffmpeg，进度来自 ffmpeg -progress，成品写入 LibDir 并生成 .meta.json。

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"

	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sentryconfig "github.com/chyou38/tslsentry-go/internal/sentry/config"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// runFrameHW 单帧抽帧优先走 rkmpp 硬解（3.2.331），VPU 忙/异常时退回软解。
// args 为原软解参数；硬解路径自动加 hwaccel 并在 -vf 前插 hwdownload。
func (s *Server) runFrameHW(args []string) error {
	if s.Comp != nil && s.Comp.HW() {
		hw := append([]string{"-hwaccel", "rkmpp", "-hwaccel_output_format", "drm_prime"}, args...)
		for i := 0; i+1 < len(hw); i++ {
			if hw[i] == "-vf" {
				hw[i+1] = "hwdownload,format=nv12," + hw[i+1]
			}
		}
		if err := exec.Command(s.Comp.HWBin(), hw...).Run(); err == nil {
			return nil
		}
	}
	return exec.Command(s.Cfg.FFmpeg, args...).Run()
}

type exportJob struct {
	ID    string
	State string // running / done / error
	Pct   int
	Err   string
	File  string
	Title string
	Push  bool
	mu    sync.Mutex
}

func (j *exportJob) set(state string, pct int, err, file string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.State, j.Pct, j.Err, j.File = state, pct, err, file
}

func (j *exportJob) setPct(pct int) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if pct > j.Pct {
		j.Pct = pct
	}
}

func (j *exportJob) snap() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]any{"id": j.ID, "state": j.State, "pct": j.Pct, "err": j.Err,
		"f": j.File, "title": j.Title}
	if j.State == "done" && j.File != "" {
		out["url"] = "/api/library/dl?f=" + j.File
	}
	return out
}

func (s *Server) jobAdd(title string, push bool) *exportJob {
	j := &exportJob{ID: fmt.Sprintf("%d", time.Now().UnixNano()), State: "running", Title: title, Push: push}
	s.jobsMu.Lock()
	if s.jobs == nil {
		s.jobs = map[string]*exportJob{}
	}
	s.jobs[j.ID] = j
	// 只保留最近 50 个任务快照
	if len(s.jobs) > 50 {
		ids := make([]string, 0, len(s.jobs))
		for id := range s.jobs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids[:len(ids)-50] {
			delete(s.jobs, id)
		}
	}
	s.jobsMu.Unlock()
	return j
}

func (s *Server) jobGet(id string) *exportJob {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	return s.jobs[id]
}

// ---------- 作品库 ----------

func (s *Server) libEnsure() {
	_ = os.MkdirAll(s.Cfg.LibDir, 0o755)
}

func (s *Server) libTTLDays() int {
	st := s.Settings.Load()
	if st.LibTTLDays < 1 || st.LibTTLDays > 180 {
		return 7
	}
	return st.LibTTLDays
}

func (s *Server) libItems() []map[string]any {
	s.libEnsure()
	items := []map[string]any{}
	ents, _ := os.ReadDir(s.Cfg.LibDir)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.Cfg.LibDir, e.Name()))
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		f, _ := m["f"].(string)
		if f == "" {
			f = strings.TrimSuffix(e.Name(), ".meta.json") + ".mp4"
		}
		p := filepath.Join(s.Cfg.LibDir, f)
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		m["f"] = f
		m["size"] = st.Size()
		if _, ok := m["ts"]; !ok {
			m["ts"] = st.ModTime().Unix()
		}
		items = append(items, m)
	}
	sort.Slice(items, func(i, j int) bool {
		return intVal(items[i]["ts"]) > intVal(items[j]["ts"])
	})
	return items
}

func (s *Server) libCleanup() {
	ttl := int64(s.libTTLDays()) * 86400
	now := time.Now().Unix()
	ents, _ := os.ReadDir(s.Cfg.LibDir)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".mp4") {
			continue
		}
		p := filepath.Join(s.Cfg.LibDir, e.Name())
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if now-st.ModTime().Unix() > ttl {
			_ = os.Remove(p)
			_ = os.Remove(filepath.Join(s.Cfg.LibDir, strings.TrimSuffix(e.Name(), ".mp4")+".meta.json"))
		}
	}
}

func (s *Server) libAPI(w http.ResponseWriter, r *http.Request) {
	s.libCleanup()
	items := s.libItems()
	total := int64(0)
	for _, it := range items {
		total += int64(intVal(it["size"]))
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "total": total,
		"ttl_days": s.libTTLDays(), "ttl_max": 180, "limit": int64(20 << 30)})
}

func (s *Server) libPick(r *http.Request, key string) (string, string, bool) {
	f := safeBase(r.URL.Query().Get(key))
	if f == "" || !strings.HasSuffix(strings.ToLower(f), ".mp4") {
		return "", "", false
	}
	p := filepath.Join(s.Cfg.LibDir, f)
	if _, err := os.Stat(p); err != nil {
		return "", "", false
	}
	return p, f, true
}

func (s *Server) libDL(w http.ResponseWriter, r *http.Request) {
	p, f, ok := s.libPick(r, "f")
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "作品不存在"})
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(f)+`"`)
	http.ServeFile(w, r, p)
}

func (s *Server) libDel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		F string `json:"f"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	f := safeBase(body.F)
	if f == "" || !strings.HasSuffix(strings.ToLower(f), ".mp4") {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	_ = os.Remove(filepath.Join(s.Cfg.LibDir, f))
	_ = os.Remove(filepath.Join(s.Cfg.LibDir, strings.TrimSuffix(f, ".mp4")+".meta.json"))
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) libTTL(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Days float64 `json:"days"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	d := int(body.Days)
	if d < 1 || d > 180 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "保留天数须为 1~180"})
		return
	}
	if _, err := s.Settings.Save(func(st *sentryconfig.Settings) { st.LibTTLDays = d }); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	s.libCleanup()
	writeJSON(w, 200, map[string]any{"ok": true, "days": d})
}

func (s *Server) libThumb(w http.ResponseWriter, r *http.Request) {
	p, f, ok := s.libPick(r, "f")
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "作品不存在"})
		return
	}
	tdir := filepath.Join(s.Cfg.LibDir, ".thumbs")
	_ = os.MkdirAll(tdir, 0o755)
	tp := filepath.Join(tdir, f+".jpg")
	if st, err := os.Stat(tp); err == nil {
		if src, err := os.Stat(p); err == nil && st.ModTime().After(src.ModTime()) {
			http.ServeFile(w, r, tp)
			return
		}
	}
	if err := s.runFrameHW([]string{"-y", "-ss", "1", "-i", p, "-frames:v", "1",
		"-vf", "scale=480:-2", "-q:v", "3", tp}); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "缩略图生成失败"})
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, tp)
}

func (s *Server) libPush(w http.ResponseWriter, r *http.Request) {
	var body struct {
		F string `json:"f"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	f := safeBase(body.F)
	if f == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	base := strings.TrimRight(strVal(s.notifyLoad()["public_url"]), "/")
	link := ""
	if base != "" {
		link = base + "/api/library/dl?f=" + url.QueryEscape(f)
	}
	text := "TSL哨兵云 作品：" + strings.ReplaceAll(strings.TrimSuffix(f, ".mp4"), "_", " ")
	if link != "" {
		text += "\n" + link
	}
	if err := s.feishuSendText(text); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已推送到飞书"})
}

func probeDuration(ffprobe, p string) int {
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", p).Output()
	if err != nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return int(f + 0.5)
}

// ---------- 导出/缝合 ----------

var camOrder = []string{"front", "back", "left_repeater", "right_repeater", "left_pillar", "right_pillar"}
var camNames = map[string]string{"front": "前视", "back": "后视", "left_repeater": "左前翼",
	"right_repeater": "右前翼", "left_pillar": "左B柱", "right_pillar": "右B柱"}

func camOfFile(name string) string {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	for _, c := range camOrder {
		if strings.HasSuffix(base, "-"+c) {
			return c
		}
	}
	return ""
}

// expClip 是一段待导出的片段: 本地 stage 路径 + 机位 + 时间戳(用于排序)。
type expClip struct {
	Path string
	Cam  string
	TS   string
}

func tsOfClip(fn string) string {
	base := strings.TrimSuffix(filepath.Base(fn), filepath.Ext(fn))
	if len(base) >= 19 {
		return base[:19]
	}
	return base
}

// eventClips 解析事件导出片段: 优先用前端明确点选的 files(按时间排序),
// 否则按事件索引里的机位过滤。车机原片只在 exFAT 镜像里时 materialize 到 stage。
func (s *Server) eventClips(cat, name string, cams []string, explicit []string) []expClip {
	if len(cams) == 0 {
		cams = camOrder
	}
	want := map[string]bool{}
	for _, c := range cams {
		if c != "" {
			want[c] = true
		}
	}
	seen := map[string]bool{}
	var out []expClip
	add := func(fn, cam string) {
		if fn == "" || seen[fn] {
			return
		}
		if cam == "" {
			cam = camOfFile(fn)
		}
		if cam != "" && !want[cam] {
			return
		}
		fp, err := s.materialize("/media/" + cat + "/" + name + "/" + fn)
		if err != nil || fp == "" {
			return
		}
		seen[fn] = true
		out = append(out, expClip{Path: fp, Cam: cam, TS: tsOfClip(fn)})
	}
	for _, f := range explicit {
		add(safeBase(f), "")
	}
	if len(out) == 0 && s.Scanner != nil {
		for _, ev := range s.Scanner.Events(false)[cat] {
			if ev.Name != name {
				continue
			}
			for _, v := range ev.Videos {
				add(v.F, v.Cam)
			}
			break
		}
	}
	ci := map[string]int{}
	for i, c := range camOrder {
		ci[c] = i
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TS != out[j].TS {
			return out[i].TS < out[j].TS
		}
		return ci[out[i].Cam] < ci[out[j].Cam]
	})
	return out
}

func clipPaths(clips []expClip) []string {
	out := make([]string, 0, len(clips))
	for _, c := range clips {
		out = append(out, c.Path)
	}
	return out
}

func (s *Server) eventFiles(cat, name string, cams []string, explicit []string) []string {
	return clipPaths(s.eventClips(cat, name, cams, explicit))
}


// qualityWidth 返回目标宽度, 0 表示保持原分辨率。
func qualityWidth(q string) int {
	switch q {
	case "1080p":
		return 1920
	case "720p":
		return 1280
	case "480p":
		return 854
	case "360p":
		return 640
	}
	return 0
}

// colsFor 返回格阵列数: 1 路单列, 2~4 路两列, 5~6 路三列。
func colsFor(n int) int {
	if n <= 1 {
		return 1
	}
	if n <= 4 {
		return 2
	}
	return 3
}

func layoutFor(n int) string {
	if n <= 0 {
		return "0_0"
	}
	cols := colsFor(n)
	cells := make([]string, 0, n)
	for i := 0; i < n; i++ {
		// xstack 的 layout 表达式里不能用 "1*w0": 会被当成单个乘子解析,
		// 所有格子塌到 (0,0) 合成尺寸只剩一格。必须写成 w0、w0+w0。
		x, y := "0", "0"
		if c := i % cols; c > 0 {
			x = strings.TrimPrefix(strings.Repeat("w0+", c), "+")
			x = strings.TrimSuffix(x, "+")
		}
		if r := i / cols; r > 0 {
			y = strings.Repeat("h0+", r)
			y = strings.TrimSuffix(y, "+")
		}
		cells = append(cells, x+"_"+y)
	}
	return strings.Join(cells, "|")
}

// writeConcatList 写 ffmpeg concat demuxer 清单, 把同一机位的多分钟片段按时间顺序接成一条。
func writeConcatList(inputs []string) (string, error) {
	f, err := os.CreateTemp("", "tslconcat-*.txt")
	if err != nil {
		return "", err
	}
	defer f.Close()
	var b strings.Builder
	for _, p := range inputs {
		b.WriteString("file '" + strings.ReplaceAll(p, "'", "'\\''") + "'\n")
	}
	if _, err := f.WriteString(b.String()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (s *Server) buildExport(inputs []string, out string, q string, wm bool, job *exportJob, cat, name string, concat bool, total float64) error {
	if len(inputs) == 0 {
		return fmt.Errorf("没有可导出的片段")
	}
	if concat && len(inputs) > 1 {
		lf, err := writeConcatList(inputs)
		if err != nil {
			return err
		}
		defer os.Remove(lf)
		inputs = []string{lf}
	}
	// 水印: 设备 ffmpeg 无 drawtext, 先出无水印片再烧遥测 ASS 字幕 (旧 Python 同款行车信息条);
	// ASS 烧录失败才回退静态 PNG 叠图 (事件时间+地点)。
	if wm {
		frames, t0, meta := s.exportTel(cat, name, inputs)
		loc := wmLoc(meta)
		tmp := out + ".nowm.mp4"
		built := false
		if bin, ok := s.exportHW(); ok {
			if err := s.buildExportHW(bin, inputs, tmp, q, job, concat, total); err == nil {
				built = true
			} else {
				log.Printf("硬编导出失败, 回退 CPU: %v", err)
				_ = os.Remove(tmp)
			}
		}
		if !built {
			if err := s.buildExportCPU(inputs, tmp, q, false, job, concat, total); err != nil {
				_ = os.Remove(tmp)
				return err
			}
		}
		if err := s.burnWMTelemetry(tmp, out, frames, t0, loc, job); err == nil {
			_ = os.Remove(tmp)
			job.setPct(100)
			return nil
		} else {
			log.Printf("遥测水印烧录失败, 回退静态水印: %v", err)
		}
		ds := "TSL哨兵云"
		if !t0.IsZero() {
			ds = t0.Format("2006-01-02 15:04:05")
		}
		png, err := s.watermarkPNG(ds + " " + loc)
		if err != nil {
			_ = os.Remove(tmp)
			return err
		}
		err = s.burnWM(tmp, out, png, job)
		os.Remove(png)
		os.Remove(tmp)
		return err
	}
	// 无水印优先 VPU：硬解 + RGA 缩放 + 硬编，
	// 实测十倍速于软解软编（10 秒内容 4 秒 vs 18 秒）。
	if !wm {
		if bin, ok := s.exportHW(); ok {
			if err := s.buildExportHW(bin, inputs, out, q, job, concat, total); err == nil {
				job.setPct(100)
				return nil
			} else {
				log.Printf("硬编导出失败, 回退 CPU: %v", err)
				_ = os.Remove(out)
			}
		}
	}
	err := s.buildExportCPU(inputs, out, q, wm, job, concat, total)
	if err == nil {
		job.setPct(100)
	}
	return err
}

// buildExportHW：所有输入硬解到 drm_prime，RGA 缩放到格阵，hwdownload 后 xstack 拼接，最后硬编。
// 导出码率按目标宽度走, 360p 也给 6M 会白白把 60s 视频撑成 45MB。
func qualityBitrate(q string) string {
	switch q {
	case "1080p":
		return "5M"
	case "720p":
		return "4M"
	case "480p":
		return "2M"
	}
	return "1200k"
}

func (s *Server) buildExportHW(bin string, inputs []string, out string, q string, job *exportJob, concat bool, total float64) error {
	w := qualityWidth(q)
	br := qualityBitrate(q)
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	for _, p := range inputs {
		args = append(args, "-hwaccel", "rkmpp", "-hwaccel_output_format", "drm_prime",
			"-probesize", "32768", "-analyzeduration", "0")
		if concat {
			args = append(args, "-f", "concat", "-safe", "0")
		}
		args = append(args, "-i", p)
	}
	var fc []string
	if len(inputs) == 1 {
		if w > 0 {
			fc = append(fc, fmt.Sprintf("[0:v]scale_rkrga=w=%d:h=-2:force_original_aspect_ratio=disable:reset_sar=1,hwdownload,format=nv12,setsar=1[v0]", w))
		} else {
			fc = append(fc, "[0:v]hwdownload,format=nv12,setsar=1[v0]")
		}
		fc = append(fc, "[v0]null[vout]")
	} else {
		cols := colsFor(len(inputs))
		cellW := 480
		if w > 0 {
			cellW = (w / cols) &^ 1
		}
		cellH := 270
		if ww, hh := s.probeWH(inputs[0]); ww > 0 && hh > 0 {
			v := int(float64(cellW)*float64(hh)/float64(ww) + 0.5)
			v -= v % 2
			if v >= 2 {
				cellH = v
			}
		}
		for i := range inputs {
			fc = append(fc, fmt.Sprintf("[%d:v]scale_rkrga=w=%d:h=%d:force_original_aspect_ratio=disable:reset_sar=1,hwdownload,format=nv12,setsar=1[v%d]",
				i, cellW, cellH, i))
		}
		labels := ""
		for i := range inputs {
			labels += fmt.Sprintf("[v%d]", i)
		}
		// 少一路(车机某路没写盘)时格阵留空位, fill=black 补黑;
		// rkmpp 版 ffmpeg 没有 lavfi/color, 不能用补输入的办法。
		// 多路导出按 12fps 出片: 车机 36fps 全帧硬编会拖到 2x 实时, 降到 12fps 后 60s 内容约 75s 出片。
		fc = append(fc, fmt.Sprintf("%sxstack=inputs=%d:layout=%s:fill=black,fps=12[vout]",
			labels, len(inputs), layoutFor(len(inputs))))
	}
	args = append(args, "-filter_complex", strings.Join(fc, ";"), "-map", "[vout]", "-map", "0:a?")
	// 与设置里的全局编码一致：H.264（默认）/ H.265。
	enc := "h264_rkmpp"
	if s.videoCodec() == "hevc" {
		enc = "hevc_rkmpp"
	}
	args = append(args, "-c:v", enc, "-rc_mode", "1", "-b:v", br, "-maxrate", br, "-bufsize", "12M")
	if enc == "hevc_rkmpp" {
		args = append(args, "-tag:v", "hvc1")
	}
	args = append(args, "-g", "24", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart",
		"-progress", "pipe:1", "-nostats", out)
	return s.runFFmpegBin(bin, args, job, total)
}

// watermarkPNG 用设备上的中文字体把水印文字渲染成半透明黑底白字 PNG,
// 交给 ffmpeg overlay 叠图; 不依赖 drawtext(设备两个 ffmpeg 都没编 freetype)。
func (s *Server) watermarkPNG(txt string) (string, error) {
	fp := s.findFont()
	if fp == "" {
		return "", fmt.Errorf("设备缺少中文字体, 水印烧不进去: 请先在设置里安装字体")
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		return "", err
	}
	var f *opentype.Font
	if strings.HasSuffix(strings.ToLower(fp), ".ttc") {
		cf, err2 := opentype.ParseCollection(raw)
		if err2 != nil || cf.NumFonts() == 0 {
			return "", fmt.Errorf("字体解析失败: %v", err2)
		}
		f, err2 = cf.Font(0)
		if err2 != nil {
			return "", fmt.Errorf("字体解析失败: %v", err2)
		}
	} else {
		f, err = opentype.Parse(raw)
		if err != nil {
			return "", fmt.Errorf("字体解析失败: %v", err)
		}
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 28, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return "", err
	}
	defer face.Close()
	m := face.Metrics()
	pad := 8
	w := int((font.MeasureString(face, txt) + fixed.I(2*pad)) / 64)
	h := int((m.Ascent+m.Descent)/64) + 2*pad
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{0, 0, 0, 0x88}}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.White, Face: face,
		Dot: fixed.P(pad, pad+int(m.Ascent/64))}
	d.DrawString(txt)
	tf, err := os.CreateTemp("", "tslwm-*.png")
	if err != nil {
		return "", err
	}
	defer tf.Close()
	if err := png.Encode(tf, img); err != nil {
		os.Remove(tf.Name())
		return "", err
	}
	return tf.Name(), nil
}

// burnWM 把水印 PNG 叠到已合成的片子上(单路 CPU 转码, 比多路软解快一个量级)。
func (s *Server) burnWM(src, out, png string, job *exportJob) error {
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", src, "-i", png,
		"-filter_complex", "[0:v][1:v]overlay=20:main_h-overlay_h-20[v]",
		"-map", "[v]", "-map", "0:a?",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-movflags", "+faststart", out}
	return s.runFFmpeg(args, job, 0)
}

// transcodeHEVC 把水印烧录后的 H.264 成品原地转成 H.265（硬件编码，音轨直接 copy）。
// 烧字幕/叠水印那步必须用系统 ffmpeg（带 libass），它没有 rkmpp 编码器，
// 所以统一在收尾时用设备定制 ffmpeg 做一次硬编转码，保证最终交付物跟随全局编码设置。
func (s *Server) transcodeHEVC(path string) error {
	bin, ok := s.exportHW()
	if !ok {
		log.Printf("导出: 无硬件编码器，H.265 降级为 H.264")
		return nil
	}
	tmp := path + ".hevc.mp4"
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", path,
		"-c:v", "hevc_rkmpp", "-rc_mode", "1", "-b:v", "5M", "-maxrate", "5M", "-bufsize", "10M",
		"-tag:v", "hvc1", "-pix_fmt", "yuv420p", "-c:a", "copy", "-movflags", "+faststart", tmp}
	if err := exec.Command(bin, args...).Run(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if st, err := os.Stat(tmp); err != nil || st.Size() < 1024 {
		_ = os.Remove(tmp)
		return fmt.Errorf("H.265 转码没有产出")
	}
	return os.Rename(tmp, path)
}

func (s *Server) probeWH(path string) (int, int) {
	out, err := exec.Command(s.Cfg.FFprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height", "-of", "csv=p=0", path).Output()
	if err != nil {
		return 0, 0
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ",")
	if len(parts) < 2 {
		return 0, 0
	}
	w, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
	return w, h
}

func (s *Server) buildExportCPU(inputs []string, out string, q string, wm bool, job *exportJob, concat bool, total float64) error {
	w := qualityWidth(q)
	if len(inputs) == 1 && !wm {
		args := []string{"-y"}
		if concat {
			args = append(args, "-f", "concat", "-safe", "0")
		}
		args = append(args, "-i", inputs[0], "-map", "0:v:0", "-map", "0:a?",
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p")
		if w > 0 {
			args = append(args, "-vf", fmt.Sprintf("scale=%d:-2", w))
		}
		args = append(args, "-movflags", "+faststart", "-progress", "pipe:1", "-nostats", out)
		return s.runFFmpeg(args, job, total)
	}
	args := []string{"-y"}
	for _, p := range inputs {
		if concat {
			args = append(args, "-f", "concat", "-safe", "0")
		}
		args = append(args, "-i", p)
	}
	var fc []string
	cols := colsFor(len(inputs))
	ew := (w / cols) &^ 1 // yuv420p 要求偶数宽: 480p 两列 426, 三列 284
	for i := range inputs {
		if w > 0 {
			fc = append(fc, fmt.Sprintf("[%d:v]scale=%d:-2,setsar=1[v%d]", i, ew, i))
		} else {
			fc = append(fc, fmt.Sprintf("[%d:v]scale=480:270,setsar=1[v%d]", i, i))
		}
	}
	labels := ""
	for i := range inputs {
		labels += fmt.Sprintf("[v%d]", i)
	}
	if len(inputs) == 1 {
		fc = append(fc, fmt.Sprintf("%snull[vout]", labels))
	} else {
		fc = append(fc, fmt.Sprintf("%sxstack=inputs=%d:layout=%s:fill=black[vout]", labels, len(inputs), layoutFor(len(inputs))))
	}
	if wm {
		png, err := s.watermarkPNG("TSL哨兵云 " + time.Now().Format("2006-01-02 15:04:05"))
		if err != nil {
			return err
		}
		defer os.Remove(png)
		args = append(args, "-i", png)
		fc = append(fc, fmt.Sprintf("[vout][%d:v]overlay=20:main_h-overlay_h-20[vwm]", len(inputs)))
		args = append(args, "-filter_complex", strings.Join(fc, ";"), "-map", "[vwm]", "-map", "0:a?")
	} else {
		args = append(args, "-filter_complex", strings.Join(fc, ";"), "-map", "[vout]", "-map", "0:a?")
	}
	args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "21", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-movflags", "+faststart", "-progress", "pipe:1", "-nostats", out)
	return s.runFFmpeg(args, job, total)
}

// insertBefore 在 args 里把一段编码参数插到 "-c:a" 之前（拿不到就追加到末尾前）。
func insertBefore(args []string, marker string, items ...string) []string {
	idx := -1
	for i, v := range args {
		if v == marker {
			idx = i
			break
		}
	}
	if idx < 0 {
		return append(args, items...)
	}
	out := make([]string, 0, len(args)+len(items))
	out = append(out, args[:idx]...)
	out = append(out, items...)
	out = append(out, args[idx:]...)
	return out
}

// exportHW 返回硬编 ffmpeg 路径；不可用则 false。
func (s *Server) exportHW() (string, bool) {
	if s.Comp == nil || !s.Comp.HW() {
		return "", false
	}
	return s.Comp.HWBin(), true
}

func (s *Server) runFFmpegBin(bin string, args []string, job *exportJob, totalSec float64) error {
	return s.runFFmpegWith(bin, args, job, totalSec)
}

func (s *Server) runFFmpeg(args []string, job *exportJob, totalSec float64) error {
	return s.runFFmpegWith(s.Cfg.FFmpeg, args, job, totalSec)
}

func (s *Server) runFFmpegWith(bin string, args []string, job *exportJob, totalSec float64) error {
	return s.runFFmpegEnv(bin, args, job, totalSec, nil)
}

func (s *Server) runFFmpegEnv(bin string, args []string, job *exportJob, totalSec float64, extra []string) error {
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), extra...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "out_time_ms=") || totalSec <= 0 || job == nil {
				continue
			}
			ms, _ := strconv.ParseFloat(strings.TrimPrefix(line, "out_time_ms="), 64)
			pct := int(ms / 1e6 / totalSec * 100)
			if pct > 0 && pct < 100 {
				job.mu.Lock()
				job.Pct = pct
				job.mu.Unlock()
			}
		}
	}()
	err = cmd.Wait()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return fmt.Errorf("%v: %s", err, msg)
	}
	return nil
}

func ffprobeDur(ffprobe string, files []string) float64 {
	total := 0.0
	for _, f := range files {
		out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration",
			"-of", "default=nw=1:nk=1", f).Output()
		if err == nil {
			v, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
			total += v
		}
	}
	return total
}

// ffprobeDurMin 取最短片段时长: 多机位格阵出片到最短一路就结束, 进度分母要用它。
func ffprobeDurMin(ffprobe string, files []string) float64 {
	min := 0.0
	for _, f := range files {
		out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration",
			"-of", "default=nw=1:nk=1", f).Output()
		if err == nil {
			v, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
			if v > 0 && (min == 0 || v < min) {
				min = v
			}
		}
	}
	return min
}

func (s *Server) startExport(cat, name string, cams []string, files []string, wm bool, q string, push bool, title string) *exportJob {
	job := s.jobAdd(title, push)
	go func() {
		clips := s.eventClips(cat, name, cams, files)
		if len(clips) == 0 {
			job.set("error", 0, "没有可导出的片段", "")
			return
		}
		inputs := clipPaths(clips)
		// 同一机位的多分钟片段按时间顺序拼接; 多机位才是格阵
		concat := true
		for _, c := range clips[1:] {
			if c.Cam != clips[0].Cam {
				concat = false
				break
			}
		}
		concat = concat && len(clips) > 1
		s.libEnsure()
		base := safeBase(name)
		if base == "" {
			base = "export"
		}
		fn := fmt.Sprintf("%s_%s_%d.mp4", base, strings.Join(cams, "-"), time.Now().Unix())
		if len(cams) == 0 {
			fn = fmt.Sprintf("%s_%d.mp4", base, time.Now().Unix())
		}
		out := filepath.Join(s.Cfg.LibDir, fn)
		dur := ffprobeDur(s.Cfg.FFprobe, inputs)
		if !concat {
			if m := ffprobeDurMin(s.Cfg.FFprobe, inputs); m > 0 {
				dur = m
			}
		}
		if err := s.buildExport(inputs, out, q, wm, job, cat, name, concat, dur); err != nil {
			job.set("error", 0, err.Error(), "")
			return
		}
		// 水印链路中间片是 H.264（系统 ffmpeg 烧字幕），收尾按全局编码转 H.265。
		if wm && s.videoCodec() == "hevc" {
			job.setPct(96)
			if err := s.transcodeHEVC(out); err != nil {
				log.Printf("导出 H.265 转码失败, 保留 H.264: %v", err)
			}
		}
		si, _ := os.Stat(out)
		// 进度用的 total 是各输入时长之和; 多机位格阵实际出片取最短一路,
		// meta/卡片里的时长必须回读成品, 否则会把 60s 的格阵写成 298s。
		outDur := ffprobeDur(s.Cfg.FFprobe, []string{out})
		if outDur <= 0 {
			outDur = dur
		}
		dur = outDur
		meta := map[string]any{"f": fn, "name": strings.ReplaceAll(base, "_", " "), "ts": time.Now().Unix(),
			"cams": cams, "dur": int(dur + 0.5), "size": si.Size(), "cat": cat, "q": q}
		data, _ := json.Marshal(meta)
		_ = os.WriteFile(filepath.Join(s.Cfg.LibDir, strings.TrimSuffix(fn, ".mp4")+".meta.json"), data, 0o644)
		job.set("done", 100, "", fn)
		if push {
			loc := "位置未知"
			for _, ev := range s.Scanner.Events(false)[cat] {
				if ev.Name == name {
					loc = locCN(ev.Meta)
					break
				}
			}
			// 封面抽一帧上传一次: 卡片缩略图 + 视频消息封面共用
			imgKey := ""
			jpg := filepath.Join(os.TempDir(), fmt.Sprintf("tfc-c-%d.jpg", time.Now().UnixNano()))
			if exec.Command("/usr/local/bin/ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
				"-ss", "0.5", "-i", out, "-frames:v", "1", "-vf", "scale=480:-2", "-q:v", "3", jpg).Run() == nil {
				if k, err := s.feishuUpload(jpg, "image", 0); err == nil {
					imgKey = k
				}
				os.Remove(jpg)
			}
			if cerr := s.feishuSendCard(s.compositeCard(fn, cams, int(dur+0.5), si.Size(), loc, time.Now().Unix(), cat, name, imgKey)); cerr != nil {
				log.Printf("飞书合成卡片失败: %v", cerr)
			}
			if err := s.feishuSendVideo(out, int(dur+0.5), imgKey); err != nil {
				// 视频发不出去(超上限等)才兜底发链接文字
				log.Printf("飞书视频推送失败, 改发链接: %v", err)
				link := ""
				if base := strings.TrimRight(strVal(s.notifyLoad()["public_url"]), "/"); base != "" {
					link = base + "/api/library/dl?f=" + url.QueryEscape(fn)
				}
				_ = s.feishuSendText("TSL哨兵云 合成完成：" + strings.ReplaceAll(base, "_", " ") + "\n" + link)
				s.notifySaveLast(false, "视频推送失败(已发链接): "+err.Error())
			} else {
				s.notifySaveLast(true, "合成视频已推送飞书 "+base)
			}
		}
	}()
	return job
}

func (s *Server) exportBurn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cat   string   `json:"cat"`
		Name  string   `json:"name"`
		Cams  []string `json:"cams"`
		WM    bool     `json:"wm"`
		Files []string `json:"files"`
		Push  int      `json:"push"`
		Q     string   `json:"q"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	if body.Cat == "" || body.Name == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	if body.Q == "" {
		body.Q = "720p"
	}
	title := "合成导出 · " + body.Name
	j := s.startExport(body.Cat, body.Name, body.Cams, body.Files, body.WM, body.Q, body.Push == 1, title)
	writeJSON(w, 200, map[string]any{"ok": true, "id": j.ID})
}

func (s *Server) stitch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cat   string   `json:"cat"`
		Name  string   `json:"name"`
		Cams  []string `json:"cams"`
		Files []string `json:"files"`
		Push  bool     `json:"push"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	j := s.startExport(body.Cat, body.Name, body.Cams, body.Files, false, "1080p", body.Push, "缝合 · "+body.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "id": j.ID})
}

func (s *Server) shareBuild(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cat   string   `json:"cat"`
		Name  string   `json:"name"`
		Cam   string   `json:"cam"`
		Files []string `json:"files"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	if body.Cam == "" || len(body.Files) == 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	j := s.startExport(body.Cat, body.Name, []string{body.Cam}, body.Files, false, "720p", false, "分享 · "+body.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "id": j.ID})
}

func (s *Server) stitchStatus(w http.ResponseWriter, r *http.Request) {
	j := s.jobGet(r.URL.Query().Get("id"))
	if j == nil {
		writeJSON(w, 404, map[string]any{"state": "error", "err": "任务不存在"})
		return
	}
	writeJSON(w, 200, j.snap())
}

func (s *Server) stitchDL(w http.ResponseWriter, r *http.Request) {
	j := s.jobGet(r.URL.Query().Get("id"))
	if j == nil {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "任务不存在"})
		return
	}
	j.mu.Lock()
	state, f := j.State, j.File
	j.mu.Unlock()
	if state != "done" || f == "" {
		writeJSON(w, 409, map[string]any{"ok": false, "msg": "任务尚未完成"})
		return
	}
	p := filepath.Join(s.Cfg.LibDir, f)
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(f)+`"`)
	http.ServeFile(w, r, p)
}

// /api/export/<cat>/<name>?cams=front,back：同步生成并直接下载（Python 版行为）。
func (s *Server) exportStream(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/export/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "路径错误"})
		return
	}
	cat, _ := url.PathUnescape(parts[0])
	name, _ := url.PathUnescape(parts[1])
	var cams []string
	for _, c := range strings.Split(r.URL.Query().Get("cams"), ",") {
		if strings.TrimSpace(c) != "" {
			cams = append(cams, strings.TrimSpace(c))
		}
	}
	q := r.URL.Query().Get("q")
	if q == "" {
		q = "orig"
	}
	clips := s.eventClips(cat, name, cams, nil)
	if len(clips) == 0 {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "没有可导出的片段"})
		return
	}
	inputs := clipPaths(clips)
	concat := true
	for _, c := range clips[1:] {
		if c.Cam != clips[0].Cam {
			concat = false
			break
		}
	}
	concat = concat && len(clips) > 1
	tmp, err := os.CreateTemp(s.Cfg.CompPartDir, "export-*.mp4")
	if err != nil {
		tmp, _ = os.CreateTemp("", "export-*.mp4")
	}
	if tmp == nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "无法创建临时文件"})
		return
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := s.buildExport(inputs, tmp.Name(), q, false, nil, cat, name, concat, ffprobeDur(s.Cfg.FFprobe, inputs)); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	http.ServeFile(w, r, tmp.Name())
}

// ---------- 皮肤 ----------

func (s *Server) activeSkin() string {
	data, err := os.ReadFile(filepath.Join(s.skinDir(), "active.json"))
	if err != nil {
		return ""
	}
	var v struct {
		Skin string `json:"skin"`
	}
	_ = json.Unmarshal(data, &v)
	return v.Skin
}

func (s *Server) skins(w http.ResponseWriter, r *http.Request) {
	_ = os.MkdirAll(s.skinDir(), 0o755)
	names := []string{}
	ents, _ := os.ReadDir(s.skinDir())
	for _, e := range ents {
		if !e.IsDir() && e.Name() != "active.json" {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	writeJSON(w, 200, map[string]any{"skins": names, "active": s.activeSkin()})
}

func (s *Server) skinActive(w http.ResponseWriter, r *http.Request) {
	name := safeBase(s.activeSkin())
	p := filepath.Join(s.skinDir(), name)
	if name == "" || !strings.HasSuffix(strings.ToLower(name), ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, err := os.Stat(p); err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	http.ServeFile(w, r, p)
}

func (s *Server) skinActivate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	name := safeBase(body.Name)
	if name == "" || !strings.HasSuffix(strings.ToLower(name), ".css") {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "皮肤不存在"})
		return
	}
	if _, err := os.Stat(filepath.Join(s.skinDir(), name)); err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "皮肤不存在"})
		return
	}
	_ = os.MkdirAll(s.skinDir(), 0o755)
	data, _ := json.Marshal(map[string]string{"skin": name})
	_ = os.WriteFile(filepath.Join(s.skinDir(), "active.json"), data, 0o644)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) skinDelete(w http.ResponseWriter, r *http.Request) {
	name := safeBase(strings.TrimPrefix(r.URL.Path, "/api/skin/"))
	if name == "" {
		writeJSON(w, 404, map[string]any{"ok": false})
		return
	}
	_ = os.Remove(filepath.Join(s.skinDir(), name))
	if s.activeSkin() == name {
		_ = os.Remove(filepath.Join(s.skinDir(), "active.json"))
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) skinMedia(w http.ResponseWriter, r *http.Request) {
	name := safeBase(strings.TrimPrefix(r.URL.Path, "/skin-media/"))
	p := filepath.Join(s.skinDir(), name)
	if name == "" {
		w.WriteHeader(404)
		return
	}
	http.ServeFile(w, r, p)
}

func (s *Server) uploadSkin(w http.ResponseWriter, r *http.Request) {
	fn, data, _, err := s.readMultipart(r, 3<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	name := safeBase(fn)
	lower := strings.ToLower(name)
	if name == "" || !(strings.HasSuffix(lower, ".css") || strings.HasSuffix(lower, ".jpg") ||
		strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".webp")) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "仅支持 css/jpg/png/webp"})
		return
	}
	_ = os.MkdirAll(s.skinDir(), 0o755)
	if err := os.WriteFile(filepath.Join(s.skinDir(), name), data, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	activated := false
	if strings.HasSuffix(lower, ".css") {
		sd, _ := json.Marshal(map[string]string{"skin": name})
		_ = os.WriteFile(filepath.Join(s.skinDir(), "active.json"), sd, 0o644)
		activated = true
	}
	msg := "图片已上传，请在 CSS 中用 /skin-media/" + name
	if activated {
		msg = "皮肤已上传并应用"
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": msg, "name": name, "activated": activated})
}

// ---------- 字体 ----------

func (s *Server) findFont() string {
	dirs := []string{s.fontDir(), "/usr/share/fonts", "/usr/lib/fonts", "/usr/local/share/fonts"}
	for _, d := range dirs {
		var found string
		filepath.WalkDir(d, func(p string, e os.DirEntry, err error) error {
			if err != nil || found != "" {
				return nil
			}
			if e.IsDir() {
				return nil
			}
			if hasExt(e.Name(), ".ttf", ".otf", ".ttc") {
				if st, err := e.Info(); err == nil && st.Size() >= 20000 && fontHasCJK(p) {
					found = p
					return filepath.SkipAll
				}
			}
			return nil
		})
		if found != "" {
			return found
		}
	}
	return ""
}

// fontHasCJK 通过 fontconfig 的 cmap 检查字体是否覆盖「中/车/刹」三个常用汉字。
func fontHasCJK(p string) bool {
	out, err := exec.Command("fc-query", "--format=%{charset}", p).Output()
	if err != nil {
		name := strings.ToLower(filepath.Base(p))
		return strings.Contains(name, "notosanssc") || strings.Contains(name, "sourcehan") ||
			strings.Contains(name, "wqy") || strings.Contains(name, "cjk")
	}
	chars := []rune{'中', '车', '刹'}
	for _, r := range chars {
		cp := int(r)
		ok := false
		for _, tok := range strings.Fields(string(out)) {
			if strings.Contains(tok, "-") {
				p := strings.SplitN(tok, "-", 2)
				a, _ := strconv.ParseInt(p[0], 16, 32)
				b, _ := strconv.ParseInt(p[1], 16, 32)
				if int64(cp) >= a && int64(cp) <= b {
					ok = true
					break
				}
			} else if v, err := strconv.ParseInt(tok, 16, 32); err == nil && int(v) == cp {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (s *Server) fontInfo(w http.ResponseWriter, r *http.Request) {
	p := s.findFont()
	info := map[string]any{"ok": p != "", "path": p, "name": "", "size": 0, "dir": s.fontDir(), "install_dir": s.fontDir()}
	if p != "" {
		if st, err := os.Stat(p); err == nil {
			info["name"], info["size"], info["dir"] = filepath.Base(p), st.Size(), filepath.Dir(p)
		}
	}
	writeJSON(w, 200, info)
}

func (s *Server) fontDownload(w http.ResponseWriter, r *http.Request) {
	_ = os.MkdirAll(s.fontDir(), 0o755)
	dst := filepath.Join(s.fontDir(), "NotoSansSC.ttf")
	if st, err := os.Stat(dst); err == nil && st.Size() > 2<<20 {
		writeJSON(w, 200, map[string]any{"ok": true, "msg": "字体已安装，无需重复下载"})
		return
	}
	srcs := []string{
		"https://cdn.jsdelivr.net/gh/google/fonts@main/ofl/notosanssc/NotoSansSC%5Bwght%5D.ttf",
		"https://gcore.jsdelivr.net/gh/google/fonts@main/ofl/notosanssc/NotoSansSC%5Bwght%5D.ttf",
		"https://raw.githubusercontent.com/google/fonts/main/ofl/notosanssc/NotoSansSC%5Bwght%5D.ttf",
	}
	var lastErr string
	for _, u := range srcs {
		resp, err := (&http.Client{Timeout: 180 * time.Second}).Get(u)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		if resp.StatusCode != 200 {
			lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
			resp.Body.Close()
			continue
		}
		tmp := dst + ".part"
		f, err := os.Create(tmp)
		if err != nil {
			resp.Body.Close()
			lastErr = err.Error()
			continue
		}
		n, err := io.Copy(f, resp.Body)
		resp.Body.Close()
		f.Close()
		if err != nil || n < 2<<20 {
			_ = os.Remove(tmp)
			lastErr = "下载内容不完整"
			continue
		}
		if err := os.Rename(tmp, dst); err != nil {
			lastErr = err.Error()
			continue
		}
		writeJSON(w, 200, map[string]any{"ok": true, "msg": fmt.Sprintf("字体已安装 (%.1fMB)", float64(n)/(1<<20))})
		return
	}
	writeJSON(w, 500, map[string]any{"ok": false, "msg": "字体下载失败: " + lastErr})
}

func (s *Server) fontUpload(w http.ResponseWriter, r *http.Request) {
	name, data, _, err := s.readMultipart(r, 100<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if !hasExt(name, ".ttf", ".otf", ".ttc") || len(data) < 20000 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "仅支持有效的 ttf/otf/ttc 字体"})
		return
	}
	_ = os.MkdirAll(s.fontDir(), 0o755)
	dst := filepath.Join(s.fontDir(), safeBase(name))
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": fmt.Sprintf("字体已安装 (%.1fMB)", float64(len(data))/(1<<20))})
}

// ---------- 音频 ----------

func listFiles(dir string) []string {
	out := []string{}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) audioAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"queue": listFiles(s.audioQDir()), "done": listFiles(s.audioDoneDir())})
}

func (s *Server) audioSetLock(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	name := safeBase(body.Name)
	if name == "" || !strings.HasSuffix(strings.ToLower(name), ".wav") {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "锁车音必须是 WAV (mp3 只能当喇叭音效)"})
		return
	}
	src := filepath.Join(s.audioQDir(), name)
	data, err := os.ReadFile(src)
	if err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "文件不存在"})
		return
	}
	_ = os.MkdirAll(s.audioQDir(), 0o755)
	if err := os.WriteFile(filepath.Join(s.audioQDir(), "LockChime.wav"), data, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	wrote := false
	if usbManageMounted() {
		if n, err := s.usbFlushBoom(); err == nil && n > 0 {
			wrote = true
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "usb_written": wrote})
}

func (s *Server) audioDelete(w http.ResponseWriter, r *http.Request) {
	name := safeBase(strings.TrimPrefix(r.URL.Path, "/api/audio/"))
	if name == "" {
		writeJSON(w, 404, map[string]any{"ok": false})
		return
	}
	dir := s.audioQDir()
	if r.URL.Query().Get("done") == "1" {
		dir = s.audioDoneDir()
	}
	_ = os.Remove(filepath.Join(dir, name))
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) uploadAudio(w http.ResponseWriter, r *http.Request) {
	name, data, _, err := s.readMultipart(r, 3<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if !hasExt(name, ".wav", ".mp3") || len(data) == 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "仅支持 wav/mp3"})
		return
	}
	if len(data) > 1<<20 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "车机要求单个音频 <1MB, 请裁剪后重试"})
		return
	}
	_ = os.MkdirAll(s.audioQDir(), 0o755)
	if err := os.WriteFile(filepath.Join(s.audioQDir(), name), data, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	wrote := false
	if usbManageMounted() {
		if n, err := s.usbFlushBoom(); err == nil && n > 0 {
			wrote = true
		}
	}
	msg := "已写入车机U盘根目录"
	if !wrote {
		msg = "已加入队列；点「连接车机U盘」时会写入根目录"
	}
	writeJSON(w, 200, map[string]any{"ok": true, "usb_written": wrote, "msg": msg})
}

// ---------- 文件浏览 / 清理 / FM ----------

func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	real, virt := s.mapArchive(r.URL.Query().Get("dir"))
	if real == "" {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "目录不存在或不在 /archive 内"})
		return
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "目录不存在或不在 /archive 内"})
		return
	}
	dirs, files := []string{}, []map[string]any{}
	for _, e := range ents {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
			continue
		}
		info, err := e.Info()
		if err == nil {
			files = append(files, map[string]any{"name": e.Name(), "size": info.Size()})
		}
	}
	sort.Strings(dirs)
	sort.Slice(files, func(i, j int) bool { return strVal(files[i]["name"]) < strVal(files[j]["name"]) })
	writeJSON(w, 200, map[string]any{"ok": true, "dir": virt, "dirs": dirs, "files": files})
}

func (s *Server) fmAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Area  string   `json:"area"`
		Op    string   `json:"op"`
		Items []string `json:"items"`
		Dest  string   `json:"dest"`
		Name  string   `json:"name"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if body.Area == "usb" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "车机U盘文件管理需先连接车机U盘；Go 版此功能在实机 USB 管理模式开放"})
		return
	}
	if len(body.Items) == 0 || len(body.Items) > 200 {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "没有选中任何文件或超过 200 项"})
		return
	}
	var paths []string
	for _, it := range body.Items {
		p, _ := s.mapArchive(it)
		if p == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "路径无效: " + it})
			return
		}
		if protectedDataPath(p) {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "系统管理目录，禁止操作: " + it})
			return
		}
		paths = append(paths, p)
	}
	done, failed := 0, []string{}
	switch body.Op {
	case "delete":
		for _, p := range paths {
			var err error
			if st, e := os.Stat(p); e == nil && st.IsDir() {
				err = os.RemoveAll(p)
			} else {
				err = os.Remove(p)
			}
			if err != nil && !os.IsNotExist(err) {
				failed = append(failed, filepath.Base(p)+": "+err.Error())
			} else {
				done++
			}
		}
	case "rename":
		if len(paths) != 1 {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "重命名只能选中一项"})
			return
		}
		nn := safeBase(body.Name)
		if nn == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "新名称无效"})
			return
		}
		dst := filepath.Join(filepath.Dir(paths[0]), nn)
		if _, err := os.Lstat(dst); err == nil {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "目标名称已存在"})
			return
		}
		if err := os.Rename(paths[0], dst); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": err.Error()})
			return
		}
		done = 1
	case "move", "copy":
		dd, _ := s.mapArchive(body.Dest)
		if dd == "" {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "目标目录不存在"})
			return
		}
		for _, p := range paths {
			dst := filepath.Join(dd, filepath.Base(p))
			if _, err := os.Lstat(dst); err == nil {
				failed = append(failed, filepath.Base(p)+": 目标已存在")
				continue
			}
			var err error
			if body.Op == "move" {
				err = os.Rename(p, dst)
			} else if st, e := os.Stat(p); e == nil && st.IsDir() {
				err = copyDir(p, dst)
			} else {
				err = copyFile(p, dst)
			}
			if err != nil {
				failed = append(failed, filepath.Base(p)+": "+err.Error())
			} else {
				done++
			}
		}
	default:
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "未知操作"})
		return
	}
	msg := fmt.Sprintf("已完成 %d 项", done)
	if len(failed) > 0 {
		msg += fmt.Sprintf(", %d 项失败: %s", len(failed), strings.Join(failed, "; "))
	}
	writeJSON(w, 200, map[string]any{"ok": done > 0, "msg": msg, "done": done, "failed": failed})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		return copyFile(p, target)
	})
}

func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	name, data, fields, err := s.readMultipart(r, 100<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if name == "" || len(data) == 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "无效的文件"})
		return
	}
	dest, virt := s.mapArchive(fields["path"])
	if fields["path"] != "" && dest == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "目标路径无效 (必须在 /archive 内)"})
		return
	}
	if dest == "" {
		dest = s.Cfg.CacheDir
		virt = "/archive"
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if err := os.WriteFile(filepath.Join(dest, name), data, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": fmt.Sprintf("已上传到 %s/%s (%d KB)", virt, name, len(data)/1024)})
}

func (s *Server) uploadUSB(w http.ResponseWriter, r *http.Request) {
	s.usbUpload(w, r)
}

func (s *Server) uploadBrandLogo(w http.ResponseWriter, r *http.Request) {
	name, data, _, err := s.readMultipart(r, 3<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if !hasExt(name, ".png", ".jpg", ".jpeg", ".webp") {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "仅支持 png/jpg/webp"})
		return
	}
	_ = os.MkdirAll(s.Cfg.BrandDir, 0o755)
	if err := os.WriteFile(filepath.Join(s.Cfg.BrandDir, "logo.png"), data, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	_, _ = s.Settings.Save(func(st *sentryconfig.Settings) { st.BrandLogo = "logo.png" })
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "品牌图标已保存", "logo": "logo.png"})
}

func (s *Server) brandPreview(w http.ResponseWriter, r *http.Request) {
	_, data, _, err := s.readMultipart(r, 15<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	tmp, _ := os.CreateTemp("", "brand-*")
	if tmp == nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "无法创建临时文件"})
		return
	}
	tmp.Write(data)
	tmp.Close()
	defer os.Remove(tmp.Name())
	out := tmp.Name() + ".jpg"
	defer os.Remove(out)
	cmd := exec.Command(s.Cfg.FFmpeg, "-y", "-i", tmp.Name(), "-vf", "scale=256:-2", "-q:v", "3", out)
	if err := cmd.Run(); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "图片无法解析"})
		return
	}
	b, err := os.ReadFile(out)
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "图片读取失败"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "data": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)})
}

// ---------- 测速 / 遥测占位 ----------

func (s *Server) speedtest(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("bytes"))
	if n <= 0 || n > 8<<20 {
		n = 512 << 10
	}
	buf := make([]byte, 1024)
	for i := range buf {
		buf[i] = byte(i * 7)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	for n > 0 {
		c := len(buf)
		if c > n {
			c = n
		}
		if _, err := w.Write(buf[:c]); err != nil {
			return
		}
		n -= c
	}
}

func (s *Server) uptest(w http.ResponseWriter, r *http.Request) {
	t0 := time.Now()
	n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, 32<<20))
	ms := time.Since(t0).Milliseconds()
	kbps := 0
	if ms > 0 {
		kbps = int(float64(n) * 8 / float64(ms))
	}
	writeJSON(w, 200, map[string]any{"ok": true, "bytes": n, "ms": ms, "kbps": kbps})
}

func (s *Server) stitchStream(w http.ResponseWriter, r *http.Request) {
	j := s.jobGet(r.URL.Query().Get("id"))
	if j == nil {
		writeJSON(w, 404, map[string]any{"ok": false, "msg": "任务不存在"})
		return
	}
	j.mu.Lock()
	state, f := j.State, j.File
	j.mu.Unlock()
	if state != "done" || f == "" {
		writeJSON(w, 409, map[string]any{"ok": false, "msg": "任务尚未完成"})
		return
	}
	p := filepath.Join(s.Cfg.LibDir, f)
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, p)
}

func (s *Server) stitchThumb(w http.ResponseWriter, r *http.Request) {
	j := s.jobGet(r.URL.Query().Get("id"))
	if j == nil {
		http.NotFound(w, r)
		return
	}
	j.mu.Lock()
	state, f := j.State, j.File
	j.mu.Unlock()
	if state != "done" || f == "" {
		http.NotFound(w, r)
		return
	}
	src := filepath.Join(s.Cfg.LibDir, f)
	out := src + ".thumb.jpg"
	if _, err := os.Stat(out); err != nil {
		if err := s.runFrameHW([]string{"-y", "-hide_banner", "-loglevel", "error", "-ss", "1", "-i", src,
			"-frames:v", "1", "-vf", "scale=480:-2", out}); err != nil {
			http.Error(w, "no thumb", 404)
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "max-age=604800")
	http.ServeFile(w, r, out)
}
