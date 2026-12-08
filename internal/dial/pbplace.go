package dial

// PB 风格的方块交互原语（照抄 PhoenixRevival-PC 的 use_item_on_blocks.go）。
//
// 为什么单独写一份：我们自己 signedit.go 里那套会额外设置
// TriggerType=PlayerInput，而 PB 的实现**不设** TriggerType（保持 0），
// 且发包顺序是 PlayerAction -> InventoryTransaction -> PlayerAction。
// 服务端对这两种写法的反应不同，所以两套都保留，便于对照。

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// PBPlaceBlock 复刻 PB 的 PlaceBlock：依次发
//
//	PlayerAction{StartItemUseOn}
//	InventoryTransaction{UseItemTransactionData{ClickBlock, face, hotbar, rtid}}
//	PlayerAction{StopItemUseOn}
func (c *Conn) PBPlaceBlock(pos protocol.BlockPos, face int32, hotbar int32, rtid uint32) error {
	if err := c.WritePacket(&packet.PlayerAction{
		EntityRuntimeID: c.runtimeID(),
		ActionType:      protocol.PlayerActionStartItemUseOn,
		BlockPosition:   pos,
	}); err != nil {
		return err
	}
	if err := c.WritePacket(&packet.InventoryTransaction{
		TransactionData: &protocol.UseItemTransactionData{
			ActionType:     protocol.UseItemActionClickBlock,
			BlockPosition:  pos,
			BlockFace:      face,
			HotBarSlot:     hotbar,
			HeldItem:       c.heldStack(),
			BlockRuntimeID: rtid,
		},
	}); err != nil {
		return err
	}
	return c.WritePacket(&packet.PlayerAction{
		EntityRuntimeID: c.runtimeID(),
		ActionType:      protocol.PlayerActionStopItemUseOn,
		BlockPosition:   pos,
	})
}

// PBSelectHotbar 复刻 PB 的 ChangeSelectedHotbarSlot（PlayerHotBar 包）。
func (c *Conn) PBSelectHotbar(slot uint8) error {
	return c.WritePacket(&packet.PlayerHotBar{
		SelectedHotBarSlot: uint32(slot),
		WindowID:           0,
		SelectHotBarSlot:   true,
	})
}

// OpenSignAt 按 PB 的 ClickBlock 形状点一块告示牌（不改变站位、不做对准）：
//
//	InventoryTransaction{UseItemTransactionData{ClickBlock, pos, face, hotbar, held, rtid}}
//	PlayerAction{StartBuildingBlock, pos}
//
// 前提：调用方已经把机器人贴到方块旁边，并且手是空的。
func (c *Conn) OpenSignAt(pos protocol.BlockPos, face int32, rtid uint32) error {
	if err := c.WritePacket(&packet.InventoryTransaction{
		TransactionData: &protocol.UseItemTransactionData{
			ActionType:     protocol.UseItemActionClickBlock,
			BlockPosition:  pos,
			BlockFace:      face,
			HotBarSlot:     0,
			HeldItem:       c.heldStack(),
			BlockRuntimeID: rtid,
		},
	}); err != nil {
		return err
	}
	return c.WritePacket(&packet.PlayerAction{
		EntityRuntimeID: c.runtimeID(),
		ActionType:      protocol.PlayerActionStartBuildingBlock,
		BlockPosition:   pos,
	})
}
