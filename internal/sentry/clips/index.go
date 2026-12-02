// Package clips 读取 tesla-live-sync 维护的片段清单，并折成前端要的“分类 → 事件 → 视频”结构。
//
// 索引文件与 Python 版一致：<cache>/index/clips.json {"clips":["SentryClips/<事件>/<文件>.mp4", ...]}
// 原片可能只存在 teslacam.img 里，URL 统一给 /media/...，取流时先查缓存区再回源镜像。
package clips

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/imgsrc"
)

// Cats 与前端顺序一致。
var Cats = []string{"SentryClips", "SavedClips", "RecentClips"}

// CamOrder6 是六路排序：左右分列、前后居中。
var CamOrder6 = []string{"left_pillar", "front", "right_pillar", "left_repeater", "back", "right_repeater"}

// Video 是事件里的一路片段。
type Video struct {
	URL string `json:"url"`
	Cam string `json:"cam"`
	F   string `json:"f"`
}

// Event 是同一个事件目录下的一组片段。
type Event struct {
	Name   string         `json:"name"`
	Videos []Video        `json:"videos"`
	Size   int64          `json:"size"`
	Meta   map[string]any `json:"meta"`
}

// Scanner 缓存索引与事件列表。
type Scanner struct {
	CacheDir string
	IndexDir string
	IMG      func() *imgsrc.Source

	idxMu     sync.Mutex
	idxAt     time.Time
	idx       []string
	evMu      sync.Mutex
	eventsAt  time.Time
	events    map[string][]Event
	eventsSig string
}

// NewScanner 创建扫描器；img 返回 nil 表示镜像暂时不可读。
func NewScanner(cacheDir, indexDir string, img func() *imgsrc.Source) *Scanner {
	return &Scanner{CacheDir: cacheDir, IndexDir: indexDir, IMG: img}
}

type clipsFile struct {
	Clips []string `json:"clips"`
}

// Index 读取 clips.json（3 秒缓存），只保留 mp4 条目。
func (s *Scanner) Index() []string {
	s.idxMu.Lock()
	defer s.idxMu.Unlock()
	if time.Since(s.idxAt) < 3*time.Second && s.idx != nil {
		return s.idx
	}
	var f clipsFile
	if data, err := os.ReadFile(filepath.Join(s.IndexDir, "clips.json")); err == nil {
		_ = json.Unmarshal(data, &f)
	}
	out := make([]string, 0, len(f.Clips))
	for _, x := range f.Clips {
		if strings.HasSuffix(strings.ToLower(x), ".mp4") {
			out = append(out, x)
		}
	}
	s.idx, s.idxAt = out, time.Now()
	return out
}

// Events 返回分类 → 事件列表（60 秒缓存，force 强制重建）。
// 实时预览的"最新一分钟"直接取自这里，缓存不能太长，否则新片段要等好几分钟才出现。
func (s *Scanner) Events(force bool) map[string][]Event {
	s.evMu.Lock()
	defer s.evMu.Unlock()
	if !force && s.events != nil && time.Since(s.eventsAt) < 60*time.Second {
		return s.events
	}
	out := map[string][]Event{}
	clips := s.Index()
	byEvent := map[string][]string{}
	for _, rel := range clips {
		parts := strings.Split(rel, "/")
		// 行车记录 RecentClips 在镜像里是平铺的: RecentClips/<ts>-<cam>.mp4,
		// 按时间戳聚合成"一分钟一个事件", 文件名去掉 ts 前缀后作为片段名。
		if len(parts) == 2 && parts[0] == "RecentClips" && strings.HasSuffix(strings.ToLower(parts[1]), ".mp4") {
			fn := parts[1]
			base := strings.TrimSuffix(fn, filepath.Ext(fn))
			if i := strings.LastIndex(base, "-"); i > 0 {
				ts, cam := base[:i], base[i+1:]
				if cam != "" {
					key := "RecentClips/" + ts
					byEvent[key] = append(byEvent[key], fn)
					continue
				}
			}
			continue
		}
		if len(parts) != 3 || !isCat(parts[0]) || !strings.HasSuffix(strings.ToLower(parts[2]), ".mp4") {
			continue
		}
		key := parts[0] + "/" + parts[1]
		byEvent[key] = append(byEvent[key], parts[2])
	}
	names := make([]string, 0, len(byEvent))
	for k := range byEvent {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, cat := range Cats {
		evs := make([]Event, 0)
		catKeys := make([]string, 0)
		for _, k := range names {
			if strings.HasPrefix(k, cat+"/") {
				catKeys = append(catKeys, k)
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(catKeys)))
		for _, key := range catKeys {
			parts := strings.SplitN(key, "/", 2)
			c, name := parts[0], parts[1]
			items := byEvent[key]
			sort.Strings(items)
			ev := Event{Name: name, Videos: make([]Video, 0, len(items)), Meta: map[string]any{}}
			for _, fn := range items {
				size := s.clipSize(c, name, fn)
				ev.Videos = append(ev.Videos, Video{
					URL: "/media/" + c + "/" + name + "/" + fn,
					Cam: camOf(fn),
					F:   fn,
				})
				ev.Size += size
			}
			ev.Meta = s.eventMeta(c, name)
			evs = append(evs, ev)
		}
		if cat == "RecentClips" {
			evs = s.dropUnfinishedRecent(evs)
		}
		out[cat] = evs
	}
	s.events, s.eventsAt = out, time.Now()
	s.eventsSig = Sig(out)
	return out
}

func (s *Scanner) dropUnfinishedRecent(evs []Event) []Event {
	kept := evs[:0]
	for i, ev := range evs {
		if i < 3 {
			ok := make([]Video, 0, len(ev.Videos))
			for _, v := range ev.Videos {
				rel := "RecentClips/" + ev.Name + "/" + v.F
				if s.hasMoov(rel) {
					ok = append(ok, v)
				}
			}
			if len(ok) == 0 {
				continue
			}
			ev.Videos = ok
		}
		kept = append(kept, ev)
	}
	return kept
}

func (s *Scanner) hasMoov(rel string) bool {
	// 与 Python 的 _src_tail_moov 一致：moov 既可能在文件尾（车机边写边追加），
	// 也可能在文件头（faststart 重排过的缓存片段），两头都要看。
	if path, ok := s.localFile(rel); ok {
		if tail, err := readRange(path, -256*1024); err == nil && strings.Contains(tail, "moov") {
			return true
		}
		if head, err := readRange(path, 0); err == nil {
			return strings.Contains(head, "moov")
		}
		return false
	}
	if img := s.img(); img != nil {
		for _, cand := range candidates(rel) {
			if size, _, ok := img.Stat(cand); ok {
				off := size - 256*1024
				if off < 0 {
					off = 0
				}
				if b, err := img.ReadRange(cand, off, 256*1024); err == nil && strings.Contains(string(b), "moov") {
					return true
				}
				if b, err := img.ReadRange(cand, 0, 256*1024); err == nil && strings.Contains(string(b), "moov") {
					return true
				}
			}
		}
	}
	return false
}

// readRange 读文件头或尾：off 为负表示从尾部倒数 |off| 字节。
func readRange(path string, off int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	n := int64(256 * 1024)
	if off < 0 {
		off = st.Size() + off
		if off < 0 {
			off = 0
		}
	}
	if st.Size()-off < n {
		n = st.Size() - off
	}
	if n <= 0 {
		return "", nil
	}
	buf := make([]byte, n)
	_, err = f.ReadAt(buf, off)
	return string(buf), err
}

// clipSize 先查缓存区，再查镜像；找不到按 0 计。
func (s *Scanner) clipSize(cat, name, fn string) int64 {
	rel := cat + "/" + name + "/" + fn
	if path, ok := s.localFile(rel); ok {
		if st, err := os.Stat(path); err == nil {
			return st.Size()
		}
	}
	if img := s.img(); img != nil {
		for _, cand := range candidates(rel) {
			if size, _, ok := img.Stat(cand); ok {
				return size
			}
		}
	}
	return 0
}

func (s *Scanner) eventMeta(cat, name string) map[string]any {
	meta := map[string]any{}
	path := filepath.Join(s.CacheDir, cat, name, "event.json")
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &meta)
		return meta
	}
	if img := s.img(); img != nil {
		if data, err := img.ReadRange(cat+"/"+name+"/event.json", 0, 65536); err == nil && len(data) > 0 {
			_ = json.Unmarshal(data, &meta)
		}
	}
	return meta
}

func (s *Scanner) localFile(rel string) (string, bool) {
	path := filepath.Join(s.CacheDir, filepath.FromSlash(rel))
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
		return path, true
	}
	return "", false
}

func (s *Scanner) img() *imgsrc.Source {
	if s.IMG == nil {
		return nil
	}
	return s.IMG()
}

func candidates(rel string) []string {
	parts := strings.Split(rel, "/")
	if len(parts) == 3 && parts[0] == "RecentClips" {
		// 行车记录在镜像里可能平铺为 RecentClips/<文件>。
		return []string{rel, parts[0] + "/" + parts[2]}
	}
	return []string{rel}
}

func isCat(c string) bool {
	for _, x := range Cats {
		if x == c {
			return true
		}
	}
	return false
}

func camOf(name string) string {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	if i := strings.LastIndex(base, "-"); i > 0 {
		return base[i+1:]
	}
	return base
}

// Sig 与前端 sigOf 同口径：分类顺序 + 事件名 + 片段数。
func Sig(d map[string][]Event) string {
	var b strings.Builder
	for i, c := range Cats {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(c)
		b.WriteByte(':')
		for j, e := range d[c] {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(e.Name)
			b.WriteByte('/')
			b.WriteString(itoa(len(e.Videos)))
		}
	}
	return b.String()
}

// Digest 给事件列表算短指纹，用于“列表未变化就不必重绘”。
func Digest(d map[string][]Event) string {
	raw, _ := json.Marshal(d)
	sum := sha1.Sum(raw)
	return hex.EncodeToString(sum[:8])
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
