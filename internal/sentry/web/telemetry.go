package web

// telemetry.go：解析 Tesla 行车片段里每帧 SEI 的 SeiMetadata protobuf。
// 与 Python 版 parse_telemetry 对齐：moov→stbl→stsz/stco/stsc 取样本偏移，
// 再按 H.264 NAL type 6 拆 SEI，去掉防竞争字节后解 protobuf。

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

var telMu sync.Mutex

type sampleRef struct {
	off int64
	sz  int64
}

type box struct {
	typ        string
	start, end int
}

func boxes(buf []byte, start, end int) []box {
	var out []box
	i := start
	for i+8 <= end && i+8 <= len(buf) {
		size := int(binary.BigEndian.Uint32(buf[i : i+4]))
		typ := string(buf[i+4 : i+8])
		hdr := 8
		if size == 1 {
			if i+16 > len(buf) {
				break
			}
			size = int(binary.BigEndian.Uint64(buf[i+8 : i+16]))
			hdr = 16
		} else if size == 0 {
			size = end - i
		}
		if size < hdr || i+size > end || i+size > len(buf) {
			break
		}
		out = append(out, box{typ: typ, start: i + hdr, end: i + size})
		i += size
	}
	return out
}

func findBox(buf []byte, name string, s, e int) (box, bool) {
	for _, b := range boxes(buf, s, e) {
		if b.typ == name {
			return b, true
		}
	}
	return box{}, false
}

func mp4VideoSamples(fp string) ([]sampleRef, int, error) {
	f, err := os.Open(fp)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	fsize := st.Size()
	var moovStart, moovEnd int64
	pos := int64(0)
	for pos+8 <= fsize {
		hdr := make([]byte, 8)
		if _, err := f.ReadAt(hdr, pos); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		hsz := int64(8)
		if size == 1 {
			ext := make([]byte, 8)
			if _, err := f.ReadAt(ext, pos+8); err != nil {
				break
			}
			size = int64(binary.BigEndian.Uint64(ext))
			hsz = 16
		} else if size == 0 {
			size = fsize - pos
		}
		if size < hsz {
			break
		}
		if typ == "moov" {
			moovStart, moovEnd = pos+hsz, pos+size
			break
		}
		pos += size
	}
	if moovStart == 0 && moovEnd == 0 {
		return nil, 0, fmt.Errorf("no moov")
	}
	moov := make([]byte, moovEnd-moovStart)
	if _, err := f.ReadAt(moov, moovStart); err != nil {
		return nil, 0, err
	}
	var stbl box
	for _, trak := range boxes(moov, 0, len(moov)) {
		if trak.typ != "trak" {
			continue
		}
		mdia, ok := findBox(moov, "mdia", trak.start, trak.end)
		if !ok {
			continue
		}
		minf, ok := findBox(moov, "minf", mdia.start, mdia.end)
		if !ok {
			continue
		}
		st, ok := findBox(moov, "stbl", minf.start, minf.end)
		if !ok {
			continue
		}
		stsd, ok := findBox(moov, "stsd", st.start, st.end)
		if !ok {
			continue
		}
		if idx := bytes.Index(moov[stsd.start:stsd.end], []byte("avcC")); idx >= 0 {
			stbl = st
			break
		}
	}
	if stbl.end == 0 {
		return nil, 0, fmt.Errorf("no avc track")
	}
	stsd, _ := findBox(moov, "stsd", stbl.start, stbl.end)
	avc := bytes.Index(moov[stsd.start:stsd.end], []byte("avcC"))
	if avc < 0 {
		return nil, 0, fmt.Errorf("no avcC")
	}
	lenSize := int(moov[stsd.start+avc+8]&3) + 1

	stsz, ok := findBox(moov, "stsz", stbl.start, stbl.end)
	if !ok {
		return nil, 0, fmt.Errorf("no stsz")
	}
	uniform := int(binary.BigEndian.Uint32(moov[stsz.start+4 : stsz.start+8]))
	n := int(binary.BigEndian.Uint32(moov[stsz.start+8 : stsz.start+12]))
	var sizes []int64
	if uniform > 0 {
		sizes = make([]int64, n)
		for i := range sizes {
			sizes[i] = int64(uniform)
		}
	} else {
		take := n
		if take > 8000 {
			take = 8000
		}
		if stsz.start+12+4*take > len(moov) {
			return nil, 0, fmt.Errorf("stsz truncated")
		}
		sizes = make([]int64, take)
		for i := 0; i < take; i++ {
			sizes[i] = int64(binary.BigEndian.Uint32(moov[stsz.start+12+4*i : stsz.start+16+4*i]))
		}
	}

	var chunkOffsets []int64
	if stco, ok := findBox(moov, "stco", stbl.start, stbl.end); ok {
		nch := int(binary.BigEndian.Uint32(moov[stco.start+4 : stco.start+8]))
		for i := 0; i < nch && stco.start+8+4*i+4 <= len(moov); i++ {
			chunkOffsets = append(chunkOffsets, int64(binary.BigEndian.Uint32(moov[stco.start+8+4*i:])))
		}
	} else if co64, ok := findBox(moov, "co64", stbl.start, stbl.end); ok {
		nch := int(binary.BigEndian.Uint32(moov[co64.start+4 : co64.start+8]))
		for i := 0; i < nch && co64.start+8+8*i+8 <= len(moov); i++ {
			chunkOffsets = append(chunkOffsets, int64(binary.BigEndian.Uint64(moov[co64.start+8+8*i:])))
		}
	}
	if len(chunkOffsets) == 0 {
		return nil, 0, fmt.Errorf("no chunk offsets")
	}

	stsc, ok := findBox(moov, "stsc", stbl.start, stbl.end)
	if !ok {
		return nil, 0, fmt.Errorf("no stsc")
	}
	ns := int(binary.BigEndian.Uint32(moov[stsc.start+4 : stsc.start+8]))
	type entry struct{ first, per, sdi int }
	var ents []entry
	for i := 0; i < ns && stsc.start+8+12*i+12 <= len(moov); i++ {
		p := stsc.start + 8 + 12*i
		ents = append(ents, entry{
			first: int(binary.BigEndian.Uint32(moov[p : p+4])),
			per:   int(binary.BigEndian.Uint32(moov[p+4 : p+8])),
			sdi:   int(binary.BigEndian.Uint32(moov[p+8 : p+12])),
		})
	}
	var offs []sampleRef
	si := 0
	for ci, co := range chunkOffsets {
		per := 1
		for _, e := range ents {
			if e.first-1 <= ci {
				per = e.per
			} else {
				break
			}
		}
		o := co
		for j := 0; j < per; j++ {
			if si >= len(sizes) || len(offs) >= 4000 {
				break
			}
			offs = append(offs, sampleRef{off: o, sz: sizes[si]})
			o += sizes[si]
			si++
		}
	}
	return offs, lenSize, nil
}

func pbVarint(b []byte, i int) (uint64, int, bool) {
	var r uint64
	var s uint
	for i < len(b) {
		x := b[i]
		i++
		r |= uint64(x&0x7f) << s
		if x&0x80 == 0 {
			return r, i, true
		}
		s += 7
		if s > 63 {
			break
		}
	}
	return 0, i, false
}

func pbDecode(b []byte) map[uint64]float64 {
	out := map[uint64]float64{}
	i := 0
	for i < len(b) {
		key, ni, ok := pbVarint(b, i)
		if !ok {
			return nil
		}
		i = ni
		fn, wt := key>>3, key&7
		switch wt {
		case 0:
			v, ni, ok := pbVarint(b, i)
			if !ok {
				return nil
			}
			out[fn] = float64(v)
			i = ni
		case 1:
			if i+8 > len(b) {
				return nil
			}
			out[fn] = math.Float64frombits(binary.LittleEndian.Uint64(b[i : i+8]))
			i += 8
		case 5:
			if i+4 > len(b) {
				return nil
			}
			out[fn] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i : i+4])))
			i += 4
		case 2:
			ln, ni, ok := pbVarint(b, i)
			if !ok {
				return nil
			}
			i = ni + int(ln)
			if i > len(b) {
				return nil
			}
		default:
			return nil
		}
	}
	if i != len(b) {
		return nil
	}
	return out
}

func stripEmulation(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, x := range b {
		if zeros >= 2 && x == 3 {
			zeros = 0
			continue
		}
		out = append(out, x)
		if x == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

func (s *Server) parseTelemetry(fp string) map[string]any {
	offs, lenSize, err := mp4VideoSamples(fp)
	if err != nil || len(offs) < 2 {
		return nil
	}
	dur := float64(probeDuration(s.Cfg.FFprobe, fp))
	if dur <= 0 {
		return nil
	}
	fps := float64(len(offs)) / dur
	fsize := int64(0)
	if st, err := os.Stat(fp); err == nil {
		fsize = st.Size()
	}
	frames := []any{}
	gearMap := map[uint64]string{0: "P", 1: "D", 2: "R", 3: "N"}
	brakes := 0
	maxSpeed := 0.0
	sumSpeed := 0.0
	f, err := os.Open(fp)
	if err != nil {
		return nil
	}
	defer f.Close()
	for k := 0; k < len(offs); k += 3 {
		s := offs[k]
		if s.off+s.sz > fsize {
			continue
		}
		data := make([]byte, s.sz)
		if _, err := f.ReadAt(data, s.off); err != nil {
			continue
		}
		// lenSize 只可能是 1/2/4，按大端解。
		pos := 0
		for pos+lenSize <= len(data) {
			n2 := 0
			for j := 0; j < lenSize; j++ {
				n2 = n2<<8 | int(data[pos+j])
			}
			if n2 <= 0 || pos+lenSize+n2 > len(data) {
				break
			}
			nal := data[pos+lenSize : pos+lenSize+n2]
			pos += lenSize + n2
			if len(nal) < 4 || nal[0]&0x1f != 6 {
				continue
			}
			pi := -1
			for i := 3; i < min(len(nal), 100); i++ {
				if nal[i] == 0x42 {
					continue
				}
				if nal[i] == 0x69 {
					pi = i + 1
				}
				break
			}
			if pi < 0 || pi >= len(nal)-1 {
				continue
			}
			payload := stripEmulation(nal[pi : len(nal)-1])
			msg := pbDecode(payload)
			if msg == nil {
				continue
			}
			spd := msg[4] * 3.6
			brake := 0
			if msg[9] != 0 {
				brake = 1
				brakes++
			}
			turn := 0
			if msg[7] != 0 {
				turn = 1
			} else if msg[8] != 0 {
				turn = 2
			}
			frames = append(frames, []any{
				math.Round(float64(k)/fps*100) / 100,
				gearMap[uint64(msg[2])],
				math.Round(spd*10) / 10,
				int(math.Round(msg[5])),
				math.Round(msg[6]*10) / 10,
				brake, turn, int(msg[10]),
				math.Round(msg[11]*1e6) / 1e6,
				math.Round(msg[12]*1e6) / 1e6,
				math.Round(msg[13]*10) / 10,
				math.Round(msg[14]*100) / 100,
				math.Round(msg[15]*100) / 100,
				math.Round(msg[16]*100) / 100,
			})
			if spd > maxSpeed {
				maxSpeed = spd
			}
			sumSpeed += spd
		}
	}
	if len(frames) == 0 {
		return nil
	}
	return map[string]any{
		"fps":         math.Round(fps*100) / 100,
		"count":       len(offs),
		"duration":    math.Round(dur*100) / 100,
		"max_speed":   math.Round(maxSpeed*10) / 10,
		"avg_speed":   math.Round(sumSpeed/float64(len(frames))*10) / 10,
		"brake_ratio": math.Round(float64(brakes)*1000/float64(len(frames))) / 10,
		"frames":      frames,
	}
}

func (s *Server) telemetry(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		writeJSON(w, 404, map[string]any{"ok": false, "reason": "bad-path"})
		return
	}
	cat, name, fn, ok := parseMediaURL(p)
	if !ok {
		writeJSON(w, 404, map[string]any{"ok": false, "reason": "bad-path"})
		return
	}
	local, imgRel := s.resolve(cat, name, fn)
	if local == "" && imgRel != "" {
		// 镜像内文件先落到本地缓存（带缓存复用），再给 ffprobe 读 SEI。
		if p, err := s.materialize(cat + "/" + name + "/" + fn); err == nil {
			local = p
		}
	}
	if local == "" {
		writeJSON(w, 404, map[string]any{"ok": false, "reason": "bad-path"})
		return
	}
	st, err := os.Stat(local)
	if err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "reason": "bad-path"})
		return
	}
	tdir := filepath.Join(s.Cfg.CacheDir, "tel-cache")
	_ = os.MkdirAll(tdir, 0o755)
	h := md5.Sum([]byte(fmt.Sprintf("%s|%d|%d", local, st.ModTime().UnixNano(), st.Size())))
	cache := filepath.Join(tdir, hex.EncodeToString(h[:])+".json")
	if data, err := os.ReadFile(cache); err == nil {
		var v map[string]any
		if json.Unmarshal(data, &v) == nil {
			writeJSON(w, 200, v)
			return
		}
	}
	telMu.Lock()
	defer telMu.Unlock()
	if data, err := os.ReadFile(cache); err == nil {
		var v map[string]any
		if json.Unmarshal(data, &v) == nil {
			writeJSON(w, 200, v)
			return
		}
	}
	tel := s.parseTelemetry(local)
	if tel == nil {
		writeJSON(w, 200, map[string]any{"ok": false, "reason": "no-sei"})
		return
	}
	tel["ok"] = true
	data, _ := json.Marshal(tel)
	_ = os.WriteFile(cache+".tmp", data, 0o644)
	_ = os.Rename(cache+".tmp", cache)
	writeJSON(w, 200, tel)
}
