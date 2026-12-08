package building

// 大 .schematic（MCEdit 布局：Blocks/Data 字节数组）的流式区域源。
//
// 目的：2 GB 以上的建筑一次性把 Blocks 数组读进内存会吃掉几个 G。
// 这里解压一次到临时文件，之后只按片（64×H×64 左右）读需要的字节，
// 内存占用 = 一个片的体积 + 少量缓冲，和文件大小无关。
//
// 目前只覆盖 MCEdit 布局（Blocks/Data/AddBlocks）；Sponge .schem 的
// BlockData 是 varint 流，随机访问代价高，继续走 OpenSchemSource 全量解析。

import (
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

type StreamSource struct {
	f       *os.File
	tmpPath string // 非空表示用完要删
	w, h, l int
	offX    int32
	offY    int32
	offZ    int32

	blocksOff, blocksLen int64
	dataOff, dataLen     int64
	addOff, addLen       int64

	mu sync.Mutex
}

// ErrNotStreamable 表示这份文件不适合流式区域读（例如 Sponge 布局）。
var ErrNotStreamable = errors.New("该 schematic 布局不支持流式读取")

// OpenStreamSchem 打开 MCEdit 布局的 .schematic/.schem，流式读取。
func OpenStreamSchem(path string) (*StreamSource, error) {
	src, cleanup, err := openMaybeGzip(path)
	if err != nil {
		return nil, err
	}
	// cleanup 在失败时也要执行
	ok := false
	defer func() {
		if !ok {
			if cleanup != nil {
				cleanup()
			}
		}
	}()

	st, err := scanMCEditHeader(src)
	if err != nil {
		return nil, err
	}
	s := &StreamSource{w: st.width, h: st.height, l: st.length,
		offX: st.offX, offY: st.offY, offZ: st.offZ,
		blocksOff: st.blocksOff, blocksLen: st.blocksLen,
		dataOff: st.dataOff, dataLen: st.dataLen,
		addOff: st.addOff, addLen: st.addLen,
		f: src}
	if cleanup != nil {
		s.tmpPath = src.Name()
	}
	ok = true
	return s, nil
}

// openMaybeGzip gzip 文件先解压到临时文件；普通文件直接打开。
func openMaybeGzip(path string) (*os.File, func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(f, head); err != nil {
		f.Close()
		return nil, nil, err
	}
	_, _ = f.Seek(0, io.SeekStart)
	if !(head[0] == 0x1f && head[1] == 0x8b) {
		return f, func() { f.Close() }, nil
	}
	// gzip 尾 4 字节 = 解压后大小；用它当解析进度总量（进度条在解压阶段就有）
	isize := int64(0)
	if st, serr := f.Stat(); serr == nil && st.Size() >= 4 {
		if _, serr := f.Seek(-4, io.SeekEnd); serr == nil {
			var tail [4]byte
			if _, rerr := io.ReadFull(f, tail[:]); rerr == nil {
				isize = int64(uint32(tail[0]) | uint32(tail[1])<<8 | uint32(tail[2])<<16 | uint32(tail[3])<<24)
			}
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, nil, err
	}
	beginParseProgress(isize)
	zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("gzip 解压失败: %w", err)
	}
	tmp, err := os.CreateTemp("", "nc-stream-*.nbt")
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	_, cerr := io.Copy(tmp, wrapProgress(zr))
	zr.Close()
	f.Close()
	if cerr != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, nil, cerr
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, nil, err
	}
	cleanup := func() { tmp.Close(); os.Remove(tmp.Name()) }
	return tmp, cleanup, nil
}

type streamHeader struct {
	width, height, length           int
	offX, offY, offZ                int32
	blocksOff, blocksLen            int64
	dataOff, dataLen                int64
	addOff, addLen                  int64
	sponge                          bool
}

type fileReader struct {
	f   *os.File
	pos int64
}

func (r *fileReader) readN(n int64) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(r.f, buf); err != nil {
		return nil, err
	}
	r.pos += n
	return buf, nil
}
func (r *fileReader) readByte() (byte, error) {
	b, err := r.readN(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}
func (r *fileReader) readInt16() (int16, error) {
	b, err := r.readN(2)
	if err != nil {
		return 0, err
	}
	return int16(uint16(b[0])<<8 | uint16(b[1])), nil
}
func (r *fileReader) readInt32() (int32, error) {
	b, err := r.readN(4)
	if err != nil {
		return 0, err
	}
	return int32(uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])), nil
}
func (r *fileReader) readString() (string, error) {
	l, err := r.readInt16()
	if err != nil {
		return "", err
	}
	if l <= 0 {
		return "", nil
	}
	b, err := r.readN(int64(l))
	if err != nil {
		return "", err
	}
	return string(b), nil
}
func (r *fileReader) skip(n int64) error {
	if n <= 0 {
		return nil
	}
	if _, err := r.f.Seek(n, io.SeekCurrent); err != nil {
		return err
	}
	r.pos += n
	return nil
}

// skipPayloadElements 已经消费了 list 头，只跳过剩余元素
func (r *fileReader) skipPayloadElements(elem byte, n int32) error {
	if elem == tagEnd || n <= 0 {
		return nil
	}
	for i := int32(0); i < n; i++ {
		if err := r.skipPayload(elem); err != nil {
			return err
		}
	}
	return nil
}

func (r *fileReader) skipPayload(typ byte) error {
	switch typ {
	case tagByte:
		_, err := r.readByte()
		return err
	case tagShort:
		_, err := r.readN(2)
		return err
	case tagInt, tagFloat:
		_, err := r.readN(4)
		return err
	case tagLong, tagDouble:
		_, err := r.readN(8)
		return err
	case tagByteArray, tagIntArray, tagLongArray:
		n, err := r.readInt32()
		if err != nil {
			return err
		}
		mult := int64(1)
		if typ == tagIntArray {
			mult = 4
		} else if typ == tagLongArray {
			mult = 8
		}
		return r.skip(int64(n) * mult)
	case tagString:
		_, err := r.readString()
		return err
	case tagList:
		et, err := r.readByte()
		if err != nil {
			return err
		}
		l, err := r.readInt32()
		if err != nil {
			return err
		}
		if et == tagEnd || l <= 0 {
			return nil
		}
		for i := int32(0); i < l; i++ {
			if err := r.skipPayload(et); err != nil {
				return err
			}
		}
		return nil
	case tagCompound:
		for {
			t, err := r.readByte()
			if err != nil {
				return err
			}
			if t == tagEnd {
				return nil
			}
			if _, err := r.readString(); err != nil {
				return err
			}
			if err := r.skipPayload(t); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("未知标签类型 %d", typ)
}

// scanMCEditHeader 只读头部：记录 Blocks/Data/AddBlocks 在解压流里的偏移。
func scanMCEditHeader(f *os.File) (*streamHeader, error) {
	r := &fileReader{f: f}
	t, err := r.readByte()
	if err != nil {
		return nil, err
	}
	if t != tagCompound {
		return nil, fmt.Errorf("不是 NBT 复合根（tag=%d）", t)
	}
	if _, err := r.readString(); err != nil {
		return nil, err
	}
	h := &streamHeader{}
	for {
		ft, err := r.readByte()
		if err != nil {
			return nil, err
		}
		if ft == tagEnd {
			break
		}
		name, err := r.readString()
		if err != nil {
			return nil, err
		}
		switch name {
		case "Width":
			v, err := r.readInt16()
			if err != nil {
				return nil, err
			}
			h.width = int(v)
		case "Height":
			v, err := r.readInt16()
			if err != nil {
				return nil, err
			}
			h.height = int(v)
		case "Length":
			v, err := r.readInt16()
			if err != nil {
				return nil, err
			}
			h.length = int(v)
		case "WEOffsetX":
			v, err := r.readInt32()
			if err != nil {
				return nil, err
			}
			h.offX = v
		case "WEOffsetY":
			v, err := r.readInt32()
			if err != nil {
				return nil, err
			}
			h.offY = v
		case "WEOffsetZ":
			v, err := r.readInt32()
			if err != nil {
				return nil, err
			}
			h.offZ = v
		case "Blocks", "Data", "AddBlocks", "Add", "BlockData", "Palette":
			if name == "Palette" {
				// Sponge 布局：不流式
				h.sponge = true
			}
			if name == "Blocks" || name == "Data" || name == "AddBlocks" || name == "Add" {
				var n int64
				switch ft {
				case tagByteArray:
					v, err := r.readInt32()
					if err != nil {
						return nil, err
					}
					n = int64(v)
				case tagList:
					// 有些导出器/gophertunnel 把 []byte 写成 List<Byte>
					et, err := r.readByte()
					if err != nil {
						return nil, err
					}
					l, err := r.readInt32()
					if err != nil {
						return nil, err
					}
					if et != tagByte || l <= 0 {
						if err := r.skipPayloadElements(et, l); err != nil {
							return nil, err
						}
						continue
					}
					n = int64(l)
				default:
					if err := r.skipPayload(ft); err != nil {
						return nil, err
					}
					continue
				}
				off := r.pos
				if err := r.skip(n); err != nil {
					return nil, err
				}
				switch name {
				case "Blocks":
					h.blocksOff, h.blocksLen = off, int64(n)
				case "Data":
					h.dataOff, h.dataLen = off, int64(n)
				case "AddBlocks", "Add":
					h.addOff, h.addLen = off, int64(n)
				}
				continue
			}
			if err := r.skipPayload(ft); err != nil {
				return nil, err
			}
		default:
			if err := r.skipPayload(ft); err != nil {
				return nil, err
			}
		}
	}
	if h.sponge {
		return nil, ErrNotStreamable
	}
	if h.width <= 0 || h.height <= 0 || h.length <= 0 {
		return nil, fmt.Errorf("缺少 Width/Height/Length（不是 .schematic）")
	}
	total := int64(h.width) * int64(h.height) * int64(h.length)
	if h.blocksLen < total {
		return nil, fmt.Errorf("Blocks 长度不足：%d < %d", h.blocksLen, total)
	}
	if h.dataLen > 0 && h.dataLen < total {
		// Data 短了按 0 补齐即可，不报错
	}
	h.blocksLen = total
	if h.dataLen > total {
		h.dataLen = total
	}
	if h.addLen > (total+1)/2 {
		h.addLen = (total + 1) / 2
	}
	return h, nil
}

func (s *StreamSource) Size() (int, int, int) { return s.w, s.h, s.l }

func (s *StreamSource) Stat() (int, int) {
	total := s.w * s.h * s.l
	if int64(total) <= 0 {
		return 0, 0
	}
	// 大文件不做全量扫描：逐字节扫 2.4 GB 的临时文件要几十秒，
	// 启动导入前会卡在那里。这里按抽样估算（误差 <2%），小文件仍精确统计。
	const exactLimit = 32 << 20 // 32MB
	if s.blocksLen <= exactLimit {
		return s.statRange(0, s.blocksLen)
	}
	const sample = 64 << 10
	stride := s.blocksLen / 128
	if stride < sample {
		stride = sample
	}
	nonAir := 0
	var sampled int64
	for off := int64(0); off < s.blocksLen; off += stride {
		n := int64(sample)
		if off+n > s.blocksLen {
			n = s.blocksLen - off
		}
		if n <= 0 {
			break
		}
		na, _ := s.statRange(off, n)
		nonAir += na
		sampled += n
	}
	if sampled == 0 {
		return 0, total
	}
	est := int(float64(nonAir) / float64(sampled) * float64(s.blocksLen))
	if est > total {
		est = total
	}
	return est, total
}

// statRange 精确统计 [off, off+n) 范围内的非空气方块（单线程读）。
func (s *StreamSource) statRange(off, n int64) (int, int) {
	buf := make([]byte, 256<<10)
	nonAir := 0
	idx := int64(0)
	var addBuf []byte
	if s.addLen > 0 {
		addBuf = make([]byte, len(buf)/2+1)
	}
	for idx < n {
		k := int64(len(buf))
		if n-idx < k {
			k = n - idx
		}
		pos := off + idx
		s.mu.Lock()
		_, e := s.f.ReadAt(buf[:k], s.blocksOff+pos)
		if addBuf != nil {
			an := (k + 1) / 2
			if _, ae := s.f.ReadAt(addBuf[:an], s.addOff+pos/2); ae != nil && ae != io.EOF {
				addBuf = nil
			}
		}
		s.mu.Unlock()
		if e != nil && e != io.EOF {
			break
		}
		for i := int64(0); i < k; i++ {
			id := int(buf[i])
			if addBuf != nil {
				p := pos + i
				hi := addBuf[p/2-pos/2]
				if p%2 == 0 {
					id |= int(hi&0x0f) << 8
				} else {
					id |= int(hi>>4) << 8
				}
			}
			if id != 0 {
				nonAir++
			}
		}
		idx += k
	}
	return nonAir, int(n)
}

// Region 读一片（z/x/y 局部坐标），返回的 Volume 只含这一片。
func (s *StreamSource) Region(r Region) (*Volume, error) {
	if r.W <= 0 || r.H <= 0 || r.L <= 0 {
		return nil, fmt.Errorf("区域尺寸非法: %dx%dx%d", r.W, r.H, r.L)
	}
	if r.X0 < 0 || r.Y0 < 0 || r.Z0 < 0 ||
		r.X0+r.W > s.w || r.Y0+r.H > s.h || r.Z0+r.L > s.l {
		return nil, fmt.Errorf("区域越界")
	}
	v := &Volume{Width: r.W, Height: r.H, Length: r.L, Format: "MCEdit .schematic (stream)", Palette: []string{""}}
	v.Offset = [3]int{int(s.offX), int(s.offY), int(s.offZ)}
	v.Index = make([]int32, r.W*r.H*r.L)
	pal := map[string]int32{"": 0}
	addName := func(name string) int32 {
		if i, ok := pal[name]; ok {
			return i
		}
		i := int32(len(v.Palette))
		v.Palette = append(v.Palette, name)
		pal[name] = i
		return i
	}
	row := make([]byte, r.W)
	var dataBuf, addBuf []byte
	if s.dataLen > 0 {
		dataBuf = make([]byte, r.W)
	}
	if s.addLen > 0 {
		addBuf = make([]byte, (r.W+1)/2)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for y := 0; y < r.H; y++ {
		for z := 0; z < r.L; z++ {
			base := int64(s.w)*(int64(y+r.Y0)*int64(s.l)+int64(z+r.Z0)) + int64(r.X0)
			if _, err := s.f.ReadAt(row, s.blocksOff+base); err != nil && err != io.EOF {
				return nil, err
			}
			if dataBuf != nil {
				if _, err := s.f.ReadAt(dataBuf, s.dataOff+base); err != nil && err != io.EOF {
					dataBuf = nil
				}
			}
			if addBuf != nil {
				if _, err := s.f.ReadAt(addBuf, s.addOff+base/2); err != nil && err != io.EOF {
					addBuf = nil
				}
			}
			for x := 0; x < r.W; x++ {
				id := int(row[x])
				if addBuf != nil {
					p := base + int64(x)
					hi := addBuf[p/2-base/2]
					if p%2 == 0 {
						id |= int(hi&0x0f) << 8
					} else {
						id |= int(hi>>4) << 8
					}
				}
				if id == 0 {
					continue
				}
				data := 0
				if dataBuf != nil {
					data = int(dataBuf[x])
				}
				name := LegacyName(id, data)
				if name == "" || name == "minecraft:air" {
					continue
				}
				v.Index[(y*r.L+z)*r.W+x] = addName(name)
			}
		}
	}
	return v, nil
}

func (s *StreamSource) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
	if s.tmpPath != "" {
		os.Remove(s.tmpPath)
		s.tmpPath = ""
	}
	return nil
}
