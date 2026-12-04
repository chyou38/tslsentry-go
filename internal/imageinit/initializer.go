package imageinit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/chyou38/tslsentry-go/internal/system"
)

const (
	minimumImageSize = 32 * 1000 * 1000 * 1000
	minimumReserve   = 8 * 1024 * 1024 * 1024
)

// Options 保存虚拟磁盘初始化的显式参数。
//
// MusicEnabled、TeslaCamPercent、MusicLabel 仅为兼容旧任务文件保留。
// SentryPod 式单卷布局没有分区表，也不再创建第二个音乐分区；传入音乐
// 参数会直接拒绝，避免生成车机无法识别的混合布局。
type Options struct {
	DataRoot        string
	ImagePath       string
	SizeBytes       int64
	WritableBytes   int64
	Label           string
	MusicEnabled    bool
	TeslaCamPercent int
	MusicLabel      string
	Execute         bool
}

// Layout 描述车机最终看到的 TeslaCam 卷容量。MusicBytes 仅用于兼容旧页面。
type Layout struct {
	TeslaCamBytes int64
	MusicBytes    int64
}

// Environment 描述镜像创建前经过核验的 backing store。
type Environment struct {
	DataRoot    string
	ImagePath   string
	FileSystem  string
	Reflink     bool
	TotalBytes  int64
	FreeBytes   int64
	ImageExists bool
}

// Command 是不会经过 shell 解释的初始化命令。
type Command struct {
	Name string
	Args []string
}

// Result 返回环境信息、执行计划和最终 loop 设备。
type Result struct {
	Environment Environment
	Commands    []Command
	LoopDevice  string
	Layout      Layout
	WasExecuted bool
}

// Inspector 隔离真实文件系统和挂载信息读取。
type Inspector interface {
	Inspect(ctx context.Context, options Options) (Environment, error)
}

// OSInspector 从 Linux 挂载表和 XFS 元数据核验 backing store。
type OSInspector struct {
	runner system.Runner
}

// NewOSInspector 创建只读环境检查器。
func NewOSInspector(runner system.Runner) *OSInspector {
	return &OSInspector{runner: runner}
}

// Inspect 确认镜像位于目标 XFS 挂载内且 reflink 已开启。
func (i *OSInspector) Inspect(ctx context.Context, options Options) (Environment, error) {
	resolvedRoot, err := filepath.EvalSymlinks(options.DataRoot)
	if err != nil {
		return Environment{}, fmt.Errorf("解析数据盘路径: %w", err)
	}
	resolvedParent, err := filepath.EvalSymlinks(filepath.Dir(options.ImagePath))
	if err != nil {
		return Environment{}, fmt.Errorf("解析镜像目录: %w", err)
	}
	resolvedImage := filepath.Join(resolvedParent, filepath.Base(options.ImagePath))
	if !isWithinRoot(filepath.ToSlash(resolvedRoot), filepath.ToSlash(resolvedImage)) {
		return Environment{}, errors.New("镜像真实路径不在数据盘目录内")
	}

	environment := Environment{DataRoot: resolvedRoot, ImagePath: resolvedImage}
	if _, err := os.Lstat(resolvedImage); err == nil {
		environment.ImageExists = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return Environment{}, fmt.Errorf("检查镜像文件: %w", err)
	}

	findmntOutput, err := i.runner.Run(ctx, "findmnt", "--noheadings", "--output", "TARGET,FSTYPE", "--target", resolvedRoot)
	if err != nil {
		return Environment{}, fmt.Errorf("读取数据盘挂载信息: %w", err)
	}
	fields := strings.Fields(string(findmntOutput))
	if len(fields) != 2 || filepath.Clean(fields[0]) != filepath.Clean(resolvedRoot) {
		return Environment{}, fmt.Errorf("数据目录不是独立挂载点: %q", strings.TrimSpace(string(findmntOutput)))
	}
	environment.FileSystem = fields[1]

	xfsOutput, err := i.runner.Run(ctx, "/usr/sbin/xfs_spaceman", "-c", "info", resolvedRoot)
	if err != nil {
		return Environment{}, fmt.Errorf("读取 XFS 特性: %w", err)
	}
	environment.Reflink = strings.Contains(string(xfsOutput), "reflink=1")

	statOutput, err := i.runner.Run(ctx, "stat", "--file-system", "--format=%S:%b:%a", resolvedRoot)
	if err != nil {
		return Environment{}, fmt.Errorf("读取数据盘容量: %w", err)
	}
	blockSize, totalBlocks, freeBlocks, err := parseStatFS(string(statOutput))
	if err != nil {
		return Environment{}, err
	}
	environment.TotalBytes, err = checkedMultiply(blockSize, totalBlocks)
	if err != nil {
		return Environment{}, fmt.Errorf("计算数据盘总容量: %w", err)
	}
	environment.FreeBytes, err = checkedMultiply(blockSize, freeBlocks)
	if err != nil {
		return Environment{}, fmt.Errorf("计算数据盘可用容量: %w", err)
	}
	return environment, nil
}

// Initializer 在完成环境核验后创建可供 Gadget 导出的 TeslaCam 镜像。
type Initializer struct {
	inspector Inspector
	runner    system.Runner
	lookPath  func(string) (string, error)
}

// New 创建镜像初始化器。
func New(inspector Inspector, runner system.Runner) *Initializer {
	return &Initializer{inspector: inspector, runner: runner, lookPath: exec.LookPath}
}

// Run 默认只返回计划，Execute 为真时才创建镜像和文件系统。
func (i *Initializer) Run(ctx context.Context, options Options) (result Result, err error) {
	if err := validateOptions(options); err != nil {
		return Result{}, err
	}
	writableBytes := effectiveWritableBytes(options)
	layout, err := PlanLayout(writableBytes, options.MusicEnabled, options.TeslaCamPercent)
	if err != nil {
		return Result{}, err
	}
	environment, err := i.inspector.Inspect(ctx, options)
	if err != nil {
		return Result{}, err
	}
	if err := validateEnvironment(environment, writableBytes); err != nil {
		return Result{}, err
	}

	commands := buildPlan(environment.ImagePath, options, layout)
	result = Result{Environment: environment, Commands: commands, Layout: layout}
	if !options.Execute {
		return result, nil
	}
	tools, err := i.requiredFormattingTools(options)
	if err != nil {
		return result, err
	}

	created := false
	defer func() {
		if err != nil && created {
			if removeErr := os.Remove(environment.ImagePath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("清理未完成镜像: %w", removeErr))
			}
		}
	}()

	for _, command := range imageCreationCommands(environment.ImagePath, options) {
		if _, err = i.runner.Run(ctx, command.Name, command.Args...); err != nil {
			return result, fmt.Errorf("创建镜像步骤 %s 失败: %w", command.Name, err)
		}
		created = true
	}

	// SentryPod 的 teslacam.img 是 0 偏移裸 exFAT 卷，不带 MBR，也不带分区表。
	// 因此 losetup 不能再要求 --partscan，mkfs 和挂载都直接针对 loop 设备本身。
	loopOutput, runErr := i.runner.Run(ctx, "losetup", "--find", "--show", environment.ImagePath)
	if runErr != nil {
		return result, fmt.Errorf("关联镜像 loop 设备: %w", runErr)
	}
	loopDevice := strings.TrimSpace(string(loopOutput))
	if !strings.HasPrefix(loopDevice, "/dev/loop") || strings.ContainsAny(loopDevice, " \t\r\n") {
		return result, fmt.Errorf("losetup 返回了异常设备路径 %q", loopDevice)
	}
	result.LoopDevice = loopDevice
	loopAttached := true
	defer func() {
		if loopAttached {
			if _, detachErr := i.runner.Run(context.WithoutCancel(ctx), "losetup", "--detach", loopDevice); detachErr != nil {
				err = errors.Join(err, fmt.Errorf("解除 loop 设备: %w", detachErr))
			}
		}
	}()

	if _, err = i.runner.Run(ctx, tools.exFAT, "-L", options.Label, loopDevice); err != nil {
		return result, fmt.Errorf("格式化裸 exFAT 卷: %w", err)
	}

	mountPath, err := os.MkdirTemp("/run", "teslabox-image-init-")
	if err != nil {
		return result, fmt.Errorf("创建镜像临时挂载点: %w", err)
	}
	defer os.Remove(mountPath)
	mounted := false
	defer func() {
		if mounted {
			if _, unmountErr := i.runner.Run(context.WithoutCancel(ctx), "umount", mountPath); unmountErr != nil {
				err = errors.Join(err, fmt.Errorf("卸载镜像临时挂载点: %w", unmountErr))
			}
		}
	}()
	if _, err = i.runner.Run(ctx, "/sbin/mount.exfat-fuse", loopDevice, mountPath); err != nil {
		return result, fmt.Errorf("挂载裸 exFAT 卷: %w", err)
	}
	mounted = true
	for _, directory := range teslaCamDirectories() {
		if err = os.MkdirAll(filepath.Join(mountPath, directory), 0o755); err != nil {
			return result, fmt.Errorf("创建 %s 目录: %w", directory, err)
		}
	}
	if _, err = i.runner.Run(ctx, "sync"); err != nil {
		return result, fmt.Errorf("同步 TeslaCam 镜像: %w", err)
	}
	if _, err = i.runner.Run(ctx, "umount", mountPath); err != nil {
		return result, fmt.Errorf("卸载 TeslaCam 镜像: %w", err)
	}
	mounted = false
	if _, err = i.runner.Run(ctx, "losetup", "--detach", loopDevice); err != nil {
		return result, fmt.Errorf("解除 TeslaCam loop 设备: %w", err)
	}
	loopAttached = false
	result.WasExecuted = true
	return result, nil
}

type formattingTools struct {
	exFAT     string
	fsckExFAT string
}

// requiredFormattingTools 在写入镜像前验证所有外部程序，避免已经创建镜像后才因缺少系统依赖而中断。
func (i *Initializer) requiredFormattingTools(Options) (formattingTools, error) {
	if _, err := i.findTool("fallocate", "util-linux"); err != nil {
		return formattingTools{}, err
	}
	if _, err := i.findTool("xfs_io", "xfsprogs"); err != nil {
		return formattingTools{}, err
	}
	exFAT, err := i.findTool("mkfs.exfat", "exfatprogs")
	if err != nil {
		return formattingTools{}, err
	}
	fsckExFAT, err := i.findTool("fsck.exfat", "exfatprogs")
	if err != nil {
		return formattingTools{}, err
	}
	return formattingTools{exFAT: exFAT, fsckExFAT: fsckExFAT}, nil
}

func (i *Initializer) findTool(name, packageName string) (string, error) {
	if i.lookPath == nil {
		return "", errors.New("格式化程序检查器不可用")
	}
	for _, candidate := range []string{"/usr/sbin/" + name, "/sbin/" + name, name} {
		if resolved, err := i.lookPath(candidate); err == nil {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("缺少 %s；请先执行 sudo apt-get install -y %s，再重新初始化", name, packageName)
}

func validateOptions(options Options) error {
	root := path.Clean(strings.ReplaceAll(strings.TrimSpace(options.DataRoot), "\\", "/"))
	image := path.Clean(strings.ReplaceAll(strings.TrimSpace(options.ImagePath), "\\", "/"))
	if !path.IsAbs(root) || root == "/" {
		return errors.New("data-root 必须是非根目录的绝对路径")
	}
	if !path.IsAbs(image) || !isWithinRoot(root, image) {
		return errors.New("image 必须是 data-root 内的绝对路径")
	}
	if options.SizeBytes < minimumImageSize {
		return fmt.Errorf("size-bytes 不能小于 %d", minimumImageSize)
	}
	if options.WritableBytes < 0 || options.WritableBytes > options.SizeBytes {
		return errors.New("writable-bytes 必须大于 0 且不能超过车机可见整盘容量")
	}
	if options.WritableBytes > 0 && options.WritableBytes != options.SizeBytes {
		return errors.New("裸 exFAT 卷必须整卷预分配，writable-bytes 必须等于 size-bytes")
	}
	if effectiveWritableBytes(options) < minimumImageSize {
		return fmt.Errorf("writable-bytes 不能小于 %d", minimumImageSize)
	}
	if options.MusicEnabled {
		return errors.New("SentryPod 单卷布局不支持音乐分区；请关闭音乐分区后重建")
	}
	if strings.TrimSpace(options.Label) == "" || len(options.Label) > 15 || strings.ContainsAny(options.Label, "/\\\t\r\n") {
		return errors.New("label 必须是 1 到 15 字节且不含路径分隔符或空白的 exFAT 卷标")
	}
	return nil
}

func validateEnvironment(environment Environment, imageSize int64) error {
	if environment.FileSystem != "xfs" {
		return fmt.Errorf("backing store 不是 XFS: %q", environment.FileSystem)
	}
	if !environment.Reflink {
		return errors.New("backing store 未启用 XFS reflink")
	}
	if environment.ImageExists {
		return fmt.Errorf("镜像已存在，拒绝覆盖: %s", environment.ImagePath)
	}
	if environment.TotalBytes-imageSize < minimumReserve {
		return fmt.Errorf("镜像过大，必须为快照至少预留 %d 字节", minimumReserve)
	}
	if environment.FreeBytes < imageSize || environment.FreeBytes-imageSize < minimumReserve {
		return fmt.Errorf("数据盘空间不足以完整预分配镜像并保留 %d 字节安全余量", minimumReserve)
	}
	return nil
}

func buildPlan(imagePath string, options Options, layout Layout) []Command {
	commands := imageCreationCommands(imagePath, options)
	commands = append(commands,
		Command{Name: "losetup", Args: []string{"--find", "--show", imagePath}},
		Command{Name: "mkfs.exfat", Args: []string{"-L", options.Label, "<loop-device>"}},
		Command{Name: "/sbin/mount.exfat-fuse", Args: []string{"<loop-device>", "<temporary-mount>"}},
	)
	for _, directory := range teslaCamDirectories() {
		commands = append(commands, Command{Name: "mkdir", Args: []string{"-p", "<temporary-mount>/" + directory}})
	}
	commands = append(commands,
		Command{Name: "sync"},
		Command{Name: "umount", Args: []string{"<temporary-mount>"}},
		Command{Name: "losetup", Args: []string{"--detach", "<loop-device>"}},
	)
	return commands
}

func imageCreationCommands(imagePath string, options Options) []Command {
	writableBytes := effectiveWritableBytes(options)
	return []Command{
		// 稀疏镜像会把车机的顺序写入持续拆成新的 XFS extent；完整预分配可避免新盘从首次录像开始累积严重碎片。
		{Name: "fallocate", Args: []string{"--length", strconv.FormatInt(writableBytes, 10), "--", imagePath}},
		// 裸 exFAT 卷直接铺满镜像；不再保留卷尾 MBR 分区或 TBRESERVE 文件。
		{Name: "truncate", Args: []string{"--size", strconv.FormatInt(options.SizeBytes, 10), "--", imagePath}},
		// reflink 快照存在时覆盖写仍会触发 COW；1 MiB 提示让 XFS 为这些写入预留连续空间，降低块层 IOPS 峰值。
		{Name: "/usr/sbin/xfs_io", Args: []string{"-c", "cowextsize 1m", imagePath}},
	}
}

func effectiveWritableBytes(options Options) int64 {
	if options.WritableBytes > 0 {
		return options.WritableBytes
	}
	return options.SizeBytes
}

func teslaCamDirectories() []string {
	return []string{
		"TeslaCam",
		"TeslaCam/RecentClips",
		"TeslaCam/SavedClips",
		"TeslaCam/SentryClips",
		"TeslaCam/EncryptedClips",
	}
}

// PlanLayout 验证单卷容量。SentryPod 布局只有 TeslaCam 一个卷，不再计算
// TeslaCam / 音乐分区比例。
func PlanLayout(sizeBytes int64, musicEnabled bool, _ int) (Layout, error) {
	if musicEnabled {
		return Layout{}, errors.New("SentryPod 单卷布局不支持音乐分区")
	}
	if sizeBytes < minimumImageSize {
		return Layout{}, fmt.Errorf("TeslaCam 卷不能小于 %d 字节", minimumImageSize)
	}
	return Layout{TeslaCamBytes: sizeBytes}, nil
}

func isWithinRoot(root, target string) bool {
	root = path.Clean(root)
	target = path.Clean(target)
	return target != root && strings.HasPrefix(target, root+"/")
}

func parseStatFS(output string) (int64, int64, int64, error) {
	parts := strings.Split(strings.TrimSpace(output), ":")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("解析 stat 输出: %q", strings.TrimSpace(output))
	}
	values := make([]int64, 3)
	for index, part := range parts {
		value, err := strconv.ParseInt(part, 10, 64)
		if err != nil || value <= 0 {
			return 0, 0, 0, fmt.Errorf("解析 stat 数值 %q", part)
		}
		values[index] = value
	}
	return values[0], values[1], values[2], nil
}

func checkedMultiply(left, right int64) (int64, error) {
	if left > math.MaxInt64/right {
		return 0, errors.New("容量数值溢出")
	}
	return left * right, nil
}
