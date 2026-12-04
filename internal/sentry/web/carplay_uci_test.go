package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUCIWritePreservesOtherKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dashplay")
	os.WriteFile(p, []byte("config dashplay 'main'\n\toption enabled '1'\n\toption name 'old.lan'\n"), 0o644)
	if err := uciWrite(p, map[string]string{"name": "new.lan", "idle_release": "60"}); err != nil {
		t.Fatal(err)
	}
	kv, _ := uciRead(p)
	if kv["name"] != "new.lan" || kv["idle_release"] != "60" || kv["enabled"] != "1" {
		t.Fatalf("bad result: %#v", kv)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "config dashplay 'main'") || strings.Count(string(b), "option name") != 1 {
		t.Fatalf("structure broken:\n%s", b)
	}
}

func TestCarplayStatusParsesConfig(t *testing.T) {
	oldC, oldI, oldP, oldN := dpConfigPath, dpIdentityDir, dpPSKPath, dpNetStatus
	defer func() { dpConfigPath, dpIdentityDir, dpPSKPath, dpNetStatus = oldC, oldI, oldP, oldN }()
	tmp := t.TempDir()
	dpConfigPath = filepath.Join(tmp, "dashplay")
	os.WriteFile(dpConfigPath, []byte("config dashplay 'main'\n\toption enabled '1'\n\toption name 'dashplay.lan'\n\toption viewer_port '18443'\n\toption idle_release '300'\n\toption tesla_mode '1'\n\toption audio_route_navigation 'carplay'\n"), 0o644)
	dpIdentityDir = filepath.Join(tmp, "id")
	os.MkdirAll(dpIdentityDir, 0o755)
	os.WriteFile(filepath.Join(dpIdentityDir, "certificate.p7b"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dpIdentityDir, "identity.pk8"), []byte("y"), 0o600)
	dpPSKPath = filepath.Join(tmp, "psk")
	os.WriteFile(dpPSKPath, []byte("12345678\n"), 0o600)
	dpNetStatus = filepath.Join(tmp, "net.json")
	os.WriteFile(dpNetStatus, []byte(`{"warning":"缺证书"}`), 0o644)
	st := (&Server{}).carplayStatus(httptest.NewRequest("GET", "/api/carplay", nil))
	if st["cert"] != true || st["name"] != "dashplay.lan" || st["viewer_port"] != "18443" ||
		st["idle_release"] != 300 || st["tesla_mode"] != true || st["audio_route"] != "carplay" ||
		st["psk_set"] != true || st["warning"] != "缺证书" {
		t.Fatalf("bad status: %#v", st)
	}
}
