package mcworld

// 网易网络子区块（SubChunk 包 RawPayload）的「方块实体尾巴」拆分。
//
// 实测（租赁服 10000000 / 1.21.130）：服务端下发的子区块载荷是
//
//	[网易 v9 子区块：版本 | 层数 | subY | 每层（blockSize | 字数组 | 调色板）]
//	[方块实体记录 x N（网络小端 NBT，varint 编码）]
//
// 尾部记录形如：
//
//	0a 00                          TAG_Compound，根名空
//	  08 05 "__tag" <...>            方块实体自己的额外数据（不透明，原样保留）
//	  08 02 "id"  06 "Barrel"      Bedrock 方块实体 id
//	  03 01 "x"   <varint>         世界坐标
//	  03 01 "y"   <varint>
//	  03 01 "z"   <varint>
//	00
//
// 这解释了为什么「只给网易 v9 解码器」的调用方在含方块实体的区块上会报
// 「解完还剩 N 字节没消费」--尾巴不是子区块格式的一部分。

import (
	"bytes"
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// EntityRef 子区块尾巴里的一条方块实体记录
type EntityRef struct {
	// X/Y/Z 世界坐标
	X, Y, Z int
	// ID Bedrock 方块实体 id（CommandBlock / Chest / Sign ...）
	ID string
	// Fields 解析出来的全部字段（含 __tag 原样字节、id、x、y、z）
	Fields map[string]any
	// Raw 这条记录的原始网络 NBT 字节
	Raw []byte
}

// numcWords 网易子区块某层占多少个 uint32（由位数算出，不是存的）
func numcWords(bits int) int {
	if bits == 0 {
		return 0
	}
	per := 32 / bits
	if per == 0 {
		return 0
	}
	n := blocksPerSubChunk / per
	switch bits {
	case 3, 5, 6:
		n++ // 这几种位数要补一个 uint32
	}
	return n
}

func numcValidBits(bits int) bool {
	switch bits {
	case 1, 2, 3, 4, 5, 6, 8, 16:
		return true
	}
	return false
}

// readUVarint 读一个无符号 varint
func readUVarint(b []byte, p int) (uint32, int, error) {
	var v uint32
	var shift uint
	for {
		if p >= len(b) {
			return 0, p, fmt.Errorf("varint 越界")
		}
		c := b[p]
		p++
		v |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			return v, p, nil
		}
		shift += 7
		if shift > 35 {
			return 0, p, fmt.Errorf("varint 过长")
		}
	}
}

// SplitNEMCSubChunk 把「网易 v9 子区块 + 方块实体尾巴」切成两段。
//
// 返回 ok=false 表示这段载荷不是网易 v9 子区块（或结构不认得），调用方应当原样使用。
// 没有尾巴时 tail 为空。
func SplitNEMCSubChunk(payload []byte) (sub, tail []byte, ok bool) {
	if len(payload) < 3 {
		return payload, nil, false
	}
	version := payload[0]
	if version != 8 && version != 9 {
		return payload, nil, false
	}
	layers := int(payload[1])
	if layers <= 0 || layers > 8 {
		return payload, nil, false
	}
	p := 2
	if version == 9 {
		p++ // 子区块 Y
	}
	for l := 0; l < layers; l++ {
		if p >= len(payload) {
			return payload, nil, false
		}
		bits := int(payload[p]) >> 1
		p++
		if bits == 0x7f {
			continue // 空层
		}
		if bits != 0 && !numcValidBits(bits) {
			return payload, nil, false
		}
		p += numcWords(bits) * 4
		if p > len(payload) {
			return payload, nil, false
		}
		if bits == 0 {
			continue // 整层同方块：没有调色板项数
		}
		u, np, err := readUVarint(payload, p)
		if err != nil {
			return payload, nil, false
		}
		p = np
		count := int(int32(u>>1) ^ -int32(u&1)) // zigzag
		if count <= 0 || count > 4096 {
			return payload, nil, false
		}
		for i := 0; i < count; i++ {
			if _, np, err := readUVarint(payload, p); err != nil {
				return payload, nil, false
			} else {
				p = np
			}
		}
	}
	if p > len(payload) {
		return payload, nil, false
	}
	return payload[:p], payload[p:], true
}

// countReader 记录已读字节，用来切出每条记录的原始区间
type tailReader struct {
	b []byte
	p int
}

func (r *tailReader) Read(p []byte) (int, error) {
	if r.p >= len(r.b) {
		return 0, fmt.Errorf("eof")
	}
	n := copy(p, r.b[r.p:])
	r.p += n
	return n, nil
}

// DecodeSubChunkEntities 解析子区块尾巴里的方块实体记录（网络小端 NBT，可连续多条）
func DecodeSubChunkEntities(tail []byte) ([]EntityRef, error) {
	if len(tail) == 0 {
		return nil, nil
	}
	var out []EntityRef
	sr := &tailReader{b: tail}
	dec := nbt.NewDecoderWithEncoding(sr, nbt.NetworkLittleEndian)
	for sr.p < len(tail) {
		start := sr.p
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return out, fmt.Errorf("方块实体记录 @%d/%d: %w", start, len(tail), err)
		}
		e := EntityRef{Fields: m, ID: tailString(m["id"])}
		e.X, e.Y, e.Z = tailInt(m["x"]), tailInt(m["y"]), tailInt(m["z"])
		e.Raw = append([]byte(nil), tail[start:sr.p]...)
		out = append(out, e)
	}
	return out, nil
}

func tailString(v any) string {
	s, _ := v.(string)
	return s
}

func tailInt(v any) int {
	switch t := v.(type) {
	case int8:
		return int(t)
	case uint8:
		return int(t)
	case int16:
		return int(t)
	case int32:
		return int(t)
	case int64:
		return int(t)
	case uint16:
		return int(t)
	case uint32:
		return int(t)
	case uint64:
		return int(t)
	}
	return 0
}

// 让编译器满意
var _ = bytes.Equal
