package web

// storage_actions.go：外接盘格式化/初始化/切换。初始化与切换复用安装包里的
// storage-init.sh / storage-use.sh，避免在 Go 里重写分区与挂载时序。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"

	"github.com/chyou38/tslsentry-go/internal/sentry/gadget"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var storageMu sync.Mutex

var devRe = regexp.MustCompile(`^/dev/(sd[a-z][0-9]*|nvme[0-9]+n[0-9]+p?[0-9]*|mmcblk[0-9]+p?[0-9]*)$`)

func diskSerial(dev string) string {
	base := strings.TrimPrefix(dev, "/dev/")
	out, _ := sh(context.Background(), "lsblk", "-no", "SERIAL", "/dev/"+base)
	serial := strings.TrimSpace(strings.Split(out, "\n")[0])
	if serial == "" {
		out, _ = sh(context.Background(), "udevadm", "info", "--query=property", "--name="+dev)
		for _, ln := range strings.Split(out, "\n") {
			if strings.HasPrefix(ln, "ID_SERIAL_SHORT=") {
				serial = strings.TrimPrefix(ln, "ID_SERIAL_SHORT=")
			}
		}
	}
	return serial
}

func diskMount(dev string) string {
	out, _ := sh(context.Background(), "lsblk", "-no", "MOUNTPOINT", dev)
	return strings.TrimSpace(strings.Split(out, "\n")[0])
}

func diskFSType(dev string) string {
	out, _ := sh(context.Background(), "lsblk", "-no", "FSTYPE", dev)
	return strings.TrimSpace(strings.Split(out, "\n")[0])
}

func (s *Server) storageFormat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Device  string `json:"device"`
		Confirm string `json:"confirm"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	dev := strings.TrimSpace(body.Device)
	if !devRe.MatchString(dev) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "只允许格式化 USB 硬盘的分区"})
		return
	}
	if gadget.ReadStatus("").HostConnected {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "OTG 仍连接主机, 请先拔出电脑/车机数据线再格式化"})
		return
	}
	base := filepath.Base(dev)
	serial := diskSerial(dev)
	expect := serial
	if expect == "" {
		expect = base
	}
	if strings.TrimSpace(body.Confirm) == "" || strings.TrimSpace(body.Confirm) != expect {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "序列号不匹配, 请输入页面显示的序列号"})
		return
	}
	if mount := diskMount(dev); mount != "" {
		if out, err := sh(r.Context(), "umount", dev); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "卸载失败: " + out})
			return
		}
	}
	out, err := sh(r.Context(), "mkfs.ext4", "-F", dev)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "格式化失败: " + tail(out, 200)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已格式化为 ext4"})
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func (s *Server) storageInit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Device  string  `json:"device"`
		Percent float64 `json:"percent"`
		SizeG   float64 `json:"size_g"`
		Confirm string  `json:"confirm"`
		Force   bool    `json:"force"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	dev := strings.TrimSpace(body.Device)
	if !devRe.MatchString(dev) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "只允许初始化 USB 硬盘"})
		return
	}
	base := filepath.Base(dev)
	serial := diskSerial(dev)
	expect := serial
	if expect == "" {
		expect = base
	}
	if strings.TrimSpace(body.Confirm) != expect {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "序列号不匹配, 请输入页面显示的序列号"})
		return
	}
	totalGB := 0
	if out, err := sh(r.Context(), "lsblk", "-b", "-no", "SIZE", dev); err == nil {
		if n, e := strconv.ParseInt(strings.TrimSpace(strings.Split(out, "\n")[0]), 10, 64); e == nil {
			totalGB = int(n / (1 << 30))
		}
	}
	if totalGB <= 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "读不到磁盘容量"})
		return
	}
	virtualGB := int(body.SizeG)
	if virtualGB <= 0 {
		virtualGB = int(float64(totalGB) * body.Percent / 100)
	}
	cacheGB := totalGB - virtualGB
	if virtualGB < 4 || cacheGB < 4 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": fmt.Sprintf("虚拟U盘与缓存区各需 4G 以上 (整块盘 %dG)", totalGB)})
		return
	}
	script := s.rtFile("storage-init.sh")
	if _, err := os.Stat(script); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "未找到 storage-init.sh；请在该设备安装完整 TSL哨兵云 运行时后重试"})
		return
	}
	storageMu.Lock()
	defer storageMu.Unlock()
	if st := readTrim("/tmp/tsf-init.progress"); st != "" {
		if !strings.HasPrefix(st, "100|") {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "初始化正在进行中, 请查看进度条"})
			return
		}
	}
	_ = os.WriteFile("/tmp/tsf-init.progress", []byte("1|开始初始化"), 0o644)
	logf, _ := os.Create("/tmp/tsf-init.log")
	if logf == nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "无法写初始化日志"})
		return
	}
	cmd := exec.Command("sh", script, dev, strconv.Itoa(virtualGB), strconv.Itoa(cacheGB))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		logf.Close()
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	go func() {
		_ = cmd.Wait()
		logf.Close()
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 0 {
			_ = os.WriteFile("/tmp/tsf-init.progress", []byte("100|完成"), 0o644)
		}
	}()
	writeJSON(w, 200, map[string]any{"ok": true, "msg": fmt.Sprintf("已初始化: 虚拟U盘 %dG / 缓存区 %dG, 页面即将刷新", virtualGB, cacheGB)})
}

func (s *Server) storageInitProgress(w http.ResponseWriter, r *http.Request) {
	pct, stage := 0, "等待开始"
	if data, err := os.ReadFile("/tmp/tsf-init.progress"); err == nil {
		raw := strings.TrimSpace(string(data))
		if i := strings.Index(raw, "|"); i > 0 {
			pct, _ = strconv.Atoi(raw[:i])
			stage = raw[i+1:]
		}
	}
	running := pct > 0 && pct < 100
	done := pct >= 100
	ok := done
	msg := ""
	if done && stage != "完成" {
		ok = false
		if data, err := os.ReadFile("/tmp/tsf-init.log"); err == nil {
			msg = tail(string(data), 300)
		}
	}
	writeJSON(w, 200, map[string]any{"running": running, "done": done, "ok": ok, "pct": pct, "stage": stage, "msg": msg})
}

func (s *Server) storageUse(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Device string `json:"device"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	dev := strings.TrimSpace(body.Device)
	if !devRe.MatchString(dev) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "只允许使用 USB 硬盘的分区"})
		return
	}
	if fst := diskFSType(dev); fst != "ext4" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "请先把该分区格式化为 ext4"})
		return
	}
	script := s.rtFile("storage-use.sh")
	if _, err := os.Stat(script); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "未找到 storage-use.sh；请在该设备安装完整 TSL哨兵云 运行时后重试"})
		return
	}
	out, err := sh(r.Context(), "sh", script, dev)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": tail(out, 300)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已切换存储盘, 页面即将刷新"})
}
