package dial

// 背包快照。
//
// 网易服务端不会持续下发 `InventoryContent`（只有护甲/副手那种小窗口），
// 但会在登录时用 **legacy InventoryTransaction** 把玩家背包整份推下来，
// 里面带真实的 `StackNetworkID` -- 这是构造 ItemStackRequest 唯一可靠的来源。
//
// 因为这份快照在 Dial 过程中就到达，必须挂在 PacketFunc 上收，不能等调用方开始读包。

import (
	"fmt"
	"os"
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// invTracker 收集背包状态
type invTracker struct {
	mu      sync.Mutex
	slots   map[byte]protocol.ItemInstance // 窗口 0 的槽位
	version uint64                         // 每次处理背包包自增（SyncHand 用它判断「同步到了」）
}

func newInvTracker() *invTracker {
	return &invTracker{slots: map[byte]protocol.ItemInstance{}}
}

// handle 处理入站的背包相关包
func (t *invTracker) handle(pk packet.Packet) {
	t.mu.Lock()
	t.version++
	t.mu.Unlock()
	if os.Getenv("NC_LOG_INV_ALL") != "" {
		fmt.Printf("[inv] 收到包 id=%d type=%T\n", pk.ID(), pk)
	}
	switch p := pk.(type) {
	case *packet.InventoryTransaction:
		t.mu.Lock()
		for _, a := range p.Actions {
			t.slots[byte(a.InventorySlot)] = a.NewItem
			if os.Getenv("NC_LOG_INV") != "" && a.NewItem.Stack.Count > 0 {
				fmt.Printf("[inv] txn win=%d slot=%d netID=%d count=%d type=%d\n",
					a.WindowID, a.InventorySlot, a.NewItem.StackNetworkID,
					a.NewItem.Stack.Count, a.NewItem.Stack.ItemType.NetworkID)
			}
		}
		t.mu.Unlock()
	case *packet.InventoryContent:
		if c := selfConn(); c != nil {
			c.bumpInvVersion()
		}
		// 网易把玩家背包拆在 119/120 等窗口下发，全部记录（窗口 0 优先）
		t.mu.Lock()
		for i, it := range p.Content {
			if p.WindowID == 0 || it.Stack.Count > 0 {
				t.slots[byte(i)] = it
			}
		}
		if os.Getenv("NC_LOG_INV") != "" {
			nonEmpty := 0
			for _, it := range p.Content {
				if it.Stack.Count > 0 {
					nonEmpty++
					fmt.Printf("[inv] content win=%d netID=%d count=%d type=%d\n",
						p.WindowID, it.StackNetworkID, it.Stack.Count, it.Stack.ItemType.NetworkID)
				}
			}
			fmt.Printf("[inv] content win=%d nonEmpty=%d len=%d\n", p.WindowID, nonEmpty, len(p.Content))
		}
		t.mu.Unlock()
	case *packet.InventorySlot:
		if c := selfConn(); c != nil {
			c.bumpInvVersion()
		}
		t.mu.Lock()
		if p.WindowID == 0 || p.NewItem.Stack.Count > 0 {
			t.slots[byte(p.Slot)] = p.NewItem
		}
		if os.Getenv("NC_LOG_INV") != "" && p.NewItem.Stack.Count > 0 {
			fmt.Printf("[inv] slot win=%d slot=%d netID=%d count=%d type=%d\n",
				p.WindowID, p.Slot, p.NewItem.StackNetworkID,
				p.NewItem.Stack.Count, p.NewItem.Stack.ItemType.NetworkID)
		}
		t.mu.Unlock()
	}
}

// snapshot 复制一份当前背包
func (t *invTracker) snapshot() map[byte]protocol.ItemInstance {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[byte]protocol.ItemInstance, len(t.slots))
	for k, v := range t.slots {
		out[k] = v
	}
	return out
}

// Inventory 返回背包快照（窗口 0 的槽位 -> 物品栈）
func (c *Conn) Inventory() map[byte]protocol.ItemInstance {
	if c.inv == nil {
		return nil
	}
	return c.inv.snapshot()
}

// FindItem 在背包里找第一件非空物品，返回槽位与物品栈
func (c *Conn) FindItem() (byte, protocol.ItemInstance, bool) {
	inv := c.Inventory()
	// 优先热栏（0-8），且物品类型必须是合法的正数
	for slot := byte(0); slot < 9; slot++ {
		if it, ok := inv[slot]; ok && it.Stack.Count > 0 && it.Stack.ItemType.NetworkID > 0 {
			return slot, it, true
		}
	}
	for slot, it := range inv {
		if it.Stack.Count > 0 && it.Stack.ItemType.NetworkID > 0 {
			return slot, it, true
		}
	}
	return 0, protocol.ItemInstance{}, false
}

// InvDump 返回背包追踪器里的槽位快照（排障用）
func (c *Conn) InvDump() []string {
	if c.inv == nil {
		return []string{"（没有背包追踪器）"}
	}
	c.inv.mu.Lock()
	defer c.inv.mu.Unlock()
	out := make([]string, 0, len(c.inv.slots))
	for slot, it := range c.inv.slots {
		out = append(out, fmt.Sprintf("slot %d: net=%d count=%d", slot, it.StackNetworkID, it.Stack.Count))
	}
	if len(out) == 0 {
		out = append(out, "（空）")
	}
	return out
}
