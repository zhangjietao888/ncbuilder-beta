package main

// missitems：列出源存档里存在、导出里缺失的容器物品（世界坐标 + 槽位 + 物品）
import (
	"fmt"
	"os"
	"sort"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
)

type it struct {
	name string
	cnt  int
	slot int
}

func itemsOf(nb building.BlockNBT) []it {
	var m map[string]any
	if len(nb.Raw) == 0 {
		return nil
	}
	if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
		return nil
	}
	list, _ := m["Items"].([]any)
	var out []it
	for _, v := range list {
		im, _ := v.(map[string]any)
		if im == nil {
			continue
		}
		name, _ := im["Name"].(string)
		cnt := 1
		switch c := im["Count"].(type) {
		case int8:
			cnt = int(c)
		case uint8:
			cnt = int(c)
		case int16:
			cnt = int(c)
		}
		slot := 0
		switch s := im["Slot"].(type) {
		case int8:
			slot = int(s)
		case uint8:
			slot = int(s)
		case int16:
			slot = int(s)
		}
		out = append(out, it{name: name, cnt: cnt, slot: slot})
	}
	return out
}

func main() {
	a, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		return
	}
	b, err := building.Open(os.Args[2])
	if err != nil {
		fmt.Println("", err)
		return
	}
	srcIdx := map[[3]int][]it{}
	for _, nb := range a.NBT {
		srcIdx[[3]int{nb.X, nb.Y, nb.Z}] = itemsOf(nb)
	}
	expIdx := map[[3]int]map[int]bool{}
	for _, nb := range b.NBT {
		m := map[int]bool{}
		for _, x := range itemsOf(nb) {
			m[x.slot] = true
		}
		expIdx[[3]int{nb.X, nb.Y, nb.Z}] = m
	}
	var keys [][3]int
	for k := range srcIdx {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][1] != keys[j][1] {
			return keys[i][1] < keys[j][1]
		}
		if keys[i][2] != keys[j][2] {
			return keys[i][2] < keys[j][2]
		}
		return keys[i][0] < keys[j][0]
	})
	total := 0
	for _, k := range keys {
		exp := expIdx[k]
		for _, x := range srcIdx[k] {
			if exp[x.slot] {
				continue
			}
			total++
			fmt.Printf("  %d %d %d  slot=%d  %s x %d\n", k[0], k[1], k[2], x.slot, x.name, x.cnt)
		}
	}
	fmt.Printf("  缺失 %d 件\n", total)
}