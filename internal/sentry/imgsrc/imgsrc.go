// Package imgsrc 只读访问 teslacam.img 里的文件，不 mount、不写镜像。
//
// 虚拟 U 盘由 USB gadget 独占导出给车机，Linux 侧不能再挂载 exFAT（非日志卷，
// 双挂载会互毁）。backing 文件本身可以只读打开：这里按 exFAT 规范解析引导扇区、
// FAT 与目录项，给网页取流层提供“是否存在、多大、按字节区间读”的能力。
//
// 全程 ReadAt 只读，不碰 UDC，不挂载。目录树与簇链做短缓存（默认 20 秒）。
package imgsrc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

const (
	endOfChain = 0xFFFFFFF7
)

// Entry 是 exFAT 目录项里的一条文件/目录记录。
type Entry struct {
	Name       string
	IsDir      bool
	Cluster    uint32
	Size       uint64
	VDL        uint64
	MTime      int64
	NoFATChain bool
	Valid      bool
}

type dirCacheItem struct {
	at      time.Time
	entries []*Entry
}

type entryCacheItem struct {
	at time.Time
	e  *Entry
}

// Source 是一个镜像文件的只读视图。
type Source struct {
	path string
	f    *os.File
	base int64

	partOffset   uint64
	volLen       uint64
	fatOffset    uint32
	fatLen       uint32
	heapOffset   uint32
	clusterCount uint32
	rootCluster  uint32
	volFlags     uint16
	bytesPerSec  uint32
	clusterSize  uint32
	numFATs      uint8
	activeFAT    uint32
	heapByte     int64

	ttl time.Duration

	// StreamBPS 返回原片直读的全局带宽上限（字节/秒）；<=0 表示不限速。
	// 只作用于 Open() 返回的流式 Reader，不影响目录/FAT/元数据读取。
	StreamBPS func() int64

	limMu   sync.Mutex
	limNext time.Time

	mu         sync.Mutex
	dirCache   map[[2]uint64]dirCacheItem
	entryCache map[string]entryCacheItem
	clusCache  map[string]struct {
		at time.Time
		v  []uint32
	}
}

// Open 打开并解析一个 exFAT 卷（支持整盘镜像里的 MBR 分区偏移）。
func Open(path string, ttl time.Duration) (*Source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	s := &Source{
		path: path, f: f, ttl: ttl,
		dirCache:   map[[2]uint64]dirCacheItem{},
		entryCache: map[string]entryCacheItem{},
		clusCache: map[string]struct {
			at time.Time
			v  []uint32
		}{},
	}
	if ttl <= 0 {
		s.ttl = 20 * time.Second
	}
	if err := s.parse(); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

func (s *Source) parse() error {
	vbr := make([]byte, 512)
	if _, err := s.f.ReadAt(vbr, 0); err != nil {
		return fmt.Errorf("读取镜像引导扇区: %w", err)
	}
	if string(vbr[3:11]) != "EXFAT   " {
		lba := binary.LittleEndian.Uint32(vbr[446+8:])
		s.base = int64(lba) * 512
		if _, err := s.f.ReadAt(vbr, s.base); err != nil {
			return fmt.Errorf("读取分区引导扇区: %w", err)
		}
	}
	if string(vbr[3:11]) != "EXFAT   " {
		return errors.New("不是 exFAT 卷")
	}
	s.partOffset = binary.LittleEndian.Uint64(vbr[64:])
	s.volLen = binary.LittleEndian.Uint64(vbr[72:])
	s.fatOffset = binary.LittleEndian.Uint32(vbr[80:])
	s.fatLen = binary.LittleEndian.Uint32(vbr[84:])
	s.heapOffset = binary.LittleEndian.Uint32(vbr[88:])
	s.clusterCount = binary.LittleEndian.Uint32(vbr[92:])
	s.rootCluster = binary.LittleEndian.Uint32(vbr[96:])
	s.volFlags = binary.LittleEndian.Uint16(vbr[106:])
	s.bytesPerSec = 1 << vbr[108]
	s.clusterSize = s.bytesPerSec << vbr[109]
	s.numFATs = vbr[110]
	s.activeFAT = s.fatOffset
	if s.numFATs > 1 && s.volFlags&0x1 != 0 {
		s.activeFAT += s.fatLen
	}
	s.heapByte = int64(s.heapOffset) * int64(s.bytesPerSec)
	if s.bytesPerSec < 512 || s.clusterSize < s.bytesPerSec {
		return errors.New("exFAT 扇区/簇参数异常")
	}
	return nil
}

func (s *Source) pread(n int, off int64) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := s.f.ReadAt(buf, off+s.base); err != nil && err != io.EOF {
		return nil, err
	}
	return buf, nil
}

func (s *Source) clusterOff(c uint32) int64 {
	return s.heapByte + int64(c-2)*int64(s.clusterSize)
}

func (s *Source) readCluster(c uint32) ([]byte, error) {
	buf := make([]byte, s.clusterSize)
	if _, err := s.f.ReadAt(buf, s.clusterOff(c)+s.base); err != nil && err != io.EOF {
		return nil, err
	}
	return buf, nil
}

func (s *Source) fatNext(c uint32) uint32 {
	off := int64(s.activeFAT)*int64(s.bytesPerSec) + int64(c)*4
	buf := make([]byte, 4)
	if _, err := s.f.ReadAt(buf, off+s.base); err != nil && err != io.EOF {
		return 0xFFFFFFFF
	}
	return binary.LittleEndian.Uint32(buf)
}

func (s *Source) chain(first uint32, max int) []uint32 {
	if first < 2 {
		return nil
	}
	if max <= 0 {
		max = int(s.clusterCount)
	}
	out := make([]uint32, 0, min(max, 4096))
	c := first
	for c >= 2 && c < s.clusterCount+2 && len(out) < max {
		out = append(out, c)
		nxt := s.fatNext(c)
		if nxt >= endOfChain || nxt < 2 || nxt == c {
			break
		}
		c = nxt
	}
	return out
}

func (s *Source) clustersFor(e *Entry) []uint32 {
	n := int((e.Size + uint64(s.clusterSize) - 1) / uint64(s.clusterSize))
	if n <= 0 {
		return nil
	}
	if e.NoFATChain {
		out := make([]uint32, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, e.Cluster+uint32(i))
		}
		return out
	}
	return s.chain(e.Cluster, n)
}

func setChecksum(buf []byte) uint16 {
	var cs uint16
	for i, b := range buf {
		if i == 2 || i == 3 {
			continue
		}
		cs = (cs << 15) | (cs >> 1)
		cs += uint16(b)
	}
	return cs
}

func dosTime(raw uint32) int64 {
	if raw == 0 {
		return 0
	}
	sec := int(raw&0x1F) * 2
	minute := int((raw >> 5) & 0x3F)
	hour := int((raw >> 11) & 0x1F)
	day := int((raw >> 16) & 0x1F)
	month := int((raw >> 21) & 0x0F)
	year := int((raw>>25)&0x7F) + 1980
	t := time.Date(year, time.Month(month), day, hour, minute, sec, 0, time.Local)
	return t.Unix()
}

func (s *Source) listDir(cluster uint32, size uint64) []*Entry {
	var cl []uint32
	if size > 0 {
		cl = s.clustersFor(&Entry{IsDir: true, Cluster: cluster, Size: size})
	} else {
		cl = s.chain(cluster, 64)
	}
	data := make([]byte, 0, int(size))
	for _, c := range cl {
		b, err := s.readCluster(c)
		if err != nil {
			break
		}
		data = append(data, b...)
	}
	out := make([]*Entry, 0, 16)
	for i := 0; i+32 <= len(data); {
		t := data[i]
		if t == 0x00 {
			break
		}
		if t != 0x85 {
			i += 32
			continue
		}
		secCount := int(data[i+1])
		setEnd := i + 32*(1+secCount)
		if secCount < 2 || setEnd > len(data) {
			break
		}
		raw := data[i:setEnd]
		ok := setChecksum(raw) == binary.LittleEndian.Uint16(raw[2:])
		attrs := binary.LittleEndian.Uint16(raw[4:])
		mtime := dosTime(binary.LittleEndian.Uint32(raw[12:]))
		var name string
		var first uint32
		var size64, vdl uint64
		var noChain bool
		for j := 0; j < secCount; j++ {
			sec := raw[32*(1+j) : 32*(2+j)]
			switch sec[0] {
			case 0xC0:
				flags := sec[1]
				vdl = binary.LittleEndian.Uint64(sec[8:])
				first = binary.LittleEndian.Uint32(sec[20:])
				size64 = binary.LittleEndian.Uint64(sec[24:])
				noChain = flags&0x02 != 0
			case 0xC1:
				name += decodeUTF16(sec[2:32])
			}
		}
		if k := strings.IndexByte(name, 0); k >= 0 {
			name = name[:k]
		}
		if name == "" || name == "." || name == ".." {
			i = setEnd
			continue
		}
		out = append(out, &Entry{
			Name: name, IsDir: attrs&0x10 != 0, Cluster: first, Size: size64,
			VDL: vdl, MTime: mtime, NoFATChain: noChain, Valid: ok,
		})
		i = setEnd
	}
	return out
}

func decodeUTF16(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, binary.LittleEndian.Uint16(b[i:]))
	}
	return string(utf16.Decode(u))
}

func (s *Source) dir(cluster uint32, size uint64) []*Entry {
	key := [2]uint64{uint64(cluster), size}
	s.mu.Lock()
	v, ok := s.dirCache[key]
	fresh := ok && time.Since(v.at) < s.ttl
	s.mu.Unlock()
	if fresh {
		return v.entries
	}
	ents := s.listDir(cluster, size)
	s.mu.Lock()
	s.dirCache[key] = dirCacheItem{at: time.Now(), entries: ents}
	if len(s.dirCache) > 512 {
		s.dirCache = map[[2]uint64]dirCacheItem{}
	}
	s.mu.Unlock()
	return ents
}

func findEntry(ents []*Entry, name string) *Entry {
	for _, e := range ents {
		if strings.EqualFold(e.Name, name) {
			return e
		}
	}
	return nil
}

func splitRel(rel string) []string {
	rel = strings.ReplaceAll(rel, `\`, "/")
	parts := strings.Split(rel, "/")
	out := parts[:0]
	for _, p := range parts {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

// TeslaCamEntry 返回镜像根目录下的 TeslaCam 目录项。
func (s *Source) TeslaCamEntry() *Entry {
	return findEntry(s.dir(s.rootCluster, 0), "TeslaCam")
}

// Entry 按相对 TeslaCam 的路径查找条目（带 20 秒缓存）。
func (s *Source) Entry(rel string) *Entry {
	rel = strings.Join(splitRel(rel), "/")
	if rel == "" {
		return s.TeslaCamEntry()
	}
	s.mu.Lock()
	v, ok := s.entryCache[rel]
	fresh := ok && time.Since(v.at) < s.ttl
	s.mu.Unlock()
	if fresh {
		return v.e
	}
	cur := s.TeslaCamEntry()
	if cur == nil {
		return nil
	}
	for _, part := range splitRel(rel) {
		if cur == nil || !cur.IsDir {
			return nil
		}
		cur = findEntry(s.dir(cur.Cluster, cur.Size), part)
		if cur == nil {
			return nil
		}
	}
	s.mu.Lock()
	s.entryCache[rel] = entryCacheItem{at: time.Now(), e: cur}
	if len(s.entryCache) > 4096 {
		s.entryCache = map[string]entryCacheItem{}
	}
	s.mu.Unlock()
	return cur
}

// Stat 返回文件大小与 mtime（秒）。
func (s *Source) Stat(rel string) (int64, int64, bool) {
	e := s.Entry(rel)
	if e == nil || e.IsDir || !e.Valid {
		return 0, 0, false
	}
	return int64(e.Size), e.MTime, true
}

// Exists 判断镜像里是否有这个非空文件。
func (s *Source) Exists(rel string) bool {
	e := s.Entry(rel)
	return e != nil && !e.IsDir && e.Size > 0
}

// List 返回目录下有效条目名。
func (s *Source) List(rel string) []string {
	e := s.Entry(rel)
	if e == nil || !e.IsDir {
		return nil
	}
	var out []string
	for _, x := range s.dir(e.Cluster, e.Size) {
		if x.Valid {
			out = append(out, x.Name)
		}
	}
	return out
}

func (s *Source) clustersOf(e *Entry) []uint32 {
	key := fmt.Sprintf("%d|%d|%t", e.Cluster, e.Size, e.NoFATChain)
	s.mu.Lock()
	v, ok := s.clusCache[key]
	fresh := ok && time.Since(v.at) < s.ttl
	s.mu.Unlock()
	if fresh {
		return v.v
	}
	cv := s.clustersFor(e)
	s.mu.Lock()
	s.clusCache[key] = struct {
		at time.Time
		v  []uint32
	}{time.Now(), cv}
	if len(s.clusCache) > 2048 {
		s.clusCache = map[string]struct {
			at time.Time
			v  []uint32
		}{}
	}
	s.mu.Unlock()
	return cv
}

// ReadRange 读取文件的一段；越界自动截断，文件不存在返回错误。
func (s *Source) ReadRange(rel string, off, length int64) ([]byte, error) {
	e := s.Entry(rel)
	if e == nil || e.IsDir {
		return nil, os.ErrNotExist
	}
	size := int64(e.Size)
	if off >= size || length <= 0 {
		return nil, nil
	}
	if off < 0 {
		off = 0
	}
	end := size
	if length > 0 && off+length < end {
		end = off + length
	}
	cs := int64(s.clusterSize)
	clusters := s.clustersOf(e)
	idx := off / cs
	inner := off % cs
	out := make([]byte, 0, end-off)
	for pos := off; pos < end && int(idx) < len(clusters); idx++ {
		cl := clusters[idx]
		piece, err := s.readCluster(cl)
		if err != nil {
			return out, err
		}
		if int(inner) > len(piece) {
			break
		}
		n := int64(len(piece)) - inner
		if rem := end - pos; n > rem {
			n = rem
		}
		out = append(out, piece[inner:inner+n]...)
		pos += n
		inner = 0
	}
	return out, nil
}

// streamWait 按全局令牌桶节流原片读取：多个播放器共享同一个上限，
// 避免网页播放把 USB 总线占满、把车机写入拖到超时。
func (s *Source) streamWait(n int) {
	if s.StreamBPS == nil || n <= 0 {
		return
	}
	bps := s.StreamBPS()
	if bps <= 0 {
		return
	}
	s.limMu.Lock()
	now := time.Now()
	if s.limNext.Before(now) {
		s.limNext = now
	}
	s.limNext = s.limNext.Add(time.Duration(int64(n) * int64(time.Second) / bps))
	d := time.Until(s.limNext)
	s.limMu.Unlock()
	if d > 0 {
		time.Sleep(d)
	}
}

// Reader 实现 io.ReadSeeker，供 http.ServeContent 直接直出镜像原片。
type Reader struct {
	s        *Source
	e        *Entry
	clusters []uint32
	off      int64
	// 3.2.332：缓存最近读过的整簇。ffmpeg/HTTP 按 32KB 小块顺序读，
	// 簇是 128KB，不缓冲会把同一簇反复读 4 遍（读放大压垮慢速 USB 盘）。
	buf   []byte
	bufCl uint32
	bufOK bool
}

// Open 打开镜像里的一个文件用于 Range 直出。
func (s *Source) Open(rel string) (*Reader, error) {
	e := s.Entry(rel)
	if e == nil || e.IsDir || e.Size == 0 {
		return nil, os.ErrNotExist
	}
	return &Reader{s: s, e: e, clusters: s.clustersOf(e)}, nil
}

func (r *Reader) Read(p []byte) (int, error) {
	size := int64(r.e.Size)
	if r.off >= size {
		return 0, io.EOF
	}
	cs := int64(r.s.clusterSize)
	idx := r.off / cs
	inner := r.off % cs
	if idx >= int64(len(r.clusters)) {
		return 0, io.EOF
	}
	cl := r.clusters[idx]
	var data []byte
	if r.bufOK && r.bufCl == cl {
		data = r.buf
	} else {
		var err error
		data, err = r.s.readCluster(cl)
		if err != nil {
			return 0, err
		}
		r.buf, r.bufCl, r.bufOK = data, cl, true
	}
	if inner >= int64(len(data)) {
		return 0, io.EOF
	}
	n := copy(p, data[inner:])
	if int64(n) > size-r.off {
		n = int(size - r.off)
	}
	r.off += int64(n)
	r.s.streamWait(n)
	if r.off >= size {
		return n, io.EOF
	}
	return n, nil
}

func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.off + offset
	case io.SeekEnd:
		abs = int64(r.e.Size) + offset
	default:
		return 0, errors.New("seek: 无效的 whence")
	}
	if abs < 0 {
		return 0, errors.New("seek: 负偏移")
	}
	r.off = abs
	return abs, nil
}

func (r *Reader) Size() int64    { return int64(r.e.Size) }
func (r *Reader) ModTime() int64 { return r.e.MTime }

// Close 关闭镜像句柄。
func (s *Source) Close() error { return s.f.Close() }

var (
	sharedMu sync.Mutex
	shared   = map[string]*Source{}
)

// Shared 按镜像路径复用同一个只读视图。
func Shared(path string, ttl time.Duration) (*Source, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if s, ok := shared[path]; ok {
		return s, nil
	}
	s, err := Open(path, ttl)
	if err != nil {
		return nil, err
	}
	shared[path] = s
	return s, nil
}

// Drop 关闭并移除共享视图（镜像重建/换盘后调用）。
func Drop(path string) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if s, ok := shared[path]; ok {
		_ = s.Close()
		delete(shared, path)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
