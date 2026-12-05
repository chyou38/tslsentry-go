// Package sentryconfig 读取 TSL哨兵云 的运行配置。
//
// 兼容 Python 版的 /etc/tesla-sentry.conf（KEY=VALUE）与环境变量 TSF_*：
// 配置文件只补缺，环境变量优先级最高；显式 TSF_DIR 时，conf 里指向默认安装目录
// 的绝对路径会跟着搬到新目录，避免 settings.json / auth.conf 和程序分家。
package sentryconfig

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const defaultRuntimeDir = "/opt/tesla-sentry"

// Config 是进程级路径与工具配置，键名与 Python 版保持一致。
type Config struct {
	RuntimeDir   string
	CacheDir     string // TSF_CACHE，虚拟 /archive 的真实根
	ImgPath      string // TSF_IMG，车机正在写的 teslacam.img
	Mnt          string // TSF_MNT，导出/管理模式下挂载点
	StageDir     string // TSF_STAGE
	IndexDir     string // CacheDir/index（tesla-live-sync 写 clips.json）
	DerivedDir   string // CacheDir/derived
	ResDir       string // CacheDir/res-cache
	ThumbDir     string // 缩略图目录覆盖项（TSF_THUMBS）；留空则随 DerivedBase 走数据盘
	PreviewDir   string // TSF_PREVIEW_CACHE
	LibDir       string // TSF_LIB，导出作品
	BrandDir     string // settings 同级的 brand 目录
	SettingsFile string // TSF_SETTINGS
	AuthFile     string // TSF_AUTH_FILE
	CompCacheDir string // 浏览池合成缓存
	CompEvDir    string // 事件池合成缓存
	CompPartDir  string // 合成中 .part 落盘（默认 /dev/shm）
	StorageMnt   string // 外接盘挂载点
	DataDir      string // 数据盘根（XFS），唯一存储根

	Port       int
	FFmpeg     string
	FFprobe    string
	VPUFFmpeg  string
	VPUFFprobe string
	CellWidth  int
	CompMaxB   int64
	CompEvMaxB int64
	ImgSrcTTL  int
	PreviewSec int
	MediaConn  int
}

// Default 返回与 Python 版一致的默认值。
func Default() Config {
	rt := envOr("TSF_DIR", defaultRuntimeDir)
	cache := envOr("TSF_CACHE", filepath.Join(rt, "cache"))
	return Config{
		RuntimeDir:   rt,
		CacheDir:     cache,
		ImgPath:      envOr("TSF_IMG", "/root/teslacam.img"),
		Mnt:          envOr("TSF_MNT", "/tmp/teslamnt"),
		StageDir:     envOr("TSF_STAGE", filepath.Join(cache, "stage")),
		IndexDir:     filepath.Join(envOr("TSF_DATA", "/mnt/tsf-storage"), "index"),
		DerivedDir:   filepath.Join(cache, "derived"),
		ResDir:       filepath.Join(cache, "res-cache"),
		ThumbDir:     envOr("TSF_THUMBS", ""),
		PreviewDir:   envOr("TSF_PREVIEW_CACHE", filepath.Join(rt, "preview-cache")),
		LibDir:       envOr("TSF_LIB", filepath.Join(envOr("TSF_DATA", "/mnt/tsf-storage"), "exports")),
		BrandDir:     filepath.Join(rt, "brand"),
		SettingsFile: envOr("TSF_SETTINGS", filepath.Join(rt, "settings.json")),
		AuthFile:     envOr("TSF_AUTH_FILE", filepath.Join(rt, "auth.conf")),
		// 合成分片属可再生的中间产物, 一律落数据盘(/mnt/tsf-storage),
		// 别写 eMMC: 根分区只有 6.5G, 六路合成 + 预合成很容易把它塞满。
		CompCacheDir: envOr("TSF_COMP_CACHE", filepath.Join(envOr("TSF_DATA", "/mnt/tsf-storage"), "cache", "comp")),
		CompEvDir:    filepath.Join(envOr("TSF_COMP_CACHE", filepath.Join(envOr("TSF_DATA", "/mnt/tsf-storage"), "cache", "comp")), "ev"),
		CompPartDir:  envOr("TSF_COMP_PART_DIR", "/dev/shm/tsf-comp"),
		StorageMnt:   "/mnt/tsf-storage",
		DataDir:      envOr("TSF_DATA", "/mnt/tsf-storage"),
		Port:         envInt("TSF_PORT", 80),
		FFmpeg:       envOr("TSF_FFMPEG", "/usr/bin/ffmpeg"),
		FFprobe:      envOr("TSF_FFPROBE", "/usr/bin/ffprobe"),
		VPUFFmpeg:    envOr("TSF_VPU_FFMPEG", "/opt/ffmpeg-rkmpp/bin/ffmpeg"),
		VPUFFprobe:   envOr("TSF_VPU_FFPROBE", "/opt/ffmpeg-rkmpp/bin/ffprobe"),
		CellWidth:    envInt("TSF_CELL", 480),
		CompMaxB:     envInt64("TSF_COMP_MAX", 2<<30),
		CompEvMaxB:   envInt64("TSF_COMP_EV_MAX", 6<<30),
		ImgSrcTTL:    envInt("TSF_IMG_SRC_TTL", 20),
		PreviewSec:   30,
	}
}

// Load 先取默认值，再读 conf 补缺，最后让显式环境变量覆盖。
func Load(confPath string) Config {
	conf := parseConf(confPath)
	explicitDir := strings.TrimSpace(conf["TSF_DIR"])
	if explicitDir == "" {
		explicitDir = strings.TrimSpace(os.Getenv("TSF_DIR"))
	}
	if explicitDir != "" {
		for k, v := range conf {
			if k != "TSF_DIR" && strings.HasPrefix(v, defaultRuntimeDir) {
				conf[k] = strings.TrimRight(explicitDir, "/") + strings.TrimPrefix(v, defaultRuntimeDir)
			}
		}
		conf["TSF_DIR"] = explicitDir
	}

	c := Default()
	apply := func(keys []string, fn func(string)) {
		for _, k := range keys {
			v, ok := conf[k]
			if ok && v != "" {
				fn(v)
				continue
			}
			if v := os.Getenv(k); v != "" {
				fn(v)
			}
		}
	}
	apply([]string{"TSF_DIR"}, func(v string) { c.RuntimeDir = v })
	apply([]string{"TSF_CACHE"}, func(v string) { c.CacheDir = v })
	apply([]string{"TSF_IMG"}, func(v string) { c.ImgPath = v })
	apply([]string{"TSF_MNT"}, func(v string) { c.Mnt = v })
	apply([]string{"TSF_STAGE"}, func(v string) { c.StageDir = v })
	apply([]string{"TSF_PREVIEW_CACHE"}, func(v string) { c.PreviewDir = v })
	apply([]string{"TSF_THUMBS"}, func(v string) { c.ThumbDir = v })
	apply([]string{"TSF_LIB"}, func(v string) { c.LibDir = v })
	apply([]string{"TSF_SETTINGS"}, func(v string) { c.SettingsFile = v })
	apply([]string{"TSF_AUTH_FILE"}, func(v string) { c.AuthFile = v })
	apply([]string{"TSF_COMP_CACHE"}, func(v string) { c.CompCacheDir = v })
	apply([]string{"TSF_COMP_PART_DIR"}, func(v string) { c.CompPartDir = v })
	apply([]string{"TSF_FFMPEG"}, func(v string) { c.FFmpeg = v })
	apply([]string{"TSF_FFPROBE"}, func(v string) { c.FFprobe = v })
	apply([]string{"TSF_VPU_FFMPEG"}, func(v string) { c.VPUFFmpeg = v })
	apply([]string{"TSF_VPU_FFPROBE"}, func(v string) { c.VPUFFprobe = v })
	apply([]string{"TSF_PORT"}, func(v string) { c.Port = atoi(v, c.Port) })
	apply([]string{"TSF_CELL"}, func(v string) { c.CellWidth = atoi(v, c.CellWidth) })
	apply([]string{"TSF_COMP_MAX"}, func(v string) { c.CompMaxB = atoi64(v, c.CompMaxB) })
	apply([]string{"TSF_COMP_EV_MAX"}, func(v string) { c.CompEvMaxB = atoi64(v, c.CompEvMaxB) })
	apply([]string{"TSF_IMG_SRC_TTL"}, func(v string) { c.ImgSrcTTL = atoi(v, c.ImgSrcTTL) })

	// 由 CacheDir / RuntimeDir 派生的目录跟随根目录变化。
	if c.DataDir == "" {
		c.DataDir = c.StorageMnt
	}
	c.IndexDir = filepath.Join(c.DataDir, "index")
	c.DerivedDir = filepath.Join(c.CacheDir, "derived")
	c.ResDir = filepath.Join(c.CacheDir, "res-cache")
	// 转码派生档/缩略图属可再生的派生文件：默认落数据盘 cache/derived，
	// 数据盘不在时由 DerivedBase 回退到运行目录(eMMC)，写入前每次现算。
	stageExplicit := conf["TSF_STAGE"] != "" || os.Getenv("TSF_STAGE") != ""
	if !stageExplicit {
		c.StageDir = filepath.Join(c.CacheDir, "stage")
	}
	c.CompEvDir = filepath.Join(c.CompCacheDir, "ev")
	c.BrandDir = filepath.Join(filepath.Dir(c.SettingsFile), "brand")
	if c.CellWidth <= 0 {
		c.CellWidth = 480
	}
	if c.Port <= 0 {
		c.Port = 80
	}
	return c
}

func parseConf(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if !strings.HasPrefix(k, "TSF_") {
			continue
		}
		out[k] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int       { return atoi(envOr(k, ""), def) }
func envInt64(k string, def int64) int64 { return atoi64(envOr(k, ""), def) }

func atoi(v string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func atoi64(v string, def int64) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return def
	}
	return n
}

// Settings 是 settings.json 的完整键集合，默认值与 Python load_settings 一致。
type Settings struct {
	AutoUpdate           bool     `json:"auto_update"`
	UpdateChannel        string   `json:"update_channel"`
	UIStyle              string   `json:"ui_style"`
	BrandName            string   `json:"brand_name"`
	BrandLogo            string   `json:"brand_logo"`
	ArchiveRetentionDays int      `json:"archive_retention_days"`
	ArchiveLowWaterPct   int      `json:"archive_low_water_pct"`
	PreviewLowWaterPct   int      `json:"preview_low_water_pct"`
	LibTTLDays           int      `json:"lib_ttl_days"`
	AmapKey              string   `json:"amap_key"`
	OpenView             string   `json:"open_view"`
	OpenAutoplay         bool     `json:"open_autoplay"`
	OldCar               bool     `json:"old_car"`
	DriveLock            bool     `json:"drive_lock"`
	ArchivePace          bool     `json:"archive_pace"`
	DrivePerf            bool     `json:"drive_perf"`
	PerfGuard            bool     `json:"perf_guard"`
	PlayUnlimited        bool     `json:"play_unlimited"`
	CPUCores             string   `json:"cpu_cores"`
	QSlots               int      `json:"q_slots"`
	CarSlots             int      `json:"car_slots"`
	EncThreads           int      `json:"enc_threads"`
	Nice                 int      `json:"nice"`
	BitratePct           int      `json:"bitrate_pct"`
	Ramp                 bool     `json:"ramp"`
	CompPreheat          bool     `json:"comp_preheat"`
	PrewarmResumeMin     int      `json:"prewarm_resume_min"`
	PreviewSec           int      `json:"preview_sec"`
	PrewarmQs            []string `json:"prewarm_qs"`
	ArchiveIntervalMin   int      `json:"archive_interval_min"`
	RecentKeepMin        int      `json:"recent_keep_min"`

	// VideoCodec 全局视频编码：h264（兼容优先，默认）/ hevc（H.265，省空间）。
	// 播放合成、后台预热、导出、缝合、分享统一走该编码。
	VideoCodec string `json:"video_codec"`

	// 个性化系统优化：运行日志实时回传
	LogShipEnabled  bool   `json:"log_ship_enabled"`
	LogShipURL      string `json:"log_ship_url"`
	LogShipInterval int    `json:"log_ship_interval_sec"`
	LogShipToken    string `json:"log_ship_token"`
}

// DefaultSettings 是 Python 版的初始设置。
func DefaultSettings() Settings {
	return Settings{
		AutoUpdate: true, UpdateChannel: "stable", UIStyle: "default",
		ArchiveRetentionDays: 0, ArchiveLowWaterPct: 10, PreviewLowWaterPct: 10,
		LibTTLDays: 7, OpenView: "all", OpenAutoplay: true, DriveLock: true,
		ArchivePace: false, DrivePerf: true, PerfGuard: false, PlayUnlimited: true,
		CPUCores: "0-3", QSlots: 4, CarSlots: 4, EncThreads: 4, Nice: 10,
		BitratePct: 100, Ramp: false, CompPreheat: true,
		PrewarmResumeMin: 2, PreviewSec: 30, PrewarmQs: []string{"360p"},
		ArchiveIntervalMin: 10, RecentKeepMin: 60,
		LogShipEnabled: false, LogShipURL: "", LogShipInterval: 5,
		VideoCodec: "h264",
	}
}

// SettingsStore 负责 settings.json 的读写；写文件走临时文件 + rename。
type SettingsStore struct {
	path string
	mu   sync.RWMutex
}

func NewSettingsStore(path string) *SettingsStore { return &SettingsStore{path: path} }

func (s *SettingsStore) Path() string { return s.path }

// Load 读取设置并做与 Python 版相同的范围校验；缺失的键保留默认值。
func (s *SettingsStore) Load() Settings {
	d := DefaultSettings()
	data, err := os.ReadFile(s.path)
	if err == nil {
		var raw Settings
		if json.Unmarshal(data, &raw) == nil {
			d = normalizeSettings(raw)
		}
	}
	return d
}

// Save 把 patch 合并进现有设置并原子落盘。
func (s *SettingsStore) Save(patch func(*Settings)) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.Load()
	if patch != nil {
		patch(&d)
	}
	d = normalizeSettings(d)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return d, err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return d, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return d, err
	}
	return d, os.Rename(tmp, s.path)
}

func normalizeSettings(d Settings) Settings {
	clamp := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	d.ArchiveRetentionDays = clamp(d.ArchiveRetentionDays, 0, 3650)
	d.ArchiveLowWaterPct = clamp(d.ArchiveLowWaterPct, 0, 50)
	d.PreviewLowWaterPct = clamp(d.PreviewLowWaterPct, 5, 30)
	d.LibTTLDays = clamp(d.LibTTLDays, 1, 180)
	d.PrewarmResumeMin = clamp(d.PrewarmResumeMin, 1, 1440)
	d.PreviewSec = clamp(d.PreviewSec, 5, 120)
	d.ArchiveIntervalMin = clamp(d.ArchiveIntervalMin, 1, 1440)
	d.RecentKeepMin = clamp(d.RecentKeepMin, 60, 10080)
	d.QSlots = clamp(d.QSlots, 1, 4)
	d.CarSlots = clamp(d.CarSlots, 1, 4)
	d.EncThreads = clamp(d.EncThreads, 1, 4)
	d.Nice = clamp(d.Nice, 0, 19)
	if d.LogShipInterval <= 0 {
		d.LogShipInterval = 5
	}
	d.LogShipInterval = clamp(d.LogShipInterval, 1, 300)
	d.BitratePct = clamp(d.BitratePct, 50, 200)
	switch d.UpdateChannel {
	case "stable", "beta", "dev":
	default:
		d.UpdateChannel = "stable"
	}
	switch d.UIStyle {
	case "default", "apple", "claude", "pixel":
	default:
		d.UIStyle = "default"
	}
	switch d.OpenView {
	case "all", "quad", "front", "back", "left_pillar", "right_pillar", "left_repeater", "right_repeater":
	default:
		d.OpenView = "all"
	}
	if d.PrewarmQs == nil {
		d.PrewarmQs = []string{"360p"}
	}
	qs := d.PrewarmQs[:0]
	for _, q := range d.PrewarmQs {
		switch q {
		case "360p", "480p", "720p", "1080p":
			qs = append(qs, q)
		}
	}
	d.PrewarmQs = qs
	// 老键 drive_perf 与 perf_guard 是反向关系，保留兼容。
	d.DrivePerf = !d.PerfGuard
	if d.BrandLogo != "" && (strings.Contains(d.BrandLogo, "/") || strings.Contains(d.BrandLogo, `\`)) {
		d.BrandLogo = ""
	}
	nm := strings.TrimSpace(d.BrandName)
	nm = strings.NewReplacer("<", "", ">", "", "&", "", `"`, "", "'", "").Replace(nm)
	if len([]rune(nm)) > 24 {
		nm = string([]rune(nm)[:24])
	}
	d.BrandName = nm
	if len(d.AmapKey) > 64 {
		d.AmapKey = d.AmapKey[:64]
	}
	if c := strings.ReplaceAll(d.CPUCores, " ", ""); c == "0,1,2,3" {
		d.CPUCores = "0-3"
	} else {
		d.CPUCores = c
	}
	return d
}

const (
	xfsSuperMagic  = 0x58465342 // 'XFSB'
	ext4SuperMagic = 0xEF53     // ext2/3/4
)

// DataDiskActive 判断数据盘是否真的挂载在 DataDir 上。
// 支持 XFS 与 ext4（2026-12 起新盘默认 ext4）；未挂载时 DataDir 只是 eMMC
// 根分区上的空目录，绝不能往里写派生文件。
func (c Config) DataDiskActive() bool {
	if c.DataDir == "" {
		return false
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(c.DataDir, &st); err != nil {
		return false
	}
	return st.Type == xfsSuperMagic || st.Type == ext4SuperMagic
}

// DerivedBase 是派生文件（清晰度转码档、缩略图）的落盘根：
// 数据盘在线放 <DataDir>/cache/derived，离线回退运行目录。每次调用现算，跟随挂载状态。
func (c Config) DerivedBase() string {
	if c.DataDiskActive() {
		return filepath.Join(c.DataDir, "cache", "derived")
	}
	return c.RuntimeDir
}

// Variants 是清晰度派生档目录。
func (c Config) Variants() string { return filepath.Join(c.DerivedBase(), "variants") }

// ThumbsDir 是缩略图目录；TSF_THUMBS 显式指定时优先。
func (c Config) ThumbsDir() string {
	if c.ThumbDir != "" {
		return c.ThumbDir
	}
	return filepath.Join(c.DerivedBase(), "thumbs")
}
