package main

import (
	"fmt"
	"os"

	"nc/internal/building"
	"nc/internal/dial"
)

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		os.Exit(1)
	}
	n, items := 0, 0
	shown := 0
	for _, nb := range v.NBT {
		if nb.Kind != "container" {
			continue
		}
		list := dial.ContainerItemsOf(nb)
		if len(list) == 0 {
			continue
		}
		n++
		items += len(list)
		if shown < 5 && nb.X == 17 && nb.Z == 10 {
			fmt.Printf("  (%d,%d,%d) %d 件\n", nb.X, nb.Y, nb.Z, len(list))
			shown++
		}
	}
	fmt.Printf("  容器 %d 个，物品合计 %d 件\n", n, items)
}