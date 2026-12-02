// Package gadget 通过 Linux configfs 管理 USB Mass Storage（OTG）导出。
//
// 只做内核 configfs 的标准操作：读 UDC/LUN 状态、写 UDC 绑定点、切换 LUN backing。
// 不做格式化、不挂载 exFAT、不碰车机写入路径；调用方负责“车机写入优先”的时序。
package gadget

import (
	"errors"
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"sort"
	"strings"
)

// Status 是当前 gadget 的只读快照。
type Status struct {
	Gadget        string `json:"gadget"`
	UDC           string `json:"udc"`
	State         string `json:"state"`
	Speed         string `json:"speed"`
	SpeedText     string `json:"speed_text"`
	MaxText       string `json:"max_text"`
	HostConnected bool   `json:"host_connected"`
	LUNBacked     bool   `json:"lun_backed"`
	LUNName       string `json:"lun_name"`
	Serial        string `json:"serial"`
}

var speedText = map[string]string{
	"1.5": "USB 1.1 1.5Mbps", "12": "USB 1.1 12Mbps", "480": "USB 2.0 480Mbps",
	"5000": "USB 3.0 5Gbps", "10000": "USB 3.1 10Gbps", "20000": "USB 3.2 20Gbps",
}

// Root 返回 configfs gadget 根目录。
func Root() string {
	if v := strings.TrimSpace(os.Getenv("TSF_GADGET")); v != "" {
		return v
	}
	return "/sys/kernel/config/usb_gadget"
}

// Discover 找到可用的 gadget 目录：优先 TSF_GADGET，其次第一个带 configs 的目录。
func Discover() (string, error) {
	root := Root()
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return "", fmt.Errorf("configfs gadget 目录不存在: %s", root)
	}
	// 指定的是具体 gadget 目录时直接使用。
	if _, err := os.Stat(filepath.Join(root, "UDC")); err == nil {
		return root, nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	var cands []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(p, "configs")); err == nil {
			cands = append(cands, p)
		}
	}
	if len(cands) == 0 {
		return "", errors.New("没有已配置的 USB gadget")
	}
	sort.Strings(cands)
	return cands[0], nil
}

// ReadStatus 读取 UDC / LUN / speed / serial。
func ReadStatus(gadgetDir string) Status {
	st := Status{Gadget: gadgetDir}
	if gadgetDir == "" {
		g, err := Discover()
		if err != nil {
			return st
		}
		gadgetDir = g
		st.Gadget = gadgetDir
	}
	st.UDC = readTrim(filepath.Join(gadgetDir, "UDC"))
	if name := readTrim(filepath.Join(gadgetDir, "strings/0x409/serialnumber")); name != "" {
		st.Serial = name
	}
	if st.UDC != "" {
		st.State = readTrim(filepath.Join("/sys/class/udc", st.UDC, "state"))
		st.Speed = readTrim(filepath.Join("/sys/class/udc", st.UDC, "current_speed"))
		if st.State == "" {
			st.State = "configured"
		}
	} else {
		st.State = "not attached"
	}
	st.SpeedText = speedText[st.Speed]
	st.MaxText = speedText[readTrim(filepath.Join("/sys/class/udc", st.UDC, "maximum_speed"))]
	st.HostConnected = st.UDC != "" && st.State != "not attached"

	for _, fn := range listFunctions(gadgetDir, "mass_storage") {
		file := readTrim(filepath.Join(gadgetDir, "functions", fn, "lun.0", "file"))
		if file != "" {
			if strings.HasPrefix(file, "/dev/") {
				st.LUNName = file
			} else {
				st.LUNName = stdpath.Base(file)
			}
			st.LUNBacked = true
			break
		}
	}
	return st
}

func listFunctions(gadgetDir, prefix string) []string {
	ents, err := os.ReadDir(filepath.Join(gadgetDir, "functions"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// UDCName 返回可绑定的控制器名（第一个 /sys/class/udc 条目）。
func UDCName() string {
	ents, err := os.ReadDir("/sys/class/udc")
	if err != nil || len(ents) == 0 {
		return ""
	}
	return ents[0].Name()
}

// Bind 把 gadget 绑定到 UDC（等价于 echo <udc> > UDC）。
func Bind(gadgetDir, udc string) error {
	if gadgetDir == "" {
		g, err := Discover()
		if err != nil {
			return err
		}
		gadgetDir = g
	}
	if udc == "" {
		udc = UDCName()
	}
	if udc == "" {
		return errors.New("没有可用的 UDC 控制器")
	}
	return writeFile(filepath.Join(gadgetDir, "UDC"), udc)
}

// Unbind 断开 UDC（等价于 echo "" > UDC），不会删除 gadget 配置。
func Unbind(gadgetDir string) error {
	if gadgetDir == "" {
		g, err := Discover()
		if err != nil {
			return err
		}
		gadgetDir = g
	}
	// 已解绑时直接返回成功：对空 UDC 再写会报 ENODEV，不能让它挡住后续流程。
	if cur, err := os.ReadFile(filepath.Join(gadgetDir, "UDC")); err == nil && strings.TrimSpace(string(cur)) == "" {
		return nil
	}
	// 解绑必须写换行：0 字节写不会产生 write 系统调用，内核收不到解绑指令。
	return writeFile(filepath.Join(gadgetDir, "UDC"), "\n")
}

// SetLUNFile 切换 mass_storage 的 backing 文件；需要 gadget 先处于未绑定状态。
// EjectLUN 清空 LUN backing（车机侧看到 U 盘被弹出）；需要先解绑 UDC。
func EjectLUN(gadgetDir string) error {
	if gadgetDir == "" {
		g, err := Discover()
		if err != nil {
			return err
		}
		gadgetDir = g
	}
	fns := listFunctions(gadgetDir, "mass_storage")
	if len(fns) == 0 {
		return errors.New("没有 mass_storage function")
	}
	return writeFile(filepath.Join(gadgetDir, "functions", fns[0], "lun.0", "file"), "\n")
}

func SetLUNFile(gadgetDir, backing string) error {
	if gadgetDir == "" {
		g, err := Discover()
		if err != nil {
			return err
		}
		gadgetDir = g
	}
	fns := listFunctions(gadgetDir, "mass_storage")
	if len(fns) == 0 {
		return errors.New("没有 mass_storage function")
	}
	if st, err := os.Stat(backing); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("backing 不是普通文件: %s", backing)
	}
	return writeFile(filepath.Join(gadgetDir, "functions", fns[0], "lun.0", "file"), backing)
}

func writeFile(path, value string) error {
	// 与 Python 的 open(path, "w") 一致：configfs 属性是“写入即替换”，
	// 用 O_TRUNC 保证普通文件模拟测试时也不会残留旧内容。
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteString(value); err != nil {
		return err
	}
	// configfs（/sys）不支持 fsync，会返回 EINVAL；写入本身已生效，不能把 Sync 失败当错误。
	if strings.HasPrefix(path, "/sys/") {
		return nil
	}
	return f.Sync()
}
