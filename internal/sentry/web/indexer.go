package web

// indexer.go：不依赖 Python live-sync，直接从 teslacam.img 只读解析
// TeslaCam 目录，周期性生成 cache/index/clips.json，供现有 clips.Scanner 使用。
// 镜像仍由车机独占写；这里只按 exFAT 结构做 ReadAt，不挂载、不写盘。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type clipsIndexFile struct {
	Clips []string `json:"clips"`
}

// startIndexer 启动后台索引器；首次立即构建，之后每 20 秒刷新一次。
func (s *Server) startIndexer() {
	go func() {
		s.buildClipsIndex()
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			s.buildClipsIndex()
		}
	}()
}

func (s *Server) buildClipsIndex() {
	src := s.imgSrc()
	if src == nil {
		return
	}
	seen := map[string]bool{}
	clips := []string{}
	add := func(rel string) {
		rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
		if rel == "" || seen[strings.ToLower(rel)] {
			return
		}
		if !strings.HasSuffix(strings.ToLower(rel), ".mp4") {
			return
		}
		seen[strings.ToLower(rel)] = true
		clips = append(clips, rel)
	}

	// 事件分类：SentryClips/<事件>/<文件>.mp4，SavedClips 同理。
	for _, cat := range []string{"SentryClips", "SavedClips"} {
		for _, ev := range src.List(cat) {
			for _, fn := range src.List(cat + "/" + ev) {
				add(cat + "/" + ev + "/" + fn)
			}
		}
	}

	// RecentClips 既可能是平铺文件，也可能是事件目录；两种都兼容。
	for _, name := range src.List("RecentClips") {
		if strings.HasSuffix(strings.ToLower(name), ".mp4") {
			add("RecentClips/" + name)
			continue
		}
		for _, fn := range src.List("RecentClips/" + name) {
			add("RecentClips/" + name + "/" + fn)
		}
	}

	sort.Strings(clips)
	data, err := json.Marshal(clipsIndexFile{Clips: clips})
	if err != nil {
		return
	}
	indexDir := s.Cfg.IndexDir
	if indexDir == "" {
		indexDir = filepath.Join(s.Cfg.CacheDir, "index")
	}
	if err := os.MkdirAll(indexDir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(indexDir, ".clips-*.json")
	if err != nil {
		return
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(name, filepath.Join(indexDir, "clips.json"))
}
