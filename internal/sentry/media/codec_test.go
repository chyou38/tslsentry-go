package media

import (
	"strings"
	"testing"
)

// 全局编码开关：H.265 必须走 hevc_rkmpp 且带 hvc1 标记，H.264 保持 h264_rkmpp。
func TestBuildArgsCodecSwitch(t *testing.T) {
	c := &Composite{CellWidth: 480, VPUFFmpeg: "/bin/true"}
	c.hwOnce.Do(func() {})
	c.hwOK = true

	hevc, err := c.buildArgs(&compJob{paths: []string{"a.mp4"}, qv: "480p", codec: "hevc"})
	if err != nil {
		t.Fatalf("hevc buildArgs: %v", err)
	}
	s := strings.Join(hevc, " ")
	if !strings.Contains(s, "hevc_rkmpp") || !strings.Contains(s, "-tag:v hvc1") {
		t.Fatalf("hevc 未使用 hevc_rkmpp/hvc1: %s", s)
	}

	h264, err := c.buildArgs(&compJob{paths: []string{"a.mp4"}, qv: "480p", codec: "h264"})
	if err != nil {
		t.Fatalf("h264 buildArgs: %v", err)
	}
	s2 := strings.Join(h264, " ")
	if !strings.Contains(s2, "h264_rkmpp") || strings.Contains(s2, "hevc_rkmpp") {
		t.Fatalf("h264 编码器不对: %s", s2)
	}
}

// 两种编码的缓存键必须隔离，切换后不会误读旧缓存。
func TestCacheKeyCodecIsolation(t *testing.T) {
	c := &Composite{}
	a := c.CacheKey(CompRequest{Paths: []string{"x"}, Quality: "480p", Codec: "h264"})
	b := c.CacheKey(CompRequest{Paths: []string{"x"}, Quality: "480p", Codec: "hevc"})
	if a == b {
		t.Fatal("h264 与 hevc 缓存键相同，切换编码会命中错误缓存")
	}
}
