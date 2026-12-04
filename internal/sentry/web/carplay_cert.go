package web

// carplay_cert.go 把 DashPlay 自带的「自己的域名」能力接进 TSL哨兵云 CarPlay 面板。
// 只写 /opt/dashplay/state/ddns.json，让 DashPlay 自己的 own-domain worker
// 用 DuckDNS 更新 A 记录、用 Let's Encrypt DNS-01 签发正式证书；
// 证书仍由 DashPlay 在 viewer_port（18443）上直接提供，不再另开 TLS 端口。

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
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
	cpStateDir       = "/opt/dashplay/state"
	cpDDNSConfigPath = filepath.Join(cpStateDir, "ddns.json")
	cpOwnStatusPath  = filepath.Join(cpStateDir, "own-domain.json")
	cpOwnCertPath    = filepath.Join(cpStateDir, "tls", "own", "fullchain.pem")
	cpLeafSANPath    = filepath.Join(cpStateDir, "tls", "leaf.san.json")
	cpCertApply      = "/usr/local/bin/cp-cert-apply.py"
	reDuckSub        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	reDuckToken      = regexp.MustCompile(`^[A-Za-z0-9-]{16,64}$`)
)

type cpDDNSConfig struct {
	Domain string `json:"domain"`
	Token  string `json:"token"`
	IPv6   bool   `json:"ipv6,omitempty"`
}

type cpOwnStatus struct {
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Reason  string `json:"reason"`
	Record  string `json:"record"`
	Address string `json:"address"`
	Warning string `json:"warning"`
}

func readCpDDNS() cpDDNSConfig {
	var c cpDDNSConfig
	data, err := os.ReadFile(cpDDNSConfigPath)
	if err != nil {
		return c
	}
	_ = json.Unmarshal(data, &c)
	c.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(c.Domain)), ".duckdns.org")
	return c
}

func writeCpDDNS(c cpDDNSConfig) error {
	if err := os.MkdirAll(filepath.Dir(cpDDNSConfigPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cpDDNSConfigPath, append(data, '\n'), 0o600)
}

func readCpOwnStatus() cpOwnStatus {
	var s cpOwnStatus
	data, err := os.ReadFile(cpOwnStatusPath)
	if err != nil {
		return s
	}
	_ = json.Unmarshal(data, &s)
	return s
}

func cpReasonText(reason string) string {
	switch reason {
	case "route":
		return "盒子还没有默认路由（没连上网络）"
	case "dns":
		return "域名解析失败"
	case "timeout":
		return "acme.sh 超时"
	case "busy":
		return "上一轮证书申请还在收尾，稍后继续"
	case "network":
		return "网络中断"
	case "certificate":
		return "证书内容不对"
	}
	if strings.HasPrefix(reason, "curl") && strings.TrimPrefix(reason, "curl") != "" {
		return "连接 Let's Encrypt 失败（" + strings.TrimPrefix(reason, "curl") + "）"
	}
	return "acme.sh 申请没有成功"
}

func cpCertInfo() (issued bool, issuer, expires string, active bool) {
	data, err := os.ReadFile(cpOwnCertPath)
	if err != nil || len(data) == 0 {
		return false, "", "", false
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return false, "", "", false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false, "", "", false
	}
	issuer = ""
	if len(cert.Issuer.Organization) > 0 {
		issuer = cert.Issuer.Organization[0]
	}
	if issuer == "" {
		issuer = cert.Issuer.CommonName
	}
	expires = cert.NotAfter.Format("2006-01-02 15:04")
	if time.Now().After(cert.NotAfter) || time.Now().Before(cert.NotBefore) {
		return false, issuer, expires, false
	}
	// DashPlay 在 leaf.san.json 里记录当前正在使用的 own 证书哈希。
	// 只有这个哈希和 own/fullchain.pem 一致，18443 才已经切换成正式证书。
	active = false
	var san struct {
		Own string `json:"own"`
	}
	if raw, err := os.ReadFile(cpLeafSANPath); err == nil && json.Unmarshal(raw, &san) == nil {
		sum := sha256.Sum256(data)
		active = san.Own == hex.EncodeToString(sum[:])[:16]
	}
	return true, issuer, expires, active
}

func cpDuckSub(raw string) (string, bool) {
	d := strings.TrimSpace(strings.ToLower(raw))
	d = strings.TrimPrefix(d, "https://")
	d = strings.TrimPrefix(d, "http://")
	d = strings.TrimRight(d, "/")
	d = strings.TrimSuffix(d, ".duckdns.org")
	if !reDuckSub.MatchString(d) {
		return "", false
	}
	return d, true
}

func (s *Server) carplayCertStatus(r *http.Request) map[string]any {
	kv, _ := uciRead(dpConfigPath)
	cfg := readCpDDNS()
	if cfg.Domain == "" {
		cfg.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(kv["duckdns_domain"])), ".duckdns.org")
	}
	tokenSet := cfg.Token != "" || kv["duckdns_token"] != ""
	native := readCpOwnStatus()
	issued, issuer, expires, active := cpCertInfo()
	if native.Record == "failed" && issued && active {
		// The certificate is already serving; a stale DuckDNS record report must not
		// make the panel look broken. The A record is separately visible as record_address.
		native.Record = ""
		native.Warning = ""
	}
	port := kv["viewer_port"]
	if port == "" {
		port = "18443"
	}
	domain := ""
	if cfg.Domain != "" {
		domain = cfg.Domain + ".duckdns.org"
	}
	url := ""
	if domain != "" && issued {
		url = "https://" + domain + ":" + port + "/"
	}
	state := "idle"
	msg := ""
	if domain != "" {
		switch {
		case issued && active:
			state = "ok"
			msg = "正式证书已生效，车机打开上面的地址即可。"
		case issued:
			state = "pending_restart"
			msg = "证书已签发，正在重启 CarPlay 切换到正式证书。"
		case native.Phase == "issuing":
			state = "working"
			msg = "正在申请正式证书，通常几分钟。"
		case native.Phase == "renewing":
			state = "working"
			msg = "正在续签正式证书，通常几分钟。"
		case native.Phase == "retry":
			state = "error"
			msg = "正式证书暂未申请到：" + cpReasonText(native.Reason) + "。DashPlay 会自动重试。"
		case native.Phase == "waiting":
			state = "waiting"
			msg = "等待盒子联网：" + cpReasonText(native.Reason) + "。"
		default:
			state = "idle"
			msg = "已保存域名，等待 DashPlay 更新解析并申请证书。"
		}
		if native.Record == "ok" && native.Address != "" {
			msg += " DuckDNS 解析已指向 " + native.Address + "。"
		} else if native.Record == "failed" {
			msg += " DuckDNS 解析更新失败，DashPlay 会继续重试。"
		} else if native.Record == "blocked" {
			msg += " " + native.Warning
		}
	}
	return map[string]any{
		"ok":             true,
		"configured":     domain != "",
		"domain":         domain,
		"token_set":      tokenSet,
		"issued":         issued,
		"active":         active,
		"issuer":         issuer,
		"expires":        expires,
		"url":            url,
		"state":          state,
		"msg":            msg,
		"phase":          native.Phase,
		"record":         native.Record,
		"record_address": native.Address,
		"viewer_port":    port,
		"helper":         carplayHelpersOK(),
	}
}

func (s *Server) carplayCertAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.carplayCertStatus(r))
	case http.MethodPost:
		var in struct {
			Action string `json:"action"`
			Domain string `json:"domain"`
			Token  string `json:"token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
			return
		}
		if in.Action != "issue" {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "不支持的操作"})
			return
		}
		sub, ok := cpDuckSub(in.Domain)
		if !ok {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "域名格式应为 xxx.duckdns.org"})
			return
		}
		kv, _ := uciRead(dpConfigPath)
		cfg := readCpDDNS()
		token := strings.TrimSpace(in.Token)
		if token == "" {
			token = cfg.Token
		}
		if token == "" {
			token = strings.TrimSpace(kv["duckdns_token"])
		}
		if !reDuckToken.MatchString(token) {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "DuckDNS Token 格式不对"})
			return
		}
		if native := readCpOwnStatus(); (native.Phase == "issuing" || native.Phase == "renewing") &&
			cfg.Domain == sub && cfg.Token == token {
			writeJSON(w, 409, map[string]any{"ok": false, "msg": "证书正在申请中，请稍等"})
			return
		}
		if err := writeCpDDNS(cpDDNSConfig{Domain: sub, Token: token, IPv6: cfg.IPv6}); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "msg": "保存证书配置失败: " + err.Error()})
			return
		}
		if err := uciWrite(dpConfigPath, map[string]string{
			"ddns_provider":  "duckdns",
			"duckdns_domain": sub,
			"duckdns_token":  token,
		}); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "msg": "写入 DashPlay 域名配置失败: " + err.Error()})
			return
		}
		_ = os.Chmod(dpConfigPath, 0o600)
		if done, err := ensureCarplayHelpers(); err != nil {
			log.Printf("carplay helpers: 申请前补齐失败: %v", err)
		} else if len(done) > 0 {
			log.Printf("carplay helpers: 申请前补齐 %v", done)
		}
		name := "cp-cert-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		if err := exec.Command("systemd-run", "--no-block", "--collect", "--unit="+name, cpCertApply).Run(); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "msg": "启动证书申请失败: " + err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "msg": "正在申请证书，约 1-3 分钟", "domain": sub + ".duckdns.org"})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
