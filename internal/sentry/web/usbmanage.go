package web

// usbmanage.go：车机U盘镜像的只读式管理写入。
// 只在「网页管理」状态（UDC 已解绑、LUN 已弹出）下挂载镜像读写，绝不与车机并发写同一镜像。
// 写完后由 usbDetach 先 umount 再重新绑定 LUN，恢复车机导出。

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/gadget"
)

const usbManageMount = "/mnt/tsf-usb-manage"

// usbManageMounted 判断镜像是否已挂到管理目录。
func usbManageMounted() bool {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[1] == usbManageMount {
			return true
		}
	}
	return false
}

// usbMountManage 挂载虚拟盘镜像到管理目录；已挂载则直接返回。
func (s *Server) usbMountManage() error {
	if usbManageMounted() {
		return nil
	}
	if err := os.MkdirAll(usbManageMount, 0o755); err != nil {
		return err
	}
	// 镜像带 MBR 分区表：exFAT 在第一个分区里，必须按分区偏移挂载，
	// 直接 loop 整盘会报 "exFAT file system is not found"。
	opts := []string{"loop,rw"}
	if off := usbImgPartitionOffset(s.Cfg.ImgPath); off > 0 {
		opts = []string{fmt.Sprintf("loop,rw,offset=%d", off), "loop,rw"}
	}
	var last string
	for _, opt := range opts {
		for _, typ := range []string{"exfat", "exfat-fuse"} {
			out, err := exec.Command("mount", "-t", typ, "-o", opt, s.Cfg.ImgPath, usbManageMount).CombinedOutput()
			if err == nil {
				return nil
			}
			last = typ + ": " + strings.TrimSpace(string(out))
		}
	}
	return fmt.Errorf("挂载虚拟U盘失败（%s）", last)
}

// usbImgPartitionOffset 解析 MBR 第一个分区的起始字节偏移；无分区表返回 0。
func usbImgPartitionOffset(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	var mbr [512]byte
	if _, err := io.ReadFull(f, mbr[:]); err != nil {
		return 0
	}
	if mbr[510] != 0x55 || mbr[511] != 0xAA {
		return 0
	}
	e := mbr[446:462]
	if e[4] == 0 { // 分区类型为空
		return 0
	}
	start := uint32(e[8]) | uint32(e[9])<<8 | uint32(e[10])<<16 | uint32(e[11])<<24
	if start == 0 {
		return 0
	}
	return int64(start) * 512
}

// usbUnmountManage 卸载管理目录；未挂载视为成功。
func usbUnmountManage() error {
	if !usbManageMounted() {
		return nil
	}
	var out []byte
	var err error
	for i := 0; i < 3; i++ {
		out, err = exec.Command("umount", usbManageMount).CombinedOutput()
		if err == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("卸载虚拟U盘失败: %s", strings.TrimSpace(string(out)))
}

// usbSafePath 把用户给的相对路径限制在镜像内，拒绝 .. 与绝对路径。
func usbSafePath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	p = strings.Trim(p, "/")
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("非法路径")
		}
	}
	return filepath.Join(usbManageMount, p), nil
}

// usbWriteFile 在管理模式挂载镜像并写入文件；dir 为镜像内相对目录（可为空）。
func (s *Server) usbWriteFile(dir, name string, data []byte) error {
	if strings.ContainsAny(name, "/\\") || name == "" || name == "." || name == ".." {
		return fmt.Errorf("非法文件名")
	}
	if err := s.usbMountManage(); err != nil {
		return err
	}
	target, err := usbSafePath(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// usbFlushBoom 把 boombox 队列里的音频写入镜像根目录，成功后移到 done。
// 只在管理模式调用（镜像已挂载），保证不打断车机写入。
func (s *Server) usbFlushBoom() (int, error) {
	if err := s.usbMountManage(); err != nil {
		return 0, err
	}
	ents, err := os.ReadDir(s.audioQDir())
	if err != nil {
		return 0, nil
	}
	n := 0
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		src := filepath.Join(s.audioQDir(), e.Name())
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := s.usbWriteFile("", e.Name(), data); err != nil {
			continue
		}
		_ = os.MkdirAll(s.audioDoneDir(), 0o755)
		_ = os.Rename(src, filepath.Join(s.audioDoneDir(), e.Name()))
		n++
	}
	return n, nil
}

// usbListDir 读镜像目录，供网页浏览。
func (s *Server) usbListDir(dir string) (dirs []string, files []map[string]any, err error) {
	if err := s.usbMountManage(); err != nil {
		return nil, nil, err
	}
	real, err := usbSafePath(dir)
	if err != nil {
		return nil, nil, err
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range ents {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
			continue
		}
		info, _ := e.Info()
		size := int64(0)
		if info != nil {
			size = info.Size()
		}
		files = append(files, map[string]any{"name": e.Name(), "size": size})
	}
	return dirs, files, nil
}

// usbDeletePath 删除镜像内文件或空目录。
func (s *Server) usbDeletePath(p string) error {
	if err := s.usbMountManage(); err != nil {
		return err
	}
	real, err := usbSafePath(p)
	if err != nil {
		return err
	}
	return os.Remove(real)
}

// usbWriteHandler 供 /api/upload/usb 使用。
func (s *Server) usbUpload(w http.ResponseWriter, r *http.Request) {
	name, data, fields, err := s.readMultipart(r, 100<<20)
	if err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	dir := fields["path"]
	if err := s.usbWriteFile(dir, filepath.Base(name), data); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "msg": "已写入车机U盘", "file": filepath.Base(name)})
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// usbBrowse 列出镜像目录；未处于管理模式时提示先连接。
func (s *Server) usbBrowse(w http.ResponseWriter, r *http.Request) {
	g := gadget.ReadStatus("")
	if g.LUNBacked {
		writeJSON(w, 200, map[string]any{"ok": true, "attached": true, "manage": false,
			"dir": r.URL.Query().Get("dir"), "dirs": []any{}, "files": []any{},
			"msg": "车机导出已连接，点「连接车机U盘」后才能写入"})
		return
	}
	dirs, files, err := s.usbListDir(r.URL.Query().Get("dir"))
	if err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "attached": false, "manage": true, "msg": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "attached": false, "manage": true,
		"dir": r.URL.Query().Get("dir"), "dirs": dirs, "files": files})
}
