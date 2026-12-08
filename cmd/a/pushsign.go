package main

import (
	"fmt"
	"strconv"
	"time"

	"nc/internal/dial"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// cmdPushSign 用「结构模板」通道推一块带文字的告示牌，然后 /structure load 摆到世界里。
//
//	pushsign <名字> <x> <y> <z> <正面文字> [背面文字]
//
// 这条路绕开点击交互：结构里直接带 block_entity_data（FrontText），
// 服务端 /structure load 时会连 NBT 一起还原 -- 已被「/structure save 你的1122 -> load 到别处」验证可行。
func (a *App) cmdPushSign(args []string) error {
	if len(args) < 5 {
		return fmt.Errorf("用法：pushsign <名字> <x> <y> <z> <正面文字> [背面文字]")
	}
	name := args[0]
	var pos [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(args[i+1])
		if err != nil {
			return fmt.Errorf("坐标要是整数：%s", args[i+1])
		}
		pos[i] = n
	}
	front := args[4]
	back := ""
	if len(args) >= 6 {
		back = args[5]
	}

	// 1x1x1 的结构：一块立式告示牌 + 方块实体数据（FrontText/BackText）
	tmpl := dial.StructTemplate{
		Size: [3]int32{1, 1, 1},
		Blocks: map[[3]int32]dial.StructBlock{
			{0, 0, 0}: {
				Name:   "minecraft:standing_sign",
				States: map[string]any{"ground_sign_direction": int32(0)},
				NBT: map[string]any{
					"id":             "Sign",
					"isMovable":      true,
					"x":              int32(pos[0]),
					"y":              int32(pos[1]),
					"z":              int32(pos[2]),
					"FrontText":      map[string]any{"Text": front},
					"BackText":       map[string]any{"Text": back},
					"isWaxed":        false,
					"IgnoreLighting": false,
				},
			},
		},
	}
	p := protocol.BlockPos{int32(pos[0]), int32(pos[1]), int32(pos[2])}
	fmt.Printf("  推送结构 %s（1x1x1 告示牌，正=%q）...\n", name, front)
	if err := a.conn.PushStructure(name, p, tmpl); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)

	cmd := fmt.Sprintf("structure load %s %d %d %d", name, pos[0], pos[1], pos[2])
	fmt.Printf("  /%s\n", cmd)
	if _, ok, _, _ := a.conn.SendCommandResult(cmd, dial.CmdTimeout()); !ok {
		fmt.Println("  （命令没回执，但可能已执行，用游戏内或导出验证）")
	}
	return nil
}
