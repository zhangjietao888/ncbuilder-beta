package main

import (
	"flag"
	"fmt"

	"nc/internal/building"
)

func main() {
	file := flag.String("file", "", "建筑文件")
	stat := flag.Bool("stat", false, "只统计不导入（非空气方块数）")
	w := flag.Int("w", 0, "只取一块：宽")
	h := flag.Int("h", 0, "只取一块：高")
	l := flag.Int("l", 0, "只取一块：长")
	flag.Parse()

	if *file == "" {
		fmt.Println("用法: scheminfo -file <文件> [-stat] [-w 64 -h 32 -l 64]")
		return
	}

	var (
		v   *building.Volume
		err error
	)
	switch {
	case *w > 0 && *h > 0 && *l > 0:
		v, err = building.OpenRegion(*file, building.Region{W: *w, H: *h, L: *l})
	case *stat:
		v, err = building.OpenStat(*file)
	default:
		v, err = building.Open(*file)
	}
	if err != nil {
		fmt.Println("", err)
		return
	}
	fmt.Println("", v.Describe())
	if *stat && v.StatTotal > 0 {
		fmt.Printf("  非空气方块 %d 个 / 总体积 %d 格（%.2f%%）\n",
			v.StatBlocks, v.StatTotal, float64(v.StatBlocks)/float64(v.StatTotal)*100)
	}
}
