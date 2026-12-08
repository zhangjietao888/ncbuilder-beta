// signvar：系统化试 BlockActorData 的各种形状
//
// 背景：服务端对 BlockActorData 的反应是「掐连接」而不是「清洗文本」。
// 但 prism 是点击成功之后才发这一包，理论上进了编辑会话就该被接受。
// 这里把形状拆成若干变体逐个试，看哪个能活下来。
//
// 用法：signvar <x> <y> <z> <文字> <变体号>
//
//	变体 0  极简：{"FrontText":{"Text":"x"}}
//	变体 1  完整新格式：FrontText 带 Text/FilteredText/SignTextColor/IgnoreLighting/
//	         PersistFormatting/TextOwner/HideGlowOutline + BackText + IsWaxed
//	变体 2  旧格式：{"Text":"x","SignTextColor":-16777216,"IgnoreLighting":0}
//	变体 3  极简 + IsWaxed=1
//	变体 4  只有 Text（FrontText 下只有 Text，不加其它）
//	变体 5  极简 + 带 x/y/z（对齐服务端自己下发的形状）
//	变体 6  完整新格式但 LockedForEditingBy 用 int64 1
//	变体 7  完整新格式但去掉 FilteredText
package main

import (
	"fmt"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// buildSignVariant 按变体号造 NBT
func buildSignVariant(variant int, text string, x, y, z int32) map[string]any {
	side := func(withFiltered, withOwner bool) map[string]any {
		m := map[string]any{
			"Text":              text,
			"SignTextColor":     int32(-16777216),
			"IgnoreLighting":    byte(0),
			"PersistFormatting": byte(1),
			"HideGlowOutline":   byte(0),
		}
		if withFiltered {
			m["FilteredText"] = ""
		}
		if withOwner {
			m["TextOwner"] = ""
		}
		return m
	}
	emptySide := func() map[string]any {
		return map[string]any{
			"Text":              "",
			"FilteredText":      "",
			"SignTextColor":     int32(-16777216),
			"IgnoreLighting":    byte(0),
			"PersistFormatting": byte(1),
			"TextOwner":         "",
			"HideGlowOutline":   byte(0),
		}
	}
	switch variant {
	case 0:
		return map[string]any{"FrontText": map[string]any{"Text": text}}
	case 1:
		return map[string]any{
			"FrontText": side(true, true),
			"BackText":  emptySide(),
			"IsWaxed":   byte(0),
		}
	case 2:
		return map[string]any{
			"Text":           text,
			"SignTextColor":  int32(-16777216),
			"IgnoreLighting": byte(0),
		}
	case 3:
		return map[string]any{
			"FrontText": map[string]any{"Text": text},
			"IsWaxed":   byte(1),
		}
	case 4:
		return map[string]any{"FrontText": map[string]any{"Text": text}}
	case 5:
		return map[string]any{
			"FrontText": map[string]any{"Text": text},
			"x":         x,
			"y":         y,
			"z":         z,
			"id":        "Sign",
		}
	case 6:
		m := map[string]any{
			"FrontText":          side(true, true),
			"BackText":           emptySide(),
			"IsWaxed":            byte(0),
			"LockedForEditingBy": int64(1),
		}
		return m
	case 7:
		return map[string]any{
			"FrontText": side(false, true),
			"BackText":  emptySide(),
			"IsWaxed":   byte(0),
		}
	}
	return map[string]any{"FrontText": map[string]any{"Text": text}}
}

// cmdSignVar 用法：signvar <x> <y> <z> <文字> <变体号>
func (a *App) cmdSignVar(args []string) {
	if a.conn == nil || a.conn.Dead() {
		fmt.Println("  还没连上服务器")
		return
	}
	if len(args) < 5 {
		fmt.Println("  用法：signvar <x> <y> <z> <文字> <变体号 0-7>")
		return
	}
	var x, y, z, variant int
	fmt.Sscanf(args[0], "%d", &x)
	fmt.Sscanf(args[1], "%d", &y)
	fmt.Sscanf(args[2], "%d", &z)
	fmt.Sscanf(args[4], "%d", &variant)
	text := args[3]
	pos := protocol.BlockPos{int32(x), int32(y), int32(z)}

	nbtMap := buildSignVariant(variant, text, int32(x), int32(y), int32(z))
	fmt.Printf("  发变体 %d 到 (%d,%d,%d)，字段 %d 个\n", variant, x, y, z, len(nbtMap))
	for k, v := range nbtMap {
		fmt.Printf("    %-20s %v\n", k, v)
	}
	if err := a.conn.WritePacket(&packet.BlockActorData{
		Position: pos,
		NBTData:  nbtMap,
	}); err != nil {
		fmt.Printf("  发送失败：%v\n", err)
		return
	}
	time.Sleep(1500 * time.Millisecond)
	if a.conn.Dead() {
		fmt.Println("  发完连接断了（这个形状被拒）")
		return
	}
	fmt.Println("  发完连接还活着")
}
