package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// USB 网络（RNDIS/ECM 直连电脑）开关。
// 模式文件 /etc/usb-gadget-mode.conf 由板级 usbgadget.sh 消费：
// USB_NET_ENABLE=1 时复合设备带网卡+串口+U盘；=0 时纯U盘。
const usbNetModeFile = "/etc/usb-gadget-mode.conf"

func usbNetConf() (mode string, enabled bool) {
	mode, enabled = "rndis", false
	data, err := os.ReadFile(usbNetModeFile)
	if err != nil {
		return
	}
	for _, ln := range strings.Split(string(data), "\n") {
		ln = strings.TrimSpace(ln)
		if v, ok := strings.CutPrefix(ln, "USB_NET_MODE="); ok {
			if v == "ecm" || v == "rndis" {
				mode = v
			}
		}
		if v, ok := strings.CutPrefix(ln, "USB_NET_ENABLE="); ok {
			switch v {
			case "0", "off", "false", "no":
			default:
				enabled = true
			}
		}
	}
	return
}

func usbNetStatus() map[string]any {
	mode, enabled := usbNetConf()
	out := map[string]any{"ok": true, "enabled": enabled, "mode": mode,
		"active": false, "iface": "usb0", "ipv4": "", "up": false}
	// 运行态：gadget 里是否真的挂了网卡功能
	for _, fn := range []string{"rndis.usb0", "ecm.usb0"} {
		if _, err := os.Stat("/sys/kernel/config/usb_gadget/sy910/configs/c.1/" + fn); err == nil {
			out["active"] = true
			out["active_fn"] = strings.TrimSuffix(fn, ".usb0")
		}
	}
	if ifc, err := net.InterfaceByName("usb0"); err == nil {
		out["up"] = ifc.Flags&net.FlagUp != 0
		if addrs, e := ifc.Addrs(); e == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
					out["ipv4"] = ipn.String()
				}
			}
		}
	}
	// carrier=1 表示电脑侧已接入（对端网卡链路起来了）
	if b, err := os.ReadFile("/sys/class/net/usb0/carrier"); err == nil {
		out["carrier"] = strings.TrimSpace(string(b)) == "1"
	}
	return out
}

func (s *Server) usbNetGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, usbNetStatus())
}

// usbNetSet 切换 USB 网络开关与网卡模式。车机写入优先：镜像 30s 内有写入直接拒绝。
// mode 沿用老 Python 版口径：rndis=Windows 免驱，ecm=Linux/macOS 免驱。
func (s *Server) usbNetSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enable *bool  `json:"enable"`
		Mode   string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enable == nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "缺少 enable 参数"})
		return
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode != "" && mode != "rndis" && mode != "ecm" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "mode 只能是 rndis(Windows) 或 ecm(Linux/macOS)"})
		return
	}
	if s.carWriting() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok": false, "msg": "车机正在写 U 盘，已拒绝切换；请等写入结束再试", "car_writing": true,
		})
		return
	}
	if s.maint != nil {
		release, err := s.maint.AcquireGadgetStart(r.Context())
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "msg": "存储维护进行中，暂不能切换 USB 网络: " + err.Error()})
			return
		}
		defer release()
	}
	cur, _ := usbNetConf()
	if mode == "" {
		mode = cur
	}
	en := "0"
	if *body.Enable {
		en = "1"
	}
	conf := fmt.Sprintf("USB_NET_MODE=%s\nUSB_NET_ENABLE=%s\n", mode, en)
	if err := os.WriteFile(usbNetModeFile, []byte(conf), 0o644); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "写模式文件失败: " + err.Error()})
		return
	}
	script := "/opt/tesla-sentry/usbgadget.sh"
	if _, err := os.Stat(script); err != nil {
		script = "/usr/local/sbin/usbgadget.sh"
	}
	out, err := runScriptTimeout(script, 40*time.Second)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "重建 USB 设备失败: " + err.Error() + " " + out})
		return
	}
	if *body.Enable {
		// DHCP 服务给电脑侧发 10.10.10.x；没装该服务也不影响静态地址访问。
		_ = exec.Command("systemctl", "start", "usb0-dhcpd").Run()
	} else {
		_ = exec.Command("systemctl", "stop", "usb0-dhcpd").Run()
		// 纯U盘模式脚本不绑定 UDC，由 Go 版 gadget 脚本挂镜像后一次绑定。
		if _, err := runScriptTimeout("/opt/tesla-sentry-go/tslsentryd-gadget.sh", 130*time.Second); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "msg": "已关闭网络，但恢复U盘绑定失败: " + err.Error()})
			return
		}
	}
	st := usbNetStatus()
	st["msg"] = "已切换，电脑/车机侧 USB 会重新枚举一次"
	writeJSON(w, 200, st)
}

func runScriptTimeout(path string, d time.Duration) (string, error) {
	cmd := exec.Command("/bin/sh", path)
	done := make(chan struct{})
	var out []byte
	var err error
	go func() {
		out, err = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return string(out), fmt.Errorf("脚本超时(%s)", d)
	}
	return string(out), err
}
