package worldgrab

// 导出链路的往返一致性用例：
//
//	子区块载荷 -> DecodeSubChunk -> 世界坐标 -> mcworld.Write -> mcworld.Read
//
// 覆盖：负 Y、跨子区块边界、方块状态串保真、空子区块。

import (
	"path/filepath"
	"testing"

	"nc/internal/mcworld"
)

// palItem 调色板一项（测试用）
type palItem struct {
	name   string
	states map[string]any
}

// subchunkBlocks 造一个子区块载荷、解出来、平移到世界坐标
func subchunkBlocks(t *testing.T, ox, oy, oz int, pal []palItem, cells map[int]int) []mcworld.Block {
	t.Helper()
	arr := make([]uint32, BlocksPerSubChunk) // 默认索引 0（空气）
	for i, pi := range cells {
		arr[i] = uint32(pi)
	}
	entries := make([][]byte, len(pal))
	for i, p := range pal {
		entries[i] = encodePersistEntry(t, p.name, p.states)
	}
	l := layer{bits: bitsForTest(len(pal)), palType: 0, cells: arr, entries: entries}
	payload := encodePayload(8, false, encodeLayer(t, l, false, false))

	blocks, err := DecodeSubChunk(payload, nil)
	if err != nil {
		t.Fatalf("解码子区块 (%d,%d,%d) 失败: %v", ox, oy, oz, err)
	}
	for i := range blocks {
		blocks[i].X += ox
		blocks[i].Y += oy
		blocks[i].Z += oz
	}
	return blocks
}

func bitsForTest(n int) int {
	switch {
	case n <= 2:
		return 1
	case n <= 4:
		return 2
	case n <= 8:
		return 3
	case n <= 16:
		return 4
	}
	return 5
}

// TestRoundTripBoundaryNegY 负 Y + 跨子区块边界 + 状态串保真
func TestRoundTripBoundaryNegY(t *testing.T) {
	pal := []palItem{
		{name: "minecraft:air"},
		{name: "minecraft:stone"},
		{name: "minecraft:oak_log", states: map[string]any{"pillar_axis": "y"}},
		{name: "minecraft:oak_stairs", states: map[string]any{"facing_direction": int32(2), "upside_down_bit": true}},
		{name: "minecraft:water", states: map[string]any{"liquid_depth": int32(3)}},
	}

	var all []mcworld.Block
	// 正 X/Z 边界两侧各一个
	all = append(all, subchunkBlocks(t, 0, 0, 0, pal, map[int]int{
		cellIndex(15, 15, 15): 1, // -> (15,15,15)
		cellIndex(0, 0, 0):    3, // -> (0,0,0) 带状态的台阶
	})...)
	all = append(all, subchunkBlocks(t, 16, 16, 16, pal, map[int]int{
		cellIndex(0, 0, 0): 2, // -> (16,16,16)
	})...)
	// 负方向边界与负 Y（子区块 y=-4）
	all = append(all, subchunkBlocks(t, 0, -64, 0, pal, map[int]int{
		cellIndex(0, 0, 0):   1, // -> (0,-64,0)
		cellIndex(15, 0, 15): 4, // -> (15,-64,15) 水
	})...)
	all = append(all, subchunkBlocks(t, -16, 0, -16, pal, map[int]int{
		cellIndex(0, 0, 0): 1, // -> (-16,0,-16)
	})...)

	if len(all) != 6 {
		t.Fatalf("应有 6 个方块，得到 %d: %+v", len(all), all)
	}

	path := filepath.Join(t.TempDir(), "boundary.mcworld")
	n, err := mcworld.Write(path, "boundary", all)
	if err != nil {
		t.Fatalf("写 .mcworld 失败: %v", err)
	}
	if n != len(all) {
		t.Fatalf("写出 %d 个，期望 %d", n, len(all))
	}
	got, _, err := mcworld.Read(path, mcworld.Block{}, mcworld.ReadOptions{})
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	if len(got) != len(all) {
		t.Fatalf("读回 %d 个，写入 %d 个", len(got), len(all))
	}

	// 坐标 + 名字 + 状态串都要对得上
	want := map[[3]int]string{
		{15, 15, 15}:  "stone",
		{0, 0, 0}:     `oak_stairs`,
		{16, 16, 16}:  "oak_log",
		{0, -64, 0}:   "stone",
		{15, -64, 15}: "water",
		{-16, 0, -16}: "stone",
	}
	gotMap := make(map[[3]int]mcworld.Block, len(got))
	for _, b := range got {
		gotMap[[3]int{b.X, b.Y, b.Z}] = b
	}
	for pos, name := range want {
		b, ok := gotMap[pos]
		if !ok {
			t.Fatalf("读回缺坐标 %v", pos)
		}
		if b.Name != name {
			t.Fatalf("坐标 %v 方块名 %q，期望 %q", pos, b.Name, name)
		}
	}
	// 状态串保真（排序后比较，读回时按 setblock 风格重建）
	statesWant := map[[3]int]string{
		{0, 0, 0}:     `["facing_direction"=2,"upside_down_bit"=true]`,
		{15, -64, 15}: `["liquid_depth"=3]`,
		{16, 16, 16}:  `["pillar_axis"="y"]`,
	}
	for pos, states := range statesWant {
		if gotMap[pos].States != states {
			t.Fatalf("坐标 %v 状态串 %q，期望 %q", pos, gotMap[pos].States, states)
		}
	}
}

// TestEmptySubChunk 全是空气的子区块：解出 0 个方块，写 .mcworld 要明确报错
func TestEmptySubChunk(t *testing.T) {
	pal := []palItem{{name: "minecraft:air"}, {name: "minecraft:stone"}}
	blocks := subchunkBlocks(t, 0, 0, 0, pal, nil)
	if len(blocks) != 0 {
		t.Fatalf("空子区块应解出 0 个方块，得到 %d", len(blocks))
	}
	path := filepath.Join(t.TempDir(), "empty.mcworld")
	if _, err := mcworld.Write(path, "empty", blocks); err == nil {
		t.Fatalf("空方块列表写出应当报错")
	}
}

// TestRoundTripManyBlocks 一个子区块铺满 + 跨 8 个子区块，数量必须一一对上
func TestRoundTripManyBlocks(t *testing.T) {
	pal := []palItem{{name: "minecraft:air"}, {name: "minecraft:stone"}, {name: "minecraft:dirt"}}
	var all []mcworld.Block
	want := map[[3]int]string{}
	origins := [][3]int{
		{0, 0, 0}, {16, 0, 0}, {0, 0, 16}, {16, 0, 16},
		{0, 16, 0}, {16, 16, 0}, {0, 16, 16}, {16, 16, 16},
	}
	for k, org := range origins {
		cells := map[int]int{}
		for i := 0; i < BlocksPerSubChunk; i += 7 { // 每 7 格放一个
			cells[i] = 1 + (i+k)%2
		}
		blocks := subchunkBlocks(t, org[0], org[1], org[2], pal, cells)
		for _, b := range blocks {
			want[[3]int{b.X, b.Y, b.Z}] = b.Name
		}
		all = append(all, blocks...)
	}

	path := filepath.Join(t.TempDir(), "many.mcworld")
	if _, err := mcworld.Write(path, "many", all); err != nil {
		t.Fatalf("写 .mcworld 失败: %v", err)
	}
	got, _, err := mcworld.Read(path, mcworld.Block{}, mcworld.ReadOptions{})
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("读回 %d 个，写入 %d 个", len(got), len(want))
	}
	for _, b := range got {
		if want[[3]int{b.X, b.Y, b.Z}] != b.Name {
			t.Fatalf("坐标 (%d,%d,%d) 读回 %q，期望 %q",
				b.X, b.Y, b.Z, b.Name, want[[3]int{b.X, b.Y, b.Z}])
		}
	}
}
