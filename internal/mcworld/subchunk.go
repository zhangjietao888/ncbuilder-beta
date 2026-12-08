package mcworld

// 子区块编解码：严格按基岩版磁盘（LevelDB）规范实现。
//
// 规范来源：Project Lodestone《Subchunk Data Format》
//   https://team-lodestone.github.io/Documentation/Bedrock/LevelDB_Output_Array_Formats/Subchunk_Format.html
//
// 版本 8/9 的布局（小端）：
//
//	[0]      版本 = 8 或 9
//	[1]      方块层数
//	         （版本 9 另有 1 字节 Y-Index）
//	每层：
//	  1 字节   最低位 = 调色板类型（0=持久化/NBT，1=运行时），高 7 位 = 每索引位数
//	  N 字节   层索引，N = ceil(4096 ÷ 每字索引数) x 4
//	           索引按 YZX 顺序（Y 先变）打包；
//	           位数为 3/5/6 时每个 32 位字只用低 30 位，高 2 位留空
//	  4 字节   调色板条目数（uint32 LE）
//	  变长     调色板条目：每个是「名字字符串 + 状态 Compound」
//
// 这里**不实现**旧版（版本 0、2~7）的 8 位方块 ID + 4 位 data 格式--本项目只写新格式，
// 读取也只支持 8/9。遇到旧版会返回明确错误而不是猜。

import (
	"encoding/binary"
	"errors"
	"fmt"

	"nc/internal/mcworld/blk"
)

const (
	// diskVersion 我们写出的子区块版本
	diskVersion = 8
	// paletteTypePersistence 调色板类型：持久化（NBT 方块名）
	paletteTypePersistence = 0
	// blocksPerSubChunk 一个子区块的方块数
	blocksPerSubChunk = 4096
	// subChunkAxis 子区块边长
	subChunkAxis = 16
)

// indicesWordCount 给定每索引位数，返回索引区占多少个 uint32
//
// 每字索引数 = floor(32 ÷ bits)。位数为 3/5/6 时每字只用 30 位，
// 但 floor(32÷bits) 的结果与按 30 位算一致（10/6/5），所以这里不用特判。
func indicesWordCount(bits int) int {
	if bits <= 0 || bits > 32 {
		return 0
	}
	perWord := 32 / bits
	if perWord <= 0 {
		return 0
	}
	return (blocksPerSubChunk + perWord - 1) / perWord
}

// EncodeSubChunk 把一个子区块编码成磁盘格式
//
// blocks 里的坐标应落在以 (baseX, baseY, baseZ) 为原点的 16³ 范围内。
func EncodeSubChunk(blocks []Block, baseX, baseY, baseZ int) ([]byte, int, error) {
	type palKey struct{ name, states string }
	palette := []palKey{{name: "minecraft:air"}}
	index := map[palKey]int{palette[0]: 0}
	cells := make([]int, blocksPerSubChunk)

	for _, b := range blocks {
		x, y, z := b.X-baseX, b.Y-baseY, b.Z-baseZ
		if x < 0 || x >= subChunkAxis || y < 0 || y >= subChunkAxis || z < 0 || z >= subChunkAxis {
			continue
		}
		k := palKey{name: b.Name, states: b.States}
		pi, ok := index[k]
		if !ok {
			palette = append(palette, k)
			pi = len(palette) - 1
			index[k] = pi
		}
		// YZX 顺序：Y 先变
		cells[(x*subChunkAxis+z)*subChunkAxis+y] = pi
	}

	bits := bitsForPalette(len(palette))
	if bits == 0 {
		return nil, 0, fmt.Errorf("调色板过大（%d），单子区块无法编码", len(palette))
	}

	out := []byte{diskVersion, 1 /* 方块层数 */}
	// 调色板类型 0 + 位数
	out = append(out, byte((bits<<1)|paletteTypePersistence))

	// 层索引（先于调色板）
	words := indicesWordCount(bits)
	perWord := 32 / bits
	indices := make([]uint32, words)
	for i, v := range cells {
		wordIdx := i / perWord
		off := uint((i % perWord) * bits)
		if wordIdx >= len(indices) {
			continue
		}
		indices[wordIdx] |= uint32(v) << off
	}
	buf := make([]byte, 4)
	for _, w := range indices {
		binary.LittleEndian.PutUint32(buf, w)
		out = append(out, buf...)
	}

	// 调色板条目数
	binary.LittleEndian.PutUint32(buf, uint32(len(palette)))
	out = append(out, buf...)

	// 调色板条目：名字 + 状态 Compound
	for _, p := range palette {
		out = append(out, leNBTString(p.name)...)
		out = append(out, encodeStatesCompound(p.states)...)
	}
	return out, len(blocks), nil
}

// bitsForPalette 选择每索引位数
//
// 规范允许 1、2、3、4、5、6、8、16。少于 2 种时用 1 位即可。
func bitsForPalette(n int) int {
	switch {
	case n <= 2:
		return 1
	case n <= 4:
		return 2
	case n <= 8:
		return 3
	case n <= 16:
		return 4
	case n <= 32:
		return 5
	case n <= 64:
		return 6
	case n <= 256:
		return 8
	case n <= 4096:
		return 16
	}
	return 0
}

// DecodeSubChunk 按磁盘规范解码一个子区块
//
// baseX/baseY/baseZ 是该子区块在世界里的原点，返回的方块坐标已加上它。
func DecodeSubChunk(val []byte, baseX, baseY, baseZ int) ([]Block, int, error) {
	if len(val) < 2 {
		return nil, 0, errors.New("子区块数据过短")
	}
	version := int(val[0])
	if version != 8 && version != 9 {
		return nil, 0, fmt.Errorf("不支持的子区块版本 %d（只支持 8/9）", version)
	}
	layers := int(val[1])
	if layers <= 0 || layers > 16 {
		return nil, 0, fmt.Errorf("方块层数非法: %d", layers)
	}
	p := 2
	if version == 9 {
		// Y-Index，跳过（我们按 baseY 定位）
		if p >= len(val) {
			return nil, 0, errors.New("版本 9 缺少 Y-Index")
		}
		p++
	}

	// 只解第一层（其他层是水/雪之类的第二层方块，本项目不使用）
	var out []Block
	skipped := 0
	first := true

	for layer := 0; layer < layers; layer++ {
		if p >= len(val) {
			return out, skipped, errors.New("子区块数据提前结束（读层头）")
		}
		bitsByte := val[p]
		p++
		paletteType := int(bitsByte & 1)
		bits := int(bitsByte >> 1)
		if bits != 0 {
			switch bits {
			case 1, 2, 3, 4, 5, 6, 8, 16:
			default:
				return out, skipped, fmt.Errorf("每索引位数非法: %d", bits)
			}
		}

		// 索引区
		var words int
		if bits == 0 {
			words = 0
		} else {
			words = indicesWordCount(bits)
		}
		if p+words*4 > len(val) {
			return out, skipped, fmt.Errorf("索引区越界（需 %d 字节）", words*4)
		}
		indicesData := val[p : p+words*4]
		p += words * 4

		// 调色板
		var paletteCount int
		var readPal func() (paletteEntry, error)
		if paletteType == paletteTypePersistence {
			if p+4 > len(val) {
				return out, skipped, errors.New("缺少调色板条目数")
			}
			paletteCount = int(int32(binary.LittleEndian.Uint32(val[p:])))
			p += 4
			readPal = func() (paletteEntry, error) {
				e, np, err := readPaletteEntry(val, p)
				p = np
				return e, err
			}
		} else {
			// 运行时 ID 调色板：条目数是 ZigZag varint，条目是 uint32
			n, np, err := readZigZagVarint(val, p)
			if err != nil {
				return out, skipped, fmt.Errorf("读运行时调色板数量失败: %w", err)
			}
			p = np
			paletteCount = n
			readPal = func() (paletteEntry, error) {
				if p+4 > len(val) {
					return paletteEntry{}, errors.New("运行时调色板越界")
				}
				p += 4 // 本项目不解析运行时 ID -> 方块名
				return paletteEntry{}, nil
			}
		}
		if paletteCount < 0 || paletteCount > 1<<20 {
			return out, skipped, fmt.Errorf("调色板条目数非法: %d", paletteCount)
		}
		palette := make([]paletteEntry, paletteCount)
		for i := 0; i < paletteCount; i++ {
			e, err := readPal()
			if err != nil {
				return out, skipped, fmt.Errorf("读调色板第 %d 项失败: %w", i, err)
			}
			palette[i] = e
		}

		// 只有第一层产出方块
		if !first {
			continue
		}
		first = false

		if bits == 0 {
			// 整层同一种方块
			if len(palette) == 0 {
				continue
			}
			e := palette[0]
			if e.air || !e.ok {
				continue
			}
			for _, v := range cellOffsets() {
				out = append(out, Block{
					X: baseX + v[0], Y: baseY + v[1], Z: baseZ + v[2],
					Name: e.name, States: e.states,
				})
			}
			continue
		}

		perWord := 32 / bits
		mask := uint32(1)<<uint(bits) - 1
		for i := 0; i < blocksPerSubChunk; i++ {
			wordIdx := i / perWord
			off := uint((i % perWord) * bits)
			if wordIdx*4+4 > len(indicesData) {
				break
			}
			w := binary.LittleEndian.Uint32(indicesData[wordIdx*4:])
			pi := int((w >> off) & mask)
			if pi >= len(palette) {
				skipped++
				continue
			}
			e := palette[pi]
			if e.air {
				continue
			}
			if !e.ok {
				skipped++
				continue
			}
			// 索引按 YZX：i = (x*16 + z)*16 + y
			y := i & 15
			z := (i >> 4) & 15
			x := (i >> 8) & 15
			out = append(out, Block{
				X: baseX + x, Y: baseY + y, Z: baseZ + z,
				Name: e.name, States: e.states,
			})
		}
	}
	return out, skipped, nil
}

// cellOffsets 返回 16³ 子区块内所有 (x,y,z)，按 YZX 顺序
func cellOffsets() [][3]int {
	out := make([][3]int, 0, blocksPerSubChunk)
	for i := 0; i < blocksPerSubChunk; i++ {
		y := i & 15
		z := (i >> 4) & 15
		x := (i >> 8) & 15
		out = append(out, [3]int{x, y, z})
	}
	return out
}

// readZigZagVarint 读一个 ZigZag 编码的 varint（运行时 ID 调色板用）
func readZigZagVarint(b []byte, p int) (int, int, error) {
	var raw uint32
	var shift uint
	for {
		if p >= len(b) {
			return 0, p, errors.New("varint 越界")
		}
		c := b[p]
		p++
		raw |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			break
		}
		shift += 7
		if shift > 35 {
			return 0, p, errors.New("varint 过长")
		}
	}
	// ZigZag 解码
	v := int32(raw>>1) ^ -int32(raw&1)
	return int(v), p, nil
}

// 确保 blk 被引用（状态串解析用）
var _ = blk.ParseStatesString
