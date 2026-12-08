package main

import (
	"fmt"
	"strconv"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// cmdSignPB 用 PB 的姿势写一块告示牌（测试单块用）。
//
//	signpb <x> <y> <z> <正面文字> [背面文字] [方块名]
func (a *App) cmdSignPB(args []string) error {
	if len(args) < 4 {
		return fmt.Errorf("用法：signpb <x> <y> <z> <正面文字> [背面文字] [方块名]")
	}
	var v [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(args[i])
		if err != nil {
			return fmt.Errorf("坐标要是整数：%s", args[i])
		}
		v[i] = n
	}
	front := args[3]
	back := ""
	block := `minecraft:oak_sign`
	if len(args) >= 5 {
		back = args[4]
	}
	if len(args) >= 6 {
		block = args[5]
	}

	nbt := map[string]any{
		"id":        "Sign",
		"isMovable": true,
		"FrontText": map[string]any{"Text": front},
		"BackText":  map[string]any{"Text": back},
	}
	pos := protocol.BlockPos{int32(v[0]), int32(v[1]), int32(v[2])}
	fmt.Printf("  写入告示牌 (%d,%d,%d) 正=%q 背=%q\n", v[0], v[1], v[2], front, back)
	if err := a.conn.WriteSignPB(pos, nbt, block); err != nil {
		return err
	}
	fmt.Println("  已按 PB 姿势写完（用 export 回读验证）")
	return nil
}
