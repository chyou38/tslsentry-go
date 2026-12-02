package web

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chyou38/tslsentry-go/internal/sentry/clips"
)

/* 飞书交互卡片: 恢复旧 Python 版样式 (缩略图 + 双列字段 + 查看录像深链按钮)。
   按钮落地 ?ev=分类/事件名 (UI openDeepLink 已支持), 任何事件点开直达播放页。 */

var camCN = map[string]string{"front": "前视", "back": "后视",
	"left_pillar": "左B柱", "right_pillar": "右B柱",
	"left_repeater": "左翼子板", "right_repeater": "右翼子板"}
var camIdxCN = map[int]string{0: "front", 3: "left_pillar", 4: "right_pillar",
	5: "left_repeater", 6: "right_repeater", 7: "back"}
var camNumCN = map[string]int{"front": 0, "left_pillar": 3, "right_pillar": 4,
	"left_repeater": 5, "right_repeater": 6, "back": 7}

func camIdxOf(v any) string {
	var n int
	switch x := v.(type) {
	case float64:
		n = int(x)
	case int:
		n = x
	case string:
		n, _ = strconv.Atoi(x)
	default:
		return ""
	}
	return camIdxCN[n]
}

// 旧 Python _reason_info 口径: reason → (分类, 主题色, 详情)
func reasonInfo(r, cat string) (string, string, string) {
	detail := map[string]string{
		"sentry_aware_object_detection": "侦测到物体移动",
		"sentry_aware_accel":            "侦测到碰撞/震动",
		"sentry_aware_door":             "车门被拉动",
		"sentry_aware_handle":           "门把手被拉动",
		"sentry_panic":                  "遭遇袭击 (紧急报警)",
		"sentry_trigger":                "哨兵模式触发",
		"user_interaction_honk":         "按喇叭保存",
		"user_interaction_dashcam_saved": "手动保存",
		"user_interaction_dashcam_menu": "行车记录仪菜单保存",
		"user_interaction_dashcam_icon_tapped":          "点击行车记录仪图标",
		"user_interaction_dashcam_launcher_tapped":      "点击行车记录仪图标",
		"user_interaction_dashcam_launcher_action_tapped": "点击行车记录仪图标",
	}[r]
	if detail == "" {
		if r == "" {
			detail = "未标注原因"
		} else {
			detail = r
		}
	}
	switch {
	case strings.HasPrefix(r, "sentry_panic"), strings.HasPrefix(r, "sentry_aware_accel"):
		return "遭遇袭击", "red", detail
	case strings.HasPrefix(r, "sentry_aware_door"), strings.HasPrefix(r, "sentry_aware_handle"):
		return "车门拉动", "orange", detail
	case strings.HasPrefix(r, "sentry_"):
		return "哨兵警觉", "blue", detail
	case strings.HasPrefix(r, "user_interaction"):
		return "手动保存", "grey", detail
	}
	// 镜像里部分事件没有 event.json: 按类别给旧版默认口径
	if cat == "SentryClips" {
		return "哨兵警觉", "blue", "侦测到物体移动"
	}
	if cat == "SavedClips" {
		return "手动保存", "grey", "点击行车记录仪图标"
	}
	return "其他事件", "grey", detail
}

func locCN(md map[string]any) string {
	city, _ := md["city"].(string)
	street, _ := md["street"].(string)
	if s := strings.TrimSpace(city + " " + street); s != "" {
		return s
	}
	return "位置未知"
}

// 事件时间: "12月2日 11:23:32"; meta.timestamp 优先, 回落目录名
func evTimeCN(md map[string]any, name string) string {
	s, _ := md["timestamp"].(string)
	if s == "" {
		s = strings.ReplaceAll(name, "_", "T")
	}
	t, err := time.Parse("2006-01-02T15:04:05", s[:min(19, len(s))])
	if err != nil {
		return name
	}
	return fmt.Sprintf("%d月%d日 %s", int(t.Month()), t.Day(), t.Format("15:04:05"))
}

func mdField(label, val string) map[string]any {
	return map[string]any{"is_short": true,
		"text": map[string]any{"tag": "lark_md", "content": "**" + label + "**\n" + val}}
}

func (s *Server) feishuSendCard(card map[string]any) error {
	return s.feishuSendMsg("interactive", card)
}

func (s *Server) evDeepLink(cat, name string) string {
	pu := strings.TrimRight(strVal(s.notifyLoad()["public_url"]), "/")
	return pu + "/?ev=" + url.QueryEscape(cat+"/"+name)
}

// 事件封面: 触发镜头那一帧 (哨兵), 否则首路; 上传飞书拿 image_key, 失败返回空
func (s *Server) eventThumbKey(ev clips.Event) string {
	if len(ev.Videos) == 0 || s.carWriting() {
		return "" // 车机写盘第一优先, 不抢 IO 抽帧
	}
	vid := ev.Videos[0]
	if ck := camIdxOf(ev.Meta["camera"]); ck != "" {
		for _, v := range ev.Videos {
			if v.Cam == ck {
				vid = v
				break
			}
		}
	}
	src, err := s.materialize(vid.URL)
	if err != nil {
		return ""
	}
	jpg := filepath.Join(os.TempDir(), fmt.Sprintf("tfc-%d.jpg", time.Now().UnixNano()))
	defer os.Remove(jpg)
	if exec.Command("/usr/local/bin/ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-ss", "1", "-i", src, "-frames:v", "1", "-vf", "scale=480:-2", "-q:v", "3", jpg).Run() != nil {
		return ""
	}
	key, err := s.feishuUpload(jpg, "image", 0)
	if err != nil {
		return ""
	}
	return key
}

func camTitle(cn string) string {
	if n, ok := camNumCN[cn]; ok {
		return camCN[cn] + " (#" + strconv.Itoa(n) + ")"
	}
	return camCN[cn]
}

// 事件卡: 哨兵警觉(浅蓝) / 手动保存(灰) / 测试(浅蓝+note)
func (s *Server) eventCard(cat string, ev clips.Event, test bool) map[string]any {
	md := ev.Meta
	if md == nil {
		md = map[string]any{}
	}
	r, _ := md["reason"].(string)
	catName, tpl, detail := reasonInfo(r, cat)
	if cat == "SavedClips" && !strings.HasPrefix(r, "sentry_") {
		catName, tpl = "手动保存", "grey"
	}
	trig := camIdxOf(md["camera"]) // 仅 meta 标注了触发镜头才显示 (旧版口径)
	head := "🚨 " + catName
	if trig != "" {
		head += " · " + camCN[trig]
	}
	if test {
		head = "🧪 [测试] " + strings.TrimPrefix(head, "🚨 ")
	}
	elems := []any{}
	if key := s.eventThumbKey(ev); key != "" {
		elems = append(elems, map[string]any{"tag": "img", "img_key": key,
			"alt": map[string]any{"tag": "plain_text", "content": "触发画面"}})
	}
	fields := []any{
		mdField("时间", evTimeCN(md, ev.Name)),
		mdField("位置", locCN(md)),
		mdField("触发原因", detail),
	}
	if trig != "" {
		fields = append(fields, mdField("触发镜头", camTitle(trig)))
	}
	fields = append(fields, mdField("片段", strconv.Itoa(len(ev.Videos))+" 路画面"))
	for i := 0; i < len(fields); i += 2 {
		end := i + 2
		if end > len(fields) {
			end = len(fields)
		}
		elems = append(elems, map[string]any{"tag": "div", "fields": fields[i:end]})
	}
	elems = append(elems, map[string]any{"tag": "action", "actions": []any{map[string]any{
		"tag": "button", "type": "primary",
		"text": map[string]any{"tag": "plain_text", "content": "查看录像"},
		"url":  s.evDeepLink(cat, ev.Name),
	}}})
	if test {
		elems = append(elems, map[string]any{"tag": "note", "elements": []any{
			map[string]any{"tag": "plain_text", "content": "这是一条测试推送"}}})
	}
	return map[string]any{
		"config": map[string]any{"wide_screen": true},
		"header": map[string]any{"template": tpl,
			"title": map[string]any{"tag": "plain_text", "content": head}},
		"elements": elems,
	}
}

// 后台合成卡: 浅蓝头 + 合成封面 + 时间/位置/镜头/时长大小 + 查看录像(作品库)
func (s *Server) compositeCard(fn string, cams []string, dur int, size int64, loc string, created int64) map[string]any {
	elems := []any{}
	jpg := filepath.Join(os.TempDir(), fmt.Sprintf("tfc-c-%d.jpg", time.Now().UnixNano()))
	out := filepath.Join(s.Cfg.LibDir, fn)
	if exec.Command("/usr/local/bin/ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-ss", "0.5", "-i", out, "-frames:v", "1", "-vf", "scale=480:-2", "-q:v", "3", jpg).Run() == nil {
		if key, err := s.feishuUpload(jpg, "image", 0); err == nil && key != "" {
			elems = append(elems, map[string]any{"tag": "img", "img_key": key,
				"alt": map[string]any{"tag": "plain_text", "content": "合成封面"}})
		}
		os.Remove(jpg)
	}
	names := make([]string, 0, len(cams))
	for _, c := range cams {
		if cn := camCN[c]; cn != "" {
			names = append(names, cn)
		}
	}
	when := time.Unix(created, 0).Format("01-02 15:04")
	elems = append(elems,
		map[string]any{"tag": "div", "fields": []any{
			mdField("时间", when),
			mdField("位置", loc),
			mdField("镜头", strings.Join(names, " ")),
			mdField("时长/大小", fmt.Sprintf("%ds · %sMB", dur,
				strconv.FormatFloat(float64(size)/1e6, 'f', 1, 64))),
		}},
		map[string]any{"tag": "action", "actions": []any{map[string]any{
			"tag": "button", "type": "primary",
			"text": map[string]any{"tag": "plain_text", "content": "查看录像"},
			"url":  strings.TrimRight(strVal(s.notifyLoad()["public_url"]), "/") + "/?lib=1",
		}}},
	)
	return map[string]any{
		"config": map[string]any{"wide_screen": true},
		"header": map[string]any{"template": "blue",
			"title": map[string]any{"tag": "plain_text",
				"content": "🎬 后台合成 · " + strconv.Itoa(len(cams)) + " 路"}},
		"elements": elems,
	}
}
