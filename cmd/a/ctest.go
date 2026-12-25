package main

// ctest：独立测试「正规链路」给容器物品改名/附魔（不导入文件）。
//
//	ctest <x> <y> <z>   在该处放一个箱子并写入几件带改名/附魔的物品
//
// 用到的链路：give -> /enchant（附魔）-> 铁砧窗口 ItemStackRequest 改名 ->
// 开箱子 -> ItemStackRequest Place -> ContainerClose。
// 结果用新会话 export 那块区域来核对。

import (
	"fmt"
	"strconv"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"nc/internal/dial"
)

func (a *App) cmdCTest(args []string) error {
	if len(args) < 3 {
		return fmt.Errorf("用法：ctest <x> <y> <z>")
	}
	x, err1 := strconv.Atoi(args[0])
	y, err2 := strconv.Atoi(args[1])
	z, err3 := strconv.Atoi(args[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return fmt.Errorf("坐标必须是整数")
	}
	fmt.Printf("  [ctest] 箱子放 (%d,%d,%d)...\n", x, y, z)
	// 站到箱子上方，保证 chunk 加载 & 点击可达
	_ = a.conn.SendCommand(fmt.Sprintf("tp %d %d %d", x, y+1, z))
	a.conn.SetPosition(float64(x), float64(y+1), float64(z))
	// 给个支撑 + 放箱子（setblock 的方块名不带 minecraft: 前缀）
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d stone", x, y-1, z))
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d chest", x, y, z))
	// 同时在旁边放一个真实铁砧（只是给用户看/对照；改名用的是 openAnvil 在 +30 格搭的临时铁砧）
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d stone", x+2, y-1, z))
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d anvil", x+2, y, z))
	time.Sleep(700 * time.Millisecond)

	items := []dial.ContainerItem{
		// 改名 + 附魔（钻石剑：火焰附加 II）
		{Name: "minecraft:diamond_sword", Count: 1, Slot: 0, CustomName: "§6烈焰测试之剑", Enchants: map[string]int{"fire_aspect": 2}},
		// 只附魔（钻石镐：效率 V + 耐久 III）
		{Name: "minecraft:diamond_pickaxe", Count: 1, Slot: 1, Enchants: map[string]int{"efficiency": 5, "unbreaking": 3}},
		// 只改名（钻石胸甲）
		{Name: "minecraft:diamond_chestplate", Count: 1, Slot: 2, CustomName: "§b改名测试之甲"},
		// 改名 + 数量 3（苹果）
		{Name: "minecraft:apple", Count: 3, Slot: 3, CustomName: "§a改名测试苹果"},
		// 对照组：普通钻石剑（不改名不附魔）
		{Name: "minecraft:diamond_sword", Count: 1, Slot: 4},
	}
	pos := protocol.BlockPos{int32(x), int32(y), int32(z)}
	if err := a.conn.FillContainer(pos, "minecraft:chest", items); err != nil {
		fmt.Printf("  [ctest] FillContainer 失败: %v\n", err)
		return err
	}
	fmt.Println("  [ctest] FillContainer 返回 nil（详情看 NC_LOG_NET 日志）")
	return nil
}
