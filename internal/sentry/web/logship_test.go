package web

import "testing"

func TestLogShipDequeueOnSuccess(t *testing.T) {
	ls := &logShip{subs: map[chan string]struct{}{}}
	for i := 0; i < 5; i++ {
		ls.append("line")
	}
	ls.ok(2)
	ls.mu.Lock()
	q, p := len(ls.pend), ls.pushed
	pushing := ls.pushing
	ls.mu.Unlock()
	if q != 3 || p != 2 || pushing {
		t.Fatalf("want queued=3 pushed=2 pushing=false, got queued=%d pushed=%d pushing=%v", q, p, pushing)
	}
}

func TestLogShipQueueCap(t *testing.T) {
	ls := &logShip{subs: map[chan string]struct{}{}}
	for i := 0; i < logPendMax+50; i++ {
		ls.append("x")
	}
	ls.mu.Lock()
	q, d, r := len(ls.pend), ls.dropped, len(ls.ring)
	ls.mu.Unlock()
	if q != logPendMax || d != 50 || r != logRingMax {
		t.Fatalf("want q=%d d=50 r=%d, got q=%d d=%d r=%d", logPendMax, logRingMax, q, d, r)
	}
}
