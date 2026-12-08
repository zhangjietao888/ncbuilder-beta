package worldgrab

import (
	"path/filepath"
	"testing"

	"nc/internal/mcworld"
)

// TestWriteReadRoundTrip 解出来的方块 -> mcworld.Write -> mcworld.Read 能原样读回来。
//
// 这一段覆盖导出链路里除了网络请求以外的全部环节：
// 子区块解码 -> 世界坐标偏移 -> 写 .mcworld -> 读回。
func TestWriteReadRoundTrip(t *testing.T) {
	cells := solidCells(0)
	// 16³ 里摆几个已知方块（含状态）
	cells[cellIndex(0, 0, 0)] = 1 // stone
	cells[cellIndex(1, 2, 3)] = 2 // oak_log[pillar_axis=y]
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

	blocks, err := DecodeSubChunk(payload, nil)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if len(blocks) != 3 {
		t.Fatalf("应解出 3 个方块，得到 %d", len(blocks))
	}

	// 子区块原点放到 (100, 64, -50)
	const ox, oy, oz = 100, 64, -50
	world := make([]mcworld.Block, 0, len(blocks))
	for _, b := range blocks {
		b.X += ox
		b.Y += oy
		b.Z += oz
		world = append(world, b)
	}

	path := filepath.Join(t.TempDir(), "roundtrip.mcworld")
	n, err := mcworld.Write(path, "roundtrip", world)
	if err != nil {
		t.Fatalf("写 .mcworld 失败: %v", err)
	}
	if n != len(world) {
		t.Fatalf("写出 %d 个，期望 %d 个", n, len(world))
	}

	got, _, err := mcworld.Read(path, mcworld.Block{}, mcworld.ReadOptions{})
	if err != nil {
		t.Fatalf("读回 .mcworld 失败: %v", err)
	}
	if len(got) != len(world) {
		t.Fatalf("读回 %d 个，写入 %d 个", len(got), len(world))
	}
	index := make(map[[3]int]string, len(got))
	for _, b := range got {
		index[[3]int{b.X, b.Y, b.Z}] = b.Name
	}
	checks := map[[3]int]string{
		{ox, oy, oz}:                "stone",
		{ox + 1, oy + 2, oz + 3}:    "oak_log",
		{ox + 15, oy + 15, oz + 15}: "stone",
	}
	for pos, want := range checks {
		if index[pos] != want {
			t.Fatalf("坐标 %v 读回 %q，期望 %q", pos, index[pos], want)
		}
	}
	if _, ok := index[[3]int{ox + 5, oy + 5, oz + 5}]; ok {
		t.Fatalf("空气位置不该有方块")
	}
}
