package web

// compheat.go：六路全景预合成。
//
// SY910 的 VPU 硬解六路 1448x938 实测只有约 1.0x 实时（h264_rkmpp 硬解+硬编，
// 比 CPU 软解快 5 倍，但仍追不上边转边播）。等用户点开"六路全景/服务端合成"再合成，
// 必然要干等十几秒，边转边播还会中途断流。
// 这里在后台先把最新的片段拼好放进缓存，前端点开直接读文件。
// 约束：车机正在写盘时一律不预合成（车机写盘永远第一优先）。

import (
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/media"
)

const heatTail = 15 // 与前端 LIVE_TAIL 一致，缓存键才命中

func (s *Server) startCompositePreheat() {
	go func() {
		time.Sleep(20 * time.Second) // 启动时先让 OTA/索引/网关注册跑完
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		lastKey := ""
		for range ticker.C {
			if s.Comp == nil || s.Scanner == nil {
				continue
			}
			if s.Settings != nil && !s.Settings.Load().CompPreheat {
				continue
			}
			// 车机写盘时绝不抢 VPU/CPU
			if s.carWriting() {
				continue
			}
			// 外层低水位时不再预合成：腾空间比预合成优先级高。
			if s.spaceLevel() >= 1 {
				continue
			}
			evs := s.Scanner.Events(false)
			var pick []*clipsEventRef
			for _, cat := range []string{"RecentClips", "SentryClips"} {
				if list := evs[cat]; len(list) > 0 && len(list[0].Videos) >= 2 {
					pick = append(pick, &clipsEventRef{cat: cat, name: list[0].Name, n: len(list[0].Videos)})
				}
			}
			for _, p := range pick {
				key := p.cat + "/" + p.name
				if key == lastKey {
					continue
				}
				paths := s.resolveLatest(p.cat, p.name)
				if len(paths) < 2 {
					continue
				}
				req := media.CompRequest{Paths: paths, Quality: "480p", Tail: heatTail}
				if s.Comp.Preheat(req) {
					lastKey = key
				}
			}
		}
	}()
}

type clipsEventRef struct {
	cat  string
	name string
	n    int
}

// resolveLatest 把某个事件下的全部机位落到 stage 本地文件（预合成要读普通文件）。
func (s *Server) resolveLatest(cat, name string) []string {
	evs := s.Scanner.Events(false)[cat]
	for _, ev := range evs {
		if ev.Name != name {
			continue
		}
		out := make([]string, 0, len(ev.Videos))
		for _, v := range ev.Videos {
			if fp, err := s.materialize(v.URL); err == nil {
				out = append(out, fp)
			}
		}
		return out
	}
	return nil
}
