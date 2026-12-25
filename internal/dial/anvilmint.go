package dial

import (
	"fmt"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// RenameExistingInAnvil 用一个已经存在、已经加载的铁砧，把背包里已有的物品整组改名。
// 不传送、不搭台、不发 give/setblock：用于单独验证官方抓包对应的 ItemStackRequest 链路。
func (c *Conn) RenameExistingInAnvil(pos protocol.BlockPos, name string) (protocol.ItemInstance, error) {
	if c.Dead() {
		return protocol.ItemInstance{}, fmt.Errorf("连接已断开")
	}
	win, err := c.OpenContainer(pos, containerTarget{Name: "minecraft:anvil", States: map[string]any{}})
	if err != nil {
		return protocol.ItemInstance{}, err
	}
	defer c.CloseContainer(win)
	// 先用空手打开铁砧（官方也是先开窗再移动物品）；随后在窗口仍打开时 give 箱子，
	// 保留服务端真实 StackNetworkID，不把它拿在主手以免点击变成“放置方块”。
	slot, inst, ok := c.FindItem()
	if !ok || inst.Stack.Count == 0 || inst.StackNetworkID == 0 {
		if err := c.giveItem("chest", 64, 0); err != nil {
			return protocol.ItemInstance{}, fmt.Errorf("开窗后 give chest 失败: %w", err)
		}
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			slot, inst, ok = c.FindItem()
			if ok && inst.Stack.Count > 0 && inst.StackNetworkID != 0 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ok || inst.Stack.Count == 0 || inst.StackNetworkID == 0 {
			return protocol.ItemInstance{}, fmt.Errorf("开窗后未同步到带有效 StackNetworkID 的箱子")
		}
	}
	c.netLog("anvilmint 使用已有物品：槽=%d type=%d count=%d SN=%d",
		slot, inst.Stack.ItemType.NetworkID, inst.Stack.Count, inst.StackNetworkID)
	time.Sleep(300 * time.Millisecond)
	out, err := c.renameInAnvil(win, slot, inst, name)
	if err != nil {
		return out, err
	}
	return out, nil
}
