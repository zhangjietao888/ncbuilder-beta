package dial

// 方块点击（交互）的原语。
//
// 官方客户端右键方块的包序
// ------------------------
//
//	PlayerAction{StartItemUseOn}                     按下
//	PlayerAuthInput{InputFlagPerformItemInteraction} 交互本体（ItemInteractionData = UseItemTransactionData{ClickBlock}）
//	PlayerAction{StopItemUseOn}                      抬起
//
// 其中**交互本体走 PlayerAuthInput** 是关键：网易租赁服按服务端权威移动处理交互，
// 单独的 InventoryTransaction 常常不进交互队列。但 PhoenixBuilder 一直用的是
// InventoryTransaction，两条路都发一份最稳（NC_NO_TXN_CLICK=1 可只发前者）。
//
// 另外两件事决定「服务端认不认」：
//   - BlockRuntimeID 必须是被点击方块的 NEMC 运行时 ID（填 0 -> 方块不匹配，丢弃）
//   - 玩家必须真的在方块旁且视线对准（见 aim.go 的 standAndAim）

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"nc/internal/mcworld/blk"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/blockmap"
)

// clickTimeout 每次点击后等服务端回应（OpenSign / ContainerOpen）的时间
// （单元测试里会被调小）
var clickTimeout = 1500 * time.Millisecond

// containerTarget 一次点击 / 开窗的目标方块
//
// 服务端要拿 BlockRuntimeID 校验「客户端看到的世界与它一致」，而运行时 ID 是
// **按状态区分**的（wall_sign facing_direction=2 和 =4 不是一个 ID），
// 所以方块名和状态都要带上。
type containerTarget struct {
	Name   string
	States map[string]any
}

// blockRuntimeID 查 NEMC 运行时 ID（先按状态精确匹配，退化成按名字）
func blockRuntimeID(t containerTarget) uint32 {
	if t.Name == "" {
		return 0
	}
	if id, ok := blockmap.NEMCRuntimeIDWithStates(t.Name, t.States); ok && id != 0 {
		return id
	}
	if id, ok := blockmap.NEMCRuntimeID(t.Name); ok {
		return id
	}
	return 0
}

// heldStack 客户端认为「手上拿的东西」（热栏 0 号的物品栈）
//
// 空手时必须是**零值**（netID 0 / count 0 = 空气）：官方客户端空手点击发的就是
// 这个形状，而 netID = -1 会被服务端当成「客户端与服务端不一致」丢掉整条交互。
func (c *Conn) heldStack() protocol.ItemInstance {
	// 优先用背包跟踪器的真实快照（网易把背包拆成 InventorySlot/InventoryContent 下发）
	if c.inv != nil {
		c.inv.mu.Lock()
		it, ok := c.inv.slots[0]
		c.inv.mu.Unlock()
		if ok && it.Stack.Count > 0 {
			return it
		}
	}
	if it, ok := c.slotOf(0, 0); ok && it.Stack.Count > 0 {
		return it
	}
	return protocol.ItemInstance{}
}

// selectHotbar 切换快捷栏并同步手持物
func (c *Conn) selectHotbar(slot byte, held protocol.ItemInstance) error {
	// 官方客户端 MobEquipment.NewItem.StackNetworkID=0（HasNetworkID=false），
	// 物品以 ItemType+NBT 标识；带着库存 netID 发可能让服务端判定不同步。
	held.StackNetworkID = 0
	held.Stack.HasNetworkID = false
	if held.Stack.ItemType.NetworkID == 348 && len(held.Stack.NBTData) == 0 {
		// 官方抓包：/give 出来的普通钻石剑 NBTData 只有 Damage:0（没有 RepairCost）。
		held.Stack.NBTData = map[string]any{"Damage": int32(0)}
	}
	if err := c.writeOut(&packet.PlayerHotBar{
		SelectedHotBarSlot: uint32(slot),
		WindowID:           0,
		SelectHotBarSlot:   true,
	}); err != nil {
		return err
	}
	return c.writeOut(&packet.MobEquipment{
		EntityRuntimeID: c.runtimeID(),
		NewItem:         held,
		InventorySlot:   slot,
		HotBarSlot:      slot,
		WindowID:        0,
	})
}

// clearHand 把快捷栏 0 号清空并让服务端也知道「我空手」。
//
// 为什么必须空手：手上有方块时点告示牌会被理解成「放方块」，服务端就不发 OpenSign；
// 点容器也可能被当成放方块而不是开箱子。
func (c *Conn) clearHand() error {
	if err := c.sendCmd("replaceitem entity @s slot.hotbar 0 air"); err != nil {
		return fmt.Errorf("清空手持失败: %w", err)
	}
	// 命令没有回执，本地快照要自己同步，否则 heldStack() 还会把旧物品带进交互里
	c.setSlotLocal(0, 0, protocol.ItemInstance{})
	if err := c.selectHotbar(0, protocol.ItemInstance{}); err != nil {
		return fmt.Errorf("同步空手失败: %w", err)
	}
	return nil
}

// ClickBlock 右键点击一个方块，返回时点击序列已全部发出（尚未等服务端回应）。
//
// 会先把自己摆到该面的外侧并对准方块中心（服务端校验视线与触及距离），
// 再发「按下 -> 交互(PlayerAuthInput) -> InventoryTransaction -> 抬起」。
func (c *Conn) ClickBlock(pos protocol.BlockPos, face int32) error {
	// NC_SKIP_RESOLVE=1：不抓取目标方块（抓取要 tp，会触发 AI 命令，被限流时会断线）
	if os.Getenv("NC_SKIP_RESOLVE") != "" || os.Getenv("NC_CLICK_NAME") != "" {
		name := os.Getenv("NC_CLICK_NAME")
		if name == "" {
			name = "minecraft:birch_standing_sign"
		}
		return c.clickAt(pos, face, containerTarget{Name: name, States: parseStatesEnv(os.Getenv("NC_CLICK_STATES"))})
	}
	// BlockRuntimeID 必须是目标方块的 NEMC 运行时 ID；填 0 服务端直接丢弃这次交互。
	// 调用方常常只给坐标，所以这里先抓那一格读回方块名 + 状态再换 ID。
	return c.clickAt(pos, face, c.resolveClickTarget(pos))
}

// resolveClickTarget 抓目标那一格方块，拿到 name + states（供 blockRuntimeID 反查）。
func (c *Conn) resolveClickTarget(pos protocol.BlockPos) containerTarget {
	if v := os.Getenv("NC_CLICK_NAME"); v != "" {
		return containerTarget{Name: v}
	}
	if c == nil || c.inner == nil || c.Dead() {
		return containerTarget{}
	}
	// 关键：先 tp 过去并**等区块真正下发**，否则服务端不会回任何子区块，
	// 抓取直接失败（表现就是 rtid=0 -> 点击被服务端静默丢弃）。
	c.startPositionSync()
	_ = c.standAndAim(pos, 1)
	time.Sleep(2200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bx, by, bz := int(pos.X()), int(pos.Y()), int(pos.Z())
	blocks, err := c.GrabRegion(ctx, bx, by, bz, bx, by, bz, nil)
	if err != nil || len(blocks) == 0 {
		c.netLog("(resolveClickTarget 抓取失败: %v)", err)
		return containerTarget{}
	}
	if len(blocks) == 0 {
		return containerTarget{}
	}
	b := blocks[0]
	name := b.Name
	if !strings.HasPrefix(name, "minecraft:") {
		name = "minecraft:" + name
	}
	var states map[string]any
	if b.States != "" {
		states = blk.ParseStatesString(b.States)
	}
	c.netLog("(目标方块 %s %s -> 换运行时 ID)", name, b.States)
	return containerTarget{Name: name, States: states}
}

// clickAt 同 ClickBlock，但要带方块信息（用于填 BlockRuntimeID）
func (c *Conn) clickAt(pos protocol.BlockPos, face int32, target containerTarget) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	// NC_CLICK_MODE=official：用官方客户端实测的点击序列（PlayerAction+Animate+InventoryTransaction）。
	if os.Getenv("NC_CLICK_MODE") == "official" || os.Getenv("NC_CLICK_OFFICIAL") != "" {
		return c.ClickBlockOfficial(pos, face, target)
	}
	// 实验开关：用 Fatalder 的点击姿势（InventoryTransaction + MovePlayer）替代
	// 老的 PlayerAction/PlayerAuthInput 组合。老姿势在本服会 reason=180 断连。
	if os.Getenv("NC_CLICK_FATALDER") != "" && target.Name != "" {
		return c.ClickBlockFatalder(pos, face, target.Name, target.States)
	}
	// (1) 站到面外侧 + 对准方块中心（同时开位置上报循环）
	c.startPositionSync()
	// NC_NO_AIM=1：跳过"对准/传送"这一步。
	// 实测对准里的 tp 会被服务端立刻踢（断开紧跟在这一步之后），
	// 排除变量时要能单独关掉它。
	if os.Getenv("NC_NO_AIM") == "" {
		if err := c.standAndAim(pos, face); err != nil {
			return err
		}
	} else {
		px, py, pz := c.Position3()
		c.netLog("已跳过对准/传送（NC_NO_AIM=1），当前位置 (%.1f,%.1f,%.1f)", px, py, pz)
	}

	x, y, z := c.Position()
	rtid := blockRuntimeID(target)
	// 抓不到目标方块时（区块没加载完）按候选运行时 ID 逐个试：
	// 告示牌只可能是 standing_sign / wall_sign / hanging_sign 这几种，
	// 服务端对「ID 不对」的点击是静默丢弃，所以多重试几个不会产生副作用。
	var candidates []uint32
	if rtid != 0 {
		candidates = []uint32{rtid}
	} else if os.Getenv("NC_CLICK_CANDIDATES") != "" {
		// 实验开关：抓不到目标方块时按候选 ID 逐个试（默认关闭，避免测试里点击数暴涨）
		candidates = []uint32{5556, 4825, 5787, 5788}
	} else {
		candidates = []uint32{0}
	}
	for _, cand := range candidates {
		act := protocol.UseItemTransactionData{
			ActionType: protocol.UseItemActionClickBlock,
			// TriggerType 必须显式写成「玩家输入」：默认 0 是 TriggerTypeUnknown，
			// 服务端会把它当成非真实输入，交互不进处理队列。
			TriggerType:     protocol.TriggerTypePlayerInput,
			BlockPosition:   pos,
			BlockFace:       face,
			HotBarSlot:      0,
			HeldItem:        c.heldStack(),
			BlockRuntimeID:  cand,
			Position:        mgl32.Vec3{float32(x), float32(y), float32(z)},
			ClickedPosition: clickedPos(face),
		}
		c.netLog("-> 点击 (%d,%d,%d) face=%d rtid=%d 位置=(%.1f,%.1f,%.1f)",
			pos.X(), pos.Y(), pos.Z(), face, cand, x, y, z)

		rid := c.runtimeID()
		// 实验模式：按官方 BlockActions 形状发交互
		if os.Getenv("NC_CLICK_MODE") == "blockactions" {
			if err := c.sendBlockActionTick(protocol.PlayerActionStartItemUseOn, pos, face); err != nil {
				return fmt.Errorf("发 BlockActions(StartItemUseOn) 失败: %w", err)
			}
			time.Sleep(80 * time.Millisecond)
			if err := c.sendBlockActionTick(protocol.PlayerActionStopItemUseOn, pos, face); err != nil {
				return fmt.Errorf("发 BlockActions(StopItemUseOn) 失败: %w", err)
			}
			time.Sleep(250 * time.Millisecond)
			continue
		}
		// NC_CLICK_TXN_ONLY=1：只发 InventoryTransaction，照 flowers-for-machines
		// 的 game_interface.(*BotClick).clickBlock -- 它全程只发这一个包，
		// 不发 PlayerAction(StartItemUseOn)，也不发 PlayerAuthInput。
		// 实测这条租赁服对 StartItemUseOn / PlayerAuthInput 都是一发就断，
		// 而 InventoryTransaction 这个形状还没试过单独发。
		if os.Getenv("NC_CLICK_TXN_ONLY") != "" {
			if err := c.writeOut(&packet.InventoryTransaction{
				Actions:         []protocol.InventoryAction{},
				TransactionData: &act,
			}); err != nil {
				return fmt.Errorf("发 InventoryTransaction(仅此一包) 失败: %w", err)
			}
			c.netLog("-> 只发 InventoryTransaction（NC_CLICK_TXN_ONLY）")
			if len(candidates) > 1 {
				time.Sleep(250 * time.Millisecond)
			}
			continue
		}
		// (2) 按下
		if err := c.writeOut(&packet.PlayerAction{
			EntityRuntimeID: rid,
			ActionType:      protocol.PlayerActionStartItemUseOn,
			BlockPosition:   pos,
		}); err != nil {
			return fmt.Errorf("发 StartItemUseOn 失败: %w", err)
		}
		// (3) 交互本体（官方形状：挂在 PlayerAuthInput 上）
		if err := c.sendAuthTick(&act); err != nil {
			return fmt.Errorf("发 PlayerAuthInput(交互) 失败: %w", err)
		}
		// (4) PhoenixBuilder 的老写法，双保险
		if os.Getenv("NC_NO_TXN_CLICK") == "" {
			if err := c.writeOut(&packet.InventoryTransaction{
				Actions:         []protocol.InventoryAction{},
				TransactionData: &act,
			}); err != nil {
				return fmt.Errorf("发 InventoryTransaction(ClickBlock) 失败: %w", err)
			}
		}
		// (5) 抬起
		if err := c.writeOut(&packet.PlayerAction{
			EntityRuntimeID: rid,
			ActionType:      protocol.PlayerActionStopItemUseOn,
			BlockPosition:   pos,
		}); err != nil {
			return fmt.Errorf("发 StopItemUseOn 失败: %w", err)
		}
		if len(candidates) > 1 {
			time.Sleep(250 * time.Millisecond)
		}
	}
	return nil
}

// drainSign 丢掉通道里残留的 OpenSign（上一次尝试留下的，会造成误判）
func (c *Conn) drainSign() {
	st := c.state()
	for {
		select {
		case <-st.sign:
			continue
		default:
		}
		return
	}
}

// waitSignOpen 等坐标匹配的 OpenSign。
//
// 返回 front 表示服务端打开的是哪一面：这同时也是「正面朝哪边」的标定来源。
func (c *Conn) waitSignOpen(pos protocol.BlockPos, timeout time.Duration) (front bool, ok bool) {
	st := c.state()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev := <-st.sign:
			if ev.Position != pos {
				c.netLog("忽略其它坐标的 OpenSign (%d,%d,%d)", ev.Position.X(), ev.Position.Y(), ev.Position.Z())
				continue
			}
			return ev.FrontSide, true
		case <-timer.C:
			return false, false
		}
	}
}
