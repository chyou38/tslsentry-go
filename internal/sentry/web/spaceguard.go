package web

import (
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// spaceGuard 数据区低水位守卫：只清理可再生数据（缩略图/派生/合成缓存），
// 作品、快照永不自动删除；车机镜像写入始终最高优先，任何清理都只碰缓存目录。
const (
	spaceGuardInterval  = 5 * time.Minute
	spaceCleanThreshold = 0.90 // 数据区占用达到 90% 开始清理
	spacePurgeMinAge    = 30 * time.Minute
)

func (s *Server) startSpaceGuard() {
	go func() {
		t := time.NewTicker(spaceGuardInterval)
		defer t.Stop()
		for range t.C {
			s.spaceGuardOnce()
		}
	}()
}

// dataAreaRatio 返回数据区（XFS 分区扣除镜像实占）的已用比例与两侧字节数。
func (s *Server) dataAreaRatio() (ratio float64, dataUsed, area int64) {
	used, total := blockUsage(s.Cfg.StorageMnt)
	imgUsed := int64(0)
	if st, err := os.Stat(s.Cfg.ImgPath); err == nil {
		imgUsed = st.Size()
		if stat, ok := st.Sys().(*syscall.Stat_t); ok {
			imgUsed = int64(stat.Blocks) * 512
		}
	}
	area = total - imgUsed
	if area <= 0 || used <= 0 {
		return 0, 0, 0
	}
	dataUsed = used - imgUsed
	if dataUsed < 0 {
		dataUsed = 0
	}
	return float64(dataUsed) / float64(area), dataUsed, area
}

func (s *Server) spaceGuardOnce() {
	ratio, dataUsed, area := s.dataAreaRatio()
	if ratio < spaceCleanThreshold {
		return
	}
	cleaned, freed := s.purgeDerived(spacePurgeMinAge)
	log.Printf("数据区 %.1f%%（%d/%d 字节），自动清理派生数据 %d 项，释放 %d MB",
		ratio*100, dataUsed, area, cleaned, freed>>20)
}

// purgeDerived 删除缩略图与派生缓存中的旧文件，跳过最近仍在使用的文件。
func (s *Server) purgeDerived(minAge time.Duration) (cleaned int, freed int64) {
	dirs := []string{s.Cfg.ThumbDir, s.Cfg.DerivedDir}
	cutoff := time.Now().Add(-minAge)
	for _, root := range dirs {
		if root == "" {
			continue
		}
		filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if info.ModTime().After(cutoff) {
				return nil
			}
			size := info.Size()
			if rmErr := os.Remove(path); rmErr == nil {
				cleaned++
				freed += size
			}
			return nil
		})
	}
	return cleaned, freed
}
