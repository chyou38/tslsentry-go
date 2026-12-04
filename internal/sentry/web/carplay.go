package web

// carplay.go 把 DashPlay 的设置内置进哨兵云：状态、开关、模式、声音、无线、端口与自动断开。
// 配置直接读写 /etc/config/dashplay（UCI 文本），改完异步重启 dashplay.service，
// 不经过 DashPlay 自己的设置页，也不改动车机写盘链路。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	dpConfigPath  = "/etc/config/dashplay"
	dpPSKPath     = "/etc/dashplay-port/wifi.psk"
	dpIdentityDir = "/opt/dashplay/identity/offline-mfi"
	dpNetStatus   = "/var/run/dashplay/network-status.json"
)

const (
	dpService      = "dashplay"
	dpProxyService = "dashplay-proxy"
)

var (
	reHostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	reWlanIPv4 = regexp.MustCompile(`inet\s+([0-9.]+)`)
	reSSID     = regexp.MustCompile(`SSID:\s*(\S.*)$`)
	reChannel  = regexp.MustCompile(`channel\s+(\d+)`)
)

// uciRead 解析 UCI 文本里的 option 键值；返回键值表和原始行（写回时保序）。
func uciRead(path string) (map[string]string, []string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}, nil
	}
	lines := strings.Split(string(data), "\n")
	kv := map[string]string{}
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if !strings.HasPrefix(t, "option ") {
			continue
		}
		f := strings.Fields(t)
		if len(f) < 3 {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(t, "option "+f[1]))
		v = strings.Trim(v, "'\"")
		kv[f[1]] = v
	}
	return kv, lines
}

func uciQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }

// uciWrite 只改 patch 里的键，其余行原样保留；缺的键补在文件末尾。
func uciWrite(path string, patch map[string]string) error {
	kv, lines := uciRead(path)
	if len(lines) == 0 {
		lines = []string{"config dashplay 'main'"}
	}
	for k, v := range patch {
		kv[k] = v
	}
	done := map[string]bool{}
	out := make([]string, 0, len(lines)+len(patch))
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "option ") {
			f := strings.Fields(t)
			if len(f) >= 2 {
				if v, ok := patch[f[1]]; ok {
					out = append(out, "\toption "+f[1]+" "+uciQuote(v))
					done[f[1]] = true
					continue
				}
			}
		}
		out = append(out, ln)
	}
	// 去掉尾部空行后补缺失键
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	for k, v := range patch {
		if !done[k] {
			out = append(out, "\toption "+k+" "+uciQuote(v))
		}
	}
	return os.WriteFile(path, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func dpFileOK(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func dpWlanInfo() (ip, ssid string, channel int) {
	if out, err := sh(context.Background(), "ip", "-4", "-o", "addr", "show", "wlan0"); err == nil {
		if m := reWlanIPv4.FindStringSubmatch(out); len(m) == 2 {
			ip = m[1]
		}
	}
	if out, err := sh(context.Background(), "iw", "dev", "wlan0", "link"); err == nil {
		for _, ln := range strings.Split(out, "\n") {
			t := strings.TrimSpace(ln)
			if m := reSSID.FindStringSubmatch(t); len(m) == 2 {
				ssid = m[1]
			}
			if m := reChannel.FindStringSubmatch(t); len(m) == 2 {
				if n, e := strconv.Atoi(m[1]); e == nil {
					channel = n
				}
			}
		}
	}
	return
}

func dpWarning() string {
	data, err := os.ReadFile(dpNetStatus)
	if err != nil {
		return ""
	}
	var v struct {
		Warning string `json:"warning"`
	}
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	return strings.TrimSpace(v.Warning)
}

func (s *Server) carplayStatus(r *http.Request) map[string]any {
	kv, _ := uciRead(dpConfigPath)
	active, _ := sh(r.Context(), "systemctl", "is-active", dpService)
	enabledSvc, _ := sh(r.Context(), "systemctl", "is-enabled", dpService)
	ip, ssid, ch := dpWlanInfo()
	cert := dpFileOK(filepath.Join(dpIdentityDir, "certificate.p7b")) &&
		dpFileOK(filepath.Join(dpIdentityDir, "identity.pk8"))
	idle, _ := strconv.Atoi(kv["idle_release"])
	viewer := kv["viewer_port"]
	if viewer == "" {
		viewer = "18443"
	}
	return map[string]any{
		"ok":            true,
		"active":        active,
		"running":       active == "active",
		"autostart":     enabledSvc == "enabled",
		"enabled":       kv["enabled"] == "1",
		"cert":          cert,
		"ip":            ip,
		"ssid":          ssid,
		"channel":       ch,
		"psk_set":       dpFileOK(dpPSKPath),
		"name":          kv["name"],
		"viewer_port":   viewer,
		"settings_port": kv["settings_port"],
		"idle_release":  idle,
		"tesla_mode":    kv["tesla_mode"] == "1",
		"shared_lan":    kv["shared_lan"] == "1",
		"audio_route":   kv["audio_route_navigation"],
		"update_check":  kv["update_check"] == "1",
		"warning":       dpWarning(),
	}
}

func dpRestartAsync() {
	name := "cp-restart-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	_ = exec.Command("systemd-run", "--no-block", "--collect", "--unit="+name,
		"systemctl", "restart", dpService).Run()
}

func (s *Server) carplayAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.carplayStatus(r))
	case http.MethodPost:
		var in struct {
			Action    string  `json:"action"`
			Name      *string `json:"name"`
			Viewer    *int    `json:"viewer_port"`
			Idle      *int    `json:"idle_release"`
			Audio     *string `json:"audio_route"`
			Tesla     *bool   `json:"tesla_mode"`
			SharedLAN *bool   `json:"shared_lan"`
			UpdateChk *bool   `json:"update_check"`
			WiFiPSK   string  `json:"wifi_psk"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
			return
		}
		switch in.Action {
		case "power_on":
			if err := uciWrite(dpConfigPath, map[string]string{"enabled": "1"}); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "msg": "写配置失败: " + err.Error()})
				return
			}
			_ = exec.Command("systemctl", "enable", dpService).Run()
			_ = exec.Command("systemd-run", "--no-block", "--collect",
				"--unit=cp-start-"+strconv.FormatInt(time.Now().UnixNano(), 36),
				"systemctl", "start", dpService).Run()
			writeJSON(w, 200, map[string]any{"ok": true, "msg": "正在启动 CarPlay"})
			return
		case "power_off":
			if err := uciWrite(dpConfigPath, map[string]string{"enabled": "0"}); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "msg": "写配置失败: " + err.Error()})
				return
			}
			_ = exec.Command("systemctl", "disable", dpService).Run()
			_ = exec.Command("systemctl", "stop", dpService).Run()
			writeJSON(w, 200, map[string]any{"ok": true, "msg": "CarPlay 已关闭"})
			return
		case "restart":
			dpRestartAsync()
			writeJSON(w, 200, map[string]any{"ok": true, "msg": "正在重启 CarPlay"})
			return
		}

		kv, _ := uciRead(dpConfigPath)
		patch := map[string]string{}
		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if !reHostname.MatchString(name) {
				writeJSON(w, 400, map[string]any{"ok": false, "msg": "地址名只能是字母、数字、点或横线"})
				return
			}
			patch["name"] = name
		}
		if in.Viewer != nil {
			port := *in.Viewer
			settingsPort, _ := strconv.Atoi(kv["settings_port"])
			if port < 1024 || port > 65535 || port == 80 || port == 443 || port == 7000 || port == settingsPort {
				writeJSON(w, 400, map[string]any{"ok": false, "msg": "画面端口需在 1024-65535，且不能和设置页端口/80/443/7000 相同"})
				return
			}
			patch["viewer_port"] = strconv.Itoa(port)
		}
		if in.Idle != nil {
			if *in.Idle < 0 || *in.Idle > 86400 {
				writeJSON(w, 400, map[string]any{"ok": false, "msg": "自动断开时间需在 0-86400 秒"})
				return
			}
			patch["idle_release"] = strconv.Itoa(*in.Idle)
		}
		if in.Audio != nil {
			if *in.Audio != "carplay" && *in.Audio != "bluetooth" {
				writeJSON(w, 400, map[string]any{"ok": false, "msg": "声音输出参数不对"})
				return
			}
			patch["audio_route_navigation"] = *in.Audio
		}
		if in.Tesla != nil {
			if *in.Tesla {
				patch["tesla_mode"] = "1"
				patch["shared_lan"] = "0"
			} else {
				patch["tesla_mode"] = "0"
			}
		}
		if in.SharedLAN != nil && !(in.Tesla != nil && *in.Tesla) {
			if *in.SharedLAN {
				patch["shared_lan"] = "1"
			} else {
				patch["shared_lan"] = "0"
			}
		}
		if in.UpdateChk != nil {
			if *in.UpdateChk {
				patch["update_check"] = "1"
			} else {
				patch["update_check"] = "0"
			}
		}
		if psk := strings.TrimSpace(in.WiFiPSK); psk != "" {
			if len(psk) < 8 || len(psk) > 63 {
				writeJSON(w, 400, map[string]any{"ok": false, "msg": "WiFi 密码需 8-63 位"})
				return
			}
			if err := os.MkdirAll(filepath.Dir(dpPSKPath), 0o755); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "msg": "创建目录失败: " + err.Error()})
				return
			}
			if err := os.WriteFile(dpPSKPath, []byte(psk+"\n"), 0o600); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "msg": "保存 WiFi 密码失败: " + err.Error()})
				return
			}
		}
		if len(patch) > 0 {
			if err := uciWrite(dpConfigPath, patch); err != nil {
				writeJSON(w, 500, map[string]any{"ok": false, "msg": "写配置失败: " + err.Error()})
				return
			}
		}
		if len(patch) > 0 || in.WiFiPSK != "" {
			dpRestartAsync()
			writeJSON(w, 200, map[string]any{"ok": true, "msg": "已保存，CarPlay 正在重启"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "msg": "没有修改"})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
