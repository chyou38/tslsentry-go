package web

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// spaceGuard 外层数据区（承载车机镜像的 XFS）低水位守卫。
//
// 与旧版的差别：
//  1. 采样周期 5 分钟 → 1 秒。盘满到写速崩盘只要几十秒，分钟级根本来不及。
//  2. 判定对象换成「整块外层 XFS 的剩余字节」，而不是「扣除镜像后的数据区比例」。
//     旧口径下镜像涨进空洞、缓存涨到几十 G 时比例仍可能低于 90%，护栏因此从不触发。
//  3. 只接受数据盘文件系统（XFS / ext4）采样：路径掉到别的挂载点（系统盘）时一律视为失败并 blocked，
//     绝不用替代文件系统的余量做决策，也不按 0 触发动作。
//
// 清理只碰可再生缓存：缩略图、派生、资源、浏览池合成、台阶缓存。作品、导出与原始录像永不自动删除。
// 车机写盘始终最高优先：这里没有任何触碰镜像、Gadget 或重启的动作。
const (
	spaceGuardInterval = time.Second

	xfsMagic  = 0x58465342 // 'XFSB'
	ext4Magic = 0xEF53     // ext2/3/4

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
	freeBytes    int64
	totalBytes   int64
	reserveBytes int64
	alertedLevel int
	lastAlert    time.Time
}

// pubSpace 是给 HTTP 侧读的快照，原子读写，避免跟 1 秒一次的采样抢锁。
type pubSpace struct {
	level   atomic.Int64
	free    atomic.Int64
	total   atomic.Int64
	reserve atomic.Int64
	blocked atomic.Bool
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

var errNotXFS = errors.New("数据区不在 ext4 数据盘上，拒绝用替代文件系统余量做决策")

// outerSpace 返回外层数据盘的空闲/总量；XFS 与 ext4 都接受，其它文件系统或读取失败返回 error。
func outerSpace(path string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if statErr := syscall.Statfs(path, &st); statErr != nil {
		return 0, 0, statErr
	}
	if st.Type != xfsMagic && st.Type != ext4Magic {
		return 0, 0, errNotXFS
	}
	bs := int64(st.Bsize)
	return int64(st.Bavail) * bs, int64(st.Blocks) * bs, nil
}

// isXFSMount 只判断路径当前是否落在数据盘文件系统（XFS 或 ext4）上；用于页面显示真实挂载状态，
// 避免数据盘未挂载时把系统盘容量误报成“已挂载”。
func isXFSMount(path string) bool {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return false
	}
	return st.Type == xfsMagic || st.Type == ext4Magic
}

func (s *Server) spaceGuardOnce() {
	free, total, err := outerSpace(s.Cfg.StorageMnt)
	if err != nil {
		s.spaceGuard.readFailed = true
		s.spaceGuard.blocked = true
		s.spaceGuard.lastLevel = 0
		s.pub.blocked.Store(true)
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
	s.spaceGuard.freeBytes, s.spaceGuard.totalBytes, s.spaceGuard.reserveBytes = free, total, reserve
	s.pubSet(level, free, total, reserve, false)

	if level == 0 {
		if s.spaceGuard.lastLevel != 0 {
			log.Printf("空间护栏：外层回到安全水位 free=%dMB 预留线=%dMB", free>>20, reserve>>20)
			s.pushSpaceAlert(fmt.Sprintf("【TSL哨兵云】外层空间已恢复：剩余 %dMB，已回到预留线 %dMB 之上", free>>20, reserve>>20))
		}
		s.spaceGuard.lastLevel, s.spaceGuard.lastLogLevel = 0, 0
		s.spaceGuard.alertedLevel = 0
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

	// 危急及以上推一次飞书，同一档位 6 小时内不重复。
	if level >= 2 && s.spaceGuard.alertedLevel < level &&
		time.Since(s.spaceGuard.lastAlert) > 6*time.Hour {
		s.spaceGuard.alertedLevel = level
		s.spaceGuard.lastAlert = time.Now()
		text := fmt.Sprintf("【TSL哨兵云】外层数据区水位告警：剩余 %dMB / 共 %dMB，预留线 %dMB，档位 %d。已自动清理可再生缓存，车机写盘不受影响。", free>>20, total>>20, reserve>>20, level)
		s.pushSpaceAlert(text)
	}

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

// pushSpaceAlert 异步推送，网络慢也不能卡住 1 秒一次的护栏。
func (s *Server) pushSpaceAlert(text string) {
	go func() {
		defer func() { _ = recover() }()
		c := s.notifyLoad()
		if v, ok := c["enabled"].(bool); !ok || !v {
			return
		}
		if err := s.feishuSendText(text); err != nil {
			log.Printf("空间告警推送失败: %v", err)
		}
	}()
}

func (s *Server) pubSet(level int, free, total, reserve int64, blocked bool) {
	s.pub.level.Store(int64(level))
	s.pub.free.Store(free)
	s.pub.total.Store(total)
	s.pub.reserve.Store(reserve)
	s.pub.blocked.Store(blocked)
}

// spaceGuardSnapshot 供 /api/storage/status 与前端展示，不在采样路径加锁。
func (s *Server) spaceGuardSnapshot() map[string]any {
	return map[string]any{
		"enabled": true, "level": s.pub.level.Load(), "blocked": s.pub.blocked.Load(),
		"free_bytes": s.pub.free.Load(), "total_bytes": s.pub.total.Load(),
		"reserve_bytes": s.pub.reserve.Load(),
	}
}

// spaceLevel 给预合成这类重活看当前水位：>=1 就不要再抢 IO/VPU。
func (s *Server) spaceLevel() int { return int(s.pub.level.Load()) }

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
	dirs := []string{s.Cfg.ThumbsDir(), s.Cfg.Variants(), s.Cfg.DerivedDir, s.Cfg.ResDir, s.Cfg.CompCacheDir, s.Cfg.StageDir}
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
