package main

// namecount：统计源存档里「改名物品」的不同名字数量、附魔的不同组合数量。
// 目的：如果名字种类很少，就能用「结构复制」批量造，不必逐件改名。
import (
	"fmt"
	"os"
	"sort"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
)

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		return
	}
	names := map[string]int{}
	ench := map[string]int{}
	total, renamed, enchanted := 0, 0, 0
	for _, nb := range v.NBT {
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
			total++
			tag, _ := im["tag"].(map[string]any)
			if tag == nil {
				continue
			}
			if disp, ok := tag["display"].(map[string]any); ok {
				if nm, ok := disp["Name"].(string); ok && nm != "" {
					renamed++
					names[nm]++
				}
			}
			if en, ok := tag["ench"].([]any); ok && len(en) > 0 {
				enchanted++
				key := ""
				for _, e := range en {
					em, _ := e.(map[string]any)
					if em == nil {
						continue
					}
					key += fmt.Sprintf("%v:%v,", em["id"], em["lvl"])
				}
				ench[key]++
			}
		}
	}
	fmt.Printf("  物品总数 %d，其中改名 %d 件，附魔 %d 件\n", total, renamed, enchanted)
	fmt.Printf("  不同名字 %d 种，不同附魔组合 %d 种\n", len(names), len(ench))
	type kv struct {
		k string
		n int
	}
	var arr []kv
	for k, n := range names {
		arr = append(arr, kv{k, n})
	}
	sort.Slice(arr, func(i, j int) bool { return arr[i].n > arr[j].n })
	fmt.Println("  名字 TOP 12：")
	for i := 0; i < len(arr) && i < 12; i++ {
		fmt.Printf("    %-24s %d 件\n", arr[i].k, arr[i].n)
	}
	var arr2 []kv
	for k, n := range ench {
		arr2 = append(arr2, kv{k, n})
	}
	sort.Slice(arr2, func(i, j int) bool { return arr2[i].n > arr2[j].n })
	fmt.Println("  附魔组合 TOP 6：")
	for i := 0; i < len(arr2) && i < 6; i++ {
		fmt.Printf("    %-30s %d 件\n", arr2[i].k, arr2[i].n)
	}
}