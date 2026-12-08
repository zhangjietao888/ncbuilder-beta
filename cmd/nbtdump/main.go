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
	for _, nb := range v.NBT {
		fmt.Printf("  (%d,%d,%d) kind=%s name=%s raw=%d 字节\n", nb.X, nb.Y, nb.Z, nb.Kind, nb.Name, len(nb.Raw))
		if len(nb.Raw) == 0 {
			continue
		}
		dec, derr := nbtx.DecodeLittleEndian(nb.Raw)
		if derr != nil {
			fmt.Printf("      NBT 解析失败: %v\n", derr)
			continue
		}
		m, ok := dec.(map[string]any)
		if !ok {
			fmt.Printf("      不是 compound\n")
			continue
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Printf("      字段: %v\n", keys)
		if it, ok := m["Items"]; ok {
			fmt.Printf("      Items = %v\n", it)
		}
	}
}