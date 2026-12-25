package dial

// 交互类下行包的分发。
//
// 三类包决定「正规链路」能不能走通，而它们**都会被 gophertunnel 的 handle 吃掉**，
// 调用方的 ReadPacket 看不到，所以只能挂在 Dialer.PacketHook 上（每个解码后的包都会回调）：
//
//	OpenSign          服务端授权编辑告示牌（回 BlockActorData 的前提）
//	ContainerOpen     服务端给窗口 ID（ItemStackRequest 里定位容器槽的前提）
//	ItemStackResponse 服务端对 ItemStackRequest 的裁决（成功 / 失败码）
//
// 另外顺手记录每个窗口的槽位内容与 netID：ItemStackRequest 里的 StackNetworkID
// 必须是服务端认可的值，唯一可靠的来源就是这些包。

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// signOpenEvent 一次 OpenSign（服务端把某块告示牌的某一侧交给客户端编辑）
type signOpenEvent struct {
	Position  protocol.BlockPos
	FrontSide bool
}

// containerOpenEvent 一次 ContainerOpen（服务端为某块容器分配了一个窗口）
type containerOpenEvent struct {
	WindowID  uint32
	Position  protocol.BlockPos
	BlockName string // 服务端不带方块名，由我们点之前填进去
}

// connState 每连接一份的交互 / 朝向状态。
//
// 为什么要按连接隔离：多机器人是同一个进程里的多个 Conn，用全局 map 会在
// 同一块告示牌上互相抢事件。
type connState struct {
	// -- 朝向与位置同步（aim.go）--
	aimMu      sync.Mutex
	yaw, pitch float32
	syncStop   chan struct{}
	syncing    bool
	tick       uint64

	// -- 下行事件 --
	mu   sync.Mutex
	sign chan signOpenEvent
	cont chan containerOpenEvent
	isr  map[int32]chan protocol.ItemStackResponse

	// windows 窗口 ID -> 槽位 -> 物品栈
	windows map[uint32]map[byte]protocol.ItemInstance
	// winBlock 窗口 ID -> 点开它时用的方块信息（容器 ID 靠它查）
	winBlock map[uint32]containerTarget

	// invVersion 背包快照版本号：每收到一次背包相关包就自增（点击前同步用）
	invVersion uint64

	// 计数（排障 / 门禁）
	openCount, closeCount int
	isrOK, isrFail        int
	// reqID ItemStackRequest 的请求 ID 自增器
	reqID int32

	// signFront 告示牌坐标 -> 「正面朝哪一面」的标定结果。
	// 服务端用 OpenSign.FrontSide 告诉我们这次点的是正面还是背面，
	// 拿它反推朝向，比猜 facing_direction 的语义可靠。
	signFront map[string]int32
}

func (c *Conn) state() *connState {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.st == nil {
		c.st = &connState{
			sign:      make(chan signOpenEvent, 8),
			cont:      make(chan containerOpenEvent, 4),
			isr:       map[int32]chan protocol.ItemStackResponse{},
			windows:   map[uint32]map[byte]protocol.ItemInstance{},
			winBlock:  map[uint32]containerTarget{},
			signFront: map[string]int32{},
		}
	}
	return c.st
}

// dispatchInbound PacketHook 里调用（解码后的下行包）。
func (c *Conn) dispatchInbound(pk packet.Packet) {
	if os.Getenv("NC_LOG_ALLPKT") != "" {
		fmt.Printf("[pkt] id=%d %T\n", pk.ID(), pk)
	}
	st := c.state()
	switch p := pk.(type) {
	case *packet.OpenSign:
		c.netLog("<- OpenSign %d %d %d front=%v",
			p.Position.X(), p.Position.Y(), p.Position.Z(), p.FrontSide)
		select {
		case st.sign <- signOpenEvent{Position: p.Position, FrontSide: p.FrontSide}:
		default:
		}
	case *packet.ContainerOpen:
		c.netLog("<- ContainerOpen window=%d pos=%d %d %d type=%d",
			p.WindowID, p.ContainerPosition.X(), p.ContainerPosition.Y(), p.ContainerPosition.Z(), p.ContainerType)
		st.mu.Lock()
		ev := containerOpenEvent{WindowID: uint32(p.WindowID), Position: p.ContainerPosition}
		if t, ok := st.winBlock[ev.WindowID]; ok {
			ev.BlockName = t.Name
		}
		st.openCount++
		windowGuard(st.windows, ev.WindowID)
		st.mu.Unlock()
		select {
		case st.cont <- ev:
		default:
		}
	case *packet.ContainerClose:
		c.netLog("<- ContainerClose window=%d serverSide=%v", p.WindowID, p.ServerSide)
		st.mu.Lock()
		st.closeCount++
		delete(st.windows, uint32(p.WindowID))
		// 窗口关掉就把方块信息一起删：否则同一个容器 ID 的老窗口会抢新窗口的响应
		delete(st.winBlock, uint32(p.WindowID))
		st.mu.Unlock()
	case *packet.PlayerList:
		if os.Getenv("NC_LOG_PLAYERLIST") != "" {
			for _, e := range p.Entries {
				fmt.Printf("[playerlist] action=%d name=%q uuid=%s xuid=%q euid=%d platformChat=%q build=%d\n",
					p.ActionType, e.Username, e.UUID.String(), e.XUID, e.EntityUniqueID, e.PlatformChatID, e.BuildPlatform)
			}
		}
	case *packet.UpdateBlock:
		// 服务端真正使用的方块 runtime ID（用于 UseItemTransactionData.BlockRuntimeID）。
		if os.Getenv("NC_LOG_PLAYERLIST") != "" {
			fmt.Printf("[updateblock] pos=%v rid=%d flags=%d layer=%d\n", p.Position, p.NewBlockRuntimeID, p.Flags, p.Layer)
		}
	case *packet.MovePlayer:
		// 服务端把我们传送过去（/tp 或服务端纠正位置）时必须回读坐标。
		// 之前没接这个包，c.Position() 一直是旧值，点击事务里带的 Position 是错的，
		// 服务端按「越距」静默丢弃 -- 表现为点了没反应。
		gd := c.inner.GameData()
		// 只接受自己的 MovePlayer。实测同一会话里会收到另一个实体 eid=159 的
		// 大量 mode=0 位置包（本机 eid=160），若不过滤会把本机坐标覆盖成别人的，
		// 导致 tp/瞄准全部错位。
		if p.EntityRuntimeID != uint64(gd.EntityRuntimeID) {
			break
		}
		c.netLog("<- MovePlayer eid=%d(本机=%d) pos=%.1f %.1f %.1f mode=%d",
			p.EntityRuntimeID, gd.EntityRuntimeID, p.Position.X(), p.Position.Y(), p.Position.Z(), p.Mode)
		c.SetPosition(float64(p.Position.X()), float64(p.Position.Y()), float64(p.Position.Z()))
	case *packet.InventoryContent:
		st.invVersion++
		// 必须喂给背包追踪器：点击时事务里的 HeldItem 要跟服务端一致，
		// 否则服务端只回 InventoryContent 重同步、不执行交互。
		if c.inv != nil {
			c.inv.handle(p)
		}
		st.mu.Lock()
		w := windowGuard(st.windows, uint32(p.WindowID))
		for i, it := range p.Content {
			w[byte(i)] = it
		}
		st.mu.Unlock()
	case *packet.InventorySlot:
		st.invVersion++
		if c.inv != nil {
			c.inv.handle(p)
		}
		st.mu.Lock()
		w := windowGuard(st.windows, uint32(p.WindowID))
		w[byte(p.Slot)] = p.NewItem
		st.mu.Unlock()
	case *packet.InventoryTransaction:
		if c.inv != nil {
			c.inv.handle(p)
		}
		// 网易服务端不持续给 InventoryContent，但会用**旧式 InventoryTransaction**
		// 推单槽变化（give / 铁砧改名 / 附魔之后都会来一条），里面带真实 StackNetworkID。
		// 这是 ItemStackRequest 里 StackNetworkID 最可靠的来源。
		st.mu.Lock()
		for _, a := range p.Actions {
			w := windowGuard(st.windows, uint32(a.WindowID))
			w[byte(a.InventorySlot)] = a.NewItem
		}
		st.mu.Unlock()
		for _, a := range p.Actions {
			if a.NewItem.Stack.Count > 0 || a.NewItem.StackNetworkID != 0 {
				c.netLog("<- InventoryTransaction win=%d slot=%d netID=%d count=%d",
					a.WindowID, a.InventorySlot, a.NewItem.StackNetworkID, a.NewItem.Stack.Count)
			}
		}
	case *packet.StructureTemplateDataResponse:
		noteStructureResponse(p.StructureName, p.StructureTemplate)
		c.netLog("<- 结构响应 %s success=%v type=%d 字段 %d 个",
			p.StructureName, p.Success, p.ResponseType, len(p.StructureTemplate))
	case *packet.ItemStackResponse:
		for _, r := range p.Responses {
			verdict := "ok"
			if r.Status != protocol.ItemStackResponseStatusOK {
				verdict = "fail"
			}
			c.netLog("<- ItemStackResponse req=%d status=%d(%s) containers=%d",
				r.RequestID, r.Status, verdict, len(r.ContainerInfo))
			st.mu.Lock()
			if r.Status == protocol.ItemStackResponseStatusOK {
				st.isrOK++
			} else {
				st.isrFail++
			}
			// 响应里带着「改完之后每个槽位的 netID」--后续请求必须用这个值，
			// 否则服务端会判 InvalidItemNetId 直接拒。
			if r.Status == protocol.ItemStackResponseStatusOK {
				for _, ci := range r.ContainerInfo {
					win, ok := responseWindow(st, ci.Container.ContainerID)
					if !ok {
						continue
					}
					w := windowGuard(st.windows, win)
					for _, si := range ci.SlotInfo {
						if si.Count == 0 {
							w[si.Slot] = protocol.ItemInstance{}
							continue
						}
						it := w[si.Slot]
						it.StackNetworkID = si.StackNetworkID
						it.Stack.Count = uint16(si.Count)
						w[si.Slot] = it
					}
				}
			}
			ch, ok := st.isr[r.RequestID]
			if ok {
				delete(st.isr, r.RequestID)
			}
			st.mu.Unlock()
			if ok {
				select {
				case ch <- r:
				default:
				}
			}
		}
	}
}

// windowGuard 取某窗口的槽位表（没有就建）
func windowGuard(m map[uint32]map[byte]protocol.ItemInstance, windowID uint32) map[byte]protocol.ItemInstance {
	w, ok := m[windowID]
	if !ok {
		w = map[byte]protocol.ItemInstance{}
		m[windowID] = w
	}
	return w
}

// responseWindow ItemStackResponse 里的协议容器 ID -> 本地窗口 ID。
//
// 为什么要映射：响应里的 ContainerInfo 用**协议容器名**（12 = 随身背包、
// 7 = 箱子...），和 ContainerOpen 给的窗口 ID 不是一回事。把箱子的槽位记到
// 窗口 0（随身背包）上会污染背包快照，之后 prepareItem 的 netID 判断就全错。
//
// 先按「已打开的窗口」匹配，再退回随身背包；认不出来就返回 false（宁可不记）。
// 调用时 st.mu 必须已持有。
func responseWindow(st *connState, containerID byte) (uint32, bool) {
	for win, t := range st.winBlock {
		if containerIDOf(t.Name) == containerID {
			return win, true
		}
	}
	if containerID == contInventory || containerID == contHotBar {
		return 0, true
	}
	return 0, false
}

// setSlotLocal 直接改本地槽位记录。
//
// 用途：命令通道（replaceitem / clear）不推回执，本地快照会停留在旧值，
// 而 heldStack() 之类的判断又依赖它 -- 发完命令就地更新，避免「手上还以为有东西」。
func (c *Conn) setSlotLocal(windowID uint32, slot byte, it protocol.ItemInstance) {
	st := c.state()
	st.mu.Lock()
	windowGuard(st.windows, windowID)[slot] = it
	st.mu.Unlock()
}

// slotOf 取某窗口某槽位的物品栈
func (c *Conn) slotOf(windowID uint32, slot byte) (protocol.ItemInstance, bool) {
	st := c.state()
	st.mu.Lock()
	defer st.mu.Unlock()
	w, ok := st.windows[windowID]
	if !ok {
		return protocol.ItemInstance{}, false
	}
	it, ok := w[slot]
	return it, ok
}

// windowSnapshot 复制某窗口的槽位快照
func (c *Conn) windowSnapshot(windowID uint32) map[byte]protocol.ItemInstance {
	st := c.state()
	st.mu.Lock()
	defer st.mu.Unlock()
	out := map[byte]protocol.ItemInstance{}
	for k, v := range st.windows[windowID] {
		out[k] = v
	}
	return out
}

// interactCounters 打开次数 / 关闭次数 / 成功的 ItemStackResponse 数 / 失败数
func (c *Conn) interactCounters() (opened, closed, isrOK, isrFail int) {
	st := c.state()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.openCount, st.closeCount, st.isrOK, st.isrFail
}

// lastConnPtr 当前连接（包级）-- 背包跟踪器这类没有 *Conn 的地方用它拿连接
var lastConnPtr atomic.Pointer[Conn]

// selfConn 返回当前连接，没有则 nil
func selfConn() *Conn { return lastConnPtr.Load() }
