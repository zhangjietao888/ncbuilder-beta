// containers 列出源文件里每个容器方块实体的坐标 / 类型 / 物品件数，用于挑「多件容器」样本。
//
// 用法: containers <文件> [最少的物品件数] [最多打印几行]
package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"

	nbt "nc/internal/pbnbt"

	"nc/internal/building"
)

type row struct {
	x, y, z int
	id      string
	items   int
	names   []string
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: containers <文件> [最少件数] [最多行]")
		os.Exit(2)
	}
	minItems, limit := 2, 40
	if len(os.Args) > 2 {
		minItems, _ = strconv.Atoi(os.Args[2])
	}
	if len(os.Args) > 3 {
		limit, _ = strconv.Atoi(os.Args[3])
	}
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("打开失败:", err)
		os.Exit(1)
	}
	var rows []row
	total := 0
	for _, nb := range v.NBT {
		var m map[string]any
		if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
			continue
		}
		items, _ := m["Items"].([]any)
		if len(items) == 0 {
			continue
		}
		r := row{x: nb.X, y: nb.Y, z: nb.Z, id: fmt.Sprint(m["id"]), items: len(items)}
		for _, it := range items {
			mm, _ := it.(map[string]any)
			name, _ := mm["Name"].(string)
			cnt, _ := mm["Count"].(uint8)
			slot, _ := mm["Slot"].(uint8)
			r.names = append(r.names, fmt.Sprintf("%s x%d @%d", name, cnt, slot))
		}
		total += len(items)
		rows = append(rows, r)
	}
	fmt.Printf("有物品的容器 %d 个，物品合计 %d 件\n", len(rows), total)
	sort.Slice(rows, func(i, j int) bool { return rows[i].items > rows[j].items })
	shown := 0
	for _, r := range rows {
		if r.items < minItems {
			continue
		}
		chunk := [2]int{floorDiv(r.x, 16), floorDiv(r.z, 16)}
		fmt.Printf("  (%3d,%d,%2d) %-14s %2d 件  区块 %v  %v\n", r.x, r.y, r.z, r.id, r.items, chunk, r.names)
		shown++
		if shown >= limit {
			break
		}
	}
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}
