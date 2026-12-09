// PB（PhoenixBuilder）风格的告示牌写入。
//
// 为什么要用这套：凭空发 BlockActorData 时，服务端会把 FrontText/BackText 丢掉
// （实测 745 条原始载荷里 Text 全是空）。PB 的做法是：
//
//	(1) /setblock <pos> air                  <- 先清掉原位方块
//	(2) /replaceitem entity @s slot.hotbar 0 oak_sign   <- 手上拿一个告示牌
//	(3) PlayerHotBar{slot 0}                 <- 切到 0 号槽
//	(4) /setblock <pos+1> emerald_block      <- 造一个可以点击的「垫块」
//	(5) 点击垫块的 4 号面（西面）             <- 客户端「亲手」把手里的告示牌放上去
//	(6) /setblock <pos> <目标告示牌方块>       <- 把刚放上去的 oak_sign 覆写成正确种类/朝向
//	(7) BlockActorData{pos, 源文件 NBT}       <- 这时注入文字才会被接受
//	(8) 恢复垫块
//
// 关键点是 (5)：告示牌必须由客户端自己放上去，服务端才认这条 BlockActorData。
package dial

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// signPBDelay 每一步之间的等待。服务端慢的时候要放大（NC_SIGN_PB_DELAY_MS）。
func signPBDelay() time.Duration {
	if v := os.Getenv("NC_SIGN_PB_DELAY_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 150 * time.Millisecond
}

// WriteSignPB 用 PB 的姿势把一块告示牌连同 NBT 写进世界。
//
//	pos     告示牌位置
//	nbt     源文件里的告示牌 NBT（原样，会被改 x/y/z）
//	target  目标方块名（含方块状态），例如 minecraft:birch_standing_sign["ground_sign_direction"=13]
func (c *Conn) WriteSignPB(pos protocol.BlockPos, nbt map[string]any, target string) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	x, y, z := pos.X(), pos.Y(), pos.Z()

	// (0) 先把自己 tp 到告示牌旁边并等回执：
	// 服务端慢的时候 tp 可能几十秒才生效，错过就会「隔空点击」-> 交互被忽略。
	tp := fmt.Sprintf("tp %d %d %d", x, y+1, z)
	_ = c.SendCommand(tp)
	time.Sleep(signPBDelay())

	// (1) 清掉原位方块（PB 注释：原来如果是告示牌，NBT 会注入失败）
	_ = c.SendCommand(fmt.Sprintf("setblock %d %d %d air", x, y, z))
	time.Sleep(signPBDelay())

	// (2) 手上拿告示牌
	_ = c.SendCommand("replaceitem entity @s slot.hotbar 0 minecraft:oak_sign")
	time.Sleep(signPBDelay())

	// (3) 切到 0 号快捷栏
	if err := c.writeOut(&packet.PlayerHotBar{
		SelectedHotBarSlot: 0,
		WindowID:           0,
		SelectHotBarSlot:   true,
	}); err != nil {
		return fmt.Errorf("切换快捷栏失败: %w", err)
	}
	time.Sleep(signPBDelay())

	// (4) 造垫块
	helper := protocol.BlockPos{int32(x + 1), int32(y), int32(z)}
	_ = c.SendCommand(fmt.Sprintf("setblock %d %d %d minecraft:emerald_block", x+1, y, z))
	time.Sleep(signPBDelay())

	// (5) 点击垫块 4 号面（手上拿着告示牌 -> 告示牌被放到 pos 上）
	//
	// 严格照 PB 的 PlaceBlock（game_control/game_interface/use_item_on_blocks.go:81）：
	//	PlayerAction(StartItemUseOn) -> InventoryTransaction(ClickBlock) -> PlayerAction(StopItemUseOn)
	// 而且事务里的 Position 保持零值（PB 没填），不要塞机器人坐标。
	var placeErr error
	if os.Getenv("NC_PB_FATALDER") != "" {
		placeErr = c.ClickBlockFatalder(helper, 4, "minecraft:emerald_block", nil)
	} else {
		placeErr = c.PlaceBlockPB(helper, 4, 0, "minecraft:emerald_block", c.signHeldItem())
	}
	if placeErr != nil {
		return fmt.Errorf("点击垫块失败: %w", placeErr)
	}
	// 实验：放牌后服务端可能像真客户端一样发 OpenSign（授予编辑权），等它一下并记录
	if os.Getenv("NC_PB_WAIT_OPENSIGN") != "" {
		if front, ok := c.waitSignOpen(pos, 1500*time.Millisecond); ok {
			c.netLog("[告示牌] PB 放牌后收到 OpenSign（front=%v）", front)
		} else {
			c.netLog("[告示牌] PB 放牌后没等到 OpenSign")
		}
	}
	time.Sleep(signPBDelay())

	// (6) 覆写成正确的告示牌种类/朝向（PB 说覆写不会影响 NBT 注入）
	if target != "" {
		_ = c.SendCommand(fmt.Sprintf("setblock %d %d %d %s", x, y, z, cmdBlockArg(target)))
		time.Sleep(signPBDelay())
	}

	// (7) 注入 NBT
	//
	// 字段表来自**真客户端**的抓包（BlockActorData id=56，324 字节）：
	//   id="Sign", isMovable=byte(1), x/y/z=int
	//   FrontText/BackText = { Text, FilteredText(""), HideGlowOutline(byte 0),
	//                          IgnoreLighting(byte 0), PersistFormatting(byte 1),
	//                          SignTextColor(int 0x0FFFFFFF), TextOwner("") }
	//   IsWaxed = byte(0)
	//   LockedForEditingBy = long(1)
	// 我们之前少发了 FilteredText / TextOwner / LockedForEditingBy，服务端会当成
	// 不完整的方块实体数据丢弃。
	if nbt != nil {
		front, back := signSideText(nbt)
		nbt = buildSignNBT(int32(x), int32(y), int32(z), front, back)
		if err := c.writeOut(&packet.BlockActorData{
			Position: pos,
			NBTData:  toEncodable(nbt).(map[string]any),
		}); err != nil {
			return fmt.Errorf("注入告示牌 NBT 失败: %w", err)
		}
		time.Sleep(signPBDelay())
	}

	// (8) 收拾垫块
	_ = c.SendCommand(fmt.Sprintf("setblock %d %d %d air", x+1, y, z))
	return nil
}

// signHeldItem 构造「手里拿着 oak_sign」的物品数据
func (c *Conn) signHeldItem() protocol.ItemInstance {
	id, ok := c.itemRuntimeID("minecraft:oak_sign")
	if !ok {
		id = 0
	}
	return protocol.ItemInstance{
		StackNetworkID: 0,
		Stack: protocol.ItemStack{
			ItemType: protocol.ItemType{NetworkID: id},
			Count:    1,
		},
	}
}

// PlaceBlockPB 完全照 PB 的 PlaceBlock 发一次「放置方块」交互。
//
//	PlayerAction(StartItemUseOn) -> InventoryTransaction(ClickBlock) -> PlayerAction(StopItemUseOn)
//
// 与之前实现的差别：事务里的 Position 保持零值，且用 PlayerAction 包住。
func (c *Conn) PlaceBlockPB(blockPos protocol.BlockPos, face int32, hotbar int32, blockName string, held protocol.ItemInstance) error {
	rid := c.runtimeID()
	if err := c.writeOut(&packet.PlayerAction{
		EntityRuntimeID: rid,
		ActionType:      protocol.PlayerActionStartItemUseOn,
		BlockPosition:   blockPos,
	}); err != nil {
		return fmt.Errorf("发 PlayerAction(Start) 失败: %w", err)
	}
	time.Sleep(signPBDelay() / 3)

	rtid := blockRuntimeID(containerTarget{Name: blockName})
	c.netLog("(PB) PlaceBlock 垫块=%s rtid=%d face=%d held=%d",
		blockName, rtid, face, held.Stack.ItemType.NetworkID)

	if err := c.writeOut(&packet.InventoryTransaction{
		Actions: []protocol.InventoryAction{},
		TransactionData: &protocol.UseItemTransactionData{
			ActionType:     protocol.UseItemActionClickBlock,
			BlockPosition:  blockPos,
			BlockFace:      face,
			HotBarSlot:     hotbar,
			HeldItem:       held,
			BlockRuntimeID: rtid,
		},
	}); err != nil {
		return fmt.Errorf("发 InventoryTransaction 失败: %w", err)
	}
	time.Sleep(signPBDelay() / 3)

	if err := c.writeOut(&packet.PlayerAction{
		EntityRuntimeID: rid,
		ActionType:      protocol.PlayerActionStopItemUseOn,
		BlockPosition:   blockPos,
	}); err != nil {
		return fmt.Errorf("发 PlayerAction(Stop) 失败: %w", err)
	}
	return nil
}
