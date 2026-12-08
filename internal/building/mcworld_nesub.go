package building

// 网易中国版 .mcworld 的子区块读取。
//
// 格式以 PhoenixBuilder 的 mirror/chunk 实现为准（decode.go / paletted_storage.go）：
//
//	键 = x(int32 LE) | z(int32 LE) | 0x2f | 子区块Y(int8)        共 10 字节
//
//	值（基岩 v9 子区块，注意第 4 个字节是 **bits<<1**）：
//	    byte  version       9（也有 8）
//	    byte  storageCount  层数
//	    [v9]  byte  subY    子区块 Y（键里也有，可忽略）
//	    每层：
//	        byte  blockSize     bits = blockSize>>1；0x7f 表示空
//	        uint32[4096/(32/bits)]  小端字数组（索引打包）
//	        [bits≠0] uint32 调色板项数 + 每项一个小端 NBT（取 name）
//	        [bits=0] 只有一项调色板
//
//	索引解包：offset = (x<<8 | z<<4 | y) * bits
//	          uint32Offset = offset / (32/bits*bits)，bitOffset = offset % (32/bits*bits)
//	          value = (words[uint32Offset] >> bitOffset) & ((1<<bits)-1)

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strings"

	"nc/internal/mcworld/blk"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// decodeNESubChunk 解一个网易子区块，返回世界坐标方块
func decodeNESubChunk(val []byte, baseX, baseY, baseZ int) ([]blk.Block, error) {
	if len(val) < 2 {
		return nil, fmt.Errorf("子区块太短（%d 字节）", len(val))
	}
	ver := val[0]
	if ver != 8 && ver != 9 {
		return nil, fmt.Errorf("未知子区块版本 %d", ver)
	}
	storages := int(val[1])
	if storages == 0 {
		return nil, nil // 空
	}
	p := 2
	if ver == 9 {
		// 子区块 Y，键里已有，跳过
		if p >= len(val) {
			return nil, io.ErrUnexpectedEOF
		}
		p++
	}

	var out []blk.Block
	for s := 0; s < storages; s++ {
		if p >= len(val) {
			return nil, fmt.Errorf("层 %d 起点越界", s)
		}
		blockSize := val[p]
		p++
		bits := int(blockSize >> 1)
		if bits == 0x7f {
			continue // 空层
		}
		if bits > 16 {
			return nil, fmt.Errorf("每格位数异常：%d（原始 %d）", bits, blockSize)
		}

		var words []uint32
		if bits != 0 {
			perWord := 32 / bits
			count := 4096 / perWord
			// 3/5/6 位是「补齐」编码：每个字装 32/bits 个索引，4096 个装不满时
			// 要额外多一个 uint32（PhoenixBuilder 的 paletteSize.uint32s 里 +1）。
			// 少了这一步，后面调色板位置会差 4 字节 -- 实测 6 位批次全都解不开。
			if bits == 3 || bits == 5 || bits == 6 {
				count++
			}
			need := count * 4
			if p+need > len(val) {
				return nil, fmt.Errorf("字数组越界：需要 %d 字节，剩余 %d", need, len(val)-p)
			}
			words = make([]uint32, count)
			for i := 0; i < count; i++ {
				words[i] = binary.LittleEndian.Uint32(val[p+i*4:])
			}
			p += need
		}

		// 调色板
		paletteCount := 1
		if bits != 0 {
			if p+4 > len(val) {
				return nil, io.ErrUnexpectedEOF
			}
			paletteCount = int(binary.LittleEndian.Uint32(val[p:]))
			p += 4
			if paletteCount <= 0 || paletteCount > 65535 {
				return nil, fmt.Errorf("调色板项数异常：%d", paletteCount)
			}
		}
		names := make([]string, 0, paletteCount)
		for i := 0; i < paletteCount; i++ {
			name, np, err := readPaletteEntryLE(val, p)
			if err != nil {
				return nil, fmt.Errorf("读调色板第 %d 项失败: %w", i, err)
			}
			names = append(names, name)
			p = np
		}

		indexMask := uint32(1)<<uint(bits) - 1
		if bits == 0 {
			indexMask = 0
		}
		filled := bits
		if bits != 0 {
			filled = 32 / bits * bits
		}

		for x := 0; x < 16; x++ {
			for z := 0; z < 16; z++ {
				for y := 0; y < 16; y++ {
					pi := 0
					if bits != 0 {
						offset := ((x << 8) | (z << 4) | y) * bits
						wi := offset / filled
						bo := uint(offset % filled)
						if wi >= len(words) {
							continue
						}
						pi = int((words[wi] >> bo) & indexMask)
					}
					if pi < 0 || pi >= len(names) {
						continue
					}
					n := strings.TrimPrefix(names[pi], "minecraft:")
					if n == "" || isAirName(n) {
						continue
					}
					out = append(out, blk.Block{
						X: baseX + x, Y: baseY + y, Z: baseZ + z, Name: n,
					})
				}
			}
		}
	}
	return out, nil
}

// readPaletteEntryLE 读一个调色板项（小端 NBT compound），返回「方块名+状态串」
//
// 关键：**必须把 states 带上**。以前只取 name，导入时所有方块都按默认状态放置 --
// 墙上的旗帜（wall_banner）朝向错了就直接贴不住、掉没（实测 29 面旗子整批消失）。
func readPaletteEntryLE(b []byte, p int) (string, int, error) {
	if p >= len(b) || b[p] != 0x0a {
		return "", 0, fmt.Errorf("不是 compound（类型 %d）", b[p])
	}
	rd := bytes.NewReader(b[p:])
	var m map[string]any
	if err := nbt.NewDecoderWithEncoding(rd, nbt.LittleEndian).Decode(&m); err != nil {
		return "", 0, fmt.Errorf("调色板项 NBT 解析失败: %w", err)
	}
	consumed := len(b[p:]) - rd.Len()
	if consumed <= 0 {
		return "", 0, fmt.Errorf("调色板项没消费字节")
	}
	name, _ := m["name"].(string)
	states, _ := m["states"].(map[string]any)
	// custom_appearance 是客户端侧的方块实体状态，服务端 1.21 不认 --
	// 带上它 setblock 会整条被拒（实测 4 个熔炉直接没落地）
	delete(states, "custom_appearance")
	n, s, ok := blk.StateString(name, states)
	if !ok {
		return "", p + consumed, nil // 空气
	}
	return "minecraft:" + n + s, p + consumed, nil
}

func readNBTStringLE(b []byte, p int) (string, int, error) {
	if p+2 > len(b) {
		return "", 0, io.ErrUnexpectedEOF
	}
	n := int(binary.LittleEndian.Uint16(b[p:]))
	p += 2
	if p+n > len(b) {
		return "", 0, fmt.Errorf("字符串内容越界 n=%d", n)
	}
	return string(b[p : p+n]), p + n, nil
}

// skipNBTPayloadLE2 跳过一个小端 NBT payload
func skipNBTPayloadLE2(b []byte, p int, t byte) (int, error) {
	fixed := map[byte]int{1: 1, 2: 2, 3: 4, 4: 8, 5: 4, 6: 8}
	if n, ok := fixed[t]; ok {
		if p+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return p + n, nil
	}
	switch t {
	case 7:
		if p+4 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(b[p:]))
		if p+4+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return p + 4 + n, nil
	case 8:
		_, q, err := readNBTStringLE(b, p)
		return q, err
	case 9:
		if p+5 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		et := b[p]
		n := int(binary.LittleEndian.Uint32(b[p+1:]))
		q := p + 5
		for i := 0; i < n; i++ {
			var err error
			q, err = skipNBTPayloadLE2(b, q, et)
			if err != nil {
				return 0, err
			}
		}
		return q, nil
	case 10:
		q := p
		for {
			if q >= len(b) {
				return 0, io.ErrUnexpectedEOF
			}
			tt := b[q]
			q++
			if tt == 0 {
				return q, nil
			}
			var err error
			_, q, err = readNBTStringLE(b, q)
			if err != nil {
				return 0, err
			}
			q, err = skipNBTPayloadLE2(b, q, tt)
			if err != nil {
				return 0, err
			}
		}
	case 11:
		if p+4 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(b[p:])) * 4
		if p+4+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return p + 4 + n, nil
	case 12:
		if p+4 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(b[p:])) * 8
		if p+4+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return p + 4 + n, nil
	}
	return 0, fmt.Errorf("未知 NBT 标签类型 %d", t)
}
