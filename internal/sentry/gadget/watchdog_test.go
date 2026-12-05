package gadget

import (
	"testing"
	"time"
)

func TestWatchdogRebindsOnlyWhenStuck(t *testing.T) {
	state := "configured"
	rebinds := 0
	StateReader = func() string { return state }
	Rebind = func() error { rebinds++; return nil }
	w := &Watchdog{Dir: t.TempDir(), StuckAfter: 15 * time.Second, Cooldown: 30 * time.Second}

	t0 := time.Now()
	// 车机正常读写：完全不碰。
	for i := 0; i < 10; i++ {
		if w.step(t0.Add(time.Duration(i) * 3 * time.Second)) {
			t.Fatal("configured 状态不应重挂")
		}
	}
	if rebinds != 0 {
		t.Fatalf("configured 下重挂了 %d 次", rebinds)
	}

	// 没插车机：也不碰。
	state = "not attached"
	for i := 10; i < 20; i++ {
		if w.step(t0.Add(time.Duration(i) * 3 * time.Second)) {
			t.Fatal("not attached 状态不应重挂")
		}
	}

	// 卡在 addressed：超过 15s 后应重挂一次，之后冷却期内不重复。
	state = "addressed"
	base := t0.Add(60 * time.Second)
	var fired []time.Duration
	for i := 0; i < 20; i++ {
		if w.step(base.Add(time.Duration(i) * 3 * time.Second)) {
			fired = append(fired, time.Duration(i)*3*time.Second)
		}
	}
	if len(fired) == 0 {
		t.Fatal("addressed 卡死时没有重挂")
	}
	if fired[0] < 15*time.Second || fired[0] > 18*time.Second {
		t.Fatalf("首次重挂发生在 %v, 期望 15~18s 之间", fired[0])
	}
	if len(fired) > 1 && fired[1]-fired[0] < 30*time.Second {
		t.Fatalf("冷却不足: %v -> %v", fired[0], fired[1])
	}
	if w.Recoveries() != len(fired) {
		t.Fatalf("Recoveries()=%d 与实测 %d 不符", w.Recoveries(), len(fired))
	}
}
