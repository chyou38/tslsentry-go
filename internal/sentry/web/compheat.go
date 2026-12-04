package web

// compheat.go：六路全景预合成。
//
// SY910 的 VPU 硬解六路 1448x938 实测只有约 1.0x 实时（h264_rkmpp 硬解+硬编，
// 比 CPU 软解快 5 倍，但仍追不上边转边播）。等用户点开"六路全景/服务端合成"再合成，
// 必然要干等十几秒，边转边播还会中途断流。
// 这里在后台先把最新的片段拼好放进缓存，前端点开直接读文件。
// 约束：车机正在写盘时一律不预合成（车机写盘永远第一优先）。
// 3.2.331：每个事件只预热第一分钟。RecentClips 按分钟聚成事件，旧逻辑每分钟
// 都当"新事件"预热一次，ffmpeg 长期与车机写入抢同一块 USB 盘导致车机超时复位；
// 现在按时间连续性识别行车会话，只在会话开头（与上一分钟间隔 >90s）预热一次，
// 后续分钟一律跳过，点开播放时再按需合成。

import (
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/media"
)

const heatTail = 15 // 与前端 LIVE_TAIL 一致，缓存键才命中

// recentSessionGap：两分钟片段间隔超过该值视为新行车会话（片段一分钟一档，留 30s 余量）。
const recentSessionGap = 90 * time.Second

// parseRecentTS 解析 RecentClips 事件名里的时间戳（2006-01-02_15-04-05）。
func parseRecentTS(name string) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02_15-04-05", name, time.Local)
	return t, err == nil
}

// newRecentSession 判断最新一分钟是否开启了新会话：无上一分钟、或间隔超过阈值。
// 时间倒流（车机对时/文件名异常）不算新会话，避免反复预热。
func newRecentSession(prev, cur time.Time, hasPrev bool) bool {
	if !hasPrev {
		return true
	}
	d := cur.Sub(prev)
	return d > recentSessionGap
}

func (s *Server) startCompositePreheat() {
	go func() {
		time.Sleep(20 * time.Second) // 启动时先让 OTA/索引/网关注册跑完
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		lastKey := ""
		var lastRecent time.Time
		hasRecent := false
		for range ticker.C {
			if s.Comp == nil || s.Scanner == nil {
				continue
			}
			if s.Settings != nil && !s.Settings.Load().CompPreheat {
				continue
			}
			// 车机在线/写盘时绝不抢 VPU/CPU；不能只等最后 30 秒写入窗口。
			if s.carBusy() {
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
				if p.cat == "RecentClips" {
					// 行车记录一分钟一个"事件"：只预热会话第一分钟，后续分钟跳过。
					ts, ok := parseRecentTS(p.name)
					if !ok {
						continue
					}
					fresh := newRecentSession(lastRecent, ts, hasRecent)
					if ts.After(lastRecent) || !hasRecent {
						lastRecent, hasRecent = ts, true
					}
					if !fresh {
						lastKey = key
						continue
					}
				}
				paths := s.resolveLatest(p.cat, p.name)
				if len(paths) < 2 {
					continue
				}
				req := media.CompRequest{Paths: paths, Quality: "480p", Tail: heatTail, Codec: s.videoCodec()}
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

// resolveLatest 返回某事件下全部机位的直读输入（3.2.332：回环 URL 只读镜像，免拷贝）。
func (s *Server) resolveLatest(cat, name string) []string {
	evs := s.Scanner.Events(false)[cat]
	for _, ev := range evs {
		if ev.Name != name {
			continue
		}
		out := make([]string, 0, len(ev.Videos))
		for _, v := range ev.Videos {
			if fp, err := s.mediaInput(v.URL); err == nil {
				out = append(out, fp)
			}
		}
		return out
	}
	return nil
}
