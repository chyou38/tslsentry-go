// Package storagejob 定义 Go 版底层存储重建任务在 Web 进程与重启后
// 一次性初始化进程之间传递的显式参数。所有路径都由服务端生成，不接受
// 浏览器传入任意系统路径。
package storagejob

type Job struct {
	DevicePath      string `json:"device_path"`
	StablePath      string `json:"stable_path"`
	Serial          string `json:"serial"`
	ImageSizeBytes  int64  `json:"image_size_bytes"`
	MusicEnabled    bool   `json:"music_enabled"`
	TeslaCamPercent int    `json:"teslacam_percent"`

	DataRoot   string `json:"data_root"`
	ImagePath  string `json:"image_path"`
	CachePath  string `json:"cache_path"`
	LibPath    string `json:"lib_path"`
	ConfigPath string `json:"config_path"`
	FstabPath  string `json:"fstab_path"`
	GadgetPath string `json:"gadget_path"`
	VendorUDC  string `json:"vendor_udc"`

	DataLabel  string `json:"data_label"`
	ImageLabel string `json:"image_label"`
	MusicLabel string `json:"music_label"`
}
