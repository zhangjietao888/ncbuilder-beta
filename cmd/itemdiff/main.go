package main

import (
	"fmt"
	"os"
	"sort"

	"nc/internal/building"
	"nc/internal/nbtx"
)

func items(path string) map[[3]int]int {
	v, err := building.Open(path)
	if err != nil {
		fmt.Println("", path, err)
		os.Exit(1)
	}
	m := map[[3]int]int{}
	for _, nb := range v.NBT {
		if nb.Kind != "container" || len(nb.Raw) == 0 {
			continue
		}
		dec, derr := nbtx.DecodeLittleEndian(nb.Raw)
		if derr != nil {
			continue
		}
		mm, ok := dec.(map[string]any)
		if !ok {
			continue
		}
		if list, ok := mm["Items"].([]any); ok {
			m[[3]int{nb.X, nb.Y, nb.Z}] = len(list)
		} else if list2, ok2 := mm["Items"].([]map[string]any); ok2 {
			// 我们自己导出的文件里 Items 是 []map[string]any（不是 []any），
			// 以前只认 []any，于是导出侧一律读成 0 -- 这不是导入的问题，是比对工具的锅。
			m[[3]int{nb.X, nb.Y, nb.Z}] = len(list2)
		}
	}
	return m
}

func main() {
	a := items(os.Args[1])
	b := items(os.Args[2])
	// 两个文件的相对原点可能不同（导出窗口的起点不等于建筑原点），
	// 先按「最小角对齐」把 b 平移过来，再做逐格比较。
	if len(a) > 0 && len(b) > 0 {
		amin := [3]int{1 << 30, 1 << 30, 1 << 30}
		bmin := [3]int{1 << 30, 1 << 30, 1 << 30}
		for k := range a {
			for i := 0; i < 3; i++ {
				if k[i] < amin[i] {
					amin[i] = k[i]
				}
			}
		}
		for k := range b {
			for i := 0; i < 3; i++ {
				if k[i] < bmin[i] {
					bmin[i] = k[i]
				}
			}
		}
		shift := [3]int{bmin[0] - amin[0], bmin[1] - amin[1], bmin[2] - amin[2]}
		if shift != [3]int{0, 0, 0} {
			fmt.Printf("  （自动对齐原点：导出坐标 - 源坐标 = %d %d %d）\n", shift[0], shift[1], shift[2])
			nb := map[[3]int]int{}
			for k, v := range b {
				nb[[3]int{k[0] - shift[0], k[1] - shift[1], k[2] - shift[2]}] = v
			}
			b = nb
		}
	}
	total := 0
	var keys [][3]int
	for k := range a {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][1] != keys[j][1] {
			return keys[i][1] < keys[j][1]
		}
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][2] < keys[j][2]
	})
	shown := 0
	for _, k := range keys {
		if a[k] == b[k] {
			continue
		}
		total += a[k] - b[k]
		if shown < 12 {
			fmt.Printf("  (%d,%d,%d) 源 %d 件 -> 导出 %d 件（差 %d）\n", k[0], k[1], k[2], a[k], b[k], a[k]-b[k])
			shown++
		}
	}
	fmt.Printf("\n  合计差 %d 件\n", total)
}
