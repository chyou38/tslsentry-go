package web

// network.go：网络状态、WiFi/热点、有线与蓝牙。WiFi/热点全部走 TeslaBox 自带的
// deviceadmin 管理器（teslaboxctl 的同一后端），不直接调用 nmcli/iw/NetworkManager。

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chyou38/tslsentry-go/internal/deviceadmin"
)

func sh(ctx context.Context, name string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func readTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

func ifaceIPv4(name string) []string {
	out := []string{}
	ifaces, _ := net.Interfaces()
	for _, f := range ifaces {
		if f.Name != name {
			continue
		}
		addrs, _ := f.Addrs()
		for _, a := range addrs {
			if ipn, _, err := net.ParseCIDR(a.String()); err == nil && ipn.To4() != nil {
				out = append(out, ipn.String())
			}
		}
	}
	return out
}

func wiredIface() string {
	out, err := sh(context.Background(), "ip", "-j", "route", "show", "default")
	if err == nil {
		re := regexp.MustCompile(`"dev":"([^"]+)"`)
		if m := re.FindStringSubmatch(out); len(m) > 1 {
			return m[1]
		}
	}
	ifaces, _ := net.Interfaces()
	for _, f := range ifaces {
		n := f.Name
		if n == "lo" || strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "veth") ||
			strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "tailscale") || strings.HasPrefix(n, "wlan") ||
			strings.HasPrefix(n, "wlp") || strings.HasPrefix(n, "bnep") {
			continue
		}
		if f.Flags&net.FlagUp != 0 {
			return n
		}
	}
	return ""
}

func defaultGW(iface string) string {
	out, err := sh(context.Background(), "ip", "-j", "route", "show", "default")
	if err != nil {
		return ""
	}
	for _, seg := range strings.Split(out, "}") {
		if strings.Contains(seg, `"dev":"`+iface+`"`) {
			re := regexp.MustCompile(`"gateway":"([^"]+)"`)
			if m := re.FindStringSubmatch(seg); len(m) > 1 {
				return m[1]
			}
		}
	}
	return ""
}

func dnsServers() []string {
	var out []string
	data, _ := os.ReadFile("/etc/resolv.conf")
	for _, ln := range strings.Split(string(data), "\n") {
		f := strings.Fields(ln)
		if len(f) >= 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out
}

func (s *Server) netStatus() map[string]any {
	base := netStatusBasic()
	wired := map[string]any{"present": false}
	if n := wiredIface(); n != "" {
		_, err := os.Stat("/sys/class/net/" + n)
		present := err == nil
		link := readTrim("/sys/class/net/" + n + "/operstate")
		mac := readTrim("/sys/class/net/" + n + "/address")
		ips := ifaceIPv4(n)
		wired = map[string]any{"present": present, "iface": n, "bus": "", "link": link, "mac": mac,
			"ipv4": ips, "dhcp": true, "gw": defaultGW(n), "dns": dnsServers(),
			"cfg_ip": first(ips), "cfg_prefix": "24", "cfg_gw": defaultGW(n), "cfg_dns": dnsServers()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	var wifi map[string]any
	if s.admin != nil {
		if ws, err := s.admin.WiFiStatus(ctx); err == nil {
			ips := []string{}
			if ws.IPAddress != "" {
				ips = append(ips, ws.IPAddress)
			}
			nets := []map[string]any{}
			for _, n := range ws.SavedNetworks {
				nets = append(nets, map[string]any{"ssid": n.SSID, "auto": n.AutoConnect,
					"psk_set": !n.RequiresPassword, "uuid": n.UUID, "active": n.Active})
			}
			link := "down"
			if len(ips) > 0 {
				link = "up"
			}
			wifi = map[string]any{"present": ws.Available, "iface": ws.Interface, "link": link,
				"ipv4": ips, "ssid": ws.CurrentConnection, "saved": savedSSIDs(ws.SavedNetworks),
				"networks": nets, "ap_active": ws.APActive, "concurrent": ws.ConcurrentMode}
		}
		if aps, err := s.admin.APSettings(ctx); err == nil {
			mode := "0"
			if aps.DesiredEnabled {
				mode = "1"
			}
			base["ap"] = map[string]any{"mode": mode, "ssid": aps.SSID, "psk": "", "band": aps.Band,
				"ch_mode": "auto", "ch_manual": aps.Channel, "channel": aps.ActiveChannel,
				"up": aps.Enabled, "clients": 0, "hw_mode": aps.Band, "available": aps.Available,
				"status": aps.StatusMessage, "concurrency": aps.ConcurrencyMode}
		}
	}
	if wifi == nil {
		wifi = map[string]any{"present": false, "networks": []any{}}
	}
	base["wired"] = wired
	base["wifi"] = wifi
	base["roll_pending"] = false
	base["bt"] = btStatus()
	base["usb"] = s.usbNetStatus()
	return base
}

func savedSSIDs(list []deviceadmin.SavedNetwork) []string {
	out := []string{}
	for _, n := range list {
		out = append(out, n.SSID)
	}
	return out
}

func (s *Server) netWired(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode   string   `json:"mode"`
		IP     string   `json:"ip"`
		Prefix string   `json:"prefix"`
		GW     string   `json:"gw"`
		DNS    []string `json:"dns"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	iface := wiredIface()
	if iface == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "未检测到有线网卡"})
		return
	}
	con := "tsf-wired-" + iface
	switch body.Mode {
	case "dhcp":
		if _, err := sh(r.Context(), "nmcli", "connection", "modify", con, "ipv4.method", "auto"); err != nil {
			if _, e2 := sh(r.Context(), "nmcli", "device", "modify", iface, "ipv4.method", "auto"); e2 != nil {
				writeJSON(w, 400, map[string]any{"ok": false, "msg": "DHCP 设置失败: " + err.Error()})
				return
			}
		}
		_, _ = sh(r.Context(), "nmcli", "connection", "up", con)
	case "static":
		pfx, _ := strconv.Atoi(body.Prefix)
		if body.IP == "" || pfx <= 0 || pfx > 32 {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "IP 或前缀无效"})
			return
		}
		args := []string{"connection", "add", "type", "ethernet", "con-name", con, "ifname", iface,
			"ipv4.method", "manual", "ipv4.addresses", fmt.Sprintf("%s/%d", body.IP, pfx)}
		if body.GW != "" {
			args = append(args, "ipv4.gateway", body.GW)
		}
		if len(body.DNS) > 0 {
			args = append(args, "ipv4.dns", strings.Join(body.DNS, ","))
		}
		_, _ = sh(r.Context(), "nmcli", "connection", "delete", con)
		if out, err := sh(r.Context(), "nmcli", args...); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "静态地址设置失败: " + out})
			return
		}
		if out, err := sh(r.Context(), "nmcli", "connection", "up", con); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "启用失败: " + out})
			return
		}
	default:
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数无效"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "有线设置已应用"})
}

func (s *Server) wifiSaved(ssid string) deviceadmin.SavedNetwork {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, err := s.admin.WiFiStatus(ctx)
	if err != nil {
		return deviceadmin.SavedNetwork{}
	}
	for _, n := range st.SavedNetworks {
		if n.SSID == ssid {
			return n
		}
	}
	return deviceadmin.SavedNetwork{}
}

func (s *Server) netWiFi(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID string `json:"ssid"`
		PSK  string `json:"psk"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if body.SSID == "" || len(body.SSID) > 32 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数无效"})
		return
	}
	saved := s.wifiSaved(body.SSID)
	req := deviceadmin.ConnectRequest{SSID: body.SSID, Password: body.PSK}
	if saved.UUID != "" {
		req.UUID, req.SSID, req.Security = saved.UUID, "", saved.Security
	} else {
		req.Security = "wpa"
		if body.PSK == "" {
			req.Security = "open"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := s.admin.Connect(ctx, req); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": deviceErr(err)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "无线连接已应用"})
}

func deviceErr(err error) string {
	if err == nil {
		return ""
	}
	var op *deviceadmin.APOperationError
	if e, ok := err.(*deviceadmin.APOperationError); ok {
		op = e
	}
	if op != nil {
		if op.Suggestion != "" {
			return op.Message + "；" + op.Suggestion
		}
		return op.Message
	}
	return err.Error()
}

func (s *Server) netWiFiSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID string `json:"ssid"`
		PSK  string `json:"psk"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if body.SSID == "" || len(body.SSID) > 32 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数无效"})
		return
	}
	data, _ := json.Marshal(map[string]string{"ssid": body.SSID, "psk": body.PSK})
	f := s.rtFile("wifi-boot.json")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if err := os.WriteFile(f, data, 0o600); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已保存，重启盒子后会自动连接"})
}

// applyBootWiFi 在启动后按官方连接通道应用“重启自动连接”的 WiFi；失败只记录，不影响主服务。
func (s *Server) applyBootWiFi() {
	data, err := os.ReadFile(s.rtFile("wifi-boot.json"))
	if err != nil {
		return
	}
	var v struct {
		SSID string `json:"ssid"`
		PSK  string `json:"psk"`
	}
	if json.Unmarshal(data, &v) != nil || v.SSID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req := deviceadmin.ConnectRequest{SSID: v.SSID, Password: v.PSK, Security: "wpa"}
	if v.PSK == "" {
		req.Security = "open"
	}
	_ = s.admin.Connect(ctx, req)
}

func (s *Server) netWiFiScan(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	aps, err := s.admin.Scan(ctx)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": deviceErr(err), "aps": []any{}})
		return
	}
	out := []map[string]any{}
	for _, a := range aps {
		sec := "开放"
		if a.Security != "" && !strings.EqualFold(a.Security, "open") {
			sec = "WPA"
		}
		out = append(out, map[string]any{"ssid": a.SSID, "signal": a.Signal, "sec": sec,
			"bssid": a.BSSID, "channel": a.Channel, "band": a.Band, "saved": a.Saved, "active": a.Active})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "ok", "aps": out})
}

func (s *Server) netWiFiForget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID string `json:"ssid"`
	}
	_ = readJSONBody(r, &body, 1<<20)
	uuid := body.SSID
	if n := s.wifiSaved(body.SSID); n.UUID != "" {
		uuid = n.UUID
	}
	if uuid == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "请选择要忘记的网络"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.admin.Forget(ctx, uuid); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": deviceErr(err)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "ok"})
}

func (s *Server) netWiFiAuto(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID string `json:"ssid"`
		Auto bool   `json:"auto"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	n := s.wifiSaved(body.SSID)
	if n.UUID == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "只支持已保存的 WiFi"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.admin.SetAutoConnect(ctx, deviceadmin.AutoConnectUpdate{UUID: n.UUID, Enabled: body.Auto}); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": deviceErr(err)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "ok"})
}

func (s *Server) netAP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enable      string `json:"enable"`
		SSID        string `json:"ssid"`
		PSK         string `json:"psk"`
		Band        string `json:"band"`
		ChannelMode string `json:"channel_mode"`
		Channel     int    `json:"channel"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	enable := body.Enable == "1" || strings.EqualFold(body.Enable, "true")
	cur, err := s.admin.APSettings(ctx)
	if err == nil {
		up := deviceadmin.APUpdate{Enabled: enable, SSID: body.SSID, Password: body.PSK,
			Band: body.Band, Channel: body.Channel, AutoConnect: cur.AutoConnect}
		if err := s.admin.UpdateAP(ctx, up); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": deviceErr(err)})
			return
		}
		if err := s.admin.SetAPRuntime(ctx, enable); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": deviceErr(err)})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "msg": "热点设置已应用"})
		return
	}
	writeJSON(w, 400, map[string]any{"ok": false, "msg": deviceErr(err)})
}

func (s *Server) netConfirm(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "无待确认变更"})
}

// /api/net/usb 目前只持久化 RNDIS/ECM 偏好；真实 gadget 切换在实机由 TeslaBox 主服务负责。
func (s *Server) netUSB(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode    string `json:"mode"`
		Enabled bool   `json:"enabled"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if body.Mode != "rndis" && body.Mode != "ecm" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "模式无效"})
		return
	}
	f := s.rtFile("usb-net.json")
	data := fmt.Sprintf(`{"mode":%q,"enabled":%v}`, body.Mode, body.Enabled)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	_ = os.WriteFile(f, []byte(data), 0o644)
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已保存，重启盒子后生效"})
}

func (s *Server) usbNetStatus() map[string]any {
	st := map[string]any{"mode": "rndis", "enabled": true, "current": "", "present": false, "ipv4": []any{}, "carrier": false, "pending": false}
	if data, err := os.ReadFile(s.rtFile("usb-net.json")); err == nil {
		var v map[string]any
		_ = json.Unmarshal(data, &v)
		if m, ok := v["mode"].(string); ok {
			st["mode"] = m
		}
		if e, ok := v["enabled"].(bool); ok {
			st["enabled"] = e
		}
	}
	for _, n := range []string{"usb0", "usb1"} {
		if _, err := os.Stat("/sys/class/net/" + n); err == nil {
			st["present"] = true
			st["current"] = "rndis"
			st["ipv4"] = ifaceIPv4(n)
			st["carrier"] = readTrim("/sys/class/net/"+n+"/carrier") == "1"
			break
		}
	}
	return st
}

// ---------- 蓝牙 ----------

func btctl(args ...string) string {
	out, _ := sh(context.Background(), "bluetoothctl", args...)
	return strings.TrimSpace(out)
}

func btStatus() map[string]any {
	st := map[string]any{"present": false, "powered": false, "discoverable": false,
		"name": "", "devices": []any{}, "pan": btPANState()}
	if _, err := os.Stat("/sys/class/bluetooth/hci0"); err != nil {
		return st
	}
	st["present"] = true
	if out, err := sh(context.Background(), "bluetoothctl", "show"); err == nil {
		for _, ln := range strings.Split(out, "\n") {
			s := strings.TrimSpace(ln)
			if strings.HasPrefix(s, "Powered:") {
				st["powered"] = strings.Contains(s, "yes")
			}
			if strings.HasPrefix(s, "Discoverable:") {
				st["discoverable"] = strings.Contains(s, "yes")
			}
			if strings.HasPrefix(s, "Alias:") {
				st["name"] = strings.TrimSpace(strings.TrimPrefix(s, "Alias:"))
			}
		}
	}
	devs := []map[string]any{}
	for _, ln := range strings.Split(btctl("devices"), "\n") {
		f := strings.SplitN(strings.TrimSpace(ln), " ", 3)
		if len(f) >= 2 && f[0] == "Device" {
			name := f[1]
			if len(f) > 2 {
				name = f[2]
			}
			info := btctl("info", f[1])
			devs = append(devs, map[string]any{"mac": f[1], "name": name,
				"paired": strings.Contains(info, "Paired: yes"), "connected": strings.Contains(info, "Connected: yes")})
		}
	}
	st["devices"] = devs
	return st
}

func btPANState() map[string]any {
	st := map[string]any{"active": false, "iface": "", "ipv4": ""}
	for _, n := range interfaceNames() {
		if strings.HasPrefix(n, "bnep") {
			st["iface"] = n
			ips := ifaceIPv4(n)
			if len(ips) > 0 {
				st["ipv4"], st["active"] = ips[0], true
			}
			break
		}
	}
	return st
}

func interfaceNames() []string {
	ents, _ := os.ReadDir("/sys/class/net")
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

var macRe = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}$`)

func (s *Server) netBT(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Power        bool   `json:"power"`
		Discoverable bool   `json:"discoverable"`
		Name         string `json:"name"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	if body.Power {
		_, _ = sh(r.Context(), "systemctl", "start", "bluetooth.service")
		btctl("power", "on")
		btctl("discoverable", "on", "off")
		if body.Name != "" {
			btctl("system-alias", body.Name[:min(32, len(body.Name))])
		}
	} else {
		btctl("power", "off")
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "蓝牙设置已应用"})
}

func (s *Server) netBTScan(w http.ResponseWriter, r *http.Request) {
	if _, err := os.Stat("/sys/class/bluetooth/hci0"); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "未检测到蓝牙", "devices": []any{}})
		return
	}
	_, _ = sh(r.Context(), "systemctl", "start", "bluetooth.service")
	btctl("power", "on")
	btctl("--timeout", "8", "scan", "on")
	st := btStatus()
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "ok", "devices": st["devices"]})
}

func (s *Server) netBTPair(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MAC string `json:"mac"`
	}
	_ = readJSONBody(r, &body, 1<<20)
	if !macRe.MatchString(body.MAC) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数无效"})
		return
	}
	out := btctl("pair", body.MAC)
	btctl("trust", body.MAC)
	out += btctl("connect", body.MAC)
	info := btctl("info", body.MAC)
	ok := strings.Contains(info, "Connected: yes") || strings.Contains(info, "Paired: yes")
	msg := "配对完成"
	if !ok {
		msg = strings.TrimSpace(out)
		if len(msg) > 160 {
			msg = msg[len(msg)-160:]
		}
	}
	writeJSON(w, 200, map[string]any{"ok": ok, "msg": msg})
}

func (s *Server) netBTRemove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MAC string `json:"mac"`
	}
	_ = readJSONBody(r, &body, 1<<20)
	if !macRe.MatchString(body.MAC) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数无效"})
		return
	}
	btctl("remove", body.MAC)
	_, _ = sh(r.Context(), "nmcli", "connection", "delete", "tsf-bt-pan-"+strings.ReplaceAll(strings.ToLower(body.MAC), ":", ""))
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "ok"})
}

func (s *Server) netBTPAN(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MAC    string `json:"mac"`
		Action string `json:"action"`
	}
	_ = readJSONBody(r, &body, 1<<20)
	if !macRe.MatchString(body.MAC) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数无效"})
		return
	}
	name := "tsf-bt-pan-" + strings.ReplaceAll(strings.ToLower(body.MAC), ":", "")
	if body.Action == "disconnect" {
		_, _ = sh(r.Context(), "nmcli", "connection", "down", name)
		writeJSON(w, 200, map[string]any{"ok": true, "msg": "蓝牙网络已断开"})
		return
	}
	if !strings.Contains(btctl("info", body.MAC), "Paired: yes") {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "请先配对手机"})
		return
	}
	_, _ = sh(r.Context(), "nmcli", "connection", "delete", name)
	if out, err := sh(r.Context(), "nmcli", "connection", "add", "type", "bluetooth", "con-name", name,
		"bt-type", "panu", "bluetooth.bdaddr", body.MAC, "ipv4.method", "auto", "ipv6.method", "ignore",
		"connection.autoconnect", "yes"); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": out})
		return
	}
	if out, err := sh(r.Context(), "nmcli", "--wait", "20", "connection", "up", name); err != nil {
		_, _ = sh(r.Context(), "nmcli", "connection", "delete", name)
		writeJSON(w, 200, map[string]any{"ok": false, "msg": out})
		return
	}
	for i := 0; i < 12; i++ {
		time.Sleep(time.Second)
		if btPANState()["active"] == true {
			break
		}
	}
	st := btPANState()
	writeJSON(w, 200, map[string]any{"ok": true, "msg": fmt.Sprintf("蓝牙网络: %v %v", st["iface"], st["ipv4"])})
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
