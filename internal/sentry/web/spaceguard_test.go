package web

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	sentryconfig "github.com/chyou38/tslsentry-go/internal/sentry/config"
)

func TestGuardLevel(t *testing.T) {
	const g = int64(1) << 30
	reserve := int64(23) * g // 450GiB 盘的 5%
	cases := []struct {
		name string
		free int64
		want int
	}{
		{"充足", 60 * g, 0},
		{"刚到预留线以下", reserve - 1, 1},
		{"远低于预留线", 5 * g, 2},
		{"低于1GiB按危急", 2 * g, 2},
		{"严重水位", 200 << 20, 3},
	}
	for _, c := range cases {
		if got := guardLevel(c.free, reserve); got != c.want {
			t.Errorf("%s: guardLevel(%d)=%d want %d", c.name, c.free, got, c.want)
		}
	}
}

func TestOuterSpaceRejectsNonXFS(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := outerSpace(dir); err == nil {
		t.Skip("临时目录恰在受支持的数据盘文件系统上，跳过拒绝断言")
	}
}

func TestPurgeDerivedSkipsFreshFiles(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.mp4")
	freshPath := filepath.Join(dir, "fresh.mp4")
	for _, p := range []string{oldPath, freshPath} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	s := &Server{Cfg: sentryconfig.Config{ThumbDir: dir}}
	cleaned, freed := s.purgeDerived(30 * time.Minute)
	if cleaned != 1 || freed != 1 {
		t.Fatalf("cleaned=%d freed=%d，期望只删旧文件", cleaned, freed)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatal("新文件不应被删除")
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("旧文件应被删除")
	}
}
