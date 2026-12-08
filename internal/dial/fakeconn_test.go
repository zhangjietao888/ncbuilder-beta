package dial

// 单元测试用的假连接。
//
// 做法：把 Conn.sink 换成一个记录器，同时允许「服务端反应」--
// 在某个上行包发出时立刻回调，把对应的下行包塞进 dispatchInbound。
// 这样「点击 -> OpenSign -> BlockActorData」「give -> ItemStackRequest -> 响应」
// 这些多步链路可以完全离线跑，不需要真账号。

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// fakeConn 记录所有上行包，并可模拟服务端反应
type fakeConn struct {
	mu      sync.Mutex
	pkts    []packet.Packet
	onWrite func(c *Conn, pk packet.Packet)
	conn    *Conn
}

func (f *fakeConn) WritePacket(pk packet.Packet) error {
	f.mu.Lock()
	f.pkts = append(f.pkts, pk)
	hook := f.onWrite
	conn := f.conn
	f.mu.Unlock()
	if hook != nil {
		hook(conn, pk)
	}
	return nil
}

// newFakeDialConn 造一个只有记录器的 Conn（没有底层连接，runtimeID = 0）
func newFakeDialConn(t *testing.T) (*Conn, *fakeConn) {
	t.Helper()
	c := &Conn{
		Logf: func(format string, args ...any) { t.Logf("[log] "+format, args...) },
		inv:  newInvTracker(),
	}
	f := &fakeConn{conn: c}
	c.sink = f
	// 把时序缩短，测试才跑得动
	oldSettle, oldClick := standSettle, clickTimeout
	oldGive, oldReq := giveTimeout, stackReqTimeout
	oldFar, oldBack, oldVT := verifyFarSleep, verifyBackSleep, verifyTimeout
	standSettle = time.Millisecond
	clickTimeout = 120 * time.Millisecond
	giveTimeout = 800 * time.Millisecond
	stackReqTimeout = 800 * time.Millisecond
	verifyFarSleep = time.Millisecond
	verifyBackSleep = time.Millisecond
	verifyTimeout = 300 * time.Millisecond
	t.Cleanup(func() {
		standSettle, clickTimeout = oldSettle, oldClick
		giveTimeout, stackReqTimeout = oldGive, oldReq
		verifyFarSleep, verifyBackSleep, verifyTimeout = oldFar, oldBack, oldVT
		c.stopPositionSync()
	})
	return c, f
}

// packets 当前已发出的包
func (f *fakeConn) packets() []packet.Packet {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]packet.Packet, len(f.pkts))
	copy(out, f.pkts)
	return out
}

// count 某类包的数量
func (f *fakeConn) count(match func(packet.Packet) bool) int {
	n := 0
	for _, pk := range f.packets() {
		if match(pk) {
			n++
		}
	}
	return n
}

// collect 取出所有满足条件的包
func (f *fakeConn) collect(match func(packet.Packet) bool) []packet.Packet {
	var out []packet.Packet
	for _, pk := range f.packets() {
		if match(pk) {
			out = append(out, pk)
		}
	}
	return out
}

// hasCommand 判断有没有下发过某条命令
//
// AI 命令走 PyRpc 通道，命令原文在 msgpack 字符串里是逐字节存在的，
// 用子串匹配就够（不需要解出整个 frame）。
func (f *fakeConn) hasCommand(cmd string) bool {
	for _, pk := range f.packets() {
		rp, ok := pk.(*rawPacket)
		if !ok {
			continue
		}
		if bytes.Contains(rp.payload, []byte(cmd)) {
			return true
		}
	}
	return false
}

// commands 命中的命令（按参数给出的顺序检查，返回缺失的那些）
func (f *fakeConn) missingCommands(cmds ...string) []string {
	var missing []string
	for _, cmd := range cmds {
		if !f.hasCommand(cmd) {
			missing = append(missing, cmd)
		}
	}
	return missing
}

// -- 常用判定 -----------------------------------------------------

func isRawCommand(pk packet.Packet) bool {
	_, ok := pk.(*rawPacket)
	return ok
}

func isAuthInput(pk packet.Packet) bool {
	_, ok := pk.(*packet.PlayerAuthInput)
	return ok
}

func isPlayerAction(pk packet.Packet, action int32) bool {
	p, ok := pk.(*packet.PlayerAction)
	return ok && p.ActionType == action
}

func isBlockActorDataAt(pos protocol.BlockPos) func(packet.Packet) bool {
	return func(pk packet.Packet) bool {
		p, ok := pk.(*packet.BlockActorData)
		return ok && p.Position == pos
	}
}

func isItemStackRequest(pk packet.Packet) bool {
	_, ok := pk.(*packet.ItemStackRequest)
	return ok
}

// interactionMoves 取出所有「挂在 PlayerAuthInput 上的方块交互」
func (f *fakeConn) interactions() []protocol.UseItemTransactionData {
	var out []protocol.UseItemTransactionData
	for _, pk := range f.packets() {
		p, ok := pk.(*packet.PlayerAuthInput)
		if !ok {
			continue
		}
		if p.InputData.Load(packet.InputFlagPerformItemInteraction) {
			out = append(out, p.ItemInteractionData)
		}
	}
	return out
}

// stackRequests 取出所有 ItemStackRequest 里的单条请求
func (f *fakeConn) stackRequests() []protocol.ItemStackRequest {
	var out []protocol.ItemStackRequest
	for _, pk := range f.packets() {
		p, ok := pk.(*packet.ItemStackRequest)
		if !ok {
			continue
		}
		out = append(out, p.Requests...)
	}
	return out
}

// plainActions 把一条请求的动作列表转成可比较的字符串（断言顺序用）
func plainActions(req protocol.ItemStackRequest) []string {
	out := make([]string, 0, len(req.Actions))
	for _, a := range req.Actions {
		switch v := a.(type) {
		case *protocol.TakeStackRequestAction:
			out = append(out, "take")
			_ = v
		case *protocol.PlaceStackRequestAction:
			out = append(out, "place")
		case *protocol.ConsumeStackRequestAction:
			out = append(out, "consume")
		case *protocol.CraftRecipeOptionalStackRequestAction:
			out = append(out, "craft_optional")
		default:
			out = append(out, "other")
		}
	}
	return out
}

// sendOpenSign 模拟服务端发一条 OpenSign
func sendOpenSign(c *Conn, pos protocol.BlockPos, front bool) {
	c.dispatchInbound(&packet.OpenSign{Position: pos, FrontSide: front})
}

// sendContainerOpen 模拟服务端发一条 ContainerOpen
func sendContainerOpen(c *Conn, windowID byte, pos protocol.BlockPos) {
	c.dispatchInbound(&packet.ContainerOpen{WindowID: windowID, ContainerPosition: pos})
}

// sendStackOK 模拟服务端对某条请求回 OK，并带上槽位 netID
func sendStackOK(c *Conn, reqID int32, containerID byte, slot, count byte, netID int32) {
	c.dispatchInbound(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		Status:    protocol.ItemStackResponseStatusOK,
		RequestID: reqID,
		ContainerInfo: []protocol.StackResponseContainerInfo{{
			Container: protocol.FullContainerName{ContainerID: containerID},
			SlotInfo: []protocol.StackResponseSlotInfo{{
				Slot: slot, HotbarSlot: slot, Count: count, StackNetworkID: netID,
			}},
		}},
	}}})
}

// sendStackFail 模拟服务端拒绝某条请求
func sendStackFail(c *Conn, reqID int32, status uint8) {
	c.dispatchInbound(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		Status: status, RequestID: reqID,
	}}})
}

// sendInventory 模拟服务端推一个槽位（InventorySlot）
func sendInventory(c *Conn, windowID byte, slot byte, netID int32, count uint16) {
	c.dispatchInbound(&packet.InventorySlot{
		WindowID: uint32(windowID),
		Slot:     uint32(slot),
		NewItem:  itemInstance(netID, count),
	})
}

// itemInstance 造一个带 netID 的物品栈
func itemInstance(netID int32, count uint16) protocol.ItemInstance {
	return protocol.ItemInstance{
		StackNetworkID: netID,
		Stack: protocol.ItemStack{
			ItemType: protocol.ItemType{NetworkID: 1},
			Count:    count,
		},
	}
}
