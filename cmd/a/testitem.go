package main

// testitem：验证「容器方块实体 NBT」能否写入带 NBT 的物品（改名 / 附魔）。
//
// 背景：命令通道的 4 种 item NBT 语法全被这服拒（只有不带 NBT 的成功）。
// 但容器是方块实体，可以走 BlockActorData（和命令方块同一条通道，已验证能写 NBT）。
// 这里就把一个 chest 的 Items 直接塞进 BlockActorData 发出去，再导出看物品名/附魔有没有留住。

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/dial"
)

func (a *App) cmdTestItem(args []string) error {
	if len(args) < 3 {
		fmt.Println("  用法: testitem <x> <y> <z> [显示名]")
		return nil
	}
	x, _ := strconv.Atoi(args[0])
	y, _ := strconv.Atoi(args[1])
	z, _ := strconv.Atoi(args[2])
	name := "测试名A"
	if len(args) > 3 {
		name = args[3]
	}

	// 先把箱子摆上（AI 命令通道）
	cmd := fmt.Sprintf("/setblock %d %d %d minecraft:chest", x, y, z)
	if err := a.conn.SendAICommandRaw(cmd); err != nil {
		fmt.Println("  发 setblock 失败:", err)
	}
	time.Sleep(700 * time.Millisecond)

	// 构造 chest 的方块实体 NBT：Items 里放一把带改名 + 附魔的钻石剑
	//
	//  2026-12-03 实测：导出 hexdump 显示物品被存成 tag:{tag:{Damage:0}} -- 双层嵌套。
	// 说明我们自己写入时多包了一层 "tag"。这里做成两种模式做对照：
	//   NC_ITEM_MODE=tag（默认，display/ench 放在 tag 里）
	//   NC_ITEM_MODE=direct（display/ench 直接挂在物品上，不再包 tag）
	mode := os.Getenv("NC_ITEM_MODE")
	mkItem := func(name string, slot byte, named bool) map[string]any {
		it := map[string]any{
			"Name":   name,
			"Count":  byte(1),
			"Damage": int16(0),
			"Slot":   slot,
		}
		if named {
			inner := map[string]any{
				"display": map[string]any{"Name": name},
				"ench": []any{
					map[string]any{"id": int16(9), "lvl": int16(5)},
				},
			}
			if mode == "direct" {
				for k, v := range inner {
					it[k] = v
				}
			} else {
				it["tag"] = inner
			}
		}
		return it
	}
	items := []any{
		mkItem("minecraft:diamond_sword", 0, true),
		mkItem("minecraft:blaze_powder", 1, false),
	}
	m := map[string]any{
		"id":         "Chest",
		"isMovable":  byte(1),
		"x":          int32(x),
		"y":          int32(y),
		"z":          int32(z),
		"Findable":   byte(0),
		"Items":      items,
		"CloseCount": int32(0),
	}
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("编码容器 NBT 失败: %w", err)
	}
	_ = raw // Raw 也编好了，但下面直接用 map 发，排除我们自己的重组逻辑
	if err := a.conn.SendRawBlockActorData(x, y, z, m); err != nil {
		return fmt.Errorf("SendRawBlockActorData 失败: %w", err)
	}
	fmt.Printf("  已发容器 BlockActorData (%d,%d,%d)，物品名=%q + 锋利5\n", x, y, z, name)
	time.Sleep(1500 * time.Millisecond)

	found := false
	for _, e := range dial.ActorCacheSnapshot() {
		if e.X == x && e.Y == y && e.Z == z {
			found = true
			fmt.Printf("  <- 服务端回声 raw=%d 字节\n", len(e.Raw))
		}
	}
	if !found {
		fmt.Println("  （缓存里没有该位置的回声，以导出结果为准）")
	}
	return nil
}
