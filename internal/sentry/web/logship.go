package web

// 个性化系统优化：运行日志实时回传
//
// 设计目标：
//   1. 盒子侧进程内保留一份最近日志环（不落盘、不占存储盘），供 /api/logs/tail 与 SSE 使用；
//   2. 开启回传后，按秒级间隔把增量日志批量 POST 到用户自己的服务器（默认本机 chen12 收集端）；
//   3. 服务器离线时队列有上限，绝不无限吃内存，网络恢复后自动补发；
//   4. 断电/掉盘现场，日志在收集端已落盘，不再受盒子上 zram journal 的限制。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	sentryconfig "github.com/chyou38/tslsentry-go/internal/sentry/config"
)

const (
	logRingMax    = 1200 // 进程内保留的最近日志行数
	logPendMax    = 1200 // 未成功回传的积压上限
	logBatchMax   = 300  // 单次 POST 最多带多少行
	logHTTPTimeot = 8 * time.Second
)

type logShip struct {
	mu      sync.Mutex
	ring    []string
	pend    []string
	seq     int64
	pushed  int
	dropped int
	lastOK  time.Time
	lastErr string
	pushing bool
	subs    map[chan string]struct{}
}

type logShipState struct {
	Enabled    bool   `json:"enabled"`
	URL        string `json:"url"`
	Interval   int    `json:"interval_sec"`
	LastOK     string `json:"last_ok,omitempty"`
	LastErr    string `json:"last_err,omitempty"`
	Pushed     int    `json:"pushed"`
	Queued     int    `json:"queued"`
	Dropped    int    `json:"dropped"`
	BufferSize int    `json:"buffer"`
	Version    string `json:"version"`
	Host       string `json:"host"`
}

func (s *Server) startLogShip() {
	ls := &logShip{subs: map[chan string]struct{}{}}
	s.logs = ls
	go ls.collect()
	go ls.pushLoop(s)
}

// collect 持续跟随 journald；journalctl 退出（journald 重启/盒子异常）时自动重连。
func (ls *logShip) collect() {
	for {
		cmd := exec.Command("journalctl", "-f", "-n", "0", "-o", "short-precise")
		out, err := cmd.StdoutPipe()
		if err != nil {
			time.Sleep(3 * time.Second)
			continue
		}
		if err := cmd.Start(); err != nil {
			time.Sleep(3 * time.Second)
			continue
		}
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 0, 32*1024), 64*1024)
		for sc.Scan() {
			ls.append(sc.Text())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		time.Sleep(2 * time.Second)
	}
}

func (ls *logShip) append(line string) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	ls.mu.Lock()
	ls.ring = append(ls.ring, line)
	if len(ls.ring) > logRingMax {
		ls.ring = ls.ring[len(ls.ring)-logRingMax:]
	}
	ls.pend = append(ls.pend, line)
	if len(ls.pend) > logPendMax {
		cut := len(ls.pend) - logPendMax
		ls.pend = ls.pend[cut:]
		ls.dropped += cut
	}
	for ch := range ls.subs {
		select {
		case ch <- line:
		default: // 订阅端太慢就丢给自己，绝不阻塞采集
		}
	}
	ls.mu.Unlock()
}

func (ls *logShip) tail(n int) []string {
	if n <= 0 {
		n = 200
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if n > len(ls.ring) {
		n = len(ls.ring)
	}
	out := make([]string, n)
	copy(out, ls.ring[len(ls.ring)-n:])
	return out
}

func (ls *logShip) snapshot() logShipState {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	st := logShipState{
		Pushed: ls.pushed, Queued: len(ls.pend), Dropped: ls.dropped,
		BufferSize: len(ls.ring), Version: Version, Host: hostName(),
	}
	if !ls.lastOK.IsZero() {
		st.LastOK = ls.lastOK.Format("2006-01-02 15:04:05")
	}
	st.LastErr = ls.lastErr
	return st
}

func (ls *logShip) pushLoop(s *Server) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var lastPush time.Time
	for range tick.C {
		st := s.Settings.Load()
		if !st.LogShipEnabled || strings.TrimSpace(st.LogShipURL) == "" {
			continue
		}
		interval := st.LogShipInterval
		if interval < 1 {
			interval = 5
		}
		if time.Since(lastPush) < time.Duration(interval)*time.Second {
			continue
		}
		lastPush = time.Now()
		ls.push(s, st.LogShipURL, st.LogShipToken, false)
	}
}

// push 取一批积压日志发给收集端；ignoreEmpty=true 时即使没有日志也发一条心跳（测试用）。
func (ls *logShip) push(s *Server, url, token string, ignoreEmpty bool) (int, error) {
	ls.mu.Lock()
	if ls.pushing {
		ls.mu.Unlock()
		return 0, nil
	}
	ls.pushing = true
	n := len(ls.pend)
	if n > logBatchMax {
		n = logBatchMax
	}
	batchCopy := append([]string(nil), ls.pend[:n]...)
	ls.mu.Unlock()

	if len(batchCopy) == 0 && !ignoreEmpty {
		ls.mu.Lock()
		ls.pushing = false
		ls.mu.Unlock()
		return 0, nil
	}
	payload := map[string]any{
		"v": Version, "host": hostName(),
		"ts":    time.Now().Format(time.RFC3339),
		"lines": batchCopy,
		"state": s.spaceGuardSnapshot(),
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		ls.fail(err)
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	cli := &http.Client{Timeout: logHTTPTimeot}
	resp, err := cli.Do(req)
	if err != nil {
		ls.fail(err)
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("收集端返回 %d", resp.StatusCode)
		ls.fail(err)
		return 0, err
	}
	ls.ok(len(batchCopy))
	return len(batchCopy), nil
}

func (ls *logShip) fail(err error) {
	ls.mu.Lock()
	ls.lastErr = err.Error()
	// 失败不丢行：下一次从队首重新补发。
	ls.pushing = false
	ls.mu.Unlock()
}

func (ls *logShip) ok(n int) {
	ls.mu.Lock()
	ls.lastOK = time.Now()
	ls.lastErr = ""
	ls.pushed += n
	if n > len(ls.pend) {
		n = len(ls.pend)
	}
	ls.pend = ls.pend[n:]
	ls.pushing = false
	ls.mu.Unlock()
}

func hostName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

// ---------- HTTP ----------

func (s *Server) logsAPI(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/logs/tail":
		n := atoiDefault(r.URL.Query().Get("n"), 200)
		writeJSON(w, 200, map[string]any{"ok": true, "lines": s.logs.tail(n), "version": Version})
	case "/api/logs/stream":
		s.logsStream(w, r)
	case "/api/logs/ship":
		s.logsShipAPI(w, r)
	case "/api/logs/test":
		st := s.Settings.Load()
		if strings.TrimSpace(st.LogShipURL) == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "先填收集端地址"})
			return
		}
		n, err := s.logs.push(s, st.LogShipURL, st.LogShipToken, true)
		if err != nil {
			writeJSON(w, 502, map[string]any{"ok": false, "msg": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "sent": n})
	default:
		writeJSON(w, 404, map[string]any{"ok": false})
	}
}

func (s *Server) logsShipAPI(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.Load()
	if r.Method == http.MethodGet {
		out := s.logs.snapshot()
		out.Enabled, out.URL, out.Interval = st.LogShipEnabled, st.LogShipURL, st.LogShipInterval
		writeJSON(w, 200, out)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var raw map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	url := strings.TrimSpace(strVal(raw["url"]))
	if url != "" && !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "地址必须以 http:// 或 https:// 开头"})
		return
	}
	enabled, _ := raw["enabled"].(bool)
	interval := int(numOr(raw["interval_sec"], 5))
	if interval < 1 {
		interval = 1
	}
	if interval > 300 {
		interval = 300
	}
	token := strings.TrimSpace(strVal(raw["token"]))
	_, _ = s.Settings.Save(func(cfg *sentryconfig.Settings) {
		cfg.LogShipEnabled = enabled
		cfg.LogShipURL = url
		cfg.LogShipInterval = interval
		cfg.LogShipToken = token
	})
	go func() {
		if enabled && url != "" {
			_, _ = s.logs.push(s, url, token, false)
		}
	}()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) logsStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "不支持流式输出"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	ch := make(chan string, 64)
	s.logs.mu.Lock()
	s.logs.subs[ch] = struct{}{}
	s.logs.mu.Unlock()
	defer func() {
		s.logs.mu.Lock()
		delete(s.logs.subs, ch)
		s.logs.mu.Unlock()
	}()

	for _, line := range s.logs.tail(atoiDefault(r.URL.Query().Get("n"), 100)) {
		fmt.Fprintf(w, "data: %s\n\n", sseSafe(line))
	}
	fl.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", sseSafe(line))
			fl.Flush()
		case <-heartbeat.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func sseSafe(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	return strings.ReplaceAll(s, "\n", " ")
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return def
	}
	return n
}

func numOr(v any, def float64) float64 {
	if f, ok := num(v); ok {
		return f
	}
	return def
}
