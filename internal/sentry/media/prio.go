package media

import (
	"context"
	"os/exec"
	"sync"
)

// 低优先级执行：车机在线时，合成/缩略图只吃“剩余”的 CPU 和 I/O。
// ionice 在 mq-deadline 上不一定完全生效，但 nice 19 + 单并发能显著降低
// 与车机写入抢 CPU/VPU 的概率；有 ionice 时再叠一层 idle。
var (
	ioniceOnce sync.Once
	ionicePath string
	nicePath   string
)

func lowPriorityCommand(ctx context.Context, bin string, args []string, low bool) *exec.Cmd {
	if !low {
		return exec.CommandContext(ctx, bin, args...)
	}
	ioniceOnce.Do(func() {
		ionicePath, _ = exec.LookPath("ionice")
		nicePath, _ = exec.LookPath("nice")
	})
	if ionicePath != "" && nicePath != "" {
		a := append([]string{"-c", "idle", nicePath, "-n", "19", bin}, args...)
		return exec.CommandContext(ctx, ionicePath, a...)
	}
	if nicePath != "" {
		a := append([]string{"-n", "19", bin}, args...)
		return exec.CommandContext(ctx, nicePath, a...)
	}
	return exec.CommandContext(ctx, bin, args...)
}
