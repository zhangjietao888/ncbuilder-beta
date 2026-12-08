package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"nc/internal/building"
)

func count(path string) map[string]int {
	v, err := building.Open(path)
	if err != nil {
		fmt.Println("", path, err)
		os.Exit(1)
	}
	m := map[string]int{}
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
				if i := strings.Index(name, "["); i > 0 {
					name = name[:i]
				}
				m[name]++
			}
		}
	}
	return m
}

func main() {
	a := count(os.Args[1])
	b := count(os.Args[2])
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var list []string
	for k := range keys {
		list = append(list, k)
	}
	sort.Strings(list)
	fmt.Println("  方块种类差异：")
	for _, k := range list {
		if a[k] != b[k] {
			fmt.Printf("    %-42s 源 %5d  导出 %5d  (%+d)\n", k, a[k], b[k], b[k]-a[k])
		}
	}
}