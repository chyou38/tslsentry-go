package web

// carplay_helper.go 把 CarPlay 证书申请依赖的小工具随二进制一起发布。
//
// 以前这三个文件只在刷机/手工部署时落到盒子上：/usr/local/bin/cp-cert-apply.py、
// /usr/local/bin/cp-duckdns-get.py，以及 DashPlay 自带 acme.sh 的
// /opt/dashplay/acme/dnsapi/dns_duckdns.sh（无 SNI 版）。只更新主程序的盒子
// 因此会出现"证书点了没反应"，CarPlay 面板也缺申请入口。这里用 go:embed 内嵌，
// 启动时和申请前各补一次：缺失或内容不同才写，已一致就跳过。

import (
	"bytes"
	"embed"
	"log"
	"os"
	"path/filepath"
)

//go:embed carplayhelp/cp-cert-apply.py carplayhelp/cp-duckdns-get.py carplayhelp/dns_duckdns.sh
var carplayHelpFS embed.FS

const (
	cpApplyBin    = "/usr/local/bin/cp-cert-apply.py"
	cpDNSGetBin   = "/usr/local/bin/cp-duckdns-get.py"
	cpAcmeDNSDir  = "/opt/dashplay/acme/dnsapi"
	cpAcmeDNSPath = cpAcmeDNSDir + "/dns_duckdns.sh"
)

// installEmbedded 把内嵌文件写到 dst；内容一致则跳过，返回是否真的写了。
func installEmbedded(asset, dst string, mode os.FileMode, backup bool) (bool, error) {
	want, err := carplayHelpFS.ReadFile("carplayhelp/" + asset)
	if err != nil {
		return false, err
	}
	if cur, err := os.ReadFile(dst); err == nil && bytes.Equal(cur, want) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	if backup {
		if _, err := os.Stat(dst); err == nil {
			_ = os.WriteFile(dst+".tsl-bak", mustRead(dst), 0o644)
		}
	}
	tmp := dst + ".tsl-tmp"
	if err := os.WriteFile(tmp, want, mode); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	_ = os.Chmod(dst, mode)
	return true, nil
}

func mustRead(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}

// ensureCarplayHelpers 补齐证书申请组件，返回本次真正写入的文件路径。
func ensureCarplayHelpers() ([]string, error) {
	var done []string
	for _, it := range []struct {
		asset, dst string
		mode       os.FileMode
		backup     bool
	}{
		{"cp-cert-apply.py", cpApplyBin, 0o755, false},
		{"cp-duckdns-get.py", cpDNSGetBin, 0o755, false},
		// 只补 DashPlay 自带的 acme.sh；没装 DashPlay 的盒子不强行造目录。
		{"dns_duckdns.sh", cpAcmeDNSPath, 0o755, true},
	} {
		if it.dst == cpAcmeDNSPath {
			if st, err := os.Stat(cpAcmeDNSDir); err != nil || !st.IsDir() {
				continue
			}
		}
		ok, err := installEmbedded(it.asset, it.dst, it.mode, it.backup)
		if err != nil {
			return done, err
		}
		if ok {
			done = append(done, it.dst)
		}
	}
	return done, nil
}

// carplayHelpersOK 表示证书申请链路的关键组件在位。
func carplayHelpersOK() bool {
	for _, p := range []string{cpApplyBin, cpDNSGetBin} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			return false
		}
	}
	return true
}

func (s *Server) ensureCarplayHelpersAsync() {
	go func() {
		done, err := ensureCarplayHelpers()
		if err != nil {
			log.Printf("carplay helpers: 补齐失败: %v", err)
			return
		}
		if len(done) > 0 {
			log.Printf("carplay helpers: 已补齐 %v", done)
		}
	}()
}
