package worldgrab

// 网络子区块（SubChunk 包的 RawPayload）解码。
//
// 布局（小端）：
//
//	byte  version        8 或 9
//	byte  layerCount     层数（层 0 是方块层，其它层是水/雪之类的附加层）
//	〔只有磁盘格式的 v9 多 1 字节 Y-Index；网络载荷没有，这里自动探测〕
//	每层：
//	  byte   header      bits = header >> 1，调色板类型 = header & 1（0=持久化/NBT，1=运行时）
//	  int32  词数        （索引区占多少个 uint32）
//	  uint32[词数]       索引字（每个方块一个索引，YZX 顺序）
//	  int32  调色板项数
//	  条目 x 项数         持久化：NBT（方块名 + 状态）；运行时：uint32 runtime id
//
// 实际服务端实现之间有三处差异，靠「解完必须正好消费掉整个载荷」来自动挑：
//  1. 词数 / 调色板项数是 int32 小端还是 varint；
//  2. 运行时 ID 是 uint32 还是 varint；
//  3. 持久化条目是「名字字符串 + 状态 Compound」还是「带 name/states 的 Compound」。
//
// 只解层 0（方块层）。解出来的坐标是子区块内相对坐标（0..15），偏移由上层加。

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/mcworld/blk"
)

const (
	// BlocksPerSubChunk 一个子区块的方块数
	BlocksPerSubChunk = 4096
	// Axis 子区块边长
	Axis = 16
)

// BlockRef 子区块内某个格子的方块
type BlockRef struct {
	Name   string // 不带 minecraft: 前缀
	States string // [a=b]，可为空
	Air    bool   // 空气（含未解析出来的空槽）
}

// Stats 解码统计（排障用：能看出用的是哪套变体、多少项没解析出来）
type Stats struct {
	Version     int // 子区块版本
	Layers      int // 层数
	Bits        int // 层 0 的每索引位数
	PaletteType int // 0=持久化 1=运行时
	Blocks      int // 非空气方块数
	Unresolved  int // 运行时 ID 在调色板里查不到（或索引越界）的格子数
	// UnresolvedHashes 解不出来的调色板项（哈希/运行时 ID -> 出现次数），排障用
	UnresolvedHashes map[uint32]int
	Variant          string // 命中的格式变体
}

// runtime 调色板条目的编码
const (
	runtimeUint32 = iota
	runtimeVarint
	runtimeZigZag
)

// variant 一种可能的载荷变体
type variant struct {
	hasY       bool // v9 是否多一个 Y-Index 字节（磁盘格式有、网络没有）
	wordsVar   bool // 词数用 varint
	palVar     bool // 调色板项数用 varint
	runtimeEnc int  // 运行时 ID 编码
	compound   bool // 持久化条目是单个 Compound（带 name/states）
	name       string
}

// variants 候选顺序：最标准的网络格式排最前，磁盘格式（带 Y-Index）排后面
func variants() []variant {
	var out []variant
	add := func(hasY, wordsVar, palVar bool, enc int, compound bool) {
		out = append(out, variant{
			hasY: hasY, wordsVar: wordsVar, palVar: palVar, runtimeEnc: enc, compound: compound,
			name: fmt.Sprintf("y=%v,words=%s,pal=%s,rt=%s,entry=%s",
				hasY, width(wordsVar), width(palVar), runtimeName(enc), entryName(compound)),
		})
	}
	// (1) 标准网络格式：都是 int32 小端、条目是「名字 + 状态」
	for _, hasY := range []bool{false, true} {
		for _, wv := range []bool{false, true} {
			for _, pv := range []bool{false, true} {
				for _, enc := range []int{runtimeUint32, runtimeVarint, runtimeZigZag} {
					add(hasY, wv, pv, enc, false)
				}
			}
			// (2) 少数实现把条目写成单个 Compound（带 name/states）
			for _, pv := range []bool{false, true} {
				for _, enc := range []int{runtimeUint32, runtimeVarint, runtimeZigZag} {
					add(hasY, wv, pv, enc, true)
				}
			}
		}
	}
	return out
}

func width(varint bool) string {
	if varint {
		return "varint"
	}
	return "uint32"
}

func runtimeName(enc int) string {
	switch enc {
	case runtimeVarint:
		return "varint"
	case runtimeZigZag:
		return "zigzag"
	}
	return "uint32"
}

func entryName(compound bool) string {
	if compound {
		return "compound"
	}
	return "string+compound"
}

// DecodeSubChunkGrid 把网络子区块载荷解成 16x16x16 网格（YZX 顺序，index = (x*16+z)*16+y）。
//
// 先按网易版（NEMC）网络格式解，失败再尝试标准基岩格式的若干变体。
func DecodeSubChunkGrid(payload []byte, pal *Palette) ([4096]BlockRef, Stats, error) {
	var empty [4096]BlockRef
	if len(payload) == 0 {
		return empty, Stats{}, errors.New("子区块载荷为空")
	}
	if len(payload) < 2 {
		return empty, Stats{}, errors.New("子区块载荷过短")
	}
	if payload[0] != 8 && payload[0] != 9 {
		return empty, Stats{}, fmt.Errorf("不支持的子区块版本 %d（只支持 8/9）", payload[0])
	}
	// (1) 网易版（NEMC）网络格式：没有词数字段，调色板是 varint 哈希
	if grid, st, err := decodeNEMC(payload, pal); err == nil {
		st.Variant = "nemc"
		return grid, st, nil
	}
	// (2) 标准基岩格式
	var firstErr error
	best := empty
	bestStats := Stats{}
	found := false
	for _, v := range variants() {
		grid, st, err := v.decode(payload, pal)
		if err != nil {
			if firstErr == nil && !v.hasY && !v.wordsVar && !v.palVar && v.runtimeEnc == runtimeUint32 && !v.compound {
				firstErr = err
			}
			continue
		}
		st.Variant = v.name
		if !found {
			best, bestStats, found = grid, st, true
		}
		// 找到一个「运行时 ID 全都能查表」的变体就收工；
		// 否则继续试，避免先命中的变体只是碰巧解开了结构。
		if st.PaletteType != 1 || st.Unresolved == 0 {
			return grid, st, nil
		}
	}
	if found {
		return best, bestStats, nil
	}
	if firstErr == nil {
		firstErr = errors.New("没有可用的解码变体")
	}
	return empty, Stats{}, fmt.Errorf("子区块载荷格式无法识别: %w", firstErr)
}

// nemcUint32Count NEMC 格式里索引区占多少个 uint32（由位数算出，不是存的）
func nemcUint32Count(bits int) int {
	if bits == 0 {
		return 0
	}
	per := 32 / bits
	if per == 0 {
		return 0
	}
	n := BlocksPerSubChunk / per
	if bits == 3 || bits == 5 || bits == 6 {
		n++ // 这几种位数要补一个 uint32
	}
	return n
}

// decodeNEMC 解网易版（NEMC）网络子区块
//
//	byte version | byte layers |〔v9: byte Y-Index〕
//	每层: byte blockSize（bits = >>1） | uint32[词数] 索引 | 调色板
//	调色板: bits!=0 时先读 varint32 项数，再逐项读 varint32 的方块哈希
func decodeNEMC(payload []byte, pal *Palette) ([4096]BlockRef, Stats, error) {
	var grid [4096]BlockRef
	var st Stats
	version := int(payload[0])
	layers := int(payload[1])
	if layers <= 0 || layers > 8 {
		return grid, st, fmt.Errorf("层数非法: %d", layers)
	}
	p := 2
	if version == 9 {
		if p >= len(payload) {
			return grid, st, io.ErrUnexpectedEOF
		}
		p++ // Y-Index
	}
	st.Version, st.Layers = version, layers
	for layer := 0; layer < layers; layer++ {
		if p >= len(payload) {
			return grid, st, errors.New("读层头时数据提前结束")
		}
		blockSize := payload[p]
		p++
		bits := int(blockSize) >> 1
		if bits == 0x7f {
			return grid, st, fmt.Errorf("空层标记 0x%02x", blockSize)
		}
		if bits != 0 && !validBits(bits) {
			return grid, st, fmt.Errorf("每索引位数非法: %d", bits)
		}
		words := nemcUint32Count(bits)
		if p+words*4 > len(payload) {
			return grid, st, fmt.Errorf("索引区越界（需 %d 字节）", words*4)
		}
		wordsData := payload[p : p+words*4]
		p += words * 4

		count := 1
		if bits != 0 {
			c, np, err := readVarint32(payload, p)
			if err != nil {
				return grid, st, fmt.Errorf("读调色板项数失败: %w", err)
			}
			count, p = c, np
		}
		if count <= 0 || count > 1<<16 {
			return grid, st, fmt.Errorf("调色板项数非法: %d", count)
		}
		ids := make([]uint32, count)
		for i := 0; i < count; i++ {
			v, np, err := readVarint32(payload, p)
			if err != nil {
				return grid, st, fmt.Errorf("读调色板第 %d 项失败: %w", i, err)
			}
			ids[i] = uint32(v)
			p = np
		}
		if layer != 0 {
			continue
		}
		st.Bits, st.PaletteType = bits, 1

		lookup := func(pi int) (BlockRef, bool) {
			if pi < 0 || pi >= count {
				st.Unresolved++
				return BlockRef{}, false
			}
			id := ids[pi]
			if e, ok := LookupNEMC(id); ok {
				if e.IsAir() {
					return BlockRef{Air: true}, true
				}
				return BlockRef{Name: e.Name, States: e.States}, true
			}
			// 兜底：dial 里从注册表建的调色板（一般用不上）
			if e, ok := pal.Get(id); ok && e.Name != "" {
				if e.IsAir() {
					return BlockRef{Air: true}, true
				}
				return BlockRef{Name: e.Name, States: e.States}, true
			}
			st.Unresolved++
			st.noteUnresolved(id)
			return BlockRef{}, false
		}

		if bits == 0 {
			ref, ok := lookup(0)
			if !ok {
				continue
			}
			for i := 0; i < BlocksPerSubChunk; i++ {
				grid[i] = ref
				if !ref.Air {
					st.Blocks++
				}
			}
			continue
		}
		perWord := 32 / bits
		mask := uint32(1)<<uint(bits) - 1
		for i := 0; i < BlocksPerSubChunk; i++ {
			wordIdx := i / perWord
			off := uint((i % perWord) * bits)
			if wordIdx*4+4 > len(wordsData) {
				return grid, st, fmt.Errorf("索引区不足以覆盖 4096 个格子")
			}
			w := binary.LittleEndian.Uint32(wordsData[wordIdx*4:])
			pi := int((w >> off) & mask)
			ref, ok := lookup(pi)
			if !ok {
				grid[i] = BlockRef{Air: true}
				continue
			}
			grid[i] = ref
			if !ref.Air {
				st.Blocks++
			}
		}
	}
	if p != len(payload) {
		return grid, st, fmt.Errorf("解完还剩 %d 字节没消费", len(payload)-p)
	}
	return grid, st, nil
}

// readVarint32 读 zigzag varint32（协议里的 Varint32）
func readVarint32(b []byte, p int) (int, int, error) {
	u, np, err := readUVarint32(b, p)
	if err != nil {
		return 0, p, err
	}
	v := int32(u>>1) ^ -int32(u&1)
	return int(v), np, nil
}

// decode 按一种变体解
func (v variant) decode(payload []byte, pal *Palette) ([4096]BlockRef, Stats, error) {
	var grid [4096]BlockRef
	st := Stats{}
	version := int(payload[0])
	layers := int(payload[1])
	if layers <= 0 || layers > 8 {
		return grid, st, fmt.Errorf("层数非法: %d", layers)
	}
	if v.hasY && version != 9 {
		return grid, st, errors.New("只有 v9 才有 Y-Index")
	}
	p := 2
	if v.hasY {
		if p >= len(payload) {
			return grid, st, io.ErrUnexpectedEOF
		}
		p++
	}
	st.Version, st.Layers = version, layers

	for layer := 0; layer < layers; layer++ {
		if p >= len(payload) {
			return grid, st, errors.New("读层头时数据提前结束")
		}
		header := payload[p]
		p++
		bits := int(header) >> 1
		palType := int(header & 1)
		if bits != 0 && !validBits(bits) {
			return grid, st, fmt.Errorf("每索引位数非法: %d", bits)
		}

		// 索引区
		words, np, err := v.readWords(payload, p)
		if err != nil {
			return grid, st, fmt.Errorf("读词数失败: %w", err)
		}
		p = np
		if words < 0 || words > 4096 {
			return grid, st, fmt.Errorf("词数非法: %d", words)
		}
		if bits == 0 && words != 0 {
			return grid, st, fmt.Errorf("位数为 0 但词数为 %d", words)
		}
		if p+words*4 > len(payload) {
			return grid, st, fmt.Errorf("索引区越界（需 %d 字节）", words*4)
		}
		wordsData := payload[p : p+words*4]
		p += words * 4

		// 调色板
		countStart := p
		count, np, cerr := v.readPalCount(payload, p)
		implicit := false
		if bits == 0 && (cerr != nil || count < 1 || count > 8) {
			// 有些实现在 bits=0（整层同一种方块）时省略调色板项数，直接给一项
			count, p, implicit = 1, countStart, true
		} else if cerr != nil {
			return grid, st, fmt.Errorf("读调色板项数失败: %w", cerr)
		} else {
			p = np
		}
		if count < 0 || count > 1<<16 {
			return grid, st, fmt.Errorf("调色板项数非法: %d", count)
		}
		if bits == 0 && !implicit && count != 1 {
			return grid, st, fmt.Errorf("位数为 0 但调色板有 %d 项", count)
		}
		if count == 0 {
			return grid, st, errors.New("调色板为空")
		}

		entries := make([]Entry, count)
		runtimeIDs := make([]uint32, count)
		for i := 0; i < count; i++ {
			if palType == 0 {
				e, np, err := readPaletteEntry(payload, p, v.compound)
				if err != nil {
					return grid, st, fmt.Errorf("调色板第 %d 项: %w", i, err)
				}
				entries[i], p = e, np
			} else {
				id, np, err := readRuntimeID(payload, p, v.runtimeEnc)
				if err != nil {
					return grid, st, fmt.Errorf("运行时调色板第 %d 项: %w", i, err)
				}
				runtimeIDs[i] = id
				p = np
			}
		}

		if layer != 0 {
			continue // 只要方块层
		}
		st.Bits, st.PaletteType = bits, palType

		lookup := func(pi int) (BlockRef, bool) {
			if pi < 0 || pi >= count {
				st.Unresolved++
				return BlockRef{}, false
			}
			ref, ok := resolveRef(entries[pi], runtimeIDs[pi], palType, pal)
			if !ok {
				st.Unresolved++
				st.noteUnresolved(runtimeIDs[pi])
				return BlockRef{}, false
			}
			return ref, true
		}

		if bits == 0 {
			ref, ok := lookup(0)
			if !ok {
				continue
			}
			for i := 0; i < BlocksPerSubChunk; i++ {
				grid[i] = ref
				if !ref.Air {
					st.Blocks++
				}
			}
			continue
		}

		perWord := 32 / bits
		mask := uint32(1)<<uint(bits) - 1
		for i := 0; i < BlocksPerSubChunk; i++ {
			wordIdx := i / perWord
			off := uint((i % perWord) * bits)
			if wordIdx*4+4 > len(wordsData) {
				return grid, st, fmt.Errorf("索引区不足以覆盖 4096 个格子（词数 %d）", words)
			}
			w := binary.LittleEndian.Uint32(wordsData[wordIdx*4:])
			pi := int((w >> off) & mask)
			ref, ok := lookup(pi)
			if !ok {
				grid[i] = BlockRef{Air: true}
				continue
			}
			grid[i] = ref
			if !ref.Air {
				st.Blocks++
			}
		}
	}

	if p != len(payload) {
		return grid, st, fmt.Errorf("解完还剩 %d 字节没消费", len(payload)-p)
	}
	return grid, st, nil
}

// resolveRef 把调色板一项变成方块（运行时 ID 查 Palette）
func resolveRef(e Entry, rid uint32, palType int, pal *Palette) (BlockRef, bool) {
	if palType == 1 {
		if pal == nil {
			return BlockRef{}, false
		}
		pe, ok := pal.Get(rid)
		if !ok {
			return BlockRef{}, false
		}
		if pe.IsAir() {
			return BlockRef{Air: true}, true
		}
		return BlockRef{Name: pe.Name, States: pe.States}, true
	}
	if e.Name == "" {
		return BlockRef{}, false
	}
	if e.IsAir() {
		return BlockRef{Air: true}, true
	}
	return BlockRef{Name: e.Name, States: e.States}, true
}

// readWords 读索引区词数
func (v variant) readWords(b []byte, p int) (int, int, error) {
	if v.wordsVar {
		u, np, err := readUVarint32(b, p)
		if err != nil {
			return 0, p, err
		}
		return int(int32(u)), np, nil
	}
	if p+4 > len(b) {
		return 0, p, io.ErrUnexpectedEOF
	}
	return int(int32(binary.LittleEndian.Uint32(b[p:]))), p + 4, nil
}

// readPalCount 读调色板项数
func (v variant) readPalCount(b []byte, p int) (int, int, error) {
	if v.palVar {
		u, np, err := readUVarint32(b, p)
		if err != nil {
			return 0, p, err
		}
		return int(int32(u)), np, nil
	}
	if p+4 > len(b) {
		return 0, p, io.ErrUnexpectedEOF
	}
	return int(int32(binary.LittleEndian.Uint32(b[p:]))), p + 4, nil
}

// readRuntimeID 读一个运行时 ID
func readRuntimeID(b []byte, p int, enc int) (uint32, int, error) {
	switch enc {
	case runtimeVarint, runtimeZigZag:
		u, np, err := readUVarint32(b, p)
		if err != nil {
			return 0, p, err
		}
		if enc == runtimeZigZag {
			return uint32(int32(u>>1) ^ -int32(u&1)), np, nil
		}
		return u, np, nil
	}
	if p+4 > len(b) {
		return 0, p, io.ErrUnexpectedEOF
	}
	return binary.LittleEndian.Uint32(b[p:]), p + 4, nil
}

var blockNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:\-]{0,127}$`)

// readPaletteEntry 读一个持久化调色板条目
//
// 标准形态：NBT String(方块名) + NBT Compound(状态)
// 少数实现：一个 Compound，里面带 name / states
func readPaletteEntry(b []byte, p int, compoundStyle bool) (Entry, int, error) {
	if compoundStyle {
		m, np, err := readNBTCompound(b, p)
		if err != nil {
			return Entry{}, p, err
		}
		name, _ := m["name"].(string)
		if name == "" {
			name, _ = m["Name"].(string)
		}
		states, _ := m["states"].(map[string]any)
		if states == nil {
			states, _ = m["States"].(map[string]any)
		}
		e, err := entryFrom(name, states)
		return e, np, err
	}
	name, np, err := readNBTString(b, p)
	if err != nil {
		return Entry{}, p, err
	}
	m, np, err := readNBTCompound(b, np)
	if err != nil {
		return Entry{}, p, err
	}
	e, err := entryFrom(name, m)
	return e, np, err
}

// entryFrom 名字 + 状态表 -> Entry（名字去前缀，状态转 setblock 风格）
func entryFrom(name string, states map[string]any) (Entry, error) {
	raw := strings.TrimSpace(name)
	if raw == "" {
		return Entry{}, errors.New("方块名为空")
	}
	if !blockNameRe.MatchString(raw) {
		return Entry{}, fmt.Errorf("方块名不像方块名: %q", raw)
	}
	n, s, ok := blk.StateString(raw, states)
	if !ok {
		// 空气（或空槽）--保留名字让上层判空气
		return Entry{Name: trimNS(raw)}, nil
	}
	return Entry{Name: n, States: s}, nil
}

func readNBTString(b []byte, p int) (string, int, error) {
	if p+2 > len(b) {
		return "", p, io.ErrUnexpectedEOF
	}
	n := int(binary.LittleEndian.Uint16(b[p:]))
	p += 2
	if n < 0 || p+n > len(b) {
		return "", p, fmt.Errorf("字符串越界（长度 %d）", n)
	}
	return string(b[p : p+n]), p + n, nil
}

// readNBTCompound 读一个「标签类型 + 名字 + 载荷」的 Compound，返回解析结果与消费的字节数
func readNBTCompound(b []byte, p int) (map[string]any, int, error) {
	if p >= len(b) {
		return nil, p, io.ErrUnexpectedEOF
	}
	if b[p] != 10 {
		return nil, p, fmt.Errorf("期望 Compound(10)，实际是 %d", b[p])
	}
	r := bytes.NewReader(b[p:])
	var m map[string]any
	if err := nbt.NewDecoderWithEncoding(r, nbt.LittleEndian).Decode(&m); err != nil {
		return nil, p, err
	}
	consumed := len(b[p:]) - r.Len()
	if consumed <= 0 {
		return nil, p, errors.New("NBT 没有消费任何字节")
	}
	return m, p + consumed, nil
}

func readUVarint32(b []byte, p int) (uint32, int, error) {
	var v uint32
	var shift uint
	for {
		if p >= len(b) {
			return 0, p, io.ErrUnexpectedEOF
		}
		c := b[p]
		p++
		v |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			return v, p, nil
		}
		shift += 7
		if shift > 35 {
			return 0, p, errors.New("varint 过长")
		}
	}
}

func validBits(bits int) bool {
	switch bits {
	case 1, 2, 3, 4, 5, 6, 8, 16:
		return true
	}
	return false
}

// DecodeSubChunk 把网络子区块载荷解成方块（只返回非空气，坐标是子区块内相对坐标 0..15）
func DecodeSubChunk(payload []byte, pal *Palette) ([]blk.Block, error) {
	grid, _, err := DecodeSubChunkGrid(payload, pal)
	if err != nil {
		return nil, err
	}
	return GridBlocks(grid), nil
}

// GridBlocks 把网格按 YZX 顺序转成方块列表（跳过空气）
func GridBlocks(grid [4096]BlockRef) []blk.Block {
	out := make([]blk.Block, 0, 256)
	for i := 0; i < BlocksPerSubChunk; i++ {
		r := grid[i]
		if r.Air || r.Name == "" {
			continue
		}
		out = append(out, blk.Block{
			X:      i >> 8,
			Y:      i & 15,
			Z:      (i >> 4) & 15,
			Name:   r.Name,
			States: r.States,
		})
	}
	return out
}

// noteUnresolved 记一个解不出来的调色板项（排障用）
func (st *Stats) noteUnresolved(h uint32) {
	if st.UnresolvedHashes == nil {
		st.UnresolvedHashes = make(map[uint32]int)
	}
	st.UnresolvedHashes[h]++
}
