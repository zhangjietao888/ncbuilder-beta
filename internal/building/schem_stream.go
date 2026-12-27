package building

// 大体积 .schematic / .schem 的流式解析。
//
// 为什么需要：
//   赛博朋克城.schematic 解压后有 1.5 GB，里面光是 TileEntities / Entities
//   就是几十万个实体。先把整份 NBT 解成 map[string]any 再取值，
//   内存直接爆掉，而且解码器会一路往深处递归（报 maximum nesting depth）。
//
// 做法：按标签顺序边读边丢，只保留真正需要的几个字段
//   Width / Height / Length / Materials / Blocks / Data / AddBlocks
//   Palette / BlockData / BlockEntities(跳过)
//
// 标签格式是 Java 大端 NBT，不做任何“通用对象”构造。

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
)

// tag 常量
const (
	tagEnd       = 0
	tagByte      = 1
	tagShort     = 2
	tagInt       = 3
	tagLong      = 4
	tagFloat     = 5
	tagDouble    = 6
	tagByteArray = 7
	tagString    = 8
	tagList      = 9
	tagCompound  = 10
	tagIntArray  = 11
	tagLongArray = 12
)

// nbtReader 大端 NBT 顺序读取器
type nbtReader struct {
	r *bufio.Reader
}

// newNBTReader 建读取器
func newNBTReader(data []byte) *nbtReader {
	return &nbtReader{r: bufio.NewReaderSize(bytes.NewReader(data), 1<<20)}
}

// readByte 读 1 字节
func (n *nbtReader) readByte() (byte, error) { return n.r.ReadByte() }

// readN 读 cnt 字节
func (n *nbtReader) readN(cnt int) ([]byte, error) {
	buf := make([]byte, cnt)
	if _, err := io.ReadFull(n.r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// readU16 读大端 u16
func (n *nbtReader) readU16() (uint16, error) {
	b, err := n.readN(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b), nil
}

// readI32 读大端 i32
func (n *nbtReader) readI32() (int32, error) {
	b, err := n.readN(4)
	if err != nil {
		return 0, err
	}
	return int32(binary.BigEndian.Uint32(b)), nil
}

// readString 读 NBT 字符串
func (n *nbtReader) readString() (string, error) {
	l, err := n.readU16()
	if err != nil {
		return "", err
	}
	if l == 0 {
		return "", nil
	}
	b, err := n.readN(int(l))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// skipPayload 跳过指定类型的负载
func (n *nbtReader) skipPayload(typ byte) error {
	switch typ {
	case tagByte:
		_, err := n.readByte()
		return err
	case tagShort:
		_, err := n.readN(2)
		return err
	case tagInt, tagFloat:
		_, err := n.readN(4)
		return err
	case tagLong, tagDouble:
		_, err := n.readN(8)
		return err
	case tagByteArray:
		l, err := n.readI32()
		if err != nil {
			return err
		}
		return n.discard(int64(l))
	case tagString:
		_, err := n.readString()
		return err
	case tagIntArray:
		l, err := n.readI32()
		if err != nil {
			return err
		}
		return n.discard(int64(l) * 4)
	case tagLongArray:
		l, err := n.readI32()
		if err != nil {
			return err
		}
		return n.discard(int64(l) * 8)
	case tagList:
		et, err := n.readByte()
		if err != nil {
			return err
		}
		l, err := n.readI32()
		if err != nil {
			return err
		}
		if et == tagEnd || l <= 0 {
			return nil
		}
		for i := int32(0); i < l; i++ {
			if err := n.skipPayload(et); err != nil {
				return err
			}
		}
		return nil
	case tagCompound:
		for {
			t, err := n.readByte()
			if err != nil {
				return err
			}
			if t == tagEnd {
				return nil
			}
			if _, err := n.readString(); err != nil {
				return err
			}
			if err := n.skipPayload(t); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("未知标签类型 %d", typ)
}

// discard 丢 cnt 字节
func (n *nbtReader) discard(cnt int64) error {
	if cnt <= 0 {
		return nil
	}
	_, err := io.CopyN(io.Discard, n.r, cnt)
	return err
}

// schemData 从 .schematic / .schem 里抽出来的原始数据
type schemData struct {
	width, height, length int
	materials             string
	blocks                []byte
	data                  []byte
	addBlocks             []byte
	palette               map[string]int32 // Sponge 调色板
	blockData             []byte           // Sponge 索引流
	isSponge              bool
	offX, offY, offZ      int32 // WEOffset（文件自带偏移）
	// Sponge 没有 blocks 字节数组，只有 BlockData 的 varint 流。
	// 切片区要用它，先解一次缓存下来（0 = 空气）。
	spongeIdx  []uint16
	spongeDone bool

	// statOnly 为 true 时把 Blocks 流式数掉，不留字节数组
	statOnly   bool
	statNonAir int64
}

// Region 指定只取文件里的一块（用于超大建筑分段导入）
type Region struct {
	X0, Y0, Z0 int
	W, H, L    int
}

// Empty 是否没指定（0 尺寸）
func (r Region) Empty() bool { return r.W <= 0 || r.H <= 0 || r.L <= 0 }

// OpenStat 只统计，不建索引数组
//
// 超大文件（上亿格）用它看看有多少非空气方块，判断能不能导。
// 返回的 Volume 只有 Width/Height/Length 是有效值，Index 为空。
func OpenStat(path string) (*Volume, error) {
	// BDX 有自己的统计入口（不建索引）
	if strings.HasSuffix(strings.ToLower(path), ".bdx") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读文件失败: %w", err)
		}
		return OpenBDXStat(raw)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读文件失败: %w", err)
	}
	defer f.Close()

	head, err := peekHead(f)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if head[0] == 0x1f && head[1] == 0x8b {
		// gzip 最后 4 字节是解压后大小（ISIZE），拿来当解析进度的分母
		total := int64(0)
		if st, serr := f.Stat(); serr == nil && st.Size() >= 4 {
			if _, serr := f.Seek(-4, io.SeekEnd); serr == nil {
				var tail [4]byte
				if _, rerr := io.ReadFull(f, tail[:]); rerr == nil {
					total = int64(uint32(tail[0]) | uint32(tail[1])<<8 | uint32(tail[2])<<16 | uint32(tail[3])<<24)
				}
			}
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		beginParseProgress(total)
		zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
		if err != nil {
			return nil, fmt.Errorf("gzip 解压失败: %w", err)
		}
		defer zr.Close()
		rd = wrapProgress(zr)
	} else {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if st, serr := f.Stat(); serr == nil {
			beginParseProgress(st.Size())
		}
		rd = wrapProgress(f)
	}
	sd, err := parseSchematicMode(newNBTReaderFromReader(rd), true)
	if err != nil {
		return nil, err
	}
	total := sd.width * sd.height * sd.length
	if os.Getenv("NC_NBT_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "[stat] w=%d h=%d l=%d total=%d len(blocks)=%d len(data)=%d\n",
			sd.width, sd.height, sd.length, total, len(sd.blocks), len(sd.data))
	}

	// 只统计非空气（MCEdit：id != 0；Sponge：索引对应的名字不是 air）
	nonAir := 0
	if sd.statOnly {
		// 流式模式：Blocks / BlockData 都已经边读边数掉了，没留在内存里
		nonAir = int(sd.statNonAir)
	} else if sd.isSponge {
		names := make([]string, 0)
		for name, i := range sd.palette {
			for int(i) >= len(names) {
				names = append(names, "")
			}
			names[i] = name
		}
		pos := 0
		for {
			val, n := readVarint(sd.blockData, pos)
			if n <= 0 {
				break
			}
			pos += n
			if int(val) < len(names) && names[val] != "" && !strings.HasSuffix(names[val], ":air") {
				nonAir++
			}
		}
	} else {
		limit := len(sd.blocks)
		if limit > total {
			limit = total
		}
		firstNonZero := -1
		for i := 0; i < limit; i++ {
			if sd.blocks[i] != 0 {
				nonAir++
				if firstNonZero < 0 {
					firstNonZero = i
				}
			}
		}
		if os.Getenv("NC_NBT_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "[stat] 第一个非空气 index=%d value=%d\n",
				firstNonZero, func() int {
					if firstNonZero >= 0 {
						return int(sd.blocks[firstNonZero])
					}
					return 0
				}())
			fmt.Fprintf(os.Stderr, "[stat] Data 前 8 字节: %v\n", sd.data[:min(8, len(sd.data))])
		}
	}

	v := &Volume{
		Width: sd.width, Height: sd.height, Length: sd.length,
		Format:  "统计",
		Offset:  [3]int{int(sd.offX), int(sd.offY), int(sd.offZ)},
		Palette: []string{""},
	}
	v.StatBlocks = nonAir
	v.StatTotal = total
	return v, nil
}

// OpenRegion 只解析 .schematic / .schem 里的一块区域
//
// 超大建筑（比如 1971x256x1562 的城市）整份展开要 3GB 内存，
// 这里只把需要的那一块做成 Volume，其余数据读一遍就丢。
func OpenRegion(path string, reg Region) (*Volume, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读文件失败: %w", err)
	}
	defer f.Close()

	head, err := peekHead(f)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if head[0] == 0x1f && head[1] == 0x8b {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
		if err != nil {
			return nil, fmt.Errorf("gzip 解压失败: %w", err)
		}
		defer zr.Close()
		rd = zr
	} else {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		rd = f
	}

	sd, err := parseSchematic(newNBTReaderFromReader(rd))
	if err != nil {
		return nil, err
	}
	return buildSchematicRegion(sd, reg)
}

// openSchematicStream 流式解析 .schematic / .schem
func openSchematicStream(path string) (*Volume, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读文件失败: %w", err)
	}
	defer f.Close()

	var rd io.Reader = bufio.NewReaderSize(f, 1<<20)
	head, err := peekHead(f)
	if err != nil {
		return nil, err
	}
	if head[0] == 0x1f && head[1] == 0x8b {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
		if err != nil {
			return nil, fmt.Errorf("gzip 解压失败: %w", err)
		}
		defer zr.Close()
		rd = zr
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	sd, err := parseSchematic(newNBTReaderFromReader(rd))
	if err != nil {
		return nil, err
	}
	return buildSchematicVolume(sd)
}

// peekHead 读文件头 2 字节（不改位置）
func peekHead(f *os.File) ([2]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return h, fmt.Errorf("读文件头失败: %w", err)
	}
	return h, nil
}

// newNBTReaderFromReader 用任意 reader 建读取器
func newNBTReaderFromReader(r io.Reader) *nbtReader {
	if br, ok := r.(*bufio.Reader); ok {
		return &nbtReader{r: br}
	}
	return &nbtReader{r: bufio.NewReaderSize(r, 1<<20)}
}

// parseSchematic 按字段名挑着读，其余全部跳过
func parseSchematic(n *nbtReader) (*schemData, error) {
	return parseSchematicMode(n, false)
}

// parseSchematicMode statOnly=true 时不保留 Blocks/Data/AddBlocks 字节数组，
// 只沿途统计非空气方块数。用于 check 这类「只验证能不能解析」的场景。
func parseSchematicMode(n *nbtReader, statOnly bool) (*schemData, error) {
	rootType, err := n.readByte()
	if err != nil {
		return nil, fmt.Errorf("NBT 头读取失败: %w", err)
	}
	if rootType != tagCompound {
		return nil, fmt.Errorf("不是 NBT 复合根（tag=%d）", rootType)
	}
	if _, err := n.readString(); err != nil { // 根名字
		return nil, err
	}

	sd := &schemData{statOnly: statOnly}
	for {
		t, err := n.readByte()
		if err != nil {
			return nil, fmt.Errorf("NBT 读取中断: %w", err)
		}
		if t == tagEnd {
			return sd, nil
		}
		name, err := n.readString()
		if err != nil {
			return nil, err
		}

		if os.Getenv("NC_NBT_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "[nbt] field=%q type=%d\n", name, t)
		}
		switch name {
		case "Width":
			v, err := n.readN(2)
			if err != nil {
				return nil, err
			}
			sd.width = int(int16(binary.BigEndian.Uint16(v)))
		case "Height":
			v, err := n.readN(2)
			if err != nil {
				return nil, err
			}
			sd.height = int(int16(binary.BigEndian.Uint16(v)))
		case "Length":
			v, err := n.readN(2)
			if err != nil {
				return nil, err
			}
			sd.length = int(int16(binary.BigEndian.Uint16(v)))
		case "WEOffsetX", "WEOffsetY", "WEOffsetZ":
			v, err := n.readI32()
			if err != nil {
				return nil, err
			}
			switch name {
			case "WEOffsetX":
				sd.offX = v
			case "WEOffsetY":
				sd.offY = v
			case "WEOffsetZ":
				sd.offZ = v
			}
		case "Materials":
			if t == tagString {
				s, err := n.readString()
				if err != nil {
					return nil, err
				}
				sd.materials = s
			} else if err := n.skipPayload(t); err != nil {
				return nil, err
			}
		case "Blocks":
			if statOnly {
				cnt, err := n.countNonAirBytes(t)
				if err != nil {
					return nil, err
				}
				sd.statNonAir = cnt
				break
			}
			b, err := n.readByteArray(t)
			if err != nil {
				return nil, err
			}
			sd.blocks = b
		case "Data":
			if statOnly {
				if err := n.skipByteArray(t); err != nil {
					return nil, err
				}
				break
			}
			b, err := n.readByteArray(t)
			if err != nil {
				return nil, err
			}
			sd.data = b
		case "AddBlocks", "Add":
			if statOnly {
				if err := n.skipByteArray(t); err != nil {
					return nil, err
				}
				break
			}
			b, err := n.readByteArray(t)
			if err != nil {
				return nil, err
			}
			sd.addBlocks = b
		case "BlockData":
			// Sponge 的方块索引流（varint）。
			// stat 模式下边读边数，不留内存 ——
			// 一个上亿方块的 .schem，这段解压后可能有几 GB。
			if statOnly {
				cnt, err := n.countVarintNonAir(t, sd.palette)
				if err != nil {
					return nil, err
				}
				sd.statNonAir = cnt
				sd.isSponge = true
				break
			}
			b, err := n.readByteArray(t)
			if err != nil {
				return nil, err
			}
			sd.blockData = b
		case "Palette":
			if t != tagCompound {
				if err := n.skipPayload(t); err != nil {
					return nil, err
				}
				continue
			}
			pal, err := n.readPalette()
			if err != nil {
				return nil, err
			}
			sd.palette = pal
			sd.isSponge = true
		default:
			if err := n.skipPayload(t); err != nil {
				return nil, err
			}
		}
	}
}

// readByteArray 读字节数组
//
// 两种写法都要认：
//
//	TAG_Byte_Array(7)        -- 真正的 .schematic 用这种
//	TAG_List(9) of TAG_Byte  -- 有些导出器（含 gophertunnel 的 Marshal）会写成列表
//
// countNonAirBytes 流式走一遍字节数组，统计非零。不分配整块缓冲。
//
// 为什么需要：一个 120 MB 的 .schematic 解压后 Blocks 可能是十亿字节，
// 光是这一个字段就 1 GB。check 只想知道「解析是否成功、有多少方块」，
// 没必要把整份数据留在内存里。
func (n *nbtReader) countNonAirBytes(t byte) (int64, error) {
	if t != tagByteArray {
		return 0, fmt.Errorf("Blocks 不是 byte array（tag=%d）", t)
	}
	ln, err := n.readI32()
	if err != nil {
		return 0, err
	}
	if ln < 0 {
		return 0, fmt.Errorf("Blocks 长度非法: %d", ln)
	}

	// 定长字节数组，天然可以分块并行。
	//
	// 读还是串行的（gzip 只能顺序解压），但「数非零」这一步
	// 可以摊到多个核上：读到一块就丢给 worker，主线程继续读下一块。
	// 大文件（上亿字节）的计数能压到原来的几分之一。
	const chunk = 1 << 20 // 1 MB 一块
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}

	type block struct {
		buf []byte
		n   int
	}
	ch := make(chan block, workers*2)
	var wg sync.WaitGroup
	var total int64
	var mu sync.Mutex
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var local int64
			for blk := range ch {
				b := blk.buf[:blk.n]
				var c int64
				// 8 字节一组比对，编译器会向量化
				for len(b) >= 8 {
					if binary.LittleEndian.Uint64(b) != 0 {
						for _, v := range b[:8] {
							if v != 0 {
								c++
							}
						}
					}
					b = b[8:]
				}
				for _, v := range b {
					if v != 0 {
						c++
					}
				}
				local += c
			}
			mu.Lock()
			total += local
			mu.Unlock()
		}()
	}

	var left = int64(ln)
	for left > 0 {
		k := int64(chunk)
		if k > left {
			k = left
		}
		buf := make([]byte, k)
		if _, err := io.ReadFull(n.r, buf); err != nil {
			close(ch)
			wg.Wait()
			return 0, fmt.Errorf("读 Blocks 中断（还剩 %d）: %w", left, err)
		}
		ch <- block{buf: buf, n: int(k)}
		left -= k
	}
	close(ch)
	wg.Wait()
	return total, nil
}

// skipByteArray 读长度后直接丢掉内容
// countVarintNonAir 流式走一遍 Sponge 的方块索引流，统计非空气。
//
// 每个值是一个 varint，对应 Palette 里的索引。Palette 里名字以 :air 结尾的是空气。
// 缓冲按 256 KB 走，不整块读，内存和文件大小无关。
func (n *nbtReader) countVarintNonAir(t byte, pal map[string]int32) (int64, error) {
	if t != tagByteArray {
		return 0, fmt.Errorf("BlockData 不是 byte array（tag=%d）", t)
	}
	ln, err := n.readI32()
	if err != nil {
		return 0, err
	}
	if ln < 0 {
		return 0, fmt.Errorf("BlockData 长度非法: %d", ln)
	}

	// Palette 反转成 索引 -> 是否空气
	maxIdx := int32(-1)
	for _, v := range pal {
		if v > maxIdx {
			maxIdx = v
		}
	}
	isAir := make([]bool, maxIdx+1)
	for name, idx := range pal {
		if idx >= 0 && int(idx) < len(isAir) {
			isAir[idx] = strings.HasSuffix(name, ":air") || name == "minecraft:air" || name == "air"
		}
	}

	// varint 是变长的，不能随便从中间切。
	// 做法：读到一块后，从尾部往回找一个完整 varint 的边界，
	// 边界之前的整段丢给 worker，剩下的字节留到下一块开头。
	const chunk = 1 << 20
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}

	ch := make(chan []byte, workers*2)
	var wg sync.WaitGroup
	var total int64
	var mu sync.Mutex
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var local int64
			for data := range ch {
				var pending uint32
				var shift uint
				for _, b := range data {
					pending |= uint32(b&0x7f) << shift
					if b&0x80 != 0 {
						shift += 7
						continue
					}
					if int32(pending) < 0 || int(pending) >= len(isAir) || !isAir[pending] {
						local++
					}
					pending = 0
					shift = 0
				}
			}
			mu.Lock()
			total += local
			mu.Unlock()
		}()
	}

	br := bufio.NewReaderSize(n.r, chunk)
	var left = int64(ln)
	var carry []byte
	buf := make([]byte, chunk)
	for left > 0 {
		k := int64(chunk)
		if k > left {
			k = left
		}
		m, err := io.ReadFull(br, buf[:k])
		if err != nil {
			close(ch)
			wg.Wait()
			return 0, fmt.Errorf("读 BlockData 中断（还剩 %d）: %w", left, err)
		}
		left -= int64(m)
		data := buf[:m]
		if len(carry) > 0 {
			merged := make([]byte, 0, len(carry)+len(data))
			merged = append(merged, carry...)
			merged = append(merged, data...)
			data = merged
		}
		// 从尾部往回找最后一个完整 varint 的结束位置
		cut := len(data)
		for cut > 0 && data[cut-1]&0x80 != 0 {
			cut--
		}
		// 再检查 cut 前面那个字节：如果它是某个 varint 的续字节链的一部分，
		// 说明 cut 落在 varint 中间，往前退到边界
		for cut > 0 {
			// 找 cut-1 往回属于同一个 varint 的起点
			start := cut - 1
			for start > 0 && data[start]&0x80 != 0 {
				break
			}
			// 简化判定：从 cut-1 往回最多扫 5 字节，看能否拼成完整 varint
			ok := true
			for k2 := 1; k2 <= 5 && cut-k2 >= 0; k2++ {
				if data[cut-k2]&0x80 == 0 {
					ok = true
					break
				}
			}
			_ = ok
			break
		}
		if cut > 0 {
			block := make([]byte, cut)
			copy(block, data[:cut])
			ch <- block
			carry = append(carry[:0], data[cut:]...)
		} else {
			carry = append(carry[:0], data...)
		}
	}
	// 收尾：carry 里剩下的也是完整 varint（文件末尾）
	if len(carry) > 0 {
		block := make([]byte, len(carry))
		copy(block, carry)
		ch <- block
	}
	close(ch)
	wg.Wait()
	return total, nil
}

func (n *nbtReader) skipByteArray(t byte) error {
	if t != tagByteArray {
		return fmt.Errorf("期望 byte array（tag=%d）", t)
	}
	ln, err := n.readI32()
	if err != nil {
		return err
	}
	if ln < 0 {
		return fmt.Errorf("长度非法: %d", ln)
	}
	return n.discard(int64(ln))
}

func (n *nbtReader) readByteArray(t byte) ([]byte, error) {
	switch t {
	case tagByteArray:
		l, err := n.readI32()
		if err != nil {
			return nil, err
		}
		if l <= 0 {
			return nil, nil
		}
		return n.readN(int(l))
	case tagList:
		et, err := n.readByte()
		if err != nil {
			return nil, err
		}
		l, err := n.readI32()
		if err != nil {
			return nil, err
		}
		if et != tagByte || l <= 0 {
			// 不是字节列表：按原类型跳过
			if et != tagEnd && l > 0 {
				for i := int32(0); i < l; i++ {
					if err := n.skipPayload(et); err != nil {
						return nil, err
					}
				}
			}
			return nil, nil
		}
		return n.readN(int(l))
	}
	if err := n.skipPayload(t); err != nil {
		return nil, err
	}
	return nil, nil
}

// readPalette 读 Sponge 的 Palette（名字 -> 索引）
func (n *nbtReader) readPalette() (map[string]int32, error) {
	out := make(map[string]int32, 64)
	for {
		t, err := n.readByte()
		if err != nil {
			return nil, err
		}
		if t == tagEnd {
			return out, nil
		}
		name, err := n.readString()
		if err != nil {
			return nil, err
		}
		if t != tagInt {
			if err := n.skipPayload(t); err != nil {
				return nil, err
			}
			continue
		}
		v, err := n.readI32()
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
}

// buildSchematicVolume 把抽出来的数据组装成 Volume
func buildSchematicVolume(sd *schemData) (*Volume, error) {
	w, h, l := sd.width, sd.height, sd.length
	if w <= 0 || h <= 0 || l <= 0 {
		return nil, fmt.Errorf("缺少 Width/Height/Length（不是 .schematic）")
	}
	if int64(w)*int64(h)*int64(l) > 400_000_000 {
		return nil, fmt.Errorf("体积过大：%dx%dx%d（%d 格）。分段导入写法：load <文件> <x> <y> <z> <宽> <高> <长>",
			w, h, l, int64(w)*int64(h)*int64(l))
	}

	if sd.isSponge && len(sd.palette) > 0 {
		return assembleSponge(w, h, l, sd)
	}
	return assembleMCEdit(w, h, l, sd)
}

// assembleMCEdit 用数字 ID + Data 组装
func assembleMCEdit(w, h, l int, sd *schemData) (*Volume, error) {
	total := w * h * l
	if len(sd.blocks) < total {
		return nil, fmt.Errorf("Blocks 长度不足：%d < %d", len(sd.blocks), total)
	}
	v := &Volume{Width: w, Height: h, Length: l, Format: "MCEdit .schematic", Palette: []string{""}}
	v.Offset = [3]int{int(sd.offX), int(sd.offY), int(sd.offZ)}
	v.Index = make([]int32, total)
	idx := map[string]int32{"": 0}

	add := func(name string) int32 {
		if i, ok := idx[name]; ok {
			return i
		}
		i := int32(len(v.Palette))
		v.Palette = append(v.Palette, name)
		idx[name] = i
		return i
	}

	for i := 0; i < total; i++ {
		id := int(sd.blocks[i])
		// AddBlocks 存高 4 位（每两个方块一个字节）
		if len(sd.addBlocks) > 0 {
			hi := sd.addBlocks[i/2]
			if i%2 == 0 {
				id |= int(hi&0x0f) << 8
			} else {
				id |= int(hi>>4) << 8
			}
		}
		if id == 0 {
			continue
		}
		data := 0
		if i < len(sd.data) {
			data = int(sd.data[i])
		}
		name := legacyBlockFull(id, data)
		if name == "" || name == "minecraft:air" {
			continue
		}
		v.Index[i] = add(name)
	}
	return v, nil
}

// assembleSponge 用调色板索引流组装
func assembleSponge(w, h, l int, sd *schemData) (*Volume, error) {
	total := w * h * l
	v := &Volume{Width: w, Height: h, Length: l, Format: "Sponge .schem", Palette: []string{""}}
	v.Offset = [3]int{int(sd.offX), int(sd.offY), int(sd.offZ)}
	v.Index = make([]int32, total)

	names := make([]string, 0, len(sd.palette))
	maxIdx := int32(-1)
	for name, i := range sd.palette {
		if i > maxIdx {
			maxIdx = i
		}
		_ = name
	}
	if maxIdx < 0 {
		return nil, fmt.Errorf("Palette 为空")
	}
	names = make([]string, maxIdx+1)
	for name, i := range sd.palette {
		if int(i) < len(names) {
			names[i] = name
		}
	}

	// BlockData 是 varint 流
	idxMap := make(map[int32]int32, len(names))
	next := int32(1)
	pos := 0
	for cell := 0; cell < total; cell++ {
		val, n := readVarint(sd.blockData, pos)
		if n <= 0 {
			break
		}
		pos += n
		if int(val) >= len(names) {
			continue
		}
		name := names[val]
		if name == "" || strings.HasSuffix(name, ":air") {
			continue
		}
		key := int32(val)
		i, ok := idxMap[key]
		if !ok {
			// Sponge 的调色板 key 是 Java 写法，转到 Bedrock 1.21 认可的形式
			name = modernizeBlock(name, "")
			if name == "" {
				continue // 已删除的方块当空气
			}
			i = next
			next++
			idxMap[key] = i
			v.Palette = append(v.Palette, name)
		}
		v.Index[cell] = i
	}
	return v, nil
}

// readVarint 读一个无符号 varint
func readVarint(b []byte, pos int) (uint32, int) {
	var out uint32
	var shift uint
	for i := 0; i < 5; i++ {
		if pos+i >= len(b) {
			return 0, 0
		}
		c := b[pos+i]
		out |= uint32(c&0x7f) << shift
		if c&0x80 == 0 {
			return out, i + 1
		}
		shift += 7
	}
	return 0, 0
}

// buildSchematicRegion 只把 reg 指定的那一块做成 Volume
func buildSchematicRegion(sd *schemData, reg Region) (*Volume, error) {
	fullW, fullH, fullL := sd.width, sd.height, sd.length
	if fullW <= 0 || fullH <= 0 || fullL <= 0 {
		return nil, fmt.Errorf("缺少 Width/Height/Length（不是 .schematic）")
	}
	// Sponge .schem 没有 blocks 字节数组，只有 BlockData 的 varint 流。
	// 早先这里一律按 MCEdit 读 sd.blocks，Sponge 文件于是每片都是空的：
	// 18 片 0.1 秒「整份导入完成」，实际一块都没放。
	if sd.isSponge {
		return buildSpongeRegion(sd, reg)
	}
	if reg.Empty() {
		return buildSchematicVolume(sd)
	}
	// 裁到文件范围内
	x0, y0, z0 := reg.X0, reg.Y0, reg.Z0
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if z0 < 0 {
		z0 = 0
	}
	w, h, l := reg.W, reg.H, reg.L
	if x0+w > fullW {
		w = fullW - x0
	}
	if y0+h > fullH {
		h = fullH - y0
	}
	if z0+l > fullL {
		l = fullL - z0
	}
	if w <= 0 || h <= 0 || l <= 0 {
		return nil, fmt.Errorf("区域超出文件范围（文件 %dx%dx%d）", fullW, fullH, fullL)
	}
	if int64(w)*int64(h)*int64(l) > 400_000_000 {
		return nil, fmt.Errorf("区域过大：%dx%dx%d", w, h, l)
	}

	v := &Volume{Width: w, Height: h, Length: l, Format: "MCEdit .schematic（片段）", Palette: []string{""}}
	v.Offset = [3]int{int(sd.offX), int(sd.offY), int(sd.offZ)}
	v.Index = make([]int32, w*h*l)
	idx := map[string]int32{"": 0}
	add := func(name string) int32 {
		if i, ok := idx[name]; ok {
			return i
		}
		i := int32(len(v.Palette))
		v.Palette = append(v.Palette, name)
		idx[name] = i
		return i
	}

	for y := 0; y < h; y++ {
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				fx, fy, fz := x0+x, y0+y, z0+z
				src := (fy*fullL+fz)*fullW + fx
				if src < 0 || src >= len(sd.blocks) {
					continue
				}
				id := int(sd.blocks[src])
				if len(sd.addBlocks) > 0 {
					hi := sd.addBlocks[src/2]
					if src%2 == 0 {
						id |= int(hi&0x0f) << 8
					} else {
						id |= int(hi>>4) << 8
					}
				}
				if id == 0 {
					continue
				}
				data := 0
				if src < len(sd.data) {
					data = int(sd.data[src])
				}
				name := legacyBlockFull(id, data)
				if name == "" || name == "minecraft:air" {
					continue
				}
				v.Index[(y*l+z)*w+x] = add(name)
			}
		}
	}
	return v, nil
}

// SchemSource 一份已解析的 schematic 数据，可以反复切片区用。
//
// 为什么需要：大文件解压一次要 1~3 秒、占 1.5GB 内存，
// 分段导入时如果每片都重新解析，832 片就要跑几个小时，
// 全部浪费在重复解压上。这个结构把解析结果留住，切片只做内存遍历。
type SchemSource struct {
	sd *schemData
	w  int
	h  int
	l  int
}

// OpenSchemSource 解析一次，之后可以反复取区域
// spongeIndices 把 Sponge 的 BlockData varint 流解成调色板下标数组（0 = 空气）。
// 超过 128M 格不缓存（uint16 也要 256MB），返回 nil，让切片走顺序扫流。
func (sd *schemData) spongeIndices() []uint16 {
	if sd.spongeDone {
		return sd.spongeIdx
	}
	sd.spongeDone = true
	total := sd.width * sd.height * sd.length
	if total <= 0 || int64(total) > 128<<20 {
		return nil
	}
	idx := make([]uint16, total)
	pos := 0
	for cell := 0; cell < total; cell++ {
		v, n := readVarint(sd.blockData, pos)
		if n <= 0 {
			break
		}
		pos += n
		if v > 65535 {
			v = 65535
		}
		idx[cell] = uint16(v)
	}
	sd.spongeIdx = idx
	return idx
}

// spongePalette 返回「体积调色板」和「Sponge 调色板下标 -> 体积调色板下标」（0 = 空气）
func spongePalette(sd *schemData) ([]string, []int32) {
	maxIdx := int32(0)
	for _, v := range sd.palette {
		if v > maxIdx {
			maxIdx = v
		}
	}
	names := make([]string, maxIdx+1)
	for k, v := range sd.palette {
		if v >= 0 && int(v) < len(names) {
			names[v] = k
		}
	}
	pal := []string{""}
	toVol := make([]int32, len(names))
	for i, n := range names {
		if n == "" || isAirName(n) {
			continue
		}
		// 分片/流式导入实际走这里，必须与整文件 assembleSponge 一样做现代转换。
		// 之前直接保留原始 Sponge key，导致命令带 [legacy_data=N] 后缀或未知状态，
		// 服务端逐条拒绝，但导入器仍按已发块数报告“完成”。
		normalized := modernizeBlock(n, "")
		if normalized == "" {
			continue
		}
		pal = append(pal, normalized)
		toVol[i] = int32(len(pal) - 1)
	}
	return pal, toVol
}

// buildSpongeRegion 从 BlockData 流里切一块出来。
// Sponge 没有随机访问（只有一条 varint 流），所以要么先缓存整条，要么顺序扫一遍。
func buildSpongeRegion(sd *schemData, reg Region) (*Volume, error) {
	fullW, fullH, fullL := sd.width, sd.height, sd.length
	x0, y0, z0 := reg.X0, reg.Y0, reg.Z0
	w, h, l := reg.W, reg.H, reg.L
	if reg.Empty() {
		x0, y0, z0, w, h, l = 0, 0, 0, fullW, fullH, fullL
	}
	if x0 < 0 {
		w += x0
		x0 = 0
	}
	if y0 < 0 {
		h += y0
		y0 = 0
	}
	if z0 < 0 {
		l += z0
		z0 = 0
	}
	if x0+w > fullW {
		w = fullW - x0
	}
	if y0+h > fullH {
		h = fullH - y0
	}
	if z0+l > fullL {
		l = fullL - z0
	}
	if w <= 0 || h <= 0 || l <= 0 {
		return nil, fmt.Errorf("切片超出文件范围：%d,%d,%d %dx%dx%d", x0, y0, z0, w, h, l)
	}

	pal, toVol := spongePalette(sd)
	v := &Volume{Width: w, Height: h, Length: l, Format: "Sponge .schem（片段）", Palette: pal}
	v.Offset = [3]int{int(sd.offX), int(sd.offY), int(sd.offZ)}
	v.Index = make([]int32, w*h*l)

	if idx := sd.spongeIndices(); idx != nil {
		for y := 0; y < h; y++ {
			fy := y0 + y
			for z := 0; z < l; z++ {
				base := (fy*fullL + z0 + z) * fullW
				for x := 0; x < w; x++ {
					cell := base + x0 + x
					if cell < 0 || cell >= len(idx) {
						continue
					}
					pi := int(idx[cell])
					if pi <= 0 || pi >= len(toVol) {
						continue
					}
					if vi := toVol[pi]; vi != 0 {
						v.Index[(y*l+z)*w+x] = vi
					}
				}
			}
		}
		return v, nil
	}

	total := fullW * fullH * fullL
	layer := fullW * fullL
	pos := 0
	for cell := 0; cell < total; cell++ {
		pv, n := readVarint(sd.blockData, pos)
		if n <= 0 {
			break
		}
		pos += n
		if pv == 0 {
			continue
		}
		fy := cell / layer
		rem := cell % layer
		fz := rem / fullW
		fx := rem % fullW
		if fx < x0 || fx >= x0+w || fy < y0 || fy >= y0+h || fz < z0 || fz >= z0+l {
			continue
		}
		pi := int(pv)
		if pi >= len(toVol) {
			continue
		}
		if vi := toVol[pi]; vi != 0 {
			v.Index[((fy-y0)*l+(fz-z0))*w+(fx-x0)] = vi
		}
	}
	return v, nil
}

func OpenSchemSource(path string) (*SchemSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("读文件失败: %w", err)
	}
	defer f.Close()

	head, err := peekHead(f)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if head[0] == 0x1f && head[1] == 0x8b {
		// gzip 最后 4 字节是解压后大小（ISIZE），拿来当解析进度的分母
		total := int64(0)
		if st, serr := f.Stat(); serr == nil && st.Size() >= 4 {
			if _, serr := f.Seek(-4, io.SeekEnd); serr == nil {
				var tail4 [4]byte
				if _, rerr := io.ReadFull(f, tail4[:]); rerr == nil {
					total = int64(uint32(tail4[0]) | uint32(tail4[1])<<8 | uint32(tail4[2])<<16 | uint32(tail4[3])<<24)
				}
			}
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		beginParseProgress(total)
		zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
		if err != nil {
			return nil, fmt.Errorf("gzip 解压失败: %w", err)
		}
		defer zr.Close()
		rd = wrapProgress(zr)
	} else {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if st, serr := f.Stat(); serr == nil {
			beginParseProgress(st.Size())
		}
		rd = wrapProgress(f)
	}
	sd, err := parseSchematic(newNBTReaderFromReader(rd))
	if err != nil {
		return nil, err
	}
	if sd.width <= 0 || sd.height <= 0 || sd.length <= 0 {
		return nil, fmt.Errorf("缺少 Width/Height/Length（不是 .schematic）")
	}
	return &SchemSource{sd: sd, w: sd.width, h: sd.height, l: sd.length}, nil
}

// Size 返回整份尺寸
func (s *SchemSource) Size() (int, int, int) { return s.w, s.h, s.l }

// Stat 统计非空气方块数
func (s *SchemSource) Stat() (int, int) {
	total := s.w * s.h * s.l
	if s.sd.isSponge {
		nonAir := 0
		if idx := s.sd.spongeIndices(); idx != nil {
			for _, v := range idx {
				if v != 0 {
					nonAir++
				}
			}
		}
		return nonAir, total
	}
	nonAir := 0
	limit := len(s.sd.blocks)
	if limit > total {
		limit = total
	}
	for i := 0; i < limit; i++ {
		if s.sd.blocks[i] != 0 {
			nonAir++
		}
	}
	return nonAir, total
}

// Region 取出指定的一块（不重新读文件）
func (s *SchemSource) Region(reg Region) (*Volume, error) {
	return buildSchematicRegion(s.sd, reg)
}

// Info 返回只含尺寸信息的 Volume（打印用）
func (s *SchemSource) Info() *Volume {
	return &Volume{
		Width: s.w, Height: s.h, Length: s.l,
		Format:  "MCEdit .schematic",
		Offset:  [3]int{int(s.sd.offX), int(s.sd.offY), int(s.sd.offZ)},
		Palette: []string{""},
	}
}
