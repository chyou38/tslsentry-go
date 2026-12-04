// tslsentryd-storage-init 是一次性底层存储重建进程。
//
// 它由 systemd 在重启后、tslsentryd 主服务之前执行：先停主服务和 Gadget，
// 卸载旧盘，然后把数据盘重建为 MBR 单分区 + XFS(reflink=1)，再创建
// SentryPod 式 0 偏移裸 exFAT 虚拟盘（无 MBR、无分区表、无音乐分区）。Web 页面只负责写任务文件并
// 触发重启，不在主服务进程里直接格式化正在使用的盘。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/chyou38/tslsentry-go/internal/driveinit"
	"github.com/chyou38/tslsentry-go/internal/imageinit"
	"github.com/chyou38/tslsentry-go/internal/maintenanceguard"
	"github.com/chyou38/tslsentry-go/internal/sentry/storagejob"
	"github.com/chyou38/tslsentry-go/internal/system"
)

var failed bool

const (
	jobPath      = "/opt/tesla-sentry-go/storage-init-job.json"
	unitName     = "tslsentryd-storage-init.service"
	gib          = int64(1) << 30
	minimumImage = int64(32) * 1000 * 1000 * 1000
)

func main() {
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	// 跨进程维护互斥：重建期间持有锁并落盘状态，主服务恢复车机导出会被拒绝。
	guard, gerr := maintenanceguard.New("/opt/tesla-sentry/maintenance.lock", "/opt/tesla-sentry/maintenance-state.json")
	if gerr == nil {
		release, err := guard.Acquire(ctx)
		if err != nil {
			storagejob.WriteProgress(95, "失败", true, false, "维护锁被占用: "+err.Error())
			_ = exec.Command("systemctl", "--no-block", "start", "tslsentryd.service").Run()
			os.Exit(1)
		}
		defer release()
		_ = guard.Save(maintenanceguard.State{Version: 1, Operation: "storage-rebuild", State: maintenanceguard.StateRunning, StartedAt: time.Now(), UpdatedAt: time.Now()})
		defer func() {
			st := maintenanceguard.StateCompleted
			if failed {
				st = maintenanceguard.StateFailed
			}
			_ = guard.Save(maintenanceguard.State{Version: 1, Operation: "storage-rebuild", State: st, UpdatedAt: time.Now()})
		}()
	}
	if err := run(ctx); err != nil {
		failed = true
		if guard != nil {
			_ = guard.Save(maintenanceguard.State{Version: 1, Operation: "storage-rebuild", State: maintenanceguard.StateFailed, UpdatedAt: time.Now(), LastError: err.Error()})
		}
		storagejob.WriteProgress(95, "失败", true, false, err.Error())
		_ = exec.Command("systemctl", "disable", unitName).Run()
		// 即使失败也拉起主服务，让页面能读取进度和错误原因。
		_ = exec.Command("systemctl", "--no-block", "start", "tslsentryd.service").Run()
		fmt.Fprintf(os.Stderr, "storage-init: %v\n", err)
		os.Exit(1)
	}
	storagejob.WriteProgress(100, "完成", true, true, "底层存储初始化完成")
	_ = exec.Command("systemctl", "disable", unitName).Run()
	_ = os.Remove(jobPath)
}

func run(ctx context.Context) error {
	storagejob.WriteProgress(3, "读取任务", false, false, "")
	data, err := os.ReadFile(jobPath)
	if err != nil {
		return fmt.Errorf("读取初始化任务: %w", err)
	}
	var job storagejob.Job
	if err := json.Unmarshal(data, &job); err != nil {
		return fmt.Errorf("解析初始化任务: %w", err)
	}
	if job.StablePath == "" || job.Serial == "" || job.ImageSizeBytes < minimumImage {
		return errors.New("初始化任务参数不完整")
	}
	if err := driveinit.RequireRoot(true); err != nil {
		return err
	}

	// 重启早期 udev 可能还没建好 by-id 链接，最多等 90 秒。
	storagejob.WriteProgress(5, "等待数据盘就绪", false, false, "")
	if err := waitForStablePath(job.StablePath, 90*time.Second); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(job.StablePath); err == nil && real != "" {
		job.DevicePath = real
	}
	// 系统盘隔离：板载 eMMC 或承载根文件系统的盘一律拒绝。
	if strings.HasPrefix(filepath.Base(job.DevicePath), "mmcblk") {
		return errors.New("拒绝操作：目标为系统盘")
	}
	if out, err := exec.Command("findmnt", "-no", "SOURCE", "/").Output(); err == nil {
		rootSrc := strings.TrimSpace(string(out))
		if rootSrc == job.DevicePath || strings.HasPrefix(rootSrc, job.DevicePath) {
			return errors.New("拒绝操作：目标承载根文件系统")
		}
	}

	// 先停 Web 和 Gadget，保证数据盘没有打开的文件，UDC 也不再导出旧镜像。
	storagejob.WriteProgress(8, "停止服务与 OTG 导出", false, false, "")
	_ = exec.Command("systemctl", "stop", "tslsentryd.service", "tslsentryd-gadget.service").Run()
	unbindGadget(job)

	storagejob.WriteProgress(12, "卸载旧数据盘", false, false, "")
	if err := unmountDataRoot(job.DataRoot); err != nil {
		return err
	}

	if missing := missingTools(); len(missing) > 0 {
		return fmt.Errorf("缺少初始化工具: %s；请先安装 xfsprogs、exfatprogs、exfat-fuse", strings.Join(missing, ", "))
	}

	runner := system.NewOSRunner()
	storagejob.WriteProgress(18, "重建数据盘 MBR 单分区 + XFS(reflink=1)", false, false, "")
	driveInit := driveinit.New(driveinit.NewLSBLKInspector(runner), runner)
	driveResult, err := driveInit.Run(ctx, driveinit.Options{
		Device: job.StablePath, ConfirmSerial: job.Serial,
		Label: job.DataLabel, MountPath: job.DataRoot, Execute: true,
	})
	if err != nil {
		return fmt.Errorf("数据盘初始化失败: %w", err)
	}

	storagejob.WriteProgress(45, "创建缓存/作品目录", false, false, "")
	for _, dir := range []string{
		job.CachePath, job.LibPath, filepath.Join(job.CachePath, "index"),
		filepath.Join(job.CachePath, "thumbs"), filepath.Join(job.CachePath, "derived"),
		filepath.Join(job.CachePath, "res-cache"), filepath.Join(job.CachePath, "stage"),
		filepath.Join(job.CachePath, "boombox-queue"), filepath.Join(job.CachePath, "boombox-done"),
		filepath.Join(job.CachePath, ".skins"), filepath.Join(filepath.Dir(job.ImagePath), "snapshots"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建目录 %s: %w", dir, err)
		}
	}
	_ = os.WriteFile(filepath.Join(job.CachePath, "index", "clips.json"), []byte("{\"clips\":[]}\n"), 0o644)

	storagejob.WriteProgress(55, "创建 0 偏移裸 exFAT 虚拟盘", false, false, "")
	writable := job.ImageSizeBytes
	imageInit := imageinit.New(imageinit.NewOSInspector(runner), runner)
	if _, err := imageInit.Run(ctx, imageinit.Options{
		DataRoot: job.DataRoot, ImagePath: job.ImagePath,
		SizeBytes: job.ImageSizeBytes, WritableBytes: writable,
		Label: job.ImageLabel, Execute: true,
	}); err != nil {
		return fmt.Errorf("创建虚拟盘失败: %w", err)
	}

	storagejob.WriteProgress(78, "更新服务配置", false, false, "")
	if err := updateConfig(job); err != nil {
		return err
	}
	storagejob.WriteProgress(88, "写入持久挂载", false, false, "")
	if err := updateFstab(job, driveResult.Partition); err != nil {
		return err
	}
	storagejob.WriteProgress(94, "同步并启动服务", false, false, "")
	_, _ = runner.Run(ctx, "sync")
	_ = exec.Command("systemctl", "--no-block", "start", "tslsentryd-gadget.service").Run()
	_ = exec.Command("systemctl", "--no-block", "start", "tslsentryd.service").Run()
	return nil
}

func unbindGadget(job storagejob.Job) {
	if job.GadgetPath == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(job.GadgetPath, "UDC"), []byte("\n"), 0o644)
	funcDir := filepath.Join(job.GadgetPath, "functions", "mass_storage.0")
	_ = os.WriteFile(filepath.Join(funcDir, "lun.0", "file"), []byte("\n"), 0o644)
	_ = os.Remove(filepath.Join(job.GadgetPath, "configs", "c.1", "massstorage"))
}

func unmountDataRoot(root string) error {
	out, _ := exec.Command("findmnt", "-no", "TARGET", "--target", root).Output()
	if strings.TrimSpace(string(out)) != filepath.Clean(root) {
		return nil
	}
	for i := 0; i < 3; i++ {
		if err := exec.Command("umount", root).Run(); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("无法卸载 %s；仍有进程占用数据盘", root)
}

func missingTools() []string {
	names := []string{"wipefs", "parted", "mkfs.xfs", "/usr/sbin/xfs_io", "mkfs.exfat", "fsck.exfat", "/sbin/mount.exfat-fuse", "fallocate", "truncate", "blkid"}
	var missing []string
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			missing = append(missing, filepath.Base(name))
		}
	}
	return missing
}

func updateConfig(job storagejob.Job) error {
	data, err := os.ReadFile(job.ConfigPath)
	if err != nil {
		return fmt.Errorf("读取服务配置: %w", err)
	}
	values := map[string]string{
		"TSF_IMG":           job.ImagePath,
		"TSF_CACHE":         job.CachePath,
		"TSF_LIB":           job.LibPath,
		"TSF_STORAGE_DEV":   job.DevicePath,
		"TSF_MOUNT":         job.DataRoot,
		"TSF_PREVIEW_CACHE": filepath.Join(job.CachePath, "preview-cache"),
		"TSF_MUSIC":         "0",
	}
	lines := strings.Split(string(data), "\n")
	found := map[string]bool{}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if value, ok := values[key]; ok {
			lines[i] = key + "=" + value
			found[key] = true
		}
	}
	var extra []string
	for _, key := range []string{"TSF_IMG", "TSF_CACHE", "TSF_LIB", "TSF_STORAGE_DEV", "TSF_MOUNT", "TSF_PREVIEW_CACHE", "TSF_MUSIC"} {
		if !found[key] {
			extra = append(extra, key+"="+values[key])
		}
	}
	if len(extra) > 0 {
		lines = append(lines, "", "# ---- 底层存储重建 ----")
		lines = append(lines, extra...)
	}
	tmp := job.ConfigPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		return fmt.Errorf("写入服务配置: %w", err)
	}
	if err := os.Rename(tmp, job.ConfigPath); err != nil {
		return fmt.Errorf("替换服务配置: %w", err)
	}
	return nil
}

func updateFstab(job storagejob.Job, partition string) error {
	uuidOut, err := exec.Command("blkid", "-s", "UUID", "-o", "value", partition).Output()
	if err != nil {
		return fmt.Errorf("读取新数据盘 UUID: %w", err)
	}
	uuid := strings.TrimSpace(string(uuidOut))
	if uuid == "" {
		return errors.New("新数据盘 UUID 为空")
	}
	data, err := os.ReadFile(job.FstabPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("读取 fstab: %w", err)
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, job.DataRoot) || strings.Contains(line, uuid) {
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	lines = append(lines, fmt.Sprintf("UUID=%s %s xfs defaults,nofail 0 2", uuid, job.DataRoot))
	if err := os.WriteFile(job.FstabPath+".tmp", []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return fmt.Errorf("写入 fstab: %w", err)
	}
	if err := os.Rename(job.FstabPath+".tmp", job.FstabPath); err != nil {
		return fmt.Errorf("替换 fstab: %w", err)
	}
	return nil
}

// waitForStablePath 轮询 by-id 链接并触发 udev settle，避免重启早期误判盘不存在。
func waitForStablePath(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Lstat(path); err == nil {
			_ = exec.Command("udevadm", "settle", "--timeout=10").Run()
			if _, err := os.Lstat(path); err == nil {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待数据盘稳定路径超时: %s", path)
		}
		_ = exec.Command("udevadm", "trigger", "--subsystem-match=block").Run()
		time.Sleep(2 * time.Second)
	}
}
