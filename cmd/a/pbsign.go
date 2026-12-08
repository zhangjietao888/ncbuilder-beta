package main

// pbsign：完整复刻 PhoenixBuilder 的「告示牌写入」流程
// （PhoenixRevival-PC/src/fastbuilder/bdump/nbt_assigner/place_sign.go）。
//
// PB 注释原文：
//   我们会在告示牌的 (~1, ~, ~) 处生成一个玻璃，
//   然后点击这个玻璃并指定点击的面是 4 以将手中的告示牌放上去。
//   这样，我们就可以取得反作弊的认同，然后我们就可以向告示牌注入 NBT 数据了。
//
// 之所以必须这样：凭空发 BlockActorData 时服务端会把 Text 清空（我们已实测
// FrontText 结构建出来了、Text 为空）。必须先用「手持告示牌 + 点击垫底方块」
// 亲手放下告示牌，取得反作弊信任，再发 NBT 才被接受。
//
// 用法：pbsign <x> <y> <z> <文字>

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"nc/internal/blockmap"
	"nc/internal/dial"
)

func (a *App) cmdPBSign(args []string) error {
	if len(args) < 4 {
		fmt.Println("  用法: pbsign <x> <y> <z> <文字>")
		return nil
	}
	x, _ := strconv.Atoi(args[0])
	y, _ := strconv.Atoi(args[1])
	z, _ := strconv.Atoi(args[2])
	text := strings.Join(args[3:], " ")

	ai := func(cmd string) {
		if err := a.conn.SendAICommandRaw(cmd); err != nil {
			fmt.Printf("  %s -> %v\n", cmd, err)
		}
		time.Sleep(400 * time.Millisecond)
	}

	// (1) tp 到目标位置并同步本地坐标（PB 也是先 tp）
	ai(fmt.Sprintf("/tp @s %d %d %d", x, y, z))
	a.conn.SetPosition(float64(x), float64(y), float64(z))
	time.Sleep(700 * time.Millisecond)

	// (2) 清空目标格（PB：原本是告示牌的话 NBT 注入会失败）
	ai(fmt.Sprintf("/setblock %d %d %d air", x, y, z))

	// (3) 手上拿告示牌 + 选中 0 号槽
	ai("/replaceitem entity @s slot.hotbar 0 oak_sign")
	if err := a.conn.PBSelectHotbar(0); err != nil {
		fmt.Println("  选中快捷栏失败:", err)
	}
	time.Sleep(400 * time.Millisecond)

	// (4) 在 (x+1, y, z) 放垫底方块 emerald_block（PB 的 PlaceBlockBase）
	ai(fmt.Sprintf("/setblock %d %d %d minecraft:emerald_block", x+1, y, z))

	// (5) 点击垫底方块的 face=4，把手里的告示牌"亲手"放到 (x,y,z)
	rtid, ok := blockmap.NEMCRuntimeID("minecraft:emerald_block")
	if !ok {
		fmt.Println("  查不到 emerald_block 的运行时 ID，用 0")
	}
	if err := a.conn.PBPlaceBlock(protocol.BlockPos{int32(x + 1), int32(y), int32(z)}, 4, 0, rtid); err != nil {
		return fmt.Errorf("PBPlaceBlock 失败: %w", err)
	}
	fmt.Printf("  已点击垫底方块 (face=4) 放置告示牌，rtid=%d\n", rtid)
	time.Sleep(800 * time.Millisecond)

	// (6) 覆写成正确的告示牌种类（PB：覆写不会导致 NBT 注入失败）
	if os.Getenv("NC_PBS_FAST") != "" {
		if err := a.conn.SendAICommandRaw(fmt.Sprintf("/setblock %d %d %d minecraft:standing_sign", x, y, z)); err != nil {
			fmt.Println("  setblock 覆写失败:", err)
		}
	} else {
		ai(fmt.Sprintf("/setblock %d %d %d minecraft:standing_sign", x, y, z))
	}

	// (7) 现在才发 BlockActorData
	var m map[string]any
	if os.Getenv("NC_SIGN_OLD") != "" {
		// 旧格式（1.18 及更早）：单字段 Text，没有 FrontText 复合结构。
		// 出这个开关的原因：这服前端版本是 1.18.30 时代的引擎，
		// 可能只认旧字段，而我们把文字写在 FrontText 里就被当成未知字段清掉了。
		m = map[string]any{
			"id":            "Sign",
			"x":             int32(x),
			"y":             int32(y),
			"z":             int32(z),
			"Text":          text,
			"SignTextColor": int32(-1),
			"isMovable":     byte(1),
		}
		fmt.Println("  （使用旧格式 Text 字段）")
	} else {
		m = dial.BuildSignNBTMap(int32(x), int32(y), int32(z), text, "")
	}
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("编码告示牌 NBT 失败: %w", err)
	}
	_ = raw
	// 实验：把 TextOwner 设成机器人自己的名字，并去掉 LockedForEditingBy。
	// 依据：真实玩家写的告示牌里 TextOwner 是玩家名（抓包见过 "38bcf52ef" 这种短 id），
	// 而服务端很可能是按 TextOwner 判断"这条 NBT 是不是作者自己写的"。
	// 关键实验：把 FilteredText 也填成正文。
	// 依据：网易服务端的聊天/告示牌过滤链会把 Text 替换为 FilteredText，
	// 而我们一直把 FilteredText 留空 -- 于是服务端"过滤"后文字就成了空串。
	// 这能同时解释：FrontText 结构建出来了、Text 却是空。
	// 关键判别实验：只改「非文本字段」--
	// SignTextColor 设成一个独特值（默认 -1 即黑色）。
	// 如果导出后颜色保住了而 Text 仍为空 -> 「文本被过滤」，其余字段照收；
	// 如果颜色也没了 -> 「整条 NBT 被丢」。
	if cv := os.Getenv("NC_SIGN_COLOR"); cv != "" {
		var c int64
		fmt.Sscanf(cv, "%d", &c)
		for _, side := range []string{"FrontText", "BackText"} {
			if sm, ok := m[side].(map[string]any); ok {
				sm["SignTextColor"] = int32(c)
			}
		}
		fmt.Printf("  （SignTextColor 设为 %d）\n", c)
	}
	if os.Getenv("NC_SIGN_FILTERED") != "" {
		for _, side := range []string{"FrontText", "BackText"} {
			if sm, ok := m[side].(map[string]any); ok {
				sm["FilteredText"] = text
			}
		}
		fmt.Println("  （FilteredText 已填成正文）")
	}
	if os.Getenv("NC_SIGN_OWNER2") != "" {
		for _, side := range []string{"FrontText", "BackText"} {
			if sm, ok := m[side].(map[string]any); ok {
				sm["TextOwner"] = "示例机器人"
			}
		}
		delete(m, "LockedForEditingBy")
		b, _ := nbt.MarshalEncoding(m, nbt.LittleEndian)
		fmt.Printf("  （TextOwner=示例机器人，已去掉 LockedForEditingBy，重编码 %d 字节）\n", len(b))
	}
	if err := a.conn.SendRawBlockActorData(x, y, z, m); err != nil {
		return fmt.Errorf("发 BlockActorData 失败: %w", err)
	}
	fmt.Printf("  已发 BlockActorData，文字=%q\n", text)
	// (8) PB 收尾：立刻备份该格再恢复（place_sign.go 的 BackupStructure/RevertStructure）。
	// 结构备份/恢复走的是服务端自己的方块复制通道，而我们已经证实
	// /structure save + /structure load 能把告示牌文字完整搬运，所以这一步有可能把 NBT 保住。
	if os.Getenv("NC_PBS_NO_STRUCT") == "" {
		name := fmt.Sprintf("ncpb%d%d%d", x, y, z)
		ai(fmt.Sprintf("/structure save %s %d %d %d %d %d %d", name, x, y, z, x, y, z))
		time.Sleep(600 * time.Millisecond)
		ai(fmt.Sprintf("/structure load %s %d %d %d", name, x, y, z))
		fmt.Println("  已做 structure save + load 收尾")
		time.Sleep(600 * time.Millisecond)
	}
	wait := 1200 * time.Millisecond
	if os.Getenv("NC_PBS_FAST") != "" {
		wait = 100 * time.Millisecond
	}
	time.Sleep(wait)

	found := false
	for _, e := range dial.ActorCacheSnapshot() {
		if e.X == x && e.Y == y && e.Z == z {
			found = true
			front, back := dial.SignTextOf(e.Raw)
			fmt.Printf("  <- 服务端回声: FrontText=%q BackText=%q raw=%d 字节\n", front, back, len(e.Raw))
		}
	}
	if !found {
		fmt.Printf("  （缓存里没有该位置回声，以导出为准；共缓存 %d 条）\n", dial.ActorCacheLen())
	}
	return nil
}
