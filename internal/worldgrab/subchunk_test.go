package worldgrab

import (
	"encoding/binary"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// ---- 造载荷的小工具（测试专用） ----

// cellIndex YZX：index = (x*16+z)*16+y
func cellIndex(x, y, z int) int { return (x*Axis+z)*Axis + y }

// encodeNBTComp 把小端 NBT Compound 编出来（标签类型 + 空名字 + 载荷）
func encodeNBTComp(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("编 NBT 失败: %v", err)
	}
	return b
}

// encodePersistEntry 持久化条目：名字字符串 + 状态 Compound
func encodePersistEntry(t *testing.T, name string, states map[string]any) []byte {
	t.Helper()
	if states == nil {
		states = map[string]any{}
	}
	out := make([]byte, 2, 64)
	binary.LittleEndian.PutUint16(out, uint16(len(name)))
	out = append(out, name...)
	out = append(out, encodeNBTComp(t, states)...)
	return out
}

// encodeCompoundEntry 单 Compound 条目：{name, states}
func encodeCompoundEntry(t *testing.T, name string, states map[string]any) []byte {
	t.Helper()
	if states == nil {
		states = map[string]any{}
	}
	return encodeNBTComp(t, map[string]any{"name": name, "states": states})
}

func packIndices(cells []uint32, bits int) []uint32 {
	perWord := 32 / bits
	words := make([]uint32, (len(cells)+perWord-1)/perWord)
	for i, v := range cells {
		words[i/perWord] |= v << uint((i%perWord)*bits)
	}
	return words
}

// layer 一层子区块（方块层）的描述
type layer struct {
	bits    int
	palType int
	cells   []uint32 // 4096 个索引
	entries [][]byte // 持久化条目 / 运行时条目（4 字节或 varint）
	uniform []byte   // bits=0 时唯一的一项
}

func encodeLayer(t *testing.T, l layer, wordsVar, palVar bool) []byte {
	t.Helper()
	out := []byte{byte(l.bits<<1) | byte(l.palType)}
	putCount := func(n int) {
		if wordsVar && n >= 0 {
			buf := make([]byte, binary.MaxVarintLen32)
			sz := binary.PutUvarint(buf, uint64(n))
			out = append(out, buf[:sz]...)
			return
		}
		buf := make([]byte, 4)
		binary.LittleEndian.PutUint32(buf, uint32(int32(n)))
		out = append(out, buf...)
	}
	if l.bits == 0 {
		putCount(0)
		putCount(1)
		out = append(out, l.uniform...)
		return out
	}
	words := packIndices(l.cells, l.bits)
	putCount(len(words))
	for _, w := range words {
		buf := make([]byte, 4)
		binary.LittleEndian.PutUint32(buf, w)
		out = append(out, buf...)
	}
	putCount(len(l.entries))
	for _, e := range l.entries {
		out = append(out, e...)
	}
	return out
}

func encodePayload(version int, hasY bool, layers ...[]byte) []byte {
	out := []byte{byte(version), byte(len(layers))}
	if hasY {
		out = append(out, 0)
	}
	for _, l := range layers {
		out = append(out, l...)
	}
	return out
}

// solidCells 4096 个格子全填 idx
func solidCells(idx uint32) []uint32 {
	cells := make([]uint32, BlocksPerSubChunk)
	for i := range cells {
		cells[i] = idx
	}
	return cells
}

// ---- 测试 ----

// TestDecodePersistentV8 标准网络格式：v8、持久化调色板、uint32 计数
func TestDecodePersistentV8(t *testing.T) {
	cells := solidCells(0)
	cells[cellIndex(1, 2, 3)] = 1
	cells[cellIndex(0, 0, 0)] = 2
	cells[cellIndex(15, 15, 15)] = 1

	l := layer{
		bits:    2,
		palType: 0,
		cells:   cells,
		entries: [][]byte{
			encodePersistEntry(t, "minecraft:air", nil),
			encodePersistEntry(t, "minecraft:stone", nil),
			encodePersistEntry(t, "minecraft:oak_log", map[string]any{"pillar_axis": "y"}),
		},
	}
	payload := encodePayload(8, false, encodeLayer(t, l, false, false))

	grid, st, err := DecodeSubChunkGrid(payload, nil)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if st.Version != 8 || st.Bits != 2 || st.PaletteType != 0 {
		t.Fatalf("统计不对: %+v", st)
	}
	if got := grid[cellIndex(1, 2, 3)]; got.Name != "stone" || got.Air {
		t.Fatalf("(1,2,3) 应为 stone，得到 %+v", got)
	}
	if got := grid[cellIndex(0, 0, 0)]; got.Name != "oak_log" || got.States != `["pillar_axis"="y"]` {
		t.Fatalf("(0,0,0) 应为 oak_log[axis=y]，得到 %+v", got)
	}
	if !grid[cellIndex(5, 5, 5)].Air {
		t.Fatalf("(5,5,5) 应为空气")
	}

	blocks, err := DecodeSubChunk(payload, nil)
	if err != nil {
		t.Fatalf("DecodeSubChunk 失败: %v", err)
	}
	if len(blocks) != 3 {
		t.Fatalf("应解出 3 个方块，得到 %d: %+v", len(blocks), blocks)
	}
	want := map[[3]int]string{
		{1, 2, 3}:    "stone",
		{0, 0, 0}:    "oak_log",
		{15, 15, 15}: "stone",
	}
	for _, b := range blocks {
		if want[[3]int{b.X, b.Y, b.Z}] != b.Name {
			t.Fatalf("坐标 (%d,%d,%d) 方块 %q 不在预期里", b.X, b.Y, b.Z, b.Name)
		}
	}
}

// TestDecodeDiskStyleYIndex v9 磁盘格式多一个 Y-Index 字节，也应能自动识别
func TestDecodeDiskStyleYIndex(t *testing.T) {
	cells := solidCells(0)
	cells[cellIndex(4, 5, 6)] = 1
	l := layer{
		bits:    1,
		palType: 0,
		cells:   cells,
		entries: [][]byte{
			encodePersistEntry(t, "minecraft:air", nil),
			encodePersistEntry(t, "minecraft:grass_block", nil),
		},
	}
	payload := encodePayload(9, true, encodeLayer(t, l, false, false))
	grid, st, err := DecodeSubChunkGrid(payload, nil)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if got := grid[cellIndex(4, 5, 6)]; got.Name != "grass_block" {
		t.Fatalf("(4,5,6) 应为 grass_block，得到 %+v", got)
	}
	if st.Blocks != 1 {
		t.Fatalf("方块数应为 1，得到 %d", st.Blocks)
	}
}

// TestDecodeRuntimeUint32 运行时调色板（uint32）+ Palette 查表
func TestDecodeRuntimeUint32(t *testing.T) {
	pal := NewPalette()
	pal.Set(3, "minecraft:stone", "")
	pal.Set(77, "minecraft:oak_planks", "")

	cells := solidCells(0)
	cells[cellIndex(7, 8, 9)] = 1
	entries := make([][]byte, 0, 2)
	for _, id := range []uint32{3, 77} {
		buf := make([]byte, 4)
		binary.LittleEndian.PutUint32(buf, id)
		entries = append(entries, buf)
	}
	l := layer{bits: 1, palType: 1, cells: cells, entries: entries}
	payload := encodePayload(8, false, encodeLayer(t, l, false, false))

	grid, st, err := DecodeSubChunkGrid(payload, pal)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if st.PaletteType != 1 || st.Unresolved != 0 {
		t.Fatalf("统计不对: %+v", st)
	}
	if got := grid[cellIndex(7, 8, 9)]; got.Name != "oak_planks" {
		t.Fatalf("(7,8,9) 应为 oak_planks，得到 %+v", got)
	}
	if got := grid[0]; got.Name != "stone" {
		t.Fatalf("(0,0,0) 应为 stone，得到 %+v", got)
	}

	// 调色板缺项：应计入 Unresolved 而不是报错
	grid2, st2, err := DecodeSubChunkGrid(payload, NewPalette())
	if err != nil {
		t.Fatalf("空调色板解码应能容忍，得到错误: %v", err)
	}
	if st2.Unresolved == 0 {
		t.Fatalf("空调色板应产生未解析计数")
	}
	if !grid2[0].Air {
		t.Fatalf("未解析的格子应视为空气")
	}
}

// TestDecodeRuntimeVarint 运行时调色板用 varint 编码也能认出来
func TestDecodeRuntimeVarint(t *testing.T) {
	pal := NewPalette()
	pal.Set(5, "minecraft:dirt", "")

	var entry []byte
	buf := make([]byte, binary.MaxVarintLen32)
	sz := binary.PutUvarint(buf, 5)
	entry = append(entry, buf[:sz]...)

	l := layer{bits: 0, palType: 1, uniform: entry}
	payload := encodePayload(8, false, encodeLayer(t, l, false, false))

	grid, st, err := DecodeSubChunkGrid(payload, pal)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if st.Blocks != BlocksPerSubChunk {
		t.Fatalf("整层 dirt 应有 4096 个方块，得到 %d", st.Blocks)
	}
	if got := grid[1234]; got.Name != "dirt" {
		t.Fatalf("整层应为 dirt，得到 %+v", got)
	}
}

// TestDecodeCompoundEntry 单 Compound（name/states）条目
func TestDecodeCompoundEntry(t *testing.T) {
	cells := solidCells(0)
	cells[cellIndex(2, 3, 4)] = 1
	l := layer{
		bits:    1,
		palType: 0,
		cells:   cells,
		entries: [][]byte{
			encodeCompoundEntry(t, "minecraft:air", nil),
			encodeCompoundEntry(t, "minecraft:oak_stairs", map[string]any{"upside_down_bit": true}),
		},
	}
	payload := encodePayload(8, false, encodeLayer(t, l, false, false))
	grid, _, err := DecodeSubChunkGrid(payload, nil)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	got := grid[cellIndex(2, 3, 4)]
	if got.Name != "oak_stairs" || got.States != `["upside_down_bit"=true]` {
		t.Fatalf("(2,3,4) 应为 oak_stairs[upside_down_bit=true]，得到 %+v", got)
	}
}

// TestDecodeBadPayload 垃圾数据要报错，不能崩
func TestDecodeBadPayload(t *testing.T) {
	cases := [][]byte{
		nil,
		{8},
		{7, 1, 0, 0, 0, 0},
		{8, 0},
		{8, 1, 0x02, 0xff, 0xff, 0xff, 0x7f},
		append([]byte{8, 1, 0x02}, make([]byte, 40)...),
	}
	for i, c := range cases {
		if _, err := DecodeSubChunk(c, nil); err == nil {
			t.Fatalf("第 %d 个坏载荷应当报错", i)
		}
	}
}

// TestPaletteBasics 调色板读写与前缀处理
func TestPaletteBasics(t *testing.T) {
	p := NewPalette()
	p.Set(1, "minecraft:stone", "")
	p.SetIfAbsent(1, "minecraft:dirt", "")
	p.Set(2, "oak_log", "[pillar_axis=y]")

	if n, ok := p.Name(1); !ok || n != "stone" {
		t.Fatalf("ID 1 应为 stone，得到 %q %v", n, ok)
	}
	if e, _ := p.Get(2); e.Name != "oak_log" || e.States != "[pillar_axis=y]" {
		t.Fatalf("ID 2 不对: %+v", e)
	}
	if _, ok := p.Name(9); ok {
		t.Fatalf("ID 9 不该存在")
	}
	if p.Len() != 2 {
		t.Fatalf("Len 应为 2，得到 %d", p.Len())
	}
	c := p.Clone()
	c.Set(3, "minecraft:sand", "")
	if p.Len() != 2 || c.Len() != 3 {
		t.Fatalf("Clone 应当是独立的")
	}
}
