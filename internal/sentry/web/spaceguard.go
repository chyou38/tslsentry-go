package web

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// spaceGuard 外层数据区（承载车机镜像的 XFS）低水位守卫。
//
// 与旧版的差别：
//  1. 采样周期 5 分钟 → 1 秒。盘满到写速崩盘只要几十秒，分钟级根本来不及。
//  2. 判定对象换成「整块外层 XFS 的剩余字节」，而不是「扣除镜像后的数据区比例」。
//     旧口径下镜像涨进空洞、缓存涨到几十 G 时比例仍可能低于 90%，护栏因此从不触发。
//  3. 只接受 XFS 采样：路径掉到别的挂载点（系统盘）时一律视为失败并 blocked，
//     绝不用替代文件系统的余量做决策，也不按 0 触发动作。
//
// 清理只碰可再生缓存：缩略图、派生、资源、浏览池合成、台阶缓存。作品、快照、原始录像永不自动删除。
// 车机写盘始终最高优先：这里没有任何触碰镜像、Gadget 或重启的动作。
const (
	spaceGuardInterval = time.Second

	xfsMagic = 0x58465342 // 'XFSB'

	spaceReserveMinBytes = int64(8) << 30 // 预留线下限 8GiB
	spaceReservePct      = int64(5)       // 预留线 = max(8GiB, 外层总量 5%)

	spaceCriticalBytes = int64(256) << 20 // 严重水位
	spaceIncidentBytes = int64(16) << 20  // 事故水位，仅告警不重启

	spaceLevel1Age = 30 * time.Minute // 低水位：清 30 分钟前的派生缓存
	spaceLevel2Age = 5 * time.Minute  // 危急水位：清 5 分钟前的派生缓存
	spaceLevel1Gap = 30 * time.Second // 同一档位的清理间隔
	spaceLevel2Gap = 10 * time.Second
)

type spaceGuardState struct {
	blocked      bool
	readFailed   bool
	lastClean    time.Time
	lastLevel    int
	lastLogLevel int
}

func (s *Server) startSpaceGuard() {
	go func() {
		t := time.NewTicker(spaceGuardInterval)
		defer t.Stop()
		for range t.C {
			s.spaceGuardOnce()
		}
	}()
}

var errNotXFS = errors.New("数据区不在 XFS 上，拒绝用替代文件系统余量做决策")

// outerSpace 返回外层 XFS 的空闲/总量；非 XFS 或读取失败返回 error。
func outerSpace(path string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if statErr := syscall.Statfs(path, &st); statErr != nil {
		return 0, 0, statErr
	}
	if st.Type != xfsMagic {
		return 0, 0, errNotXFS
	}
	bs := int64(st.Bsize)
	return int64(st.Bavail) * bs, int64(st.Blocks) * bs, nil
}

func (s *Server) spaceGuardOnce() {
	free, total, err := outerSpace(s.Cfg.StorageMnt)
	if err != nil {
		s.spaceGuard.readFailed = true
		s.spaceGuard.blocked = true
		s.spaceGuard.lastLevel = 0
		if s.spaceGuard.lastLogLevel != -1 {
			log.Printf("空间护栏：无法确认外层剩余空间（%v），暂停可再生数据清理，不按 0 容量或旧值动作", err)
			s.spaceGuard.lastLogLevel = -1
		}
		return
	}
	if s.spaceGuard.readFailed {
		log.Printf("空间护栏：外层数据区恢复 free=%dMB total=%dMB", free>>20, total>>20)
	}
	s.spaceGuard.readFailed = false
	s.spaceGuard.blocked = false

	reserve := total * spaceReservePct / 100
	if reserve < spaceReserveMinBytes {
		reserve = spaceReserveMinBytes
	}
	level := guardLevel(free, reserve)

	if level == 0 {
		if s.spaceGuard.lastLevel != 0 {
			log.Printf("空间护栏：外层回到安全水位 free=%dMB 预留线=%dMB", free>>20, reserve>>20)
		}
		s.spaceGuard.lastLevel, s.spaceGuard.lastLogLevel = 0, 0
		return
	}

	if level > s.spaceGuard.lastLogLevel {
		log.Printf("空间护栏：外层低水位 free=%dMB total=%dMB 预留线=%dMB 档位=%d", free>>20, total>>20, reserve>>20, level)
		s.spaceGuard.lastLogLevel = level
	}
	if level >= 3 && free < spaceIncidentBytes {
		log.Printf("空间护栏：外层接近耗尽 free=%dKB，仅告警，不改动镜像与 Gadget", free>>10)
	}
	s.spaceGuard.lastLevel = level

	// 同一档位按间隔清理，避免每秒遍历目录把 IO 抢走。
	gap := spaceLevel1Gap
	age := spaceLevel1Age
	if level >= 2 {
		gap, age = spaceLevel2Gap, spaceLevel2Age
	}
	if time.Since(s.spaceGuard.lastClean) < gap {
		return
	}
	cleaned, freed := s.purgeDerived(age)
	s.spaceGuard.lastClean = time.Now()
	if cleaned > 0 {
		log.Printf("空间护栏：清理可再生缓存 %d 项，释放 %dMB", cleaned, freed>>20)
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// guardLevel 按外层剩余字节与预留线给出档位：0 安全、1 低水位、2 危急、3 严重。
func guardLevel(free, reserve int64) int {
	switch {
	case free < spaceCriticalBytes:
		return 3
	case free < maxInt64(int64(1)<<30, reserve/4):
		return 2
	case free < reserve:
		return 1
	}
	return 0
}

// purgeDerived 删除缩略图、派生、资源、浏览池合成与台阶缓存中超过 minAge 的文件。
// 只碰这些可再生目录；正在写入的新文件因 mtime 新于 cutoff 天然被跳过。
func (s *Server) purgeDerived(minAge time.Duration) (cleaned int, freed int64) {
	dirs := []string{s.Cfg.ThumbDir, s.Cfg.DerivedDir, s.Cfg.ResDir, s.Cfg.CompCacheDir, s.Cfg.StageDir}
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
