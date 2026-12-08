package main

// standchk：统计源存档里酿造台的物品槽位分布，确认「导出缺失的 24 件」是否就是燃料槽
import (
	"fmt"
	"os"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
)

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		return
	}
	stands, items := 0, 0
	slotCount := map[int]int{}
	for _, nb := range v.NBT {
		if !strings.Contains(nb.Name, "brewing_stand") {
			continue
		}
		stands++
		if len(nb.Raw) == 0 {
			continue
		}
		var m map[string]any
		if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
			continue
		}
		list, _ := m["Items"].([]any)
		for _, it := range list {
			im, _ := it.(map[string]any)
			if im == nil {
				continue
			}
			items++
			if s, ok := im["Slot"].(int8); ok {
				slotCount[int(s)]++
			} else if s2, ok := im["Slot"].(uint8); ok {
				slotCount[int(s2)]++
			}
		}
	}
	fmt.Printf("  酿造台 %d 个，物品 %d 件\n", stands, items)
	fmt.Printf("  槽位分布: %v\n", slotCount)
}