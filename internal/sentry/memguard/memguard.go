// Package memguard 是整机内存闸门：任何重负载 ffmpeg 启动前都要先过这里，
// 避免 2GB 内存的盒子被“合成 + 转码”同时吃干后触发 OOM 重启（连带 OTG 掉线）。
package memguard

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	// StartMinMB 启动重负载 ffmpeg 所需的最低 MemAvailable。
	StartMinMB = 600
	// KeepMinMB 运行中允许的最低 MemAvailable，低于它主动退出让路。
	KeepMinMB = 300
)

var playback int32

// AvailableMB 返回 /proc/meminfo 的 MemAvailable（MB）。读不到时返回 0，调用方按“未知”放行。
func AvailableMB() int {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.Atoi(fields[1])
		if err != nil {
			return 0
		}
		return kb / 1024
	}
	return 0
}

// BeginPlayback/EndPlayback 标记“播放/合成”正在进行，转码任务看到后应立即让路。
func BeginPlayback() { atomic.AddInt32(&playback, 1) }
func EndPlayback()   { atomic.AddInt32(&playback, -1) }
func PlaybackActive() bool {
	return atomic.LoadInt32(&playback) > 0
}
