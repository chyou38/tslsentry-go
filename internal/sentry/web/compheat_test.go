package web

import (
	"testing"
	"time"
)

func TestParseRecentTS(t *testing.T) {
	ts, ok := parseRecentTS("2026-12-03_20-41-05")
	if !ok || ts.Hour() != 20 || ts.Minute() != 41 {
		t.Fatalf("解析失败: %v %v", ts, ok)
	}
	if _, ok := parseRecentTS("SentryClips-事件"); ok {
		t.Fatal("非法时间戳不应解析成功")
	}
}

func TestNewRecentSession(t *testing.T) {
	base := time.Date(2026, 12, 3, 20, 41, 5, 0, time.Local)
	cases := []struct {
		name    string
		prev    time.Time
		cur     time.Time
		hasPrev bool
		want    bool
	}{
		{"启动后第一分钟", time.Time{}, base, false, true},
		{"连续下一分钟不预热", base, base.Add(60 * time.Second), true, false},
		{"连续 90s 边界不预热", base, base.Add(90 * time.Second), true, false},
		{"断档后新会话要预热", base, base.Add(91 * time.Second), true, true},
		{"停车一小时后新会话", base, base.Add(time.Hour), true, true},
		{"时间倒流不预热", base, base.Add(-5 * time.Minute), true, false},
	}
	for _, c := range cases {
		if got := newRecentSession(c.prev, c.cur, c.hasPrev); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
