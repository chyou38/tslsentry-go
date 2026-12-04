// 六路合成：单槽 worker + .part 边写边发 + remux faststart 转正。
//
// 参数与 Python 版对齐：单格 480 宽、xstack 布局、CBR 2.4M、GOP 24；
// 有 ffmpeg-rockchip（h264_rkmpp + scale_rkrga）时走硬解硬编，没有则退回 libx264。
package media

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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/memguard"
)

// CompRequest 是一次合成请求；Paths 为本机可 seek 的绝对路径。
// 3.2.332：镜像原片由上层暂存到 tmpfs（RAM）后传入，数据盘零二次写入。
type CompRequest struct {
	Paths    []string
	Quality  string
	Tail     float64
	Offset   float64
	Prefetch bool
	// Codec 指定输出编码："h264"（默认）/ "hevc"（H.265 硬编）。
	Codec string
}

type compJob struct {
	key    string
	out    string
	part   string
	paths  []string
	qv     string
	tail   float64
	offset float64
	codec  string
	done   chan struct{}
	bg     bool // 后台预热任务：车机一上线立即取消；用户点开的合成不取消

	mu    sync.Mutex
	state string // queued/running/done/error
	err   error
	size  int64
	dur   float64
}

// Composite 管理合成任务与缓存。
type Composite struct {
	CellWidth int
	FFmpeg    string
	FFprobe   string
	VPUFFmpeg string
	CacheDir  string
	EvDir     string
	PartDir   string
	// Stat 返回路径对应源的大小与修改时间；直读 URL 由镜像元数据给出，
	// 本地路径回退 os.Stat。用于缓存键，确保原片更新后缓存失效。
	Stat func(path string) (size, mtime int64, ok bool)
	// Busy 返回车机是否在线/正在写盘；为真时合成和 remux 都降到最低优先级。
	Busy func() bool

	hwOnce    sync.Once
	hwOK      bool
	protoOnce sync.Once
	protoOK   bool
	slot      chan struct{}

	mu   sync.Mutex
	jobs map[string]*compJob
}

func NewComposite(cellWidth int, ffmpeg, ffprobe, vpu string, cacheDir, evDir, partDir string) *Composite {
	if cellWidth <= 0 {
		cellWidth = 480
	}
	c := &Composite{
		CellWidth: cellWidth, FFmpeg: ffmpeg, FFprobe: ffprobe, VPUFFmpeg: vpu,
		CacheDir: cacheDir, EvDir: evDir, PartDir: partDir,
		slot: make(chan struct{}, 1),
		jobs: map[string]*compJob{},
	}
	_ = os.MkdirAll(c.CacheDir, 0o755)
	_ = os.MkdirAll(c.EvDir, 0o755)
	_ = os.MkdirAll(c.PartDir, 0o755)
	return c
}

// HW 对外暴露硬解/硬编是否可用，导出等其它路径复用同一套探测。
func (c *Composite) HW() bool { return c.hwAvailable() }

// HWBin 返回带 rkmpp 的 ffmpeg 绝对路径。
func (c *Composite) HWBin() string { return c.VPUFFmpeg }

func (c *Composite) hwAvailable() bool {
	c.hwOnce.Do(func() {
		st, err := os.Stat(c.VPUFFmpeg)
		if err != nil || st.IsDir() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, c.VPUFFmpeg, "-hide_banner", "-encoders").Output()
		if err != nil || !strings.Contains(string(out), "h264_rkmpp") {
			return
		}
		out2, err := exec.CommandContext(ctx, c.VPUFFmpeg, "-hide_banner", "-filters").Output()
		if err != nil || !strings.Contains(string(out2), "scale_rkrga") {
			return
		}
		c.hwOK = true
	})
	return c.hwOK
}

// ProtoOK 探测定制 ffmpeg 是否带 http 协议（3.2.333 起为全功能构建）。
// 带 http 时合成可直接吃回环 /media 地址，镜像裸流直读，数据盘与 tmpfs 均零副本。
func (c *Composite) ProtoOK() bool {
	c.protoOnce.Do(func() {
		if c.VPUFFmpeg == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, c.VPUFFmpeg, "-hide_banner", "-protocols").Output()
		if err != nil {
			return
		}
		for _, ln := range strings.Split(string(out), "\n") {
			if strings.TrimSpace(ln) == "http" {
				c.protoOK = true
				return
			}
		}
	})
	return c.protoOK
}

// CacheKey 与 Python 版同口径（v4）：路径排序 + size/mtime + 路数 + 末尾秒数。
// H.265 输出读写 "v4h|" 前缀，避免与存量 H.264 缓存互相顶掉。
func (c *Composite) CacheKey(req CompRequest) string {
	h := sha1.New()
	if req.Codec == "hevc" {
		_, _ = io.WriteString(h, "v4h|")
	} else {
		_, _ = io.WriteString(h, "v4|")
	}
	paths := append([]string(nil), req.Paths...)
	sort.Strings(paths)
	for _, p := range paths {
		sz, mt, ok := int64(0), int64(0), false
		if c.Stat != nil {
			sz, mt, ok = c.Stat(p)
		} else if st, err := os.Stat(p); err == nil {
			sz, mt, ok = st.Size(), st.ModTime().Unix(), true
		}
		if ok {
			fmt.Fprintf(h, "%s|%d|%d|", p, sz, mt)
		} else {
			fmt.Fprintf(h, "%s|", p)
		}
	}
	fmt.Fprintf(h, "|g|%d", len(paths))
	if req.Tail > 0 {
		fmt.Fprintf(h, "|t%.0f", req.Tail)
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func (c *Composite) cachePool(paths []string) string {
	if len(paths) == 0 {
		return c.CacheDir
	}
	p := filepath.ToSlash(paths[0])
	if strings.Contains(p, "/SentryClips/") || strings.Contains(p, "/SavedClips/") {
		return c.EvDir
	}
	return c.CacheDir
}

// CachedFile 返回已转正的缓存文件（含另一池的兼容候选）。
func (c *Composite) CachedFile(req CompRequest) string {
	key := c.CacheKey(req) + ".mp4"
	primary := filepath.Join(c.cachePool(req.Paths), key)
	other := filepath.Join(c.CacheDir, key)
	if primary != other {
		if st, err := os.Stat(primary); err == nil && st.Size() > 1024 {
			return primary
		}
	}
	if st, err := os.Stat(other); err == nil && st.Size() > 1024 {
		return other
	}
	if st, err := os.Stat(filepath.Join(c.EvDir, key)); err == nil && st.Size() > 1024 {
		return filepath.Join(c.EvDir, key)
	}
	return ""
}

// Meta 读取缓存旁的 .meta sidecar。
func (c *Composite) Meta(req CompRequest) (cached bool, offset, dur float64) {
	f := c.CachedFile(req)
	if f == "" {
		return false, 0, 0
	}
	data, err := os.ReadFile(f + ".meta")
	if err != nil {
		// 老缓存可能没有 .meta 伴生文件: 直接探测成品时长, 免得前端拿到 dur=0 把时间轴画错。
		return true, 0, c.probeDuration(f)
	}
	var m struct {
		Offset float64 `json:"offset"`
		Dur    float64 `json:"dur"`
	}
	_ = json.Unmarshal(data, &m)
	return true, m.Offset, m.Dur
}

// Preheat 后台把定长片段预合成到缓存（不占播放请求的等待时间）。
// 六路硬解只有约 1.0x 实时，等用户点开再合成必然要干等 15 秒以上；
// 有新的行车记录/哨兵片段就先在后台拼好，前端点开直接读缓存。
func (c *Composite) Preheat(req CompRequest) bool {
	if req.Tail <= 0 {
		return false
	}
	// 车机在线时不预热：后台合成会读同一块 USB 盘，直接让路。
	if c.Busy != nil && c.Busy() {
		return false
	}
	if c.CachedFile(req) != "" {
		return false
	}
	req.Prefetch = true // 标记为后台预热，车机上线立即取消
	c.ensureJob(req)
	return true
}

func (c *Composite) ensureJob(req CompRequest) *compJob {
	key := c.CacheKey(req)
	out := filepath.Join(c.cachePool(req.Paths), key+".mp4")
	c.mu.Lock()
	defer c.mu.Unlock()
	if j, ok := c.jobs[key]; ok {
		select {
		case <-j.done:
			// 失败的任务允许重跑
			if j.state == "error" {
				delete(c.jobs, key)
			} else {
				return j
			}
		default:
			return j
		}
	}
	j := &compJob{
		key: key, out: out,
		part:  filepath.Join(c.PartDir, fmt.Sprintf("%s.%d.part", key, time.Now().UnixNano())),
		paths: req.Paths, qv: req.Quality, tail: req.Tail, offset: req.Offset,
		codec: req.Codec, done: make(chan struct{}),
		bg: req.Prefetch, state: "queued",
	}
	c.jobs[key] = j
	go c.run(j)
	return j
}

func (c *Composite) run(j *compJob) {
	c.slot <- struct{}{}
	defer func() { <-c.slot }()
	// 播放/合成优先：转码任务看到这个标记会在 2 秒内让路，把内存腾出来。
	memguard.BeginPlayback()
	defer memguard.EndPlayback()
	j.mu.Lock()
	j.state = "running"
	j.mu.Unlock()
	err := c.produce(j)
	j.mu.Lock()
	if err != nil {
		j.state, j.err = "error", err
	} else {
		j.state = "done"
	}
	j.mu.Unlock()
	close(j.done)
}

func (c *Composite) produce(j *compJob) error {
	if st, err := os.Stat(j.out); err == nil && st.Size() > 1024 {
		return nil
	}
	// 后台预热：车机已经在线就立刻放弃，连 ffprobe 都不要去读 USB。
	if j.bg && c.Busy != nil && c.Busy() {
		return fmt.Errorf("车机在线，取消后台预合成")
	}
	// 内存闸门：等转码让路、MemAvailable 回到安全线再启动合成，最多等 30 秒。
	deadline := time.Now().Add(30 * time.Second)
	for {
		mb := memguard.AvailableMB()
		if mb <= 0 || mb >= memguard.StartMinMB {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("内存不足(%dMB)，已取消本次合成", mb)
		}
		time.Sleep(500 * time.Millisecond)
	}
	_ = os.MkdirAll(filepath.Dir(j.out), 0o755)
	_ = os.MkdirAll(filepath.Dir(j.part), 0o755)
	args, err := c.buildArgs(j)
	if err != nil {
		return err
	}
	if j.bg && c.Busy != nil && c.Busy() {
		return fmt.Errorf("车机在线，取消后台预合成")
	}
	// 单槽 worker：给主合成一个硬超时，任何卡死（源读不动/ffmpeg 挂住）
	// 都不能把合成槽永久占住，否则后续所有播放都会"合成未就绪"。
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if j.bg && c.Busy != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					if c.Busy() {
						log.Printf("composite yield: 车机上线，取消后台预热 %s", j.key)
						cancel()
						return
					}
				}
			}
		}()
	}
	busy := c.Busy != nil && c.Busy()
	cmd := lowPriorityCommand(ctx, args[0], args[1:], busy)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	part, err := os.Create(j.part)
	if err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	written, err := io.Copy(part, stdout)
	_ = part.Close()
	waitErr := cmd.Wait()
	if err != nil || waitErr != nil {
		_ = os.Remove(j.part)
		if err != nil {
			return err
		}
		return fmt.Errorf("ffmpeg: %w", waitErr)
	}
	if written < 1024 {
		_ = os.Remove(j.part)
		return fmt.Errorf("合成没有产出数据")
	}
	// remux faststart，让成片可拖动；失败时保留 fragmented 版至少能播。
	tmp := j.out + ".remux.mp4"
	rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer rcancel()
	remux := lowPriorityCommand(rctx, c.FFmpeg, []string{"-y", "-hide_banner", "-loglevel", "error",
		"-i", j.part, "-c", "copy", "-movflags", "+faststart", tmp}, busy)
	if err := remux.Run(); err == nil {
		if st, e := os.Stat(tmp); e == nil && st.Size() > 1024 {
			_ = os.Rename(tmp, j.out)
		} else {
			_ = os.Remove(tmp)
			_ = os.Rename(j.part, j.out)
		}
	} else {
		_ = os.Remove(tmp)
		_ = os.Rename(j.part, j.out)
	}
	dur := c.probeDuration(j.out)
	size := int64(0)
	if st, err := os.Stat(j.out); err == nil {
		size = st.Size()
	}
	j.mu.Lock()
	j.dur, j.size = dur, size
	j.mu.Unlock()
	meta := fmt.Sprintf(`{"offset":%.3f,"dur":%.3f,"size":%d,"qv":%q,"n":%d,"ts":%d}`,
		j.offset, dur, size, j.qv, len(j.paths), time.Now().Unix())
	_ = os.WriteFile(j.out+".meta", []byte(meta), 0o644)
	// .part 留给正在跟读的播放器，2 分钟后由清理任务收走。
	return nil
}

func (c *Composite) buildArgs(j *compJob) ([]string, error) {
	qv := j.qv
	if qv == "" {
		qv = "360p"
	}
	cellW := c.CellWidth
	cellH := 360
	if w, h := c.probeSize(j.paths[0]); w > 0 && h > 0 {
		v := int(float64(cellW)*float64(h)/float64(w) + 0.5)
		v -= v % 2
		if v >= 2 {
			cellH = v
		}
	}
	layout, _, _ := Layout(len(j.paths), cellW, cellH)
	ff := c.FFmpeg
	hw := c.hwAvailable()
	if hw {
		ff = c.VPUFFmpeg
	}
	args := []string{ff, "-hide_banner", "-loglevel", "warning", "-y"}
	tail := j.tail
	if tail > 60 {
		tail = 60
	}
	if tail < 0 {
		tail = 0
	}
	durs := make([]float64, len(j.paths))
	for i, p := range j.paths {
		durs[i] = c.probeDuration(p)
	}
	for i, p := range j.paths {
		ss := 0.0
		if tail > 0 && durs[i] > tail {
			ss = durs[i] - tail
		}
		if hw {
			args = append(args, "-hwaccel", "rkmpp", "-hwaccel_output_format", "drm_prime",
				"-probesize", "32768", "-analyzeduration", "0")
		}
		if ss > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.3f", ss))
		}
		args = append(args, "-i", p)
	}
	var fc []string
	for i := range j.paths {
		if hw {
			fc = append(fc, fmt.Sprintf("[%d:v]scale_rkrga=w=%d:h=%d:force_original_aspect_ratio=disable:reset_sar=1,hwdownload,format=nv12,fps=24,setsar=1[v%d]", i, cellW, cellH, i))
		} else {
			fc = append(fc, fmt.Sprintf("[%d:v]scale=%d:%d:force_original_aspect_ratio=disable,fps=24,setsar=1[v%d]", i, cellW, cellH, i))
		}
	}
	if len(j.paths) == 1 {
		fc = append(fc, "[v0]null[vout]")
	} else {
		var in strings.Builder
		for i := range j.paths {
			fmt.Fprintf(&in, "[v%d]", i)
		}
		fc = append(fc, fmt.Sprintf("%sxstack=inputs=%d:layout=%s:fill=black[vout]", in.String(), len(j.paths), layout))
	}
	args = append(args, "-filter_complex", strings.Join(fc, ";"), "-map", "[vout]", "-an")
	// 编码器由设置的全局 video_codec 决定：H.264 兼容优先（默认），H.265 省空间。
	if hw {
		enc := "h264_rkmpp"
		if j.codec == "hevc" {
			enc = "hevc_rkmpp"
		}
		args = append(args, "-c:v", enc, "-rc_mode", "1", "-b:v", "2400k", "-maxrate", "2400k", "-bufsize", "4800k")
		if enc == "hevc_rkmpp" {
			// hvc1 才能被 Safari/部分车机识别；hev1 兼容面更窄。
			args = append(args, "-tag:v", "hvc1")
		}
	} else {
		// 无 VPU 时只能软件编码：当前构建没有 libx265，H.265 选择降级为 H.264 并记录。
		if j.codec == "hevc" {
			log.Printf("合成: 当前 ffmpeg 无 libx265，H.265 降级为 H.264")
		}
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-b:v", "2400k", "-maxrate", "2400k", "-bufsize", "4800k")
	}
	args = append(args, "-pix_fmt", "yuv420p", "-g", "24", "-flush_packets", "1")
	t := tail
	if t <= 0 {
		t = durs[0]
	}
	if t > 0 {
		args = append(args, "-t", fmt.Sprintf("%.3f", t))
	}
	args = append(args, "-movflags", "frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
	return args, nil
}

// Layout 返回 xstack 布局串；1..6 路与 Python 版一致。
func Layout(n, cellW, cellH int) (string, int, int) {
	switch n {
	case 1:
		return "0_0", cellW, cellH
	case 2:
		return fmt.Sprintf("0_0|%d_0", cellW), cellW * 2, cellH
	case 3:
		return fmt.Sprintf("0_0|%d_0|%d_%d", cellW, cellW/2, cellH), cellW * 2, cellH * 2
	case 4:
		return fmt.Sprintf("0_0|%d_0|0_%d|%d_%d", cellW, cellH, cellW, cellH), cellW * 2, cellH * 2
	default:
		return fmt.Sprintf("0_0|%d_0|%d_0|0_%d|%d_%d|%d_%d", cellW, cellW*2, cellH, cellW, cellH, cellW*2, cellH),
			cellW * 3, cellH * 2
	}
}

func (c *Composite) probeSize(path string) (int, int) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, c.FFprobe, "-v", "error", "-select_streams", "v:0",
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

func (c *Composite) probeDuration(path string) float64 {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, c.FFprobe, "-v", "error", "-show_entries",
		"format=duration", "-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return v
}

// Stream 先查缓存，未命中则启动任务并跟读正在写入的 .part。
// 定长片段（tail>0）先等整段合成完再整段发送：六路硬解在 SY910 上只有约 1.0x 实时，
// 边转边播必然中途断流（浏览器缓冲被抽干 = “无法合成视频”）；等 16 秒后一次给全段，
// 播放器可正常缓冲/拖动，体验远好于播两秒卡一次。
func (c *Composite) Stream(ctx context.Context, w http.ResponseWriter, r *http.Request, req CompRequest) {
	if f := c.CachedFile(req); f != "" {
		w.Header().Set("X-TSF-Variant", "composite")
		_ = ServeLocal(w, r, f, "video/mp4")
		return
	}
	j := c.ensureJob(req)
	if req.Tail > 0 && req.Tail <= 90 {
		wait := time.Duration(req.Tail*1.4+12) * time.Second
		if wait > 90*time.Second {
			wait = 90 * time.Second
		}
		select {
		case <-j.done:
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
		if f := c.CachedFile(req); f != "" {
			w.Header().Set("X-TSF-Variant", "composite")
			_ = ServeLocal(w, r, f, "video/mp4")
			return
		}
	}
	deadline := time.Now().Add(6 * time.Second)
	var f *os.File
	for time.Now().Before(deadline) {
		ff, err := os.Open(j.part)
		if err == nil {
			f = ff
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
	if f == nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false,"msg":"合成未就绪"}`))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 128*1024)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == io.EOF {
			j.mu.Lock()
			done := j.state == "done" || j.state == "error"
			j.mu.Unlock()
			if done {
				// 追上任务写入末尾：再试一次，仍有数据就继续。
				if n2, _ := f.Read(buf); n2 > 0 {
					_, _ = w.Write(buf[:n2])
					continue
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Millisecond):
			}
			continue
		}
		if err != nil {
			return
		}
	}
}
