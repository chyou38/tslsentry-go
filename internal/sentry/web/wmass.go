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

// 刹车: 卡片右 128 处, 44×40 白/红填充块 —— 圆角矩形 + 右上翘尖 (对齐 live-assets brake.png)
func assBrake(cx, cy, h float64) string {
	u := h / 40
	var b strings.Builder
	// 主体: 宽 34u 高 26u, 圆心略偏左下
	b.WriteString(assRrect(cx-19*u, cy-10*u, 34*u, 26*u, 8*u, false))
	// 右上斜尖: 底边贴主体顶边, 顶点探到图标右上角
	b.WriteString(assPts([][2]float64{
		{cx + 9*u, cy - 10*u}, {cx + 21.5*u, cy - 20*u}, {cx + 15*u, cy - 10*u},
	}))
	return b.String()
}

// 电门: 卡片右 224 处, 28×56 踏板 —— 顶部横杆 + 圆角竖板 + 底部斜灰块 (对齐 pedal.png)
func assThr(cx, cy, h float64) string {
	u := h / 56
	var b strings.Builder
	// 顶部横杆
	b.WriteString(assPts([][2]float64{
		{cx - 3.4*u, cy - 28*u}, {cx + 3.4*u, cy - 28*u},
		{cx + 3.4*u, cy - 21*u}, {cx - 3.4*u, cy - 21*u},
	}))
	// 踏板主体
	b.WriteString(assRrect(cx-10*u, cy-22*u, 20*u, 36*u, 4.5*u, false))
	// 底部斜块(鞋/地面)
	b.WriteString(assPts([][2]float64{
		{cx - 13*u, cy + 27*u}, {cx + 10*u, cy + 27*u},
		{cx + 15*u, cy + 19*u}, {cx - 13*u, cy + 19*u},
	}))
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
	// 与技能包 tesla-hud.mjs 同一套设计基准: 1920×84 仪表带,
	// 中央 592×76 圆角 24 卡片, 车速居中, 左档位/方向盘/左转向灯, 右转向灯/刹车/电门,
	// 卡片外左侧录像时间、右侧事件地点与坐标。字号/间距/图标全部按画面宽度等比缩放,
	// 保证预览(canvas)、截图、设备端导出三处观感一致。
	sc := float64(W) / 1920.0
	ri := func(v float64) int { return int(v*sc + 0.5) }
	fsz := func(v float64) int {
		r := ri(v)
		if r < 8 {
			r = 8
		}
		return r
	}
	bh := ri(84)
	// 技能包坐标全部是 1920 基准, 矢量图/图标函数接受实际像素, 统一乘 sc
	X := func(v float64) float64 { return v * sc }
	const (
		colWhite = "&H00F8F6F4&" // #f4f6f8
		colBlue  = "&H00FF6600&" // #0066ff
		colRed   = "&H004040FF&" // #ff4040
		colGreen = "&H006EFF32&" // #32ff6e
		colGrey  = "&H00B9B4B4&" // #b4b4b9
		colMuted = "&H00B0A8A0&"
	)
	cx := 960.0
	left, right := cx-296.0, cx+296.0 // 卡片左右边: 664 / 1256
	var b strings.Builder
	// ASS 的 \1c 只吃 6 位 RGB, 8 位色(&HAABBGGRR&)里的 AA 会被丢弃, 半透明色必须拆到 \1a
	shape := func(a, bb float64, color, pathdata string) {
		rgb, alpha := color, "&H00&"
		if len(color) == 11 && strings.HasPrefix(color, "&H") && strings.HasSuffix(color, "&") {
			rgb = "&H" + color[4:10] + "&"
			alpha = "&H" + color[2:4] + "&"
		}
		b.WriteString(fmt.Sprintf("Dialogue: 1,%s,%s,WmV,,0,0,0,,{\\an7\\pos(0,0)\\p1\\bord0\\shad0\\1c%s\\1a%s}%s{\\p0}\n", assTS(a), assTS(bb), rgb, alpha, pathdata))
	}
	// an: 1/2/3 底对齐, 4/5/6 中心, 7/8/9 顶对齐
	txt := func(a, bb float64, an, px, py, fsep int, color, body string) {
		b.WriteString(fmt.Sprintf("Dialogue: 2,%s,%s,Wm,,0,0,0,,{\\an%d\\pos(%d,%d)\\fs%d\\1c%s}%s\n", assTS(a), assTS(bb), an, px, py, fsep, color, body))
	}
	b.WriteString("[Script Info]\nScriptType: v4.00+\nPlayResX: " + strconv.Itoa(W) + "\nPlayResY: " + strconv.Itoa(H) + "\nWrapStyle: 2\nScaledBorderAndShadow: yes\n\n")
	b.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	b.WriteString(fmt.Sprintf("Style: Wm,Noto Sans SC,%d,&H00FFFFFF,&H00FFFFFF,&H78000000,&H60000000,1,0,0,0,100,100,0,0,1,1,1,5,0,0,0,1\n", fsz(16)))
	b.WriteString(fmt.Sprintf("Style: WmV,Noto Sans SC,%d,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,7,0,0,0,1\n\n", fsz(16)))
	b.WriteString("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	// 整条压暗: ASS 不做模糊, 用半透明深色代替"采画面上方一条做磨砂底"
	shape(0, dur, "&H99000000&", assPts([][2]float64{{0, 0}, {float64(W), 0}, {float64(W), float64(bh)}, {0, float64(bh)}}))
	// 中央玻璃卡片: 深色半透明圆角矩形 (技能包 #0e151b 63%→49% 渐变 + 1px 淡边)
	shape(0, dur, "&H801B150E&", assRrect(left*sc, 4*sc, 592*sc, 76*sc, 24*sc, false))

	arrow := func(ax, ay, s float64, flip bool) string {
		fx := func(v float64) float64 {
			if flip {
				return ax - v*s
			}
			return ax + v*s
		}
		return assPts([][2]float64{
			{fx(-13), ay}, {fx(0), ay - 12*s}, {fx(0), ay - 5*s}, {fx(13), ay - 5*s},
			{fx(13), ay + 5*s}, {fx(0), ay + 5*s}, {fx(0), ay + 12*s},
		})
	}

	gearLab := map[string]string{"D": "档位-前进", "R": "档位-倒车", "N": "档位-空档", "P": "档位-驻车"}
	apLab := map[int]string{1: "FSD", 2: "自动转向", 3: "自适应巡航"}
	// 无遥测: 只保留录像时间 + 地点 (与技能包"缺失数据与有效零值不同"的原则一致)
	dateLine := func(a, bb float64, tt time.Time) {
		if tt.IsZero() {
			tt = time.Now()
		}
		txt(a, bb, 9, ri(left-40), ri(30), fsz(16), colWhite, "录像时间")
		txt(a, bb, 9, ri(left-40), ri(56), fsz(16), colWhite, assEsc(tt.Format("2006-01-02 15:04:05")))
	}
	locLine := func(a, bb float64, latlon string) {
		body := "事件地点  " + assEsc(loc)
		if loc == "" {
			body = "事件地点  未提供"
		}
		txt(a, bb, 7, ri(right+40), ri(30), fsz(16), colMuted, body)
		txt(a, bb, 7, ri(right+40), ri(56), fsz(16), colMuted, latlon)
	}
	if len(frames) == 0 {
		dateLine(0, dur, t0)
		locLine(0, dur, "SEI 坐标  未提供")
		return os.WriteFile(path, []byte(b.String()), 0o644)
	}
	for a := 0.0; a < dur; a += 1.0 {
		bb := a + 1
		if bb > dur {
			bb = dur
		}
		f := wmFrameAt(frames, a+0.05)
		tt := t0
		if !t0.IsZero() {
			tt = t0.Add(time.Duration(numAt(f, 0) * float64(time.Second)))
		}
		dateLine(a, bb, tt)
		// 坐标: SEI 帧自带经纬度有效时用 SEI, 否则退回事件坐标
		lat, lon := numAt(f, 8), numAt(f, 9)
		latlon := "SEI 坐标  未提供"
		if lat != 0 || lon != 0 {
			if math.Abs(lat) <= 90 && math.Abs(lon) <= 180 {
				latlon = fmt.Sprintf("SEI 坐标  %.5f, %.5f", lat, lon)
			}
		}
		locLine(a, bb, latlon)

		// 左: 蓝色档位字母 + 档位说明
		gear := strAt(f, 1)
		gc := colBlue
		switch gear {
		case "R":
			gc = colRed
		case "N":
			gc = "&H0000B9F5&"
		case "P":
			gc = colGrey
		}
		txt(a, bb, 5, ri(cx-224), ri(33), fsz(34), gc, "{\\b1}"+assEsc(gear))
		lab := gearLab[gear]
		if lab == "" {
			lab = "档位-未知"
		}
		txt(a, bb, 5, ri(cx-224), ri(70), fsz(13), colMuted, assEsc(lab))

		// 方向盘: 按角度旋转, AP 启动时蓝色 (与预览同色规则)
		apv := int(numAt(f, 7))
		wcol := colBlue // 方向盘统一蓝色, 与预览同素材同色
		if apv == 1 || apv == 2 {
			wcol = colBlue
		}
		shape(a, bb, wcol, assWheel(X(cx-128), X(32), 34*sc, numAt(f, 4)))
		txt(a, bb, 5, ri(cx-128), ri(70), fsz(13), colMuted,
			assEsc(fmt.Sprintf("方向盘 %+.1f°", numAt(f, 4))))

		// 车速 (居中, 34px) + km/h (11px) + 驾驶状态标签
		sp := strconv.Itoa(int(math.Max(0, math.Round(numAt(f, 2)))))
		txt(a, bb, 5, ri(cx), ri(33), fsz(34), colWhite, "{\\b1}"+sp)
		txt(a, bb, 5, ri(cx), ri(54), fsz(11), colMuted, "km/h")
		al := "手动"
		if n := apLab[apv]; n != "" {
			al = n
		}
		acol := colMuted
		if apv >= 1 && apv <= 3 {
			acol = colBlue
		}
		txt(a, bb, 5, ri(cx), ri(70), fsz(13), acol, assEsc(al))

		// 右: 刹车圆盘 + 标签 (踩下变红)
		brkOn := numAt(f, 5) != 0
		bcol := colWhite
		blab := colMuted
		if brkOn {
			bcol = colRed
			blab = colRed
		}
		shape(a, bb, bcol, assBrake(X(cx+128), X(32), 40*sc))
		txt(a, bb, 5, ri(cx+128), ri(70), fsz(13), blab, "刹车")

		// 右: 电门踏板 (按百分比从底部填充蓝色)
		pedal := math.Max(0, math.Min(100, numAt(f, 3)))
		shape(a, bb, colWhite, assThr(X(cx+224), X(32), 56*sc))
		if pedal > 0 {
			// 踏板可视区约 y=15..44 (28 基准), 按百分比自下而上填充
			ptop := X(32) + sc*(14.0-36.0*pedal/100.0)
			shape(a, bb, colBlue, assPts([][2]float64{
				{X(cx+224) - 9.5*sc, ptop}, {X(cx+224) + 9.5*sc, ptop},
				{X(cx+224) + 9.5*sc, X(32) + 13.5*sc}, {X(cx+224) - 9.5*sc, X(32) + 13.5*sc},
			}))
		}
		txt(a, bb, 5, ri(cx+224), ri(70), fsz(13), colMuted,
			assEsc(fmt.Sprintf("电门 %.0f%%", pedal)))
	}
	// 转向灯: 卡片内左右 59px 处. 成品视频里保持常亮(有转向即绿), 不做 0.4s 闪烁,
	// 免得烧录后出现半亮/抽搐观感; 预览侧仍按技能包 frameTime 节拍闪烁.
	for a := 0.0; a < dur; a += 1.0 {
		bb := a + 1
		if bb > dur {
			bb = dur
		}
		f := wmFrameAt(frames, a+0.05)
		turn := int(numAt(f, 6))
		on := true
		lc, rc := colGrey, colGrey
		if turn == 1 && on {
			lc = colGreen
		}
		if turn == 2 && on {
			rc = colGreen
		}
		shape(a, bb, lc, arrow(X(cx-59), X(32), sc, false))
		shape(a, bb, rc, arrow(X(cx+59), X(32), sc, true))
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
