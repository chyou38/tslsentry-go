package web

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// wmass.go：导出/推送合成视频的行车遥测 HUD —— 与本地播放器遥测面板同款:
// 顶部半透明条, 左「日期/时间(+地点)」, 依次 挡位字母+档位·X / 方向盘图标+角度 /
// ◀车速▶+km/h+手动/AP / 刹车图标+刹车 / 电门图标+电门N%。逐秒取源片段 SEI 遥测,
// 转向灯 0.4s 节拍闪烁; 无遥测片段退化为「日期时间+地点」静态条。
// 烧录用系统 ffmpeg 的 ass 滤镜 + fontsdir 指向设备本地中文字体 (fontconfig 只有 DejaVu)。

func (s *Server) exportTel(cat, name string, inputs []string) ([][]any, time.Time, map[string]any) {
	meta := map[string]any{}
	for _, ev := range s.Scanner.Events(false)[cat] {
		if ev.Name == name {
			meta = ev.Meta
			break
		}
	}
	pick := inputs[0]
	for _, p := range inputs {
		if strings.HasSuffix(p, "-front.mp4") {
			pick = p
			break
		}
	}
	var t0 time.Time
	// 事件名即时间戳; 输入路径是缓存哈希名, 不能从 basename 取时间
	if len(name) >= 19 {
		t0, _ = time.Parse("2006-01-02_15-04-05", name[:19])
	}
	if t0.IsZero() {
		bn := filepath.Base(pick)
		if len(bn) >= 19 {
			t0, _ = time.Parse("2006-01-02_15-04-05", bn[:19])
		}
	}
	var rows []any
	if st, err := os.Stat(pick); err == nil {
		h := md5.Sum([]byte(fmt.Sprintf("%s|%d|%d", pick, st.ModTime().UnixNano(), st.Size())))
		cache := filepath.Join(s.Cfg.CacheDir, "tel-cache", hex.EncodeToString(h[:])+".json")
		if data, err := os.ReadFile(cache); err == nil {
			var v map[string]any
			if json.Unmarshal(data, &v) == nil {
				rows, _ = v["frames"].([]any)
			}
		}
		if rows == nil {
			if tel := s.parseTelemetry(pick); tel != nil {
				rows, _ = tel["frames"].([]any)
			}
		}
	}
	frames := make([][]any, 0, len(rows))
	for _, r := range rows {
		if f, ok := r.([]any); ok && len(f) >= 8 {
			frames = append(frames, f)
		}
	}
	return frames, t0, meta
}

func wmLoc(meta map[string]any) string {
	city, _ := meta["city"].(string)
	street, _ := meta["street"].(string)
	return strings.TrimSpace(strings.Join([]string{city, street}, "·"))
}

func assTS(t float64) string {
	if t < 0 {
		t = 0
	}
	return fmt.Sprintf("%d:%02d:%02d.%02d", int(t)/3600, (int(t)%3600)/60, int(t)%60, int((t-float64(int(t)))*100))
}

func assEsc(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "{", "\\{")
	s = strings.ReplaceAll(s, "}", "\\}")
	return strings.ReplaceAll(s, "\n", " ")
}

func numAt(f []any, i int) float64 {
	if i >= len(f) {
		return 0
	}
	switch v := f[i].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		x, _ := strconv.ParseFloat(v, 64)
		return x
	}
	return 0
}

func strAt(f []any, i int) string {
	if i >= len(f) {
		return ""
	}
	s, _ := f[i].(string)
	return s
}

func wmFrameAt(frames [][]any, t float64) []any {
	ans := frames[0]
	for _, f := range frames {
		if numAt(f, 0) <= t {
			ans = f
		} else {
			break
		}
	}
	return ans
}

/* ---- ASS 矢量绘图 (与旧 Python _ass_* 同思路: 多边形拼圆环, 不依赖填充规则) ---- */

func assPts(pts [][2]float64) string {
	var b strings.Builder
	b.WriteString("m")
	for i, p := range pts {
		if i > 0 {
			b.WriteString(" l")
		}
		b.WriteString(fmt.Sprintf(" %.1f %.1f", p[0], p[1]))
	}
	return b.String()
}

func assCircle(cx, cy, r float64, steps int) string {
	pts := make([][2]float64, 0, steps)
	for i := 0; i < steps; i++ {
		a := 2 * math.Pi * float64(i) / float64(steps)
		pts = append(pts, [2]float64{cx + r*math.Cos(a), cy + r*math.Sin(a)})
	}
	return assPts(pts)
}

func assRrect(x, y, w, h, r float64, rev bool) string {
	if r > w/2 {
		r = w / 2
	}
	if r > h/2 {
		r = h / 2
	}
	pts := [][2]float64{}
	corners := [][4]float64{{x + w - r, y + r, -90, 0}, {x + w - r, y + h - r, 0, 90},
		{x + r, y + h - r, 90, 180}, {x + r, y + r, 180, 270}}
	for _, c := range corners {
		for i := 0; i <= 6; i++ {
			a := (c[2] + (c[3]-c[2])*float64(i)/6) * math.Pi / 180
			pts = append(pts, [2]float64{c[0] + r*math.Cos(a), c[1] + r*math.Sin(a)})
		}
	}
	if rev {
		for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
			pts[i], pts[j] = pts[j], pts[i]
		}
	}
	return assPts(pts)
}

func assRing(cx, cy, r, lw float64, seg int) string {
	var b strings.Builder
	for i := 0; i < seg; i++ {
		a1 := 2 * math.Pi * float64(i) / float64(seg)
		a2 := 2 * math.Pi * float64(i+1) / float64(seg)
		ro, ri := r+lw/2, r-lw/2
		b.WriteString(assPts([][2]float64{
			{cx + ri*math.Cos(a1), cy + ri*math.Sin(a1)},
			{cx + ro*math.Cos(a1), cy + ro*math.Sin(a1)},
			{cx + ro*math.Cos(a2), cy + ro*math.Sin(a2)},
			{cx + ri*math.Cos(a2), cy + ri*math.Sin(a2)},
		}))
	}
	return b.String()
}

func rotPt(px, py, cx, cy, ang float64) [2]float64 {
	a := ang * math.Pi / 180
	dx, dy := px-cx, py-cy
	return [2]float64{cx + dx*math.Cos(a) - dy*math.Sin(a), cy + dx*math.Sin(a) + dy*math.Cos(a)}
}

// 线段矢量 (带宽度的四边形), 用于 SVG stroke 路径
func assSeg(x1, y1, x2, y2, lw float64) string {
	dx, dy := x2-x1, y2-y1
	l := math.Hypot(dx, dy)
	if l < 0.01 {
		l = 0.01
	}
	nx, ny := -dy/l*lw/2, dx/l*lw/2
	return assPts([][2]float64{{x1 + nx, y1 + ny}, {x2 + nx, y2 + ny}, {x2 - nx, y2 - ny}, {x1 - nx, y1 - ny}})
}

// 24 viewBox 坐标 → 画面坐标
func svgPt(cx, cy, u, px, py float64) (float64, float64) {
	return cx + (px-12)*u, cy + (py-12)*u
}

// 方向盘: 与播放器 SVG 同几何 (外圈 r9 + 毂圈 r2.6 + 左右横辐 y10.5 + 竖辐 14.6→21), 按角度旋转
func assWheel(cx, cy, box, ang float64) string {
	u := box / 24
	lw := 1.8 * u
	var b strings.Builder
	b.WriteString(assRing(cx, cy, 9*u, lw, 20))
	b.WriteString(assRing(cx, cy, 2.6*u, lw, 12))
	segs := [][4]float64{{3.2, 10.5, 9.2, 10.5}, {14.8, 10.5, 20.8, 10.5}, {12, 14.6, 12, 21}}
	for _, s := range segs {
		x1, y1 := svgPt(cx, cy, u, s[0], s[1])
		x2, y2 := svgPt(cx, cy, u, s[2], s[3])
		p1 := rotPt(x1, y1, cx, cy, ang)
		p2 := rotPt(x2, y2, cx, cy, ang)
		b.WriteString(assSeg(p1[0], p1[1], p2[0], p2[1], lw))
	}
	return b.String()
}

// 刹车: 外圈 r10.2 + 内圈 r3.4 + 右上斜 tick (19.2,4.8→21.4,2.6)
func assBrake(cx, cy, box float64) string {
	u := box / 24
	lw := 1.7 * u
	var b strings.Builder
	b.WriteString(assRing(cx, cy, 10.2*u, lw, 20))
	b.WriteString(assRing(cx, cy, 3.4*u, lw, 12))
	x1, y1 := svgPt(cx, cy, u, 19.2, 4.8)
	x2, y2 := svgPt(cx, cy, u, 21.4, 2.6)
	b.WriteString(assSeg(x1, y1, x2, y2, lw))
	return b.String()
}

// 电门: 外圈 r10.2 + 踏板胶囊环 + 踏板横线 y14.2
func assThr(cx, cy, box float64) string {
	u := box / 24
	lw := 1.7 * u
	var b strings.Builder
	b.WriteString(assRing(cx, cy, 10.2*u, lw, 20))
	px, py := svgPt(cx, cy, u, 9.1, 6.2)
	b.WriteString(assRrect(px, py, 5.8*u, 10.8*u, 2.0*u, false) + " " +
		assRrect(px+lw, py+lw, 5.8*u-2*lw, 10.8*u-2*lw, math.Max(0.5, 2.0*u-lw), true))
	x1, y1 := svgPt(cx, cy, u, 9.6, 14.2)
	x2, y2 := svgPt(cx, cy, u, 14.4, 14.2)
	b.WriteString(assSeg(x1, y1, x2, y2, lw))
	return b.String()
}

func assTri(cx, cy, s float64, left bool) string {
	if left {
		return assPts([][2]float64{{cx, cy - s*0.62}, {cx, cy + s*0.62}, {cx - s, cy}})
	}
	return assPts([][2]float64{{cx, cy - s*0.62}, {cx, cy + s*0.62}, {cx + s, cy}})
}

func writeWMASS(path string, frames [][]any, t0 time.Time, loc string, dur float64, W, H int) error {
	if W < 320 || H < 240 || dur < 1 {
		return fmt.Errorf("画面尺寸/时长不足")
	}
	// 播放器 CSS 像素是绝对值: 图标26/挡位23/车速25/标签11/列宽92 不随播放器宽度缩放,
	// 烧录按画面宽度换算 (900px 宽播放器 ≈ 1:1), 保证手机全屏看与本地播放器观感一致
	sc := float64(W) / 900.0
	if sc < 0.72 {
		sc = 0.72
	}
	ri := func(v float64) int { return int(v*sc + 0.5) }
	pad, bh := ri(12), ri(70)
	y1 := ri(23)          // 值区中心 (pad8 + 30/2)
	labB := ri(64)        // 标签区底 (pad8 + 30 + 26)
	y2 := labB - ri(7)    // 单行标签中心
	y3 := labB - ri(20)   // 车速第一行 km/h
	fBig, fMid, fLab := ri(23), ri(13), ri(11)
	if fLab < 8 {
		fLab = 8
	}
	if fBig < 13 {
		fBig = 13
	}
	const white, muted, blue, red, amber = "&H00FFFFFF&", "&HBFB2A8&", "&HF67C2F&", "&H3A45FF&", "&H0B9EF5&"
	var b strings.Builder
	shape := func(a, bb float64, color, path string) {
		b.WriteString(fmt.Sprintf("Dialogue: 1,%s,%s,WmV,,0,0,0,,{\\an7\\pos(0,0)\\p1\\bord0\\shad0\\1c%s}%s{\\p0}\n", assTS(a), assTS(bb), color, path))
	}
	txt := func(a, bb float64, an int, px, py, fs int, color, body string) {
		b.WriteString(fmt.Sprintf("Dialogue: 2,%s,%s,Wm,,0,0,0,,{\\an%d\\pos(%d,%d)\\fs%d\\1c%s}%s\n", assTS(a), assTS(bb), an, px, py, fs, color, body))
	}
	// 顶部半透明条 rgba(13,18,26,.15)
	b.WriteString("[Script Info]\nScriptType: v4.00+\nPlayResX: " + strconv.Itoa(W) + "\nPlayResY: " + strconv.Itoa(H) + "\nWrapStyle: 2\nScaledBorderAndShadow: yes\n\n")
	b.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	b.WriteString(fmt.Sprintf("Style: Wm,Noto Sans SC,%d,&H00FFFFFF,&H00FFFFFF,&H78000000,&H60000000,1,0,0,0,100,100,0,0,1,1,1,5,0,0,0,1\n", fLab))
	b.WriteString(fmt.Sprintf("Style: WmV,Noto Sans SC,%d,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,7,0,0,0,1\n\n", fLab))
	b.WriteString("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	b.WriteString(fmt.Sprintf("Dialogue: 0,%s,%s,WmV,,0,0,0,,{\\an7\\pos(0,0)\\bord0\\shad0\\1c&H1A120D&\\alpha&HD9&\\p1}%s{\\p0}\n",
		assTS(0), assTS(dur), assPts([][2]float64{{0, 0}, {float64(W), 0}, {float64(W), float64(bh)}, {0, float64(bh)}})))
	gx, wx, sx, bx, tx := float64(W)*0.32, float64(W)*0.42, float64(W)*0.52, float64(W)*0.62, float64(W)*0.72
	dateBlock := func(a, bb float64, tt time.Time) {
		txt(a, bb, 4, pad, y1, fMid, white, assEsc(tt.Format("2006-01-02")))
		body := assEsc(tt.Format("15:04:05"))
		if loc != "" {
			body += "{\\fs" + strconv.Itoa(fLab) + "\\c" + muted + "}  " + assEsc(loc)
		}
		txt(a, bb, 4, pad, y2, fMid, white, body)
	}
	if len(frames) == 0 {
		tt := t0
		if tt.IsZero() {
			tt = time.Now()
		}
		dateBlock(0, dur, tt)
		return os.WriteFile(path, []byte(b.String()), 0o644)
	}
	gearLab := map[string]string{"D": "档位·前进", "R": "档位·倒车", "N": "档位·空挡", "P": "档位·驻车"}
	apLab := map[int]string{1: "FSD", 2: "AP", 3: "TACC"}
	for a := 0.0; a < dur; a += 1.0 {
		bb := a + 1
		if bb > dur {
			bb = dur
		}
		f := wmFrameAt(frames, a+0.05)
		tt := t0.Add(time.Duration(numAt(f, 0) * float64(time.Second)))
		dateBlock(a, bb, tt)
		gear := strAt(f, 1)
		gc := muted
		switch gear {
		case "D":
			gc = blue
		case "R":
			gc = red
		case "N":
			gc = amber
		}
		txt(a, bb, 5, int(gx), y1, fBig, gc, "{\\b1}"+assEsc(gear))
		lab := gearLab[gear]
		if lab == "" {
			lab = "档位·—"
		}
		txt(a, bb, 5, int(gx), y2, fLab, muted, assEsc(lab))
		apv := int(numAt(f, 7))
		wcol := white
		if apv != 0 {
			wcol = blue
		}
		shape(a, bb, wcol, assWheel(wx, float64(y1), float64(ri(26)), numAt(f, 4)))
		txt(a, bb, 5, int(wx), y2, fLab, muted, assEsc(fmt.Sprintf("方向盘 %.1f°", numAt(f, 4))))
		sp := strconv.Itoa(int(math.Max(0, math.Round(numAt(f, 2)))))
		txt(a, bb, 5, int(sx), y1, ri(25), white, "{\\b1}"+sp)
		txt(a, bb, 5, int(sx), y3, fLab, muted, "km/h")
		al := "手动"
		if n := apLab[apv]; n != "" {
			al = n
		}
		txt(a, bb, 5, int(sx), y2, fLab, muted, assEsc(al))
		brkOn := numAt(f, 5) != 0
		bcol := white
		if brkOn {
			bcol = red
		}
		shape(a, bb, bcol, assBrake(bx, float64(y1), float64(ri(26))))
		blab := muted
		if brkOn {
			blab = red
		}
		txt(a, bb, 5, int(bx), y2, fLab, blab, "刹车")
		shape(a, bb, white, assThr(tx, float64(y1), float64(ri(26))))
		txt(a, bb, 5, int(tx), y2, fLab, muted, assEsc(fmt.Sprintf("电门 %d%%", int(numAt(f, 3)+0.5))))
	}
	// 转向灯三角: 0.4s 节拍闪烁 (与播放器同相位)
	ts := float64(ri(10))
	for a := 0.0; a < dur; a += 0.4 {
		bb := a + 0.4
		if bb > dur {
			bb = dur
		}
		f := wmFrameAt(frames, a+0.05)
		turn := int(numAt(f, 6))
		on := int(a/0.4)%2 == 0
		lc, rc := "&H5F544A&", "&H5F544A&"
		if turn == 1 && on {
			lc = amber
		}
		if turn == 2 && on {
			rc = amber
		}
		shape(a, bb, lc, assTri(sx-float64(ri(34)), float64(y1), ts, true))
		shape(a, bb, rc, assTri(sx+float64(ri(34)), float64(y1), ts, false))
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// burnWMTelemetry: 无水印片 → 烧遥测 HUD ASS → 成品 (fontsdir 用设备本地中文字体)
func (s *Server) burnWMTelemetry(src, out string, frames [][]any, t0 time.Time, loc string, job *exportJob) error {
	W, H := s.probeWH(src)
	if W == 0 || H == 0 {
		return fmt.Errorf("读不到成品分辨率")
	}
	dur := float64(probeDuration(s.Cfg.FFprobe, src))
	ass, err := os.CreateTemp("", "tslwm-*.ass")
	if err != nil {
		return err
	}
	ass.Close()
	defer os.Remove(ass.Name())
	if err := writeWMASS(ass.Name(), frames, t0, loc, dur, W, H); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(s.Cfg.CacheDir, "last-wm.ass"), []byte(readAll(ass.Name())), 0o644)
	vf := "ass=" + ass.Name()
	var env []string
	if fp := s.findFont(); fp != "" {
		vf += ":fontsdir=" + filepath.Dir(fp)
		// 静态 ffmpeg 的 libass 只认 FONTCONFIG_FILE 指定的字体配置, fontsdir 单独不生效
		if conf := filepath.Join(filepath.Dir(fp), "fonts.conf"); func() bool { _, e := os.Stat(conf); return e == nil }() {
			env = append(env, "FONTCONFIG_FILE="+conf)
		}
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", src,
		"-vf", vf,
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-movflags", "+faststart", out}
	return s.runFFmpegEnv(s.Cfg.FFmpeg, args, job, 0, env)
}

func readAll(p string) string {
	d, _ := os.ReadFile(p)
	return string(d)
}
