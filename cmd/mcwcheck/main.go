// mcwcheck 读一个 .mcworld 并打印方块统计，用于验证导出结果。
//
// 用法：mcwcheck <文件.mcworld> [抽样数]
package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"

	"nc/internal/building"
	"nc/internal/mcworld"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: mcwcheck <文件.mcworld> [抽样数]")
		os.Exit(2)
	}
	path := os.Args[1]
	sample := 8
	if len(os.Args) >= 3 {
		if n, err := strconv.Atoi(os.Args[2]); err == nil && n > 0 {
			sample = n
		}
	}
	blocks, skipped, err := mcworld.Read(path, mcworld.Block{}, mcworld.ReadOptions{})
	if err != nil {
		// 默认导出是「网易布局」，mcworld.Read 只认标准基岩布局，会报
		// "世界里没有子区块记录"。这里退回 building.Open（两种布局都认），
		// 至少把方块总数/包围盒/种类打出来，而不是直接说读不了。
		if printViaBuilding(path, sample) {
			return
		}
		fmt.Println("读取失败:", err)
		os.Exit(1)
	}
	nameCount := map[string]int{}
	minX, minY, minZ := 1<<31-1, 1<<31-1, 1<<31-1
	maxX, maxY, maxZ := -1<<31, -1<<31, -1<<31
	for _, b := range blocks {
		nameCount[b.Name]++
		if b.X < minX {
			minX = b.X
		}
		if b.Y < minY {
			minY = b.Y
		}
		if b.Z < minZ {
			minZ = b.Z
		}
		if b.X > maxX {
			maxX = b.X
		}
		if b.Y > maxY {
			maxY = b.Y
		}
		if b.Z > maxZ {
			maxZ = b.Z
		}
	}
	fmt.Printf("方块总数 %d（跳过 %d）\n", len(blocks), skipped)
	fmt.Printf("包围盒 (%d,%d,%d) ~ (%d,%d,%d)\n", minX, minY, minZ, maxX, maxY, maxZ)
	type kv struct {
		k string
		v int
	}
	var list []kv
	for k, v := range nameCount {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
	fmt.Println("方块种类:")
	for i, e := range list {
		if i >= sample {
			fmt.Printf("  ... 共 %d 种\n", len(list))
			break
		}
		fmt.Printf("  %-32s %d\n", e.k, e.v)
	}
	fmt.Println("抽样坐标:")
	for i, b := range blocks {
		if i >= sample {
			break
		}
		fmt.Printf("  (%d,%d,%d) %s %s\n", b.X, b.Y, b.Z, b.Name, b.States)
	}
}

// printViaBuilding 用 building.Open 读（支持标准/网易两种布局），打印统计。
// 返回 false 表示这个文件 building 也读不了。
func printViaBuilding(path string, sample int) bool {
	v, err := building.Open(path)
	if err != nil {
		return false
	}
	if len(v.Index) == 0 {
		return false
	}
	fmt.Println("（标准布局读取失败，按网易布局兜底：方块统计不含世界坐标）")
	nameCount := map[string]int{}
	total := 0
	minX, minY, minZ := 1<<31-1, 1<<31-1, 1<<31-1
	maxX, maxY, maxZ := -1<<31, -1<<31, -1<<31
	type one struct {
		x, y, z int
		name    string
	}
	var samples []one
	idx := func(x, y, z int) int { return (y*v.Length+z)*v.Width + x }
	for y := 0; y < v.Height; y++ {
		for z := 0; z < v.Length; z++ {
			for x := 0; x < v.Width; x++ {
				i := idx(x, y, z)
				if i < 0 || i >= len(v.Index) {
					continue
				}
				pi := v.Index[i]
				if pi <= 0 || int(pi) >= len(v.Palette) {
					continue
				}
				name := v.Palette[pi]
				if name == "" {
					continue
				}
				total++
				nameCount[name]++
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if z < minZ {
					minZ = z
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
				if z > maxZ {
					maxZ = z
				}
				if len(samples) < sample {
					samples = append(samples, one{x, y, z, name})
				}
			}
		}
	}
	fmt.Printf("方块总数 %d（跳过 0）\n", total)
	fmt.Printf("尺寸 %dx%dx%d  包围盒 (%d,%d,%d) ~ (%d,%d,%d)\n", v.Width, v.Height, v.Length, minX, minY, minZ, maxX, maxY, maxZ)
	type kv struct {
		k string
		v int
	}
	var list []kv
	for k, n := range nameCount {
		list = append(list, kv{k, n})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
	fmt.Println("方块种类:")
	for i, e := range list {
		if i >= sample {
			fmt.Printf("  ... 共 %d 种\n", len(list))
			break
		}
		fmt.Printf("  %-32s %d\n", e.k, e.v)
	}
	fmt.Println("抽样坐标（体积内坐标）:")
	for _, b := range samples {
		fmt.Printf("  (%d,%d,%d) %s\n", b.x, b.y, b.z, b.name)
	}
	return true
}
