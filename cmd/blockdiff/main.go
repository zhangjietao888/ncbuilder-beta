// blockdiff 对比两个 .mcworld 的方块，打印「源有、导出没有/不一样」的坐标
package main

import (
	"fmt"
	"os"

	"nc/internal/building"
)

func load(path string) (map[[3]int]string, int) {
	v, err := building.Open(path)
	if err != nil {
		fmt.Println("", path, err)
		os.Exit(1)
	}
	m := make(map[[3]int]string, len(v.Index))
	n := 0
	for y := 0; y < v.Height; y++ {
		for z := 0; z < v.Length; z++ {
			for x := 0; x < v.Width; x++ {
				idx := v.Index[(y*v.Length+z)*v.Width+x]
				if int(idx) < 0 || int(idx) >= len(v.Palette) {
					continue
				}
				name := v.Palette[idx]
				if name == "" {
					continue
				}
				m[[3]int{x, y, z}] = name
				n++
			}
		}
	}
	return m, n
}

func main() {
	if len(os.Args) < 3 {
		fmt.Println("用法: blockdiff <源.mcworld> <导出.mcworld>")
		os.Exit(2)
	}
	a, na := load(os.Args[1])
	b, nb := load(os.Args[2])
	fmt.Printf("  源 %d 个方块，导出 %d 个\n", na, nb)

	missing := 0
	changed := 0
	shown := 0
	// 先把「缺失」全部打出来（它们才是真正的问题），再抽样打印「不同」
	for k, v := range a {
		if _, ok := b[k]; !ok {
			fmt.Printf("  缺  (%d,%d,%d) 源=%s\n", k[0], k[1], k[2], v)
		}
	}
	for k, v := range a {
		got, ok := b[k]
		if !ok {
			missing++
			if shown < 25 {
				fmt.Printf("  缺  (%d,%d,%d) 源=%s\n", k[0], k[1], k[2], v)
				shown++
			}
			continue
		}
		if got != v {
			changed++
			if shown < 25 {
				fmt.Printf("  变  (%d,%d,%d) 源=%s 导出=%s\n", k[0], k[1], k[2], v, got)
				shown++
			}
		}
	}
	extra := 0
	for k, v := range b {
		if _, ok := a[k]; !ok {
			extra++
			if shown < 25 {
				fmt.Printf("  多  (%d,%d,%d) 导出=%s\n", k[0], k[1], k[2], v)
				shown++
			}
		}
	}
	fmt.Printf("\n  缺失 %d，不同 %d，多出 %d\n", missing, changed, extra)
}
