// 缩略图：按（来源 + 大小 + mtime + 秒数）哈希缓存在数据盘，只抽一帧。
package media

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Thumbs 抽帧并缓存 jpg。
type Thumbs struct {
	Dir string
	// DirFn 每次取目录时现算（数据盘挂载状态会变），非空时优先于 Dir。
	DirFn  func() string
	FFmpeg string
	// HWBin/HWOK：有 rkmpp 硬解时抽帧走 VPU，不再用 CPU 软解（3.2.331）。
	HWBin string
	HWOK  func() bool
	// Busy：车机在线/写盘时只允许一张缩略图排队，并强制软解+低优先级，
	// 避免缩略图与车机写入抢 VPU/USB。
	Busy         func() bool
	SkipWhenBusy func() bool // 车机在线时直接跳过 ffmpeg 抽帧，避免任何 USB 读
	sem          chan struct{}
	carSem       chan struct{}
}

func NewThumbs(dir, ffmpeg string, concurrency int) *Thumbs {
	if concurrency <= 0 {
		concurrency = 4
	}
	return &Thumbs{
		Dir: dir, FFmpeg: ffmpeg,
		sem:    make(chan struct{}, concurrency),
		carSem: make(chan struct{}, 1),
	}
}

var ErrThumbBusy = errors.New("车机在线，跳过缩略图抽帧")

// Get 返回缩略图路径。local 与 remote 二选一：本地缓存文件优先，镜像片段给本机 /media URL。
// srcKey 是缓存身份（本地绝对路径或 img://相对路径）。
func (t *Thumbs) Get(local, remote, srcKey string, size, mtime int64, ss float64) (string, error) {
	if ss < 0 {
		ss = 0
	}
	if ss > 3600 {
		ss = 3600
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d|%.1f", srcKey, size, mtime, ss)))
	dir := t.Dir
	if t.DirFn != nil {
		dir = t.DirFn()
	}
	out := filepath.Join(dir, hex.EncodeToString(sum[:])+".jpg")
	if st, err := os.Stat(out); err == nil && st.Size() > 0 {
		_ = os.Chtimes(out, time.Now(), time.Now())
		return out, nil
	}
	_ = os.Remove(out) // 0 字节残骸
	if t.SkipWhenBusy != nil && t.SkipWhenBusy() {
		return "", ErrThumbBusy
	}
	if t.FFmpeg == "" {
		return "", fmt.Errorf("没有 ffmpeg")
	}
	src := local
	if src == "" {
		src = remote
	}
	if src == "" {
		return "", fmt.Errorf("没有可抽帧的来源")
	}
	busy := t.Busy != nil && t.Busy()
	sem := t.sem
	if busy {
		sem = t.carSem
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-time.After(25 * time.Second):
		return "", fmt.Errorf("缩略图队列忙")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 先写临时文件再原子改名：同一帧并发请求（六路海报会同时来）
	// 不能直接写同一个 out，否则可能读到半张图。
	tf, err := os.CreateTemp(dir, ".thumb-*.jpg")
	if err != nil {
		return "", err
	}
	tmp := tf.Name()
	_ = tf.Close()
	bin := t.FFmpeg
	vf := "scale=480:-2"
	var pre []string
	hw := !busy && t.HWOK != nil && t.HWBin != "" && t.HWOK()
	if hw {
		bin = t.HWBin
		pre = []string{"-hwaccel", "rkmpp", "-hwaccel_output_format", "drm_prime"}
		vf = "hwdownload,format=nv12,scale=480:-2"
	}
	mkargs := func(pre []string, vf string) []string {
		args := []string{"-hide_banner", "-loglevel", "error", "-y"}
		args = append(args, pre...)
		return append(args, "-ss", strconv.FormatFloat(ss, 'f', 3, 64), "-i", src,
			"-frames:v", "1", "-vf", vf, "-q:v", "5", tmp)
	}
	cmd := lowPriorityCommand(ctx, bin, mkargs(pre, vf), busy)
	runErr := cmd.Run()
	if runErr != nil && hw {
		// VPU 忙/异常时退回软解，保证缩略图总能出。
		cmd = lowPriorityCommand(ctx, t.FFmpeg, mkargs(nil, "scale=480:-2"), busy)
		runErr = cmd.Run()
	}
	if runErr != nil {
		_ = os.Remove(tmp)
		_ = os.Remove(out)
		return "", runErr
	}
	st, err := os.Stat(tmp)
	if err != nil || st.Size() == 0 {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("抽帧没有产出")
	}
	if err := os.Rename(tmp, out); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return out, nil
}

// Cleanup 清掉超过 ttl 的缩略图。
func (t *Thumbs) Cleanup(ttl time.Duration) {
	dir := t.Dir
	if t.DirFn != nil {
		dir = t.DirFn()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cut := time.Now().Add(-ttl)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		info, err := e.Info()
		if err == nil && info.ModTime().Before(cut) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
