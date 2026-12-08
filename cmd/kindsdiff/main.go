package main

import (
	"fmt"
	"os"
	"sort"

	"nc/internal/building"
	"nc/internal/nbtx"
)

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		os.Exit(1)
	}
	w := func(path string) map[[3]int]int {
		vv, _ := building.Open(path)
		out := map[[3]int]int{}
		for _, nb := range vv.NBT {
			if nb.Kind != "container" || len(nb.Raw) == 0 {
				continue
			}
			dec, derr := nbtx.DecodeLittleEndian(nb.Raw)
			if derr != nil {
				continue
			}
			m, _ := dec.(map[string]any)
			if l, ok := m["Items"].([]any); ok {
				out[[3]int{nb.X, nb.Y, nb.Z}] = len(l)
			}
		}
		return out
	}
	a := w(os.Args[1])
	b := w(os.Args[2])
	kinds := map[string]int{}
	for _, nb := range v.NBT {
		if nb.Kind != "container" {
			continue
		}
		k := [3]int{nb.X, nb.Y, nb.Z}
		if a[k] != b[k] {
			name := nb.Name
			if i := len(name); i > 0 {
				for j := 0; j < len(name); j++ {
					if name[j] == '[' {
						name = name[:j]
						break
					}
				}
			}
			kinds[name]++
		}
	}
	var list []string
	for k := range kinds {
		list = append(list, k)
	}
	sort.Strings(list)
	for _, k := range list {
		fmt.Printf("  %-40s %d 个容器\n", k, kinds[k])
	}
}