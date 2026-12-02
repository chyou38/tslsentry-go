package web

// storage_rebuild.go：TeslaBox 上游式底层存储重建。
//
// 网页只做预检和“写任务 + 重启”两件事，真正的破坏性分区/格式化由
// tslsentryd-storage-init 在重启后、主服务启动前执行，避免主服务自己
// 持有数据盘文件却要在运行中卸载、格式化。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/chyou38/tslsentry-go/internal/imageinit"
	"github.com/chyou38/tslsentry-go/internal/maintenanceguard"
	"github.com/chyou38/tslsentry-go/internal/sentry/gadget"
	"github.com/chyou38/tslsentry-go/internal/sentry/storagejob"
)

const storageInitJobPath = "/opt/tesla-sentry-go/storage-init-job.json"

const storageInitUnit = `[Unit]
Description=TSL哨兵云 底层存储重建
After=local-fs.target usbgadget.service
Before=tslsentryd.service tslsentryd-gadget.service
ConditionPathExists=/opt/tesla-sentry-go/storage-init-job.json

[Service]
Type=oneshot
ExecStart=/opt/tesla-sentry-go/tslsentryd-storage-init
TimeoutStartSec=1800

[Install]
WantedBy=multi-user.target
`

type rebuildDisk struct {
	Device     string `json:"device"`
	StablePath string `json:"stable_path"`
	SizeBytes  int64  `json:"size_bytes"`
	Serial     string `json:"serial"`
	Model      string `json:"model"`
	Mount      string `json:"mount"`
	FSType     string `json:"fstype"`
	Mounted    bool   `json:"mounted"`
	IsXFS      bool   `json:"is_xfs"`
	SystemDisk bool   `json:"system_disk"`
}

func (s *Server) storageRebuildInfo(w http.ResponseWriter, r *http.Request) {
	mount := s.Cfg.StorageMnt
	if mount == "" {
		mount = "/mnt/tsf-storage"
	}
	dev := dataDiskForMount(mount)
	if dev == "" || isSystemDisk(dev) {
		dev = findUSBDataDisk()
	}
	if dev != "" && isSystemDisk(dev) {
		dev = ""
	}
	if dev == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "未检测到 USB 数据盘；请插回数据盘后刷新"})
		return
	}
	disk := inspectRebuildDisk(dev, mount)
	if disk.SizeBytes <= 0 {
		if usb := findUSBDataDisk(); usb != "" && usb != dev {
			dev = usb
			disk = inspectRebuildDisk(dev, mount)
		}
	}
	if disk.SizeBytes <= 0 {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "数据盘未插入或已断开；请插回数据盘后刷新"})
		return
	}
	stable := findStablePath(dev)
	tools := map[string]bool{}
	var missing []string
	for _, name := range []string{"wipefs", "parted", "mkfs.xfs", "/usr/sbin/xfs_io", "mkfs.exfat", "fsck.exfat", "/sbin/mount.exfat-fuse", "fallocate", "truncate", "blkid", "mkfs.vfat"} {
		if _, err := exec.LookPath(name); err == nil {
			tools[filepath.Base(name)] = true
		} else {
			tools[filepath.Base(name)] = false
			missing = append(missing, filepath.Base(name))
		}
	}
	sort.Strings(missing)
	var imgSize, imgUsed int64
	if st, err := os.Stat(s.Cfg.ImgPath); err == nil {
		imgSize = st.Size()
		imgUsed = st.Size()
	}
	reserve := diskReserveBytes(disk.SizeBytes)
	maxImage := disk.SizeBytes - reserve - int64(1)<<30
	if maxImage < int64(32)*1000*1000*1000 {
		maxImage = 0
	}
	g := gadget.ReadStatus("")
	writeJSON(w, 200, map[string]any{
		"ok": true, "current": disk, "stable_path": stable, "image_path": s.Cfg.ImgPath,
		"host_connected": g.HostConnected, "otg_kind": "configfs", "state": g.State, "udc": g.UDC,
		"image_size": imgSize, "image_used": imgUsed, "tools": tools, "missing_tools": missing,
		"limits": map[string]any{
			"min_image_bytes": int64(32) * 1000 * 1000 * 1000,
			"reserve_bytes":   reserve,
			"max_image_bytes": maxImage,
			"default_image_g": int(disk.SizeBytes / (1 << 30) * 80 / 100),
		},
		"progress": storagejob.ReadProgress(),
	})
}

func (s *Server) storageRebuildStart(w http.ResponseWriter, r *http.Request) {
	if s.maint != nil {
		if st, exists, err := s.maint.Load(); err == nil && exists &&
			(st.State == maintenanceguard.StateRunning || st.State == maintenanceguard.StateInterrupted ||
				st.State == maintenanceguard.StateCancelledUnsafe || st.State == maintenanceguard.StateFailed) {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "msg": "已有存储维护处于 " + string(st.State) + " 状态，请先处理后再初始化"})
			return
		}
	}
	var body struct {
		Device          string  `json:"device"`
		StablePath      string  `json:"stable_path"`
		Serial          string  `json:"serial"`
		ImageSizeG      float64 `json:"image_size_g"`
		Music           bool    `json:"music"`
		TeslaCamPercent int     `json:"teslacam_percent"`
		Confirm         string  `json:"confirm"`
		OTGDisconnected bool    `json:"otg_disconnected"`
	}
	if err := readJSONBody(r, &body, 1<<20); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	dev := strings.TrimSpace(body.Device)
	if !devRe.MatchString(dev) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "数据盘路径不合法"})
		return
	}
	if isSystemDisk(dev) {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "拒绝操作：该设备是系统盘，已隔离"})
		return
	}
	stable := strings.TrimSpace(body.StablePath)
	if stable == "" {
		stable = findStablePath(dev)
	}
	if stable == "" {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "该盘没有 /dev/disk/by-id 稳定路径，无法安全重建"})
		return
	}
	serial := diskSerial(dev)
	if serial == "" || serial != strings.TrimSpace(body.Serial) || strings.TrimSpace(body.Confirm) != serial {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "设备序列号确认不匹配"})
		return
	}
	// OTG 已连接也允许提交：重建进程会先停服务、解绑 UDC 再格式化，
	// 页面已经做过两次显式确认。
	sizeBytes := int64(body.ImageSizeG * float64(1<<30))
	if sizeBytes < int64(32)*1000*1000*1000 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "虚拟盘至少 32G"})
		return
	}
	mount := s.Cfg.StorageMnt
	if mount == "" {
		mount = "/mnt/tsf-storage"
	}
	disk := inspectRebuildDisk(dev, mount)
	if disk.SizeBytes <= 0 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "读不到目标盘容量"})
		return
	}
	if sizeBytes > disk.SizeBytes-diskReserveBytes(disk.SizeBytes)-int64(1)<<30 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "虚拟盘容量过大，数据盘要保留 5% 安全区（至少 8G）"})
		return
	}
	if !body.Music && sizeBytes-sizeBytes*5/100 < int64(32)*1000*1000*1000 {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "单分区虚拟盘至少 34G：卷尾保留 5% 后 TeslaCam 仍须 ≥32G"})
		return
	}
	percent := body.TeslaCamPercent
	if percent == 0 {
		percent = 80
	}
	if _, err := imageinit.PlanLayout(sizeBytes, body.Music, percent); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	job := storagejob.Job{
		DevicePath: dev, StablePath: stable, Serial: serial,
		ImageSizeBytes: sizeBytes, MusicEnabled: body.Music, TeslaCamPercent: percent,
		DataRoot: "/mnt/tsf-storage", ImagePath: "/mnt/tsf-storage/images/teslacam.img",
		CachePath: "/mnt/tsf-storage/cache", LibPath: "/mnt/tsf-storage/exports",
		ConfigPath: "/etc/tesla-sentry.conf", FstabPath: "/etc/fstab",
		GadgetPath: "/sys/kernel/config/usb_gadget/sy910",
		DataLabel:  "TSLDATA", ImageLabel: "TESLACAM", MusicLabel: "MUSIC",
	}
	data, err := json.Marshal(job)
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "生成任务失败"})
		return
	}
	if err := os.MkdirAll(filepath.Dir(storageInitJobPath), 0o755); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if err := os.WriteFile(storageInitJobPath, data, 0o600); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "写任务文件失败: " + err.Error()})
		return
	}
	// 不重启整机：用独立 transient 单元跑初始化。它由 PID1 持有，
	// 不随哨兵服务停止而被杀；只停哨兵/OTG，格式化完再拉回。
	_ = os.Remove(storagejob.ProgressPath)
	if out, err := exec.Command("systemd-run", "--collect",
		"--unit=tslsentryd-storage-init-run",
		"--property=Type=oneshot",
		"--property=TimeoutStartSec=1800",
		"/opt/tesla-sentry-go/tslsentryd-storage-init").CombinedOutput(); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": "启动初始化任务失败: " + tail(string(out), 200)})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "msg": fmt.Sprintf("任务已启动：虚拟盘 %dG%s，不重启整机，哨兵服务暂停约 1-2 分钟", int(body.ImageSizeG), musicText(body.Music)),
	})
}

func (s *Server) storageRebuildProgress(w http.ResponseWriter, r *http.Request) {
	p := storagejob.ReadProgress()
	writeJSON(w, 200, p)
}

func inspectRebuildDisk(dev, mount string) rebuildDisk {
	disk := rebuildDisk{Device: dev, Mount: mount}
	if out, err := sh(context.Background(), "lsblk", "-b", "-no", "SIZE,SERIAL,TYPE,FSTYPE", dev); err == nil {
		fields := strings.Fields(strings.Split(strings.TrimSpace(out), "\n")[0])
		if len(fields) >= 1 {
			disk.SizeBytes, _ = strconv.ParseInt(fields[0], 10, 64)
		}
		if len(fields) >= 2 {
			disk.Serial = fields[1]
		}
		if len(fields) >= 4 {
			disk.FSType = fields[3]
		}
	}
	if out, err := os.ReadFile("/sys/block/" + filepath.Base(dev) + "/device/model"); err == nil {
		disk.Model = strings.TrimSpace(string(out))
	}
	if out, err := sh(context.Background(), "findmnt", "-no", "SOURCE,FSTYPE,TARGET", "--target", mount); err == nil {
		fields := strings.Fields(strings.TrimSpace(out))
		if len(fields) >= 3 && filepath.Clean(fields[2]) == filepath.Clean(mount) {
			disk.FSType = fields[1]
			disk.Mounted = true
		}
	}
	disk.IsXFS = strings.EqualFold(disk.FSType, "xfs")
	disk.SystemDisk = strings.HasPrefix(dev, "/dev/mmcblk") || strings.Contains(dev, "boot")
	return disk
}

func dataDiskForMount(mount string) string {
	// 只认精确挂载点：findmnt --target 在未挂载时会回落到根文件系统，
	// 那样会把系统盘误当成数据盘，必须比对 TARGET。
	out, err := sh(context.Background(), "findmnt", "-no", "SOURCE,TARGET", "--target", mount)
	if err != nil {
		return ""
	}
	fields := strings.Fields(strings.Split(strings.TrimSpace(out), "\n")[0])
	if len(fields) < 2 || filepath.Clean(fields[1]) != filepath.Clean(mount) {
		return ""
	}
	source := fields[0]
	if out, err := sh(context.Background(), "lsblk", "-no", "PKNAME", source); err == nil {
		parent := strings.TrimSpace(strings.Split(out, "\n")[0])
		if parent != "" {
			return "/dev/" + parent
		}
	}
	return wholeDiskPath(source)
}

// findUSBDataDisk 在 /mnt/tsf-storage 尚未挂载（例如盘刚在电脑上格式化完插回）
// 时，从 lsblk 中挑出最大的 USB 整盘，供页面直接展示并初始化。
func findUSBDataDisk() string {
	out, err := exec.Command("lsblk", "-b", "-J", "-o", "NAME,SIZE,SERIAL,TYPE,TRAN,MODEL").Output()
	if err != nil {
		return ""
	}
	var payload struct {
		BlockDevices []struct {
			Name      string `json:"name"`
			Size      int64  `json:"size"`
			Type      string `json:"type"`
			Transport string `json:"tran"`
		} `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return ""
	}
	best := ""
	var bestSize int64
	for _, d := range payload.BlockDevices {
		if d.Type != "disk" || !strings.EqualFold(d.Transport, "usb") {
			continue
		}
		if d.Size > bestSize {
			best, bestSize = "/dev/"+d.Name, d.Size
		}
	}
	return best
}

// wholeDiskPath 在设备节点暂时消失（USB 被拔掉）时，仍从挂载源推断整盘路径，
// 便于页面提示“数据盘已断开”，而不是把 /dev/sda1 当成整盘。
func wholeDiskPath(source string) string {
	base := filepath.Base(source)
	for _, prefix := range []string{"nvme", "mmcblk"} {
		if strings.HasPrefix(base, prefix) {
			if i := strings.Index(base, "p"); i > 0 {
				return "/dev/" + base[:i]
			}
		}
	}
	if len(base) >= 3 && base[0] == 's' && base[1] >= 'a' && base[1] <= 'z' {
		i := 2
		for i < len(base) && base[i] >= '0' && base[i] <= '9' {
			i++
		}
		if i > 2 && i == len(base) {
			return "/dev/" + base[:2]
		}
	}
	return source
}

func findStablePath(dev string) string {
	entries, err := os.ReadDir("/dev/disk/by-id")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "-part") {
			continue
		}
		link := filepath.Join("/dev/disk/by-id", e.Name())
		target, err := filepath.EvalSymlinks(link)
		if err != nil {
			continue
		}
		if filepath.Clean(target) == filepath.Clean(dev) {
			return link
		}
	}
	return ""
}

func musicText(v bool) string {
	if v {
		return " + 音乐分区"
	}
	return ""
}

const toolsProgressPath = "/opt/tesla-sentry-go/storage-tools-progress.json"

var toolsInstallMu sync.Mutex
var toolsInstallRunning bool

type toolsProgress struct {
	Pct     int    `json:"pct"`
	Stage   string `json:"stage"`
	Running bool   `json:"running"`
	Done    bool   `json:"done"`
	OK      bool   `json:"ok"`
	Msg     string `json:"msg,omitempty"`
}

func writeToolsProgress(p toolsProgress) {
	data, _ := json.Marshal(p)
	_ = os.WriteFile(toolsProgressPath+".tmp", data, 0o644)
	_ = os.Rename(toolsProgressPath+".tmp", toolsProgressPath)
}

func (s *Server) storageToolsProgress(w http.ResponseWriter, r *http.Request) {
	data, err := os.ReadFile(toolsProgressPath)
	if err != nil {
		writeJSON(w, 200, toolsProgress{Pct: 0, Stage: "尚未开始"})
		return
	}
	var p toolsProgress
	_ = json.Unmarshal(data, &p)
	writeJSON(w, 200, p)
}

func (s *Server) storageToolsInstall(w http.ResponseWriter, r *http.Request) {
	toolsInstallMu.Lock()
	defer toolsInstallMu.Unlock()
	if toolsInstallRunning {
		writeJSON(w, 200, map[string]any{"ok": false, "msg": "工具安装正在进行中"})
		return
	}
	toolsInstallRunning = true
	writeToolsProgress(toolsProgress{Pct: 5, Stage: "apt-get update", Running: true})
	go func() {
		defer func() { toolsInstallRunning = false }()
		update := exec.Command("apt-get", "update")
		if out, err := update.CombinedOutput(); err != nil {
			writeToolsProgress(toolsProgress{Pct: 100, Stage: "失败", Done: true, Msg: "apt-get update: " + tail(string(out), 300)})
			return
		}
		writeToolsProgress(toolsProgress{Pct: 35, Stage: "安装 xfsprogs / exfat-fuse", Running: true})
		install := exec.Command("apt-get", "install", "-y", "xfsprogs", "exfat-fuse")
		if out, err := install.CombinedOutput(); err != nil {
			writeToolsProgress(toolsProgress{Pct: 100, Stage: "失败", Done: true, Msg: "apt-get install: " + tail(string(out), 400)})
			return
		}
		writeToolsProgress(toolsProgress{Pct: 100, Stage: "完成", Done: true, OK: true, Msg: "xfsprogs / exfat-fuse 已安装"})
	}()
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已开始安装格式化工具"})
}

// diskReserveBytes 数据盘安全区：5%，且不低于上游要求的 8GiB。
func diskReserveBytes(total int64) int64 {
	reserve := total * 5 / 100
	if min := int64(8) << 30; reserve < min {
		reserve = min
	}
	return reserve
}

// isSystemDisk 判断设备是否承载根/_boot 文件系统或为板载 eMMC，
// 这类盘永远不允许进入底层存储重建流程。
func isSystemDisk(dev string) bool {
	if dev == "" {
		return false
	}
	base := filepath.Base(dev)
	if strings.HasPrefix(base, "mmcblk") || strings.Contains(base, "boot") {
		return true
	}
	for _, target := range []string{"/", "/boot"} {
		out, err := sh(context.Background(), "findmnt", "-no", "SOURCE", "--target", target)
		if err != nil {
			continue
		}
		source := strings.TrimSpace(strings.Split(out, "\n")[0])
		if source == "" {
			continue
		}
		if wholeDiskPath(source) == dev || source == dev {
			return true
		}
	}
	return false
}
