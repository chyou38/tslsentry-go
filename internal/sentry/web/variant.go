package web

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/media"
	"github.com/chyou38/tslsentry-go/internal/sentry/memguard"
)

/*
按需清晰度转码（360p/480p/720p/1080p）。

Go 版早期只把 q 参数透传给 /media 但没实现派生档，浏览器拿到的永远是原画。
这里补上：首次请求某档时先回原画保证秒开，同时后台用 rkmpp 硬解硬编生成派生档，
前端轮询 /api/variant_state 就绪后原地热切。派生档按“源文件大小+mtime+档位”做键，
源片更新自动失效；目录总量超 3GB 时按最旧优先回收。
*/

const (
	variantMaxBytes = int64(1) << 30           // 1GiB, 放 eMMC 运行目录, 不写车机 USB 数据盘
	variantLowBytes = int64(3) * (1 << 30) / 4 // 768MiB
)

var variantWidths = map[string]int{
	"360p": 640, "480p": 854, "720p": 1280, "1080p": 1920,
}
var variantBitrates = map[string]string{
	"360p": "1000k", "480p": "1600k", "720p": "3000k", "1080p": "5500k",
}

type variantJob struct {
	cat, name, fn string
	q             string
	preview       int
	key           string
}

type variantMeta struct {
	W       int    `json:"w"`
	H       int    `json:"h"`
	Q       string `json:"q"`
	Preview int    `json:"preview"`
	Rel     string `json:"rel"`
	At      int64  `json:"at"`
}

var (
	varOnce    sync.Once
	varQueue   = make(chan variantJob, 128)
	varMu      sync.Mutex
	varPending = map[string]bool{}
)

func normVariantQ(q string) string {
	if _, ok := variantWidths[q]; ok {
		return q
	}
	return ""
}

/*
派生档落数据盘 cache/derived/variants: 转码全程被 carBusy 闸门挡着，

	只在车机断开/不写盘时才跑，不与车机抢同一块 USB；数据盘不在时自动回退 eMMC。
*/
func (s *Server) variantDir() string {
	return s.Cfg.Variants()
}

func (s *Server) variantPaths(key string) (mp4, meta string) {
	d := s.variantDir()
	return filepath.Join(d, key+".mp4"), filepath.Join(d, key+".json")
}

// variantKey 用源身份+大小+mtime+档位+预览时长做键，源片一变旧档自动作废。
func variantKey(id string, size, mtime int64, q string, preview int) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d|%s|%d", id, size, mtime, q, preview)))
	return hex.EncodeToString(sum[:16])
}

func (s *Server) sourceIdentity(cat, name, fn string) (id string, size, mtime int64, ok bool) {
	local, imgRel := s.resolve(cat, name, fn)
	if local != "" {
		if st, err := os.Stat(local); err == nil && st.Mode().IsRegular() {
			return local, st.Size(), st.ModTime().UnixNano(), true
		}
	}
	if imgRel != "" {
		if img := s.imgSrc(); img != nil {
			if e := img.Entry(imgRel); e != nil {
				return imgRel, int64(e.Size), e.MTime, true
			}
		}
	}
	return "", 0, 0, false
}

func (s *Server) variantReady(key string) (variantMeta, bool) {
	mp4, metaPath := s.variantPaths(key)
	if st, err := os.Stat(mp4); err != nil || st.Size() <= 0 {
		return variantMeta{}, false
	}
	var m variantMeta
	if b, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m, true
}

// ensureVariant 把缺档排进后台队列；同一档只排一次。
func (s *Server) ensureVariant(cat, name, fn, q string, preview int, key string) {
	if q == "" {
		return
	}
	// 车机在线时不排队派生转码：转码要读同一块 USB 盘，且会占 VPU。
	// 等车机断开后，前端下一次请求会自动重新排队。
	if s.carBusy() {
		return
	}
	if _, ok := s.variantReady(key); ok {
		return
	}
	varMu.Lock()
	if varPending[key] {
		varMu.Unlock()
		return
	}
	varPending[key] = true
	varMu.Unlock()
	s.startVariantWorker()
	job := variantJob{cat: cat, name: name, fn: fn, q: q, preview: preview, key: key}
	select {
	case varQueue <- job:
	default:
		varMu.Lock()
		delete(varPending, key)
		varMu.Unlock()
	}
}

func (s *Server) startVariantWorker() {
	varOnce.Do(func() {
		_ = os.MkdirAll(s.variantDir(), 0o755)
		go func() {
			for job := range varQueue {
				s.runVariant(job)
				varMu.Lock()
				delete(varPending, job.key)
				varMu.Unlock()
			}
		}()
	})
}

// serveVariantIfReady 命中派生档就直接回；没有则排队并返回 false（调用方回原画兜底）。
func (s *Server) serveVariantIfReady(w http.ResponseWriter, r *http.Request, cat, name, fn, q string, preview int) bool {
	q = normVariantQ(q)
	if q == "" {
		return false
	}
	id, size, mtime, ok := s.sourceIdentity(cat, name, fn)
	if !ok {
		return false
	}
	/* 完整档优先: 已转好就直接给完整档(可拖进度) */
	key := variantKey(id, size, mtime, q, 0)
	if _, ok := s.variantReady(key); ok {
		mp4, _ := s.variantPaths(key)
		_ = media.ServeLocal(w, r, mp4, "video/mp4")
		return true
	}
	/* 14 秒预览: 先把开头转出来马上能看, 完整档排在其后, 转好由前端原址热切 */
	if preview > 0 {
		pkey := variantKey(id, size, mtime, q, preview)
		if _, ok := s.variantReady(pkey); ok {
			mp4, _ := s.variantPaths(pkey)
			_ = media.ServeLocal(w, r, mp4, "video/mp4")
			return true
		}
		s.ensureVariant(cat, name, fn, q, preview, pkey)
	}
	s.ensureVariant(cat, name, fn, q, 0, key)
	return false
}

func (s *Server) runVariant(job variantJob) {
	width := variantWidths[job.q]
	if width <= 0 {
		return
	}
	/* 车机在线时绝不转码：只要 UDC 还枚举着车机，后台转码读同一块 USB 盘，
	   会与车机写入抢 I/O/VPU；必须等车机真正断开后再补档。 */
	if s.carBusy() {
		return
	}
	for i := 0; i < 200; i++ {
		if !s.carBusy() {
			break
		}
		if i == 199 {
			log.Printf("variant postponed: car online/writing %s %s", job.fn, job.q)
			return
		}
		time.Sleep(3 * time.Second)
	}
	if s.carBusy() {
		return
	}
	/* 有播放/合成 ffmpeg 在跑时绝不插队转码, 否则两块硬编抢 VPU/CPU 会把播放卡死 */
	if otherFFmpeg(0) > 0 {
		log.Printf("variant postponed: playback active %s %s", job.fn, job.q)
		return
	}
	/* 内存闸门: 启动转码前留足余量, 防止和合成流一起把 2GB 内存吃干触发 OOM 重启 */
	if mb := memguard.AvailableMB(); mb > 0 && mb < memguard.StartMinMB {
		log.Printf("variant postponed: low memory %dMB %s %s", mb, job.fn, job.q)
		return
	}
	_ = os.MkdirAll(s.variantDir(), 0o755)
	mp4, metaPath := s.variantPaths(job.key)
	tmp := mp4 + ".tmp"
	_ = os.Remove(tmp)
	defer os.Remove(tmp)

	input := s.selfBase + "/media/" + job.cat + "/" + job.name + "/" + job.fn + "?q=orig"
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", input}
	if job.preview > 0 {
		args = append(args, "-t", strconv.Itoa(job.preview))
	}
	args = append(args,
		"-map", "0:v:0", "-map", "0:a?",
		"-filter_threads", "1",
		"-vf", fmt.Sprintf("scale=%d:-2", width),
		"-threads", "1", "-c:v", "h264_rkmpp",
		"-b:v", variantBitrates[job.q], "-maxrate", variantBitrates[job.q], "-bufsize", "2M",
		"-c:a", "aac", "-b:a", "96k",
		"-movflags", "+faststart", "-f", "mp4", tmp,
	)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nice", append([]string{"-n", "19", s.Cfg.VPUFFmpeg}, args...)...)
	if err := cmd.Start(); err != nil {
		log.Printf("variant start failed %s: %v", job.fn, err)
		return
	}
	/* 转码期间一旦有播放 ffmpeg 起来, 立刻让路(杀掉本任务, 下次轮询再补) */
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if s.carBusy() {
					log.Printf("variant yield: car online/writing %s %s", job.fn, job.q)
					cancel()
					return
				}
				if n := otherFFmpeg(cmd.Process.Pid); n > 0 {
					log.Printf("variant yield: playback started (%d ffmpeg) %s %s", n, job.fn, job.q)
					cancel()
					return
				}
				if memguard.PlaybackActive() {
					log.Printf("variant yield: playback active %s %s", job.fn, job.q)
					cancel()
					return
				}
				if mb := memguard.AvailableMB(); mb > 0 && mb < memguard.KeepMinMB {
					log.Printf("variant yield: low memory %dMB %s %s", mb, job.fn, job.q)
					cancel()
					return
				}
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	if err != nil {
		log.Printf("variant transcode failed %s %s: %v", job.cat+"/"+job.name+"/"+job.fn, job.q, err)
		return
	}
	if st, err := os.Stat(tmp); err != nil || st.Size() == 0 {
		log.Printf("variant empty output %s %s", job.fn, job.q)
		return
	}
	if err := os.Rename(tmp, mp4); err != nil {
		log.Printf("variant rename failed %s: %v", job.key, err)
		return
	}
	m := variantMeta{Q: job.q, Preview: job.preview, Rel: job.cat + "/" + job.name + "/" + job.fn, At: time.Now().Unix()}
	if w, h := probeVideoSize(s.Cfg.VPUFFmpeg, mp4); w > 0 {
		m.W, m.H = w, h
	}
	if b, err := json.Marshal(m); err == nil {
		_ = os.WriteFile(metaPath, b, 0o644)
	}
	s.variantGC()
}

func probeVideoSize(ffmpeg, path string) (int, int) {
	probe := strings.Replace(ffmpeg, "ffmpeg", "ffprobe", 1)
	out, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height", "-of", "csv=s=x:p=0", path).Output()
	if err != nil {
		return 0, 0
	}
	parts := strings.Split(strings.TrimSpace(string(out)), "x")
	if len(parts) != 2 {
		return 0, 0
	}
	w, _ := strconv.Atoi(parts[0])
	h, _ := strconv.Atoi(parts[1])
	return w, h
}

// variantGC 控制派生档总量: 超上限按最旧删到低水位; eMMC 整盘已用达 80% 时按最旧清到 79% 以下兜底。
func (s *Server) variantGC() {
	type entry struct {
		path string
		at   time.Time
		size int64
	}
	var list []entry
	var total int64
	_ = filepath.WalkDir(s.variantDir(), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".mp4") {
			return nil
		}
		if st, e := d.Info(); e == nil {
			list = append(list, entry{p, st.ModTime(), st.Size()})
			total += st.Size()
		}
		return nil
	})
	// 目标剩余量: 先按容量上限算, 再叠加 eMMC 压力保护
	limit := variantLowBytes
	if total <= variantMaxBytes {
		limit = total
	}
	pressurePath := "/"
	if s.Cfg.DataDiskActive() && strings.HasPrefix(s.variantDir(), s.Cfg.DataDir) {
		pressurePath = "" // 落在数据盘时不做 eMMC 压力回收
	}
	if u, t := blockUsage(pressurePath); pressurePath != "" && t > 0 && u*100/t >= 80 {
		excess := u - t*79/100
		diskLimit := total - excess
		if diskLimit < limit {
			limit = diskLimit
		}
		if limit < 0 {
			limit = 0
		}
		log.Printf("variant gc: emmc pressure used=%d/%d, target=%d", u, t, limit)
	}
	if total <= limit {
		return
	}
	for i := 0; i < len(list); i++ {
		for j := i + 1; j < len(list); j++ {
			if list[j].at.Before(list[i].at) {
				list[i], list[j] = list[j], list[i]
			}
		}
	}
	for _, e := range list {
		if total <= limit {
			break
		}
		_ = os.Remove(e.path)
		_ = os.Remove(strings.TrimSuffix(e.path, ".mp4") + ".json")
		total -= e.size
	}
}

// kickVariants 处理前端的批量转码预提交。
func (s *Server) kickVariants(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
		Q     string   `json:"q"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	q := normVariantQ(req.Q)
	n := 0
	if q != "" {
		for _, p := range req.Paths {
			cat, name, fn, ok := parseMediaURL(p)
			if !ok {
				continue
			}
			id, size, mtime, ok := s.sourceIdentity(cat, name, fn)
			if !ok {
				continue
			}
			s.ensureVariant(cat, name, fn, q, 0, variantKey(id, size, mtime, q, 0))
			n++
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "queued": n, "q": q})
}

// variantState 给前端轮询：full=true 表示目标完整档已可播。
func (s *Server) variantState(w http.ResponseWriter, r *http.Request) {
	u := r.URL.Query().Get("u")
	q := normVariantQ(r.URL.Query().Get("q"))
	cat, name, fn, ok := parseMediaURL(u)
	if !ok || q == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "full": false})
		return
	}
	id, size, mtime, ok := s.sourceIdentity(cat, name, fn)
	if !ok {
		writeJSON(w, 200, map[string]any{"ok": false, "full": false})
		return
	}
	key := variantKey(id, size, mtime, q, 0)
	m, ready := s.variantReady(key)
	if ready {
		writeJSON(w, 200, map[string]any{"ok": true, "full": true, "q": q, "w": m.W, "h": m.H, "preview": 0})
		return
	}
	pv := 0
	if pkey := variantKey(id, size, mtime, q, 14); pkey != key {
		if _, ok := s.variantReady(pkey); ok {
			pv = 14
		} else {
			s.ensureVariant(cat, name, fn, q, 14, pkey)
		}
	}
	s.ensureVariant(cat, name, fn, q, 0, key)
	writeJSON(w, 200, map[string]any{"ok": true, "full": false, "q": q, "w": variantWidths[q], "preview": pv})
}

func trimLog(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[len(s)-300:]
	}
	return s
}

// otherFFmpeg 统计除 exclude 外正在运行的 ffmpeg 进程数（播放/合成/转码）。
func otherFFmpeg(exclude int) int {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == exclude {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/comm")
		if err == nil && strings.TrimSpace(string(b)) == "ffmpeg" {
			n++
		}
	}
	return n
}
