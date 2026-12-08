// signprism：复刻 flowers-for-machines 的告示牌写入流程
// （见 nbt_assigner/nbt_block/sign.go，开源库，prism 工具箱用的就是它）
//
// 和我们以前的 PB 方案有三点不同：
//
//	(1) 辅助方块是「告示牌自己」（cherry_wall_sign），不是石头/绿宝石垫块
//	(2) 用 setblock 直接放辅助告示牌，不靠「手上拿告示牌亲手放」
//	(3) BlockActorData 只写 {"FrontText":{"Text":"..."}}，
//	   不写 SignTextColor / PersistFormatting / TextOwner / LockedForEditingBy
//
//	最后再把辅助告示牌覆写成目标方块。
package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// cmdSignPrism 用法：signprism <x> <y> <z> <文字> [目标方块名]
func (a *App) cmdSignPrism(args []string) {
	if a.conn == nil || a.conn.Dead() {
		fmt.Println("  还没连上服务器")
		return
	}
	if len(args) < 4 {
		fmt.Println("  用法：signprism <x> <y> <z> <文字> [目标方块名]")
		return
	}
	var x, y, z int
	fmt.Sscanf(args[0], "%d", &x)
	fmt.Sscanf(args[1], "%d", &y)
	fmt.Sscanf(args[2], "%d", &z)
	text := args[3]
	target := "minecraft:birch_standing_sign"
	if len(args) >= 5 {
		target = args[4]
		if !strings.Contains(target, ":") {
			target = "minecraft:" + target
		}
	}
	pos := protocol.BlockPos{int32(x), int32(y), int32(z)}
	const helper = "minecraft:cherry_wall_sign"
	const helperStates = `["minecraft:facing_direction"=4]`

	fmt.Printf("  (1) 清空 (%d,%d,%d)\n", x, y, z)
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d air", x, y, z))
	time.Sleep(400 * time.Millisecond)

	fmt.Printf("  (2) 放辅助告示牌 %s\n", helper)
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d %s %s", x, y, z, helper, helperStates))
	time.Sleep(700 * time.Millisecond)

	fmt.Println("  (3) 点击辅助告示牌（用 NC_CLICK_NAME 跳过抓取）")
	os.Setenv("NC_CLICK_NAME", helper)
	os.Setenv("NC_CLICK_STATES", helperStates)
	err := a.conn.ClickBlock(pos, 4)
	os.Unsetenv("NC_CLICK_NAME")
	os.Unsetenv("NC_CLICK_STATES")
	if err != nil {
		fmt.Printf("  点击失败：%v\n", err)
		return
	}
	time.Sleep(900 * time.Millisecond)

	fmt.Println("  (4) 发极简 BlockActorData（只写 FrontText.Text）")
	nbtMap := map[string]any{
		"FrontText": map[string]any{"Text": text},
	}
	if err := a.conn.WritePacket(&packet.BlockActorData{
		Position: pos,
		NBTData:  nbtMap,
	}); err != nil {
		fmt.Printf("  发 BlockActorData 失败：%v\n", err)
		return
	}
	time.Sleep(900 * time.Millisecond)

	fmt.Printf("  (5) 覆写成目标方块 %s\n", target)
	_ = a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d %s", x, y, z, target))
	time.Sleep(500 * time.Millisecond)

	fmt.Println("  完成。用 signlist / 导出验证文字是否留下")
}
