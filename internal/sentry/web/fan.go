package web

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"net/http"

	"github.com/chyou38/tslsentry-go/internal/fancontrol"
)

// initFanControl 接管 ROCK 3A 的 pwm-fan（hwmon pwm1）并把控制器挂到 Web。
// 硬件不可用时只记录日志，不影响车机写入与主服务。
func (s *Server) initFanControl() {
	hwmon := findHwMonByName("pwmfan")
	if hwmon == "" {
		log.Printf("风扇控制: 未检测到 hwmon pwmfan（设备树未启用风扇），界面将显示不可用")
	}
	m, err := fancontrol.New(fancontrol.Config{
		StatePath:       filepath.Join(s.Cfg.RuntimeDir, "fan.json"),
		HwMonDir:        hwmon,
		TemperaturePath: "/sys/class/thermal/thermal_zone0/temp",
		PeriodNS:        10000,
		ActiveLow:       true,
		PollInterval:    5 * time.Second,
		StartupDelay:    5 * time.Second,
	})
	if err != nil {
		log.Printf("风扇控制初始化失败: %v", err)
		return
	}
	s.fan = m
	go m.Run(context.Background())
	log.Printf("风扇控制已接管: hwmon=%s 状态文件=%s", hwmon, filepath.Join(s.Cfg.RuntimeDir, "fan.json"))
}

// findHwMonByName 按 name 查找 hwmon 目录，避免 hwmonN 编号在重启后变化。
func findHwMonByName(name string) string {
	dirs, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(data)) == name {
			return dir
		}
	}
	return ""
}

func (s *Server) fanAPI(w http.ResponseWriter, r *http.Request) {
	if s.fan == nil {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"available": false, "reason": "未检测到风扇硬件或控制器初始化失败"})
			return
		}
		writeJSON(w, 400, map[string]any{"ok": false, "msg": "风扇控制器不可用"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.fan.Status())
	case http.MethodPost:
		var settings fancontrol.Settings
		if err := readJSONBody(r, &settings, 1<<16); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": "参数格式错误"})
			return
		}
		status, err := s.fan.Update(settings)
		if err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "msg": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "status": status})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, 405, map[string]any{"ok": false, "msg": "method not allowed"})
	}
}
