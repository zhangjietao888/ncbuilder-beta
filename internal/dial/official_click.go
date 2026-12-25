package dial

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var officialTickBase, officialTickSeq uint64

// ClickBlockOfficial 按官方 Windows 客户端 1.21.130 实测抓到的顺序点击方块：
//
//	PlayerAction{StartItemUseOn, BlockPosition, ResultPosition=neighbour, BlockFace}
//	Animate{ActionType=1 SwingArm, EntityRuntimeID, Data=0, SwingSource=4 Interact}
//	InventoryTransaction{UseItemTransactionData{ActionType=0, TriggerType=1, ..., ClickedPosition, ClientPrediction=1}}
//	(约 100ms 后) PlayerAction{StopItemUseOn, BlockPosition, ResultPosition=0}
//
// 数据来源：Frida 在官方客户端压缩函数 Minecraft.Windows.exe+0x1882e20 入口抓到的未压缩 Bedrock 包
// （mc_bedrock.bin，rec 257/286 等）。
func (c *Conn) ClickBlockOfficial(pos protocol.BlockPos, face int32, target containerTarget) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	if v := os.Getenv("NC_FORCE_FACE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			face = int32(n)
		}
	}
	rtid := blockRuntimeID(target)
	// 2026-12-20 相同服务端/协议官方抓包：点击已放置铁砧时
	// UseItemTransactionData.BlockRuntimeID = 1509232843。服务器对 nc 从本地表算出的
	// 6521 静默忽略（不踢、不回 ContainerOpen）；铁砧必须用抓包中的线上值。
	if strings.EqualFold(strings.TrimPrefix(target.Name, "minecraft:"), "anvil") {
		rtid = 1509232843
	}
	if v := os.Getenv("NC_OFFICIAL_RTID_OVERRIDE"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			rtid = uint32(n)
			c.netLog("-> [official] 使用环境变量覆盖的 runtime ID: %d", rtid)
		}
	}
	if v := os.Getenv("NC_OFFICIAL_SERVER_RTID"); v != "" {
		// 实验：用服务端 StartGame 下发的方块表（下标即 runtime ID）里的 anvil，而不是内置 NEMC 表的小 ID。
		if cands := c.serverBlockRuntimeCandidates(target); len(cands) > 0 {
			idx := 0
			if v != "1" {
				if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < len(cands) {
					idx = n
				}
			}
			rtid = cands[idx]
			c.netLog("-> [official] 使用服务端 runtime ID %d（候选 %d 个: %v）", rtid, len(cands), cands)
		} else {
			c.netLog("-> [official] 服务端方块表里没找到 %s，退回内置 NEMC ID %d", target.Name, rtid)
		}
	}
	if rtid == 0 {
		return fmt.Errorf("查不到 %s %v 的运行时 ID", target.Name, target.States)
	}
	// 官方三连包是同一批次连续发出的；实验：发之前先暂停后台每 50ms 的 PlayerAuthInput，避免插进三连包中间。
	if os.Getenv("NC_OFFICIAL_STOP_SYNC") != "" {
		c.stopPositionSync()
		defer c.startPositionSync()
	}
	if os.Getenv("NC_CLICK_NO_TP") == "" {
		if err := c.standAndAim(pos, face); err != nil {
			return err
		}
	} else {
		// 机器人已由服务端放在真实铁砧旁：只在本地上报朝向，不执行会触发 reason180 的 /tp。
		c.aimAt(blockCenter(pos))
	}
	if os.Getenv("NC_VERIFY_BLOCK") != "" {
		cmd := fmt.Sprintf("testforblock %d %d %d anvil", pos.X(), pos.Y(), pos.Z())
		msg, ok, has, elapsed := c.SendCommandResult(cmd, 3*time.Second)
		c.netLog("testforblock 回执: ok=%v has=%v msg=%q elapsed=%v cmd=%q", ok, has, msg, elapsed, cmd)
	}
	// 实验：官方点击时手里拿着石头（NetworkID 391, Count 1）。nc 默认 SyncHand 会把主手清成空手。
	if os.Getenv("NC_OFFICIAL_GIVE_STONE") != "" {
		if err := c.giveItem("stone", 1, 0); err != nil {
			return fmt.Errorf("官方点击实验：give stone 失败: %w", err)
		}
		time.Sleep(600 * time.Millisecond)
	}
	if os.Getenv("NC_SKIP_INV_SYNC") == "" {
		c.SyncHand(6 * time.Second)
	}
	x, y, z := c.Position()
	held := c.heldStack()
	// 官方 UseItemTransactionData 的手持物是不带自定义名称 NBT 的临时投影：
	// 抓包 rec1518 为 ItemType145 count64、NBTData 空、StackNetworkID=0。
	// give 回来的真实物品带 display.name，会多出约 18 字节，服务端会静默丢弃点击。
	held.StackNetworkID = 0
	held.Stack.NBTData = map[string]any{}
	held.Stack.CanBePlacedOn = nil
	held.Stack.CanBreak = nil
	if held.Stack.ItemType.NetworkID == 145 && held.Stack.Count > 0 {
		// 用全新结构体切断任何共享 NBT 引用；官方铁砧 HeldItem 是纯 {type145, count64}。
		held = protocol.ItemInstance{Stack: protocol.ItemStack{
			ItemType: protocol.ItemType{NetworkID: 145},
			Count:    held.Stack.Count,
			NBTData:  map[string]any{},
		}}
	}
	// 官方 UseItemTransactionData.HeldItem 的 StackNetworkID 恒为 0（HasNetworkID=false），
	// 物品靠 ItemType.NetworkID + NBT 标识；带上库存快照的 netID 会被服务端视为不一致并重置交互。
	held.StackNetworkID = 0
	held.Stack.HasNetworkID = false
	// NC_SKIP_ITEM_NBT 会丢掉服务端物品 NBT；普通 diamond_sword 的 NBT 至少含 Damage/RepairCost，
	// 否则 UseItem 的 HeldItem 与服务端不一致，会被判无效并触发背包重同步（看起来像剑消失）。
	if len(held.Stack.NBTData) == 0 && held.Stack.ItemType.NetworkID != 145 {
		// 官方抓包：/give 得到的普通钻石剑 HeldItem.NBTData 只有 Damage:0，不能多塞 RepairCost。
		held.Stack.NBTData = map[string]any{"Damage": int32(0)}
	}
	if os.Getenv("NC_OFFICIAL_GIVE_STONE") != "" && held.Stack.Count == 0 {
		// 背包跟踪器没看到刚 give 的石头时，按官方抓包构造同样的 HeldItem：NetworkID 391, Count 1。
		held = protocol.ItemInstance{Stack: protocol.ItemStack{
			ItemType: protocol.ItemType{NetworkID: 391},
			Count:    1,
			NBTData:  map[string]any{},
		}}
	}
	rid := c.runtimeID()

	var dx, dy, dz int32
	switch face {
	case 0:
		dy = -1
	case 1:
		dy = 1
	case 2:
		dz = -1
	case 3:
		dz = 1
	case 4:
		dx = -1
	case 5:
		dx = 1
	}
	resultPos := protocol.BlockPos{pos.X() + dx, pos.Y() + dy, pos.Z() + dz}

	c.netLog("-> [official] click (%d,%d,%d) face=%d rtid=%d held(net=%d,count=%d) pos=(%.1f,%.1f,%.1f)",
		pos.X(), pos.Y(), pos.Z(), face, rtid, held.StackNetworkID, held.Stack.Count, x, y, z)
	clicked := clickedPos(face)
	if v := os.Getenv("NC_FORCE_CLICKED"); v != "" {
		var cx, cy, cz float64
		if _, err := fmt.Sscanf(v, "%f,%f,%f", &cx, &cy, &cz); err == nil {
			clicked = mgl32.Vec3{float32(cx), float32(cy), float32(cz)}
		}
	}
	hotbarSlot := int32(0)
	if v := os.Getenv("NC_OFFICIAL_HOTBAR"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			hotbarSlot = int32(n)
			if err := c.selectHotbar(byte(hotbarSlot), protocol.ItemInstance{}); err == nil {
				time.Sleep(300 * time.Millisecond)
			}
		}
	}

	if os.Getenv("NC_CLICK_FLOWERS") != "" {
		// 参考 flowers-for-machines v1.7.2 bot_click.go：只发 InventoryTransaction(UseItem ClickBlock)，
		// 然后补两条 PlayerAuthInput 提交变化（不先发 PlayerAction/Animate，也不发 StopItemUseOn）。
		act := protocol.UseItemTransactionData{
			ActionType:       protocol.UseItemActionClickBlock,
			TriggerType:      protocol.TriggerTypePlayerInput,
			BlockPosition:    pos,
			BlockFace:        face,
			HotBarSlot:       hotbarSlot,
			HeldItem:         held,
			Position:         mgl32.Vec3{float32(x), float32(y), float32(z)},
			ClickedPosition:  clicked,
			BlockRuntimeID:   rtid,
			ClientPrediction: protocol.ClientPredictionSuccess,
		}
		it := &packet.InventoryTransaction{Actions: []protocol.InventoryAction{}, TransactionData: &act}
		if err := c.writeOut(it); err != nil {
			return fmt.Errorf("发 InventoryTransaction(ClickBlock) 失败: %w", err)
		}
		c.netLog("-> [flowers-click] 已发 UseItem ClickBlock，随后补两条 AuthInput")
		time.Sleep(100 * time.Millisecond)
		_ = c.sendAuthTick(nil)
		time.Sleep(100 * time.Millisecond)
		_ = c.sendAuthTick(nil)
		return nil
	}
	pa := &packet.PlayerAction{
		EntityRuntimeID: rid,
		ActionType:      protocol.PlayerActionStartItemUseOn,
		BlockPosition:   pos,
		ResultPosition:  resultPos,
		BlockFace:       face,
	}
	dumpOutPacket(c, pa)
	// 官方 2026-12-20 抓包（箱子/铁砧重新放置）：
	// 第一批 [Animate(源3), PlayerAction(StartItemUseOn), Animate(源2), InventoryTransaction]，
	// 约 24ms 后第二批 [PlayerAction(StopItemUseOn), PlayerAuthInput]。
	// 这里源号是协议线上的数值，不是 iota 常量名。
	an := &packet.Animate{
		ActionType:       packet.AnimateActionSwingArm,
		EntityRuntimeID:  rid,
		Data:             0,
		SwingSource:      uint8(3),
		SwingSourceExtra: true,
	}
	an2 := &packet.Animate{
		ActionType:       packet.AnimateActionSwingArm,
		EntityRuntimeID:  rid,
		Data:             0,
		SwingSource:      uint8(2),
		SwingSourceExtra: true,
	}
	act := protocol.UseItemTransactionData{
		ActionType:       protocol.UseItemActionClickBlock,
		TriggerType:      protocol.TriggerTypePlayerInput,
		BlockPosition:    pos,
		BlockFace:        face,
		HotBarSlot:       hotbarSlot,
		HeldItem:         held,
		Position:         mgl32.Vec3{float32(x), float32(y), float32(z)},
		ClickedPosition:  clicked,
		BlockRuntimeID:   rtid,
		ClientPrediction: protocol.ClientPredictionSuccess,
	}
	it := &packet.InventoryTransaction{
		Actions:         []protocol.InventoryAction{},
		TransactionData: &act,
	}
	dumpOutPacket(c, it)
	if err := c.writeBatchOut([]packet.Packet{an, pa, an2, it}); err != nil {
		return fmt.Errorf("发官方点击批次失败: %w", err)
	}
	// 抓包实测第一批到第二批间隔：箱子 23.873ms / 44.987ms，铁砧 26.858ms / 27.817ms。
	// 使用 25ms；随后同批提交 StopItemUseOn + PlayerAuthInput。
	time.Sleep(25 * time.Millisecond)
	stop := &packet.PlayerAction{
		EntityRuntimeID: rid,
		ActionType:      protocol.PlayerActionStopItemUseOn,
		BlockPosition:   resultPos,
	}
	if err := c.writeBatchOut([]packet.Packet{stop, c.buildOfficialAuthTick()}); err != nil {
		return fmt.Errorf("发 PlayerAction(StopItemUseOn) 失败: %w", err)
	}
	return nil
}

// sendOfficialAuthTick 发一条按官方抓包字段拼的 PlayerAuthInput：Flags=[50,52]（VerticalCollision、DownRight），
// InputMode=1、PlayMode=2、InteractionModel=0、Delta=(0,-0.0784,0)。用于 NC_NO_AUTH_INPUT=1 时在点击前
// 单独补一条合法输入（实验用 NC_OFFICIAL_AUTH_TICK=1 开启）。
func (c *Conn) buildOfficialAuthTick() *packet.PlayerAuthInput {
	x, y, z := c.Position()
	st := c.state()
	st.aimMu.Lock()
	yaw, pitch := st.yaw, st.pitch
	st.tick++
	tick := st.tick
	if v := os.Getenv("NC_OFFICIAL_TICK"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			if officialTickBase == 0 {
				officialTickBase = n
			}
			tick = officialTickBase + officialTickSeq
		}
	}
	officialTickSeq++
	st.aimMu.Unlock()

	flags := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
	flags.Set(packet.InputFlagVerticalCollision)
	// 2026-12-20 官方抓包所有互动/容器/改名批次的 AuthInput 都带 bit24。
	// V6 标准布局解码为 Flags=[24,50,52]，缺 bit24 或尾部错位都会被服务端踢。
	flags.Set(24)
	pk := &packet.PlayerAuthInput{
		Pitch:              pitch,
		Yaw:                yaw,
		Position:           mgl32.Vec3{float32(x), float32(y), float32(z)},
		MoveVector:         mgl32.Vec2{},
		HeadYaw:            yaw,
		InputData:          flags,
		InputMode:          packet.InputModeTouch,
		PlayMode:           packet.PlayModeScreen,
		InteractionModel:   packet.InteractionModelTouch,
		InteractPitch:      pitch,
		InteractYaw:        yaw,
		Tick:               tick,
		Delta:              mgl32.Vec3{},
		AnalogueMoveVector: mgl32.Vec2{},
		CameraOrientation:  mgl32.Vec3{0, 0, 1},
		RawMoveVector:      mgl32.Vec2{},
	}
	c.netLog("-> [official] auth tick=%d flags=[50,52] pos=(%.2f,%.2f,%.2f) yaw=%.2f pitch=%.2f", tick, x, y, z, yaw, pitch)
	return pk
}

// serverBlockRuntimeCandidates 在服务端 StartGame.Blocks 下发的方块表里按名字找候选 runtime ID（下标即 ID）。
func (c *Conn) serverBlockRuntimeCandidates(t containerTarget) []uint32 {
	if c.grab == nil {
		return nil
	}
	g := c.grab
	name := strings.TrimPrefix(t.Name, "minecraft:")
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := g.pal.FindByName(name)
	for _, rid := range out {
		if e, ok := g.pal.Get(rid); ok {
			c.netLog("   server palette %s rid=%d states=%s", e.Name, rid, e.States)
		}
	}
	return out
}

// dumpOutPacket 在 NC_DUMP_PKT=1 时打印包 ID + payload 的十六进制（与 gophertunnel WritePacket 的编码一致）。
func dumpOutPacket(c *Conn, pk packet.Packet) {
	if os.Getenv("NC_DUMP_PKT") == "" {
		return
	}
	var b bytes.Buffer
	hdr := &packet.Header{PacketID: pk.ID()}
	if err := hdr.Write(&b); err != nil {
		return
	}
	pk.Marshal(protocol.NewWriter(&b, 0))
	c.netLog("DUMP %T len=%d hex=%s", pk, b.Len(), hex.EncodeToString(b.Bytes()))
}
