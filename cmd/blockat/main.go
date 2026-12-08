package main

import (
	"fmt"
	"os"
	"strconv"

	"nc/internal/building"
)

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		os.Exit(1)
	}
	x, _ := strconv.Atoi(os.Args[2])
	y, _ := strconv.Atoi(os.Args[3])
	z, _ := strconv.Atoi(os.Args[4])
	name := "<越界>"
	if x >= 0 && x < v.Width && y >= 0 && y < v.Height && z >= 0 && z < v.Length {
		idx := v.Index[(y*v.Length+z)*v.Width+x]
		if int(idx) < len(v.Palette) {
			name = v.Palette[idx]
		}
	}
	if name == "" {
		name = "空气"
	}
	fmt.Printf("  (%d,%d,%d) = %s\n", x, y, z, name)
	for _, nb := range v.NBT {
		if nb.X == x && nb.Y == y && nb.Z == z {
			fmt.Printf("     ^ 有方块实体: kind=%s name=%s\n", nb.Kind, nb.Name)
		}
	}
}