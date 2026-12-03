package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

/*
/api/live 里的「存储与系统状态」数据：全部走 statfs 与 /proc，

	不遍历目录（数据盘 450G 走 Walk 会把 10s 轮询拖死）。
*/
var (
	sysMu   sync.Mutex
	sysPrev = statSample{at: time.Unix(0, 0)}
)

type statSample struct {
	at                time.Time
	cpuTotal, cpuIdle uint64
	ioRead, ioWrite   int64
	netRx, netTx      int64
	transTicks        map[int]uint64
}

// readNetBytes 汇总非 lo 接口收发字节 (顶栏网速用)
func readNetBytes() (rx, tx int64) {
	b, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		i := strings.Index(line, ":")
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		if name == "lo" || name == "" {
			continue
		}
		f := strings.Fields(line[i+1:])
		if len(f) < 16 {
			continue
		}
		r, _ := strconv.ParseInt(f[0], 10, 64)
		t, _ := strconv.ParseInt(f[8], 10, 64)
		rx += r
		tx += t
	}
	return
}

var devNameRe = regexp.MustCompile(`^(mmcblk\d+|sd[a-z]+|nvme\d+n\d+|vd[a-z]+|xvd[a-z]+)$`)

// diskStats 返回虚拟U盘与数据盘的占用（前端 storvusb/stortot 两行用）。
func (s *Server) diskStats() map[string]any {
	imgNominal, imgUsed := int64(0), int64(0)
	if st, err := os.Stat(s.Cfg.ImgPath); err == nil {
		imgNominal = st.Size()
		imgUsed = st.Size()
		if stat, ok := st.Sys().(*syscall.Stat_t); ok {
			imgUsed = int64(stat.Blocks) * 512
		}
	}
	dataUsed, dataTotal := blockUsage(s.Cfg.DataDir)
	return map[string]any{
		"img_used": imgUsed, "img_nominal": imgNominal, "img_real": imgUsed,
		"disk_used": dataUsed, "disk_total": dataTotal,
		// 数据盘「不含镜像」口径：容量=分区容量-镜像标称, 占用=已用-镜像实际块占用
		"disk_file_used": max64(0, dataUsed-imgUsed), "disk_img_used": imgUsed,
		"disk_area_total": max64(0, dataTotal-imgUsed),
	}
}

func blockUsage(path string) (used, total int64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Blocks == 0 {
		return 0, 0
	}
	bs := int64(st.Bsize)
	total = int64(st.Blocks) * bs
	used = int64(st.Blocks-st.Bfree) * bs
	return
}

// cachedDirUsage 对"导出/缩略图"这类目录做目录统计，但 60 秒内复用结果，
// 避免页面轮询把 IO 全花在 Walk 上。
var (
	dirUsageMu    sync.Mutex
	dirUsageCache = map[string]struct {
		at   time.Time
		used int64
	}{}
)

func cachedDirUsage(path string) (used, total int64) {
	if path == "" {
		return 0, 0
	}
	dirUsageMu.Lock()
	if v, ok := dirUsageCache[path]; ok && time.Since(v.at) < 60*time.Second {
		dirUsageMu.Unlock()
		return v.used, blockTotal(path)
	}
	dirUsageMu.Unlock()
	u := walkUsage(path)
	dirUsageMu.Lock()
	dirUsageCache[path] = struct {
		at   time.Time
		used int64
	}{time.Now(), u}
	dirUsageMu.Unlock()
	return u, blockTotal(path)
}

func walkUsage(path string) int64 {
	var used int64
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			used += info.Size()
		}
		return nil
	})
	return used
}

func blockTotal(path string) int64 {
	_, total := blockUsage(path)
	return total
}

// ffmpegTicks 返回每个 ffmpeg 进程累计占用的 CPU 时间（jiffies）。
// 与 /proc/stat 的整机 jiffies 增量相除，即为「转码占整机 CPU 百分比」。
func ffmpegTicks() map[int]uint64 {
	out := map[int]uint64{}
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return out
	}
	for _, d := range dirs {
		name := d.Name()
		if !d.IsDir() || len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		cb, err := os.ReadFile("/proc/" + name + "/cmdline")
		if err != nil || len(cb) == 0 {
			continue
		}
		cmd := strings.ReplaceAll(string(cb), "\x00", " ")
		if !strings.Contains(cmd, "ffmpeg") {
			continue
		}
		b, err := os.ReadFile("/proc/" + name + "/stat")
		if err != nil || len(b) == 0 {
			continue
		}
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) < 13 {
			continue
		}
		ut, _ := strconv.ParseUint(f[11], 10, 64) // utime
		st, _ := strconv.ParseUint(f[12], 10, 64) // stime
		pid, _ := strconv.Atoi(name)
		out[pid] = ut + st
	}
	return out
}

// sysStats 返回温度/CPU/内存/转码进程/磁盘读写/硬转自检。
func (s *Server) sysStats() map[string]any {
	total, idle := readCPUTicks()
	ioR, ioW := readDiskBytes()
	nR, nT := readNetBytes()
	transTicks := ffmpegTicks()
	now := time.Now()
	sysMu.Lock()
	prev := sysPrev
	cpuPct := -1.0
	transPct := -1.0
	ioRPct, ioWPct := int64(0), int64(0)
	netRPct, netTPct := int64(0), int64(0)
	if !prev.at.IsZero() && total > prev.cpuTotal && now.Sub(prev.at) >= time.Second {
		if d := total - prev.cpuTotal; d > 0 {
			cpuPct = float64(d-(idle-prev.cpuIdle)) / float64(d) * 100
			if prev.transTicks != nil {
				var used uint64
				for pid, t := range transTicks {
					if p, ok := prev.transTicks[pid]; ok && t >= p {
						used += t - p
					}
				}
				transPct = float64(used) / float64(d) * 100
			}
		}
		if dt := now.Sub(prev.at).Seconds(); dt > 0 {
			if ioR >= prev.ioRead {
				ioRPct = int64(float64(ioR-prev.ioRead) / dt)
			}
			if ioW >= prev.ioWrite {
				ioWPct = int64(float64(ioW-prev.ioWrite) / dt)
			}
			if nR >= prev.netRx {
				netRPct = int64(float64(nR-prev.netRx) / dt)
			}
			if nT >= prev.netTx {
				netTPct = int64(float64(nT-prev.netTx) / dt)
			}
		}
	}
	sysPrev = statSample{at: now, cpuTotal: total, cpuIdle: idle, ioRead: ioR, ioWrite: ioW, netRx: nR, netTx: nT, transTicks: transTicks}
	sysMu.Unlock()

	memUsed, memTotal := readMem()
	emmcUsed, emmcTotal := blockUsage("/")
	out := map[string]any{
		"mem_used": memUsed, "mem_total": memTotal,
		"emmc_used": emmcUsed, "emmc_total": emmcTotal,
		"trans_n": len(transTicks),
		"io_read": ioRPct, "io_write": ioWPct,
		"net_rx": netRPct, "net_tx": netTPct,
		"hw": map[string]any{"ok": hwOK(s.Cfg.VPUFFmpeg)},
	}
	if transPct >= 0 {
		out["trans_pct"] = int(transPct + 0.5)
	}
	if t := cpuTemp(); t != nil {
		out["cpu_temp"] = *t
	}
	if cpuPct >= 0 {
		out["cpu_pct"] = int(cpuPct + 0.5)
	}
	return out
}

func readCPUTicks() (total, idle uint64) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 5 {
			return 0, 0
		}
		var vals []uint64
		for _, x := range f[1:] {
			v, _ := strconv.ParseUint(x, 10, 64)
			total += v
			vals = append(vals, v)
		}
		idle = vals[3]
		if len(vals) > 4 {
			idle += vals[4] // iowait 也按空闲算
		}
		break
	}
	return
}

func readDiskBytes() (read, write int64) {
	b, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 10 || !devNameRe.MatchString(f[2]) {
			continue
		}
		rs, _ := strconv.ParseInt(f[5], 10, 64)
		ws, _ := strconv.ParseInt(f[9], 10, 64)
		read += rs * 512
		write += ws * 512
	}
	return
}

func readMem() (used, total int64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	var avail int64
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseInt(f[1], 10, 64)
		v *= 1024
		switch f[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			avail = v
		}
	}
	if total > 0 {
		used = total - avail
	}
	return
}

func cpuTemp() *int {
	if b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp"); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 0 {
			t := v / 1000
			return &t
		}
	}
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	for _, z := range zones {
		if b, err := os.ReadFile(z); err == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 0 {
				t := v / 1000
				return &t
			}
		}
	}
	return nil
}

// ffmpegCount 数当前在跑的视频转码进程（前端「转码 ×N」用）。
func ffmpegCount() int {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	n := 0
	for _, d := range dirs {
		if !d.IsDir() || d.Name()[0] < '0' || d.Name()[0] > '9' {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		if err != nil || len(b) == 0 {
			continue
		}
		cmd := strings.ReplaceAll(string(b), "\x00", " ")
		// 只统计常驻的 ffmpeg；ffprobe 是毫秒级一次性进程，计进去会让"转码 ×N"乱跳。
		if strings.Contains(cmd, "ffmpeg") {
			n++
		}
	}
	return n
}

// hwOK 硬转自检：VPU 版 ffmpeg 存在且 mpp 设备节点可读。
func hwOK(vpuFFmpeg string) bool {
	if vpuFFmpeg == "" {
		return false
	}
	if _, err := os.Stat(vpuFFmpeg); err != nil {
		return false
	}
	for _, dev := range []string{"/dev/rkvdec", "/dev/mpp_service", "/dev/dri"} {
		if _, err := os.Stat(dev); err == nil {
			return true
		}
	}
	return false
}
