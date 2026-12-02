package gadget

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 用临时目录模拟 configfs，验证 UDC/LUN 的写入路径与解绑换行。
func TestConfigfsWrites(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"configs/c.1", "functions/mass_storage.0/lun.0"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "UDC"), []byte("dummy_udc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "functions/mass_storage.0/lun.0/file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(t.TempDir(), "teslacam.img")
	if err := os.WriteFile(img, []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TSF_GADGET", root)

	g, err := Discover()
	if err != nil || g != root {
		t.Fatalf("Discover=%q,%v", g, err)
	}
	if err := SetLUNFile("", img); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "functions/mass_storage.0/lun.0/file"))
	if strings.TrimSpace(string(b)) != img {
		t.Fatalf("lun file=%q", b)
	}
	if err := EjectLUN(""); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(root, "functions/mass_storage.0/lun.0/file"))
	if string(b) != "\n" {
		t.Fatalf("LUN 弹出必须写换行, got %q", b)
	}
	if err := Unbind(""); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(root, "UDC"))
	if string(b) != "\n" {
		t.Fatalf("解绑必须写换行, got %q", b)
	}
}
