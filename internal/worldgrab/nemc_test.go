package worldgrab

// 网易版（NEMC）网络子区块的真实载荷回归测试。
//
// testdata 里的两个文件是 2026-12-01 从租赁服 10000000 实测 dump 下来的：
//   nemc_stone_subchunk.bin   把一个 16³ 子区块整块 /fill 成 stone 后抓到的
//   nemc_terrain_subchunk.bin 真实地形（y=112..127，含空气与已有建筑）

import (
	"os"
	"testing"
)

// TestComputeBlockHash 哈希算法要跟服务端一致（这几个值是从服务端实测的）
func TestComputeBlockHash(t *testing.T) {
	cases := []struct {
		name string
		id   uint32
	}{
		{"minecraft:air", 0xdbf44120},
		{"minecraft:stone", 0x80310e21},
		{"minecraft:dirt", 0x824eef86},
		{"minecraft:oak_planks", 0x728b1ab6},
		{"minecraft:glass", 0x374b17d2},
		{"minecraft:sandstone", 0xa43117fb},
		{"minecraft:iron_block", 0xc806ec5f},
		{"minecraft:white_wool", 0x9096f28e},
	}
	for _, c := range cases {
		if got := ComputeBlockHash(c.name, nil); got != c.id {
			t.Fatalf("%s 哈希 = 0x%08x，期望 0x%08x", c.name, got, c.id)
		}
	}
}

// TestNEMCTable 内置方块表要能把哈希反查回名字
func TestNEMCTable(t *testing.T) {
	if err := NEMCError(); err != nil {
		t.Fatalf("NEMC 方块表加载失败: %v", err)
	}
	if NEMCBlockCount < 1000 {
		t.Fatalf("NEMC 方块表条目太少: %d", NEMCBlockCount)
	}
	cases := map[uint32]string{
		0xdbf44120: "air",
		0x80310e21: "stone",
		0x824eef86: "dirt",
		0x728b1ab6: "oak_planks",
		0x374b17d2: "glass",
		0x9096f28e: "white_wool",
	}
	for id, want := range cases {
		e, ok := LookupNEMC(id)
		if !ok {
			t.Fatalf("哈希 0x%08x 查不到方块", id)
		}
		if e.Name != want {
			t.Fatalf("哈希 0x%08x -> %q，期望 %q", id, e.Name, want)
		}
	}
}

// TestDecodeNEMCStoneSubChunk 实测载荷：子区块里被 /fill 成 stone 的那一块要全是 stone
//
// 这个子区块对应 (187,12,187)，而 /fill 的盒子是 3000..3015（跨到下一个区块），
// 落在本区块里的只有 x/z 各 8 格、y 16 层，所以是 8x8x16 = 1024 个 stone。
func TestDecodeNEMCStoneSubChunk(t *testing.T) {
	raw, err := os.ReadFile("testdata/nemc_stone_subchunk.bin")
	if err != nil {
		t.Skip("缺 testdata:", err)
	}
	blocks, err := DecodeSubChunk(raw, nil)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if len(blocks) != 1024 {
		t.Fatalf("应解出 1024 个方块，得到 %d", len(blocks))
	}
	for _, b := range blocks {
		if b.Name != "stone" {
			t.Fatalf("(%d,%d,%d) 是 %q，期望 stone", b.X, b.Y, b.Z, b.Name)
		}
	}
}

// TestDecodeNEMCTerrainSubChunk 真实地形载荷：能解开、方块名都在内置表里、坐标在 0..15
func TestDecodeNEMCTerrainSubChunk(t *testing.T) {
	raw, err := os.ReadFile("testdata/nemc_terrain_subchunk.bin")
	if err != nil {
		t.Skip("缺 testdata:", err)
	}
	grid, st, err := DecodeSubChunkGrid(raw, nil)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if st.Variant != "nemc" {
		t.Fatalf("应命中 nemc 变体，实际 %q", st.Variant)
	}
	if st.Unresolved != 0 {
		t.Fatalf("有 %d 个格子没解析出来（内置表不全？）", st.Unresolved)
	}
	if st.Blocks == 0 {
		t.Fatalf("没解出方块")
	}
	seen := map[string]bool{}
	for i, ref := range grid {
		if ref.Air {
			continue
		}
		if ref.Name == "" {
			t.Fatalf("格子 %d 有名字为空的方块", i)
		}
		seen[ref.Name] = true
		x, y, z := i>>8, i&15, (i>>4)&15
		if x < 0 || x > 15 || y < 0 || y > 15 || z < 0 || z > 15 {
			t.Fatalf("坐标越界: %d,%d,%d", x, y, z)
		}
	}
	t.Logf("解出 %d 个方块，%d 种：%v", st.Blocks, len(seen), seen)
}
