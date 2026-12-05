package gadget

// watchdog.go 车机 OTG 链路卡死自愈（3.2.367）。
//
// 现像：车机高速写入时 dwc3 偶发 device reset，内核在同一时刻报
// "request ... was not queued to ep1out"，即 mass storage 的在途请求被丢掉。
// 主机（车机）随后不再重发 set_configuration，UDC 就永久停在 addressed：
// 车机面板显示 U 盘掉了，不人工拔插永远不会回来。2026-12-05 01:37 这次
// 就一直卡到早上 08:40，七个多小时没恢复。
//
// 处理：只在 UDC 连续停在 addressed 超过阈值时做一次软重挂（解绑 + 重新绑定
// UDC），实测 1 秒内回到 configured。configured（车机正在读写）和 not attached
// （没插车机）一律不碰，保证车机写盘永远第一优先。

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// StateReader 读 UDC 当前状态；测试可替换。
var StateReader = func() string {
	udc := UDCName()
	if udc == "" {
		return ""
	}
	return readTrim(filepath.Join("/sys/class/udc", udc, "state"))
}

// Rebind 软重挂：解绑后立刻重新绑定，等价于把 USB 线拔了再插。
var Rebind = func() error {
	if err := Unbind(""); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	return Bind("", "")
}

// Watchdog 监控 UDC 状态并自愈卡死的 addressed。
type Watchdog struct {
	Dir        string        // 事件日志与计数落盘目录
	Interval   time.Duration // 采样间隔，默认 3s
	StuckAfter time.Duration // 连续 addressed 多久才动手，默认 15s
	Cooldown   time.Duration // 两次重挂的最小间隔，默认 30s

	mu         sync.Mutex
	count      int
	stuckSince time.Time
	lastRebind time.Time
	fails      int
}

func (w *Watchdog) logPath() string {
	if w.Dir == "" {
		return ""
	}
	return filepath.Join(w.Dir, "gadget-watch.log")
}

func (w *Watchdog) record(line string) {
	if p := w.logPath(); p != "" {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), line)
			_ = f.Close()
			trimLines(p, 400)
		}
	}
}

func trimLines(p string, keep int) {
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) <= keep {
		return
	}
	out := strings.Join(lines[len(lines)-keep:], "\n") + "\n"
	_ = os.WriteFile(p, []byte(out), 0o644)
}

// Recoveries 返回累计自愈次数（从事件日志里数成功的重挂）。
func (w *Watchdog) Recoveries() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.count > 0 {
		return w.count
	}
	b, err := os.ReadFile(w.logPath())
	if err != nil {
		return 0
	}
	n := 0
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.Contains(ln, "action=rebind result=ok") {
			n++
		}
	}
	w.count = n
	return n
}

// step 执行一次采样判断，返回本次是否真的重挂了。时间由调用方给，方便测试。
func (w *Watchdog) step(now time.Time) bool {
	if w.StuckAfter <= 0 {
		w.StuckAfter = 15 * time.Second
	}
	if w.Cooldown <= 0 {
		w.Cooldown = 30 * time.Second
	}
	st := StateReader()
	if st != "addressed" {
		w.stuckSince = time.Time{}
		w.fails = 0
		return false
	}
	if w.stuckSince.IsZero() {
		w.stuckSince = now
		return false
	}
	if now.Sub(w.stuckSince) < w.StuckAfter {
		return false
	}
	if !w.lastRebind.IsZero() && now.Sub(w.lastRebind) < w.Cooldown {
		return false
	}
	w.lastRebind = now
	w.stuckSince = time.Time{}
	if err := Rebind(); err != nil {
		w.fails++
		log.Printf("gadget watchdog: 软重挂失败(第%d次): %v", w.fails, err)
		w.record(fmt.Sprintf("action=rebind result=fail err=%q", err.Error()))
		return false
	}
	w.fails = 0
	log.Printf("gadget watchdog: UDC 卡在 addressed，已软重挂")
	w.record("action=rebind result=ok")
	w.mu.Lock()
	w.count++
	w.mu.Unlock()
	return true
}

// Run 阻塞运行，随进程退出。启动时先睡两个间隔，避开开机枚举。
func (w *Watchdog) Run() {
	if w.Interval <= 0 {
		w.Interval = 3 * time.Second
	}
	time.Sleep(2 * w.Interval)
	tick := time.NewTicker(w.Interval)
	defer tick.Stop()
	for range tick.C {
		w.step(time.Now())
	}
}
