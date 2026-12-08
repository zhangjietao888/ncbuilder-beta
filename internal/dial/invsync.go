// 点击前的背包同步。
//
// 为什么需要：网易租赁服的反作弊会校验「客户端声称的手持物品」与「服务端认为的背包」，
// 不一致时直接用 reason=180 踢线（实测：点击发出后服务端连发 5 条 InventoryContent 纠正，
// 然后断开）。Fatalder 的做法是每次交互前用 replaceitem 把目标物放到手上、等背包同步，
// 且要求 GetItemStack 必须存在，否则不点。
//
// 这里做同样的事：发一条 replaceitem，然后等背包快照真的更新，再把真实手持物品拿去点。
package dial

import (
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// invVersion 背包快照的版本号（每次收到背包包自增），用于判断「同步到了」
func (c *Conn) invVersion() uint64 {
	if c == nil || c.inv == nil {
		return 0
	}
	c.inv.mu.Lock()
	defer c.inv.mu.Unlock()
	return c.inv.version
}

// bumpInvVersion 由背包相关包的处理函数调用
func (c *Conn) bumpInvVersion() {}

// SyncHand 把热栏 0 号槽清空并等待服务端下发新的背包快照。
//
// 返回 true 表示确实等到了背包更新。
func (c *Conn) SyncHand(timeout time.Duration) bool {
	if c == nil || c.inner == nil || c.Dead() {
		return false
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	before := c.invVersion()
	// 服务端不会因为 replaceitem 就推背包快照（实测：同步窗口内 0 条背包包）。
	// 官方客户端切手持槽时会发 MobEquipment，服务端收到后会回背包数据 -- 用它触发同步。
	rid := c.runtimeID()
	for _, slot := range []byte{1, 0} {
		_ = c.writeOut(&packet.MobEquipment{
			EntityRuntimeID: rid,
			NewItem:         protocol.ItemInstance{},
			InventorySlot:   slot,
			HotBarSlot:      slot,
			WindowID:        0,
		})
		time.Sleep(60 * time.Millisecond)
	}
	// 顺手把手持清空，避免拿着染料/蜜脾点告示牌造成染色或封蜡
	_ = c.SendCommand("replaceitem entity @s slot.weapon.mainhand 0 minecraft:air 1 0")

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c.invVersion() != before {
			c.netLog("(背包已同步，version %d -> %d)", before, c.invVersion())
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	c.netLog("(背包同步超时 %v，继续用现有快照)", timeout)
	return false
}

// heldSnapshot 取热栏 0 号的真实物品快照（同步后再取）
func (c *Conn) heldSnapshot() protocol.ItemInstance {
	if it, ok := c.slotOf(0, 0); ok && it.Stack.Count > 0 {
		return it
	}
	return protocol.ItemInstance{}
}
