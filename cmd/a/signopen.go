package main

// signopen（按操作者指定姿势）：
//   1. /setblock <x> <y> <z> minecraft:standing_sign   -- 只用命令放
//   2. /tp @s <x> <y-1> <z>                            -- 站到告示牌**正下方**一格
//   3. 之后不再有任何传送
//   4. 空手 -> 点击告示牌（优先点底面 face=0，因为机器人在它正下方）-> 等 OpenSign
//   5. 拿到编辑会话后写 BlockActorData
//
// 用法：signopen <x> <y> <z> [文字]

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"nc/internal/blockmap"
	"nc/internal/dial"
)

func (a *App) cmdSignOpen(args []string) error {
	if len(args) < 3 {
		fmt.Println("  用法: signopen <x> <y> <z> [文字]")
		return nil
	}
	x, _ := strconv.Atoi(args[0])
	y, _ := strconv.Atoi(args[1])
	z, _ := strconv.Atoi(args[2])
	text := ""
	if len(args) > 3 {
		text = strings.Join(args[3:], " ")
	}
	pos := protocol.BlockPos{int32(x), int32(y), int32(z)}

	ai := func(cmd string) {
		if err := a.conn.SendAICommandRaw(cmd); err != nil {
			fmt.Printf("  %s -> %v\n", cmd, err)
		}
		time.Sleep(400 * time.Millisecond)
	}

	// (1) 放告示牌
	ai(fmt.Sprintf("/setblock %d %d %d minecraft:standing_sign", x, y, z))

	// (2) 站到正下方一格（只此一次传送）
	ai(fmt.Sprintf("/tp @s %d %d %d", x, y-1, z))
	time.Sleep(600 * time.Millisecond)

	// (3) 空手
	if err := a.conn.ClearHandPub(); err != nil {
		fmt.Println("  清空手持失败:", err)
	}
	time.Sleep(250 * time.Millisecond)

	// (4) 点击告示牌：机器人在正下方，先点底面 face=0，再依次试其它面
	rtid, okID := blockmap.NEMCRuntimeID("minecraft:standing_sign")
	fmt.Printf("  standing_sign rtid=%d（查到=%v），机器人站在 (%d,%d,%d)\n", rtid, okID, x, y-1, z)

	got := false
	for _, face := range []int32{0, 1, 4, 5, 2, 3} {
		if err := a.conn.OpenSignAt(pos, face, rtid); err != nil {
			fmt.Printf("  点击(face=%d)失败: %v\n", face, err)
			return nil
		}
		front, ok := a.conn.WaitSignOpenPub(pos, 1200*time.Millisecond)
		if ok {
			fmt.Printf("  face=%d 收到 OpenSign（front=%v）\n", face, front)
			got = true
			break
		}
	}
	if !got {
		fmt.Println("  六个面都试过，没有 OpenSign")
	}

	// (5) 写文本
	if text != "" {
		m := dial.BuildSignNBTMap(int32(x), int32(y), int32(z), text, "")
		if err := a.conn.SendRawBlockActorData(x, y, z, m); err != nil {
			return fmt.Errorf("发 BlockActorData 失败: %w", err)
		}
		fmt.Printf("  已发文字=%q\n", text)
		time.Sleep(800 * time.Millisecond)
	}
	return nil
}
