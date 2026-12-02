package web

// sentrypush.go：哨兵事件 → 飞书自动推送。
//
// 之前 Go 版只有"手动点推送"和"测试消息"两条路径，飞书所以一直不响：
// 六路哨兵录到新事件后没有任何巡检把消息发出去。
// 这里按 UI 承诺的节奏（每 10 秒巡检一轮）扫 SentryClips，只要出现新事件目录
// 就发一条文字告警到飞书（群机器人 webhook 或应用私聊，channel 由 notify.json 决定）。
// 首轮只做基线登记，不把历史事件一次性刷屏。

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const sentryPushInterval = 10 * time.Second

func (s *Server) startSentryPush() {
	go func() {
		statePath := s.rtFile("push-state.json")
		seen := loadPushState(statePath)
		var stateMod time.Time
		time.Sleep(8 * time.Second) // 等索引第一轮建好

		first := true
		for {
			// 状态文件被手工改过就重载, 免得内存里的旧标记把重推吞掉
			if st, err := os.Stat(statePath); err == nil && st.ModTime().After(stateMod) {
				seen = loadPushState(statePath)
				stateMod = st.ModTime()
			}
			s.sentryPushOnce(&seen, &first, statePath)
			time.Sleep(sentryPushInterval)
		}
	}()
}

type pushStateFile struct {
	Seen []string `json:"seen"` // cat/name
	At   int64    `json:"at"`
}

func loadPushState(path string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var st pushStateFile
	if json.Unmarshal(data, &st) == nil {
		for _, k := range st.Seen {
			out[k] = true
		}
	}
	return out
}

func (s *Server) sentryPushOnce(seen *map[string]bool, first *bool, statePath string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("哨兵推送巡检异常: %v", r)
		}
	}()
	if s.Scanner == nil {
		return
	}
	c := s.notifyLoad()
	if v, ok := c["enabled"].(bool); !ok || !v {
		return
	}

	evs := s.Scanner.Events(false)
	sentry := evs["SentryClips"]

	// 只推"已写完 moov 的成品"，写入中的不推（车机还在写会读坏文件）
	names := make([]string, 0, len(sentry))
	for _, ev := range sentry {
		if len(ev.Videos) < 2 {
			continue
		}
		names = append(names, ev.Name)
	}
	sort.Strings(names)

	if *first {
		// 基线：把现有事件全部标为已推送，避免开机刷屏历史
		for _, n := range names {
			(*seen)["SentryClips/"+n] = true
		}
		*first = false
		s.savePushState(statePath, *seen)
		log.Printf("哨兵推送基线登记 %d 条, 之后新事件将自动推飞书", len(names))
		return
	}

	pushed := 0
	for _, n := range names {
		key := "SentryClips/" + n
		if (*seen)[key] {
			continue
		}
		(*seen)[key] = true
		if err := s.feishuSendText(s.sentryPushText(n)); err != nil {
			log.Printf("哨兵推送失败 %s: %v", n, err)
			delete(*seen, key) // 下轮重试
			break
		}
		pushed++
		// 配置 media=thumb 时再补一张首帧缩略图, 飞书里直接能看到画面
		if strVal(c["media"]) == "thumb" && !s.carWriting() {
			if tp, err := s.sentryThumb(n); err == nil {
				if err := s.feishuSendImage(tp); err != nil {
					log.Printf("哨兵缩略图推送失败 %s: %v", n, err)
				}
				os.Remove(tp)
			}
		}
		for _, ev := range sentry {
			if ev.Name == n {
				s.notifySaveLast(true, "哨兵事件 "+n+" 已推送飞书")
				break
		}
		}
	}
	if pushed > 0 {
		s.savePushState(statePath, *seen)
		log.Printf("哨兵事件已推送飞书 %d 条", pushed)
	}
}

func (s *Server) sentryPushText(name string) string {
	c := s.notifyLoad()
	ts := name
	if t, err := time.Parse("2006-01-02_15-04-05", name); err == nil {
		ts = t.Format("2006-01-02 15:04:05")
		}
	var b strings.Builder
	b.WriteString("🚨 TSL哨兵云 · 哨兵告警\n")
	fmt.Fprintf(&b, "时间：%s\n", ts)
	fmt.Fprintf(&b, "事件：%s（六路已录制）\n", name)
	if base := strings.TrimRight(strVal(c["public_url"]), "/"); base != "" {
		fmt.Fprintf(&b, "查看：%s/#sentry\n", base)
	}
	return b.String()
}

func (s *Server) savePushState(path string, seen map[string]bool) {
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// 只留最近 200 条，防止状态文件无限增长
	if len(keys) > 200 {
		keys = keys[len(keys)-200:]
	}
	data, _ := json.MarshalIndent(pushStateFile{Seen: keys, At: time.Now().Unix()}, "", " ")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err == nil {
		_ = os.Rename(tmp, path)
	}
}

// sentryThumb 取事件第一路的首帧做 480 宽缩略图, 供飞书图片消息。
func (s *Server) sentryThumb(name string) (string, error) {
	evs := s.Scanner.Events(false)["SentryClips"]
	var url0 string
	for _, ev := range evs {
		if ev.Name == name && len(ev.Videos) > 0 {
			url0 = ev.Videos[0].URL
			break
		}
	}
	if url0 == "" {
		return "", fmt.Errorf("事件无视频: %s", name)
	}
	p, err := s.materialize(url0)
	if err != nil {
		return "", err
	}
	tf, err := os.CreateTemp("", "tslthumb-*.jpg")
	if err != nil {
		return "", err
	}
	tf.Close()
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", p,
		"-vf", "scale=480:-2", "-frames:v", "1", "-q:v", "3", tf.Name()}
	if err := s.runFFmpeg(args, nil, 0); err != nil {
		os.Remove(tf.Name())
		return "", err
	}
	return tf.Name(), nil
}
