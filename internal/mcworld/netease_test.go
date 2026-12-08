package mcworld_test

// 网易布局写入器的验收：写出来的文件必须能被本仓库的导入器 building.Open 读回。

import (
	"path/filepath"
	"strings"
	"testing"

	"nc/internal/building"
	"nc/internal/mcworld"
)

// TestWriteNeteaseReadableByBuilding 写 -> building.Open -> 数量/名字一致
func TestWriteNeteaseReadableByBuilding(t *testing.T) {
	blocks := []mcworld.Block{
		{X: 0, Y: 0, Z: 0, Name: "stone"},
		{X: 1, Y: 2, Z: 3, Name: "oak_planks"},
		{X: 15, Y: 15, Z: 15, Name: "stone"},
		{X: 4, Y: 5, Z: 6, Name: "oak_stairs", States: `["upside_down_bit"=true,"weirdo_direction"=2]`},
		{X: 7, Y: 8, Z: 9, Name: "oak_log", States: `["pillar_axis"="x"]`},
	}
	dir := t.TempDir()
	// building.Open 要求文件名带导入范围
	path := filepath.Join(dir, "t@[0,0,0]~[15,15,15].mcworld")

	n, err := mcworld.WriteNetease(path, "t", blocks)
	if err != nil {
		t.Fatalf("WriteNetease 失败: %v", err)
	}
	if n != len(blocks) {
		t.Fatalf("写出 %d 个，期望 %d", n, len(blocks))
	}

	v, err := building.Open(path)
	if err != nil {
		t.Fatalf("building.Open 读不回网易布局：%v", err)
	}
	if v.Blocks() != int64(len(blocks)) {
		t.Fatalf("读回 %d 个方块，期望 %d（%s）", v.Blocks(), len(blocks), v.Describe())
	}
	if v.Width != 16 || v.Height != 16 || v.Length != 16 {
		t.Fatalf("体积应为 16x16x16，实际 %dx%dx%d", v.Width, v.Height, v.Length)
	}

	// building 内部把方块名统一成带命名空间的形式
	want := map[[3]int]string{
		{0, 0, 0}:    "minecraft:stone",
		{1, 2, 3}:    "minecraft:oak_planks",
		{15, 15, 15}: "minecraft:stone",
		{4, 5, 6}:    "minecraft:oak_stairs",
		{7, 8, 9}:    "minecraft:oak_log",
	}
	for pos, name := range want {
		if got := v.NameAt(pos[0], pos[1], pos[2]); !strings.HasPrefix(got, name) {
			t.Fatalf("(%d,%d,%d) 读回 %q，期望 %q", pos[0], pos[1], pos[2], got, name)
		}
	}
	// 没放方块的格子应为空
	if got := v.NameAt(8, 8, 8); got != "" {
		t.Fatalf("(8,8,8) 应为空，读回 %q", got)
	}
}

// TestWriteNeteaseNegativeY 负 Y（子区块 y=-4）也要能读回
func TestWriteNeteaseNegativeY(t *testing.T) {
	blocks := []mcworld.Block{
		{X: 0, Y: -64, Z: 0, Name: "stone"},
		{X: 15, Y: -49, Z: 15, Name: "bedrock"},
		{X: 3, Y: -60, Z: 4, Name: "dirt"},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "n@[0,-64,0]~[15,-49,15].mcworld")

	if _, err := mcworld.WriteNetease(path, "n", blocks); err != nil {
		t.Fatalf("WriteNetease 失败: %v", err)
	}
	v, err := building.Open(path)
	if err != nil {
		t.Fatalf("building.Open 失败: %v", err)
	}
	if v.Blocks() != int64(len(blocks)) {
		t.Fatalf("读回 %d 个方块，期望 %d", v.Blocks(), len(blocks))
	}
	if got := v.NameAt(0, 0, 0); got != "minecraft:stone" {
		t.Fatalf("原点应为 stone，读回 %q", got)
	}
	if got := v.NameAt(15, 15, 15); got != "minecraft:bedrock" {
		t.Fatalf("对角应为 bedrock，读回 %q", got)
	}
}

// TestWriteNeteaseManySubChunks 跨 8 个子区块（含边界）也要能读回
func TestWriteNeteaseManySubChunks(t *testing.T) {
	var blocks []mcworld.Block
	for x := 0; x < 32; x++ {
		for z := 0; z < 32; z++ {
			for y := 0; y < 32; y++ {
				if (x+y+z)%3 != 0 {
					continue
				}
				name := "stone"
				if y >= 16 {
					name = "dirt"
				}
				blocks = append(blocks, mcworld.Block{X: x, Y: y, Z: z, Name: name})
			}
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "m@[0,0,0]~[31,31,31].mcworld")
	if _, err := mcworld.WriteNetease(path, "m", blocks); err != nil {
		t.Fatalf("WriteNetease 失败: %v", err)
	}
	v, err := building.Open(path)
	if err != nil {
		t.Fatalf("building.Open 失败: %v", err)
	}
	if v.Blocks() != int64(len(blocks)) {
		t.Fatalf("读回 %d 个方块，期望 %d（%s）", v.Blocks(), len(blocks), v.Describe())
	}
}
