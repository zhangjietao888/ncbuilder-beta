package main

import (
	"fmt"
	"os"

	nbt "nc/internal/pbnbt"

	"nc/internal/building"
)

func main() {
	v, _ := building.Open(os.Args[1])
	want := map[string]bool{"BrewingStand": true, "Crafter": true, "Dispenser": true, "Hopper": true, "Dropper": true}
	shown := map[string]int{}
	for _, nb := range v.NBT {
		var m map[string]any
		if nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian) != nil {
			continue
		}
		id := fmt.Sprint(m["id"])
		if !want[id] {
			continue
		}
		items, _ := m["Items"].([]any)
		if len(items) == 0 || shown[id] >= 2 {
			continue
		}
		shown[id]++
		fmt.Printf("%s (%d,%d,%d) %d 件: ", id, nb.X, nb.Y, nb.Z, len(items))
		for _, it := range items {
			mm, _ := it.(map[string]any)
			fmt.Printf("[%v %v x%v]", mm["Slot"], mm["Name"], mm["Count"])
		}
		fmt.Println()
	}
}
