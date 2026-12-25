package dial

// 容器填充 -- 带「物品改名 / 附魔」的正规链路。
//
// 为什么 replaceitem 不够
// ----------------------
// `replaceitem block <x> <y> <z> slot.container <槽> <物品> <数量> <数据值>` 只写
// 「物品名 + 数量 + 数据值」，**没有任何 NBT 参数** -- 服务端也不接受组件语法
// （实测 {"minecraft:custom_name":...} 无回执）。所以改名 / 附魔永远丢。
//
// 官方客户端怎么做的
// ------------------
//
//	改名：铁砧窗口 + ItemStackRequest
//	      背包槽 --Take--> 铁砧输入槽（容器 0 / 槽 1）
//	      CraftRecipeOptional(FilterStrings=[新名字]) + Consume(输入槽) + Place(产出槽 60/50 -> 背包槽)
//	      （cmd/anvil/main.go 已在本服跑通过这条链路）
//	附魔：/enchant @s <附魔数字 ID> <等级>，对**手持**物品生效；
//	      数字 ID 与 NBT 里 tag.ench[].id 是同一套编号，直接透传
//	放进容器：右键容器拿窗口 ID（ContainerOpen）->
//	      ItemStackRequest Place（背包槽 -> 容器槽，容器 ID 按方块种类查）-> ContainerClose
//	      物品带着改名 / 附魔后的 NBT 一起过去
//
// 物品从哪来：`give @s <物品> <数量> <数据值>`。**必须用 give**：
// replaceitem 不触发 InventoryTransaction，客户端拿不到 StackNetworkID，
// 而 ItemStackRequest 里的 StackNetworkID 一旦是 0 就会被判 InvalidItemNetId。

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// 协议容器名（Bedrock FullContainerName.ContainerID，取值来自 PhoenixBuilder 的实测表）
const (
	contAnvilInput    = byte(0)  // 铁砧输入
	contInventory     = byte(12) // 随身背包（含快捷栏，槽位 0-35）
	contHotBar        = byte(28) // 快捷栏（部分响应里用这个 ID）
	contFurnace       = byte(25) // 熔炉
	contSmoker        = byte(28) // 烟熏炉
	contShulkerBox    = byte(30) // 潜影盒
	contBlastFurnace  = byte(45) // 高炉
	contBarrel        = byte(58) // 木桶
	contBrewingStand  = byte(59) // 酿造台
	contGeneric       = byte(7)  // 箱子 / 陷阱箱 / 漏斗 / 发射器 / 投掷器
	contCreatedOutput = byte(60) // 铁砧的虚拟产出槽
)

const (
	// anvilInputSlot 铁砧窗口里的输入槽
	anvilInputSlot = byte(1)
	// createdOutputSlot 铁砧虚拟产出槽
	createdOutputSlot = byte(50)
	// hotbarSize 快捷栏槽位数（只有这些能被选为「手持」）
	hotbarSize = 9
	// inventorySize 随身背包槽位数
	inventorySize = 36
	// fillBatch 一批最多准备多少件（改名后的物品先塞进背包 9..35）
	fillBatch = 27
)

var (
	// giveTimeout 等「give 之后物品进背包」的超时
	giveTimeout = 3 * time.Second
	// stackReqTimeout 等 ItemStackResponse 的超时
	stackReqTimeout = 15 * time.Second
)

// ContainerItem 一件要放进容器的物品（对应 NBT 里 Items 的一条）
type ContainerItem struct {
	Name       string
	Count      int
	Data       int
	Slot       int
	CustomName string
	// Enchants 附魔：键可以是数字 ID（"26"）也可以是名字（"mending"）
	Enchants map[string]int
}

// needsRename 这件物品是否需要走铁砧
func (it ContainerItem) needsRename() bool { return strings.TrimSpace(it.CustomName) != "" }

// enchantByName 附魔名 -> 数字 ID（Bedrock 0 基编号，与 NBT 的 tag.ench[].id 一致）
var enchantByName = map[string]int{
	"protection": 0, "fire_protection": 1, "feather_falling": 2, "blast_protection": 3,
	"projectile_protection": 4, "thorns": 5, "respiration": 6, "depth_strider": 7,
	"aqua_affinity": 8, "sharpness": 9, "smite": 10, "bane_of_arthropods": 11,
	"knockback": 12, "fire_aspect": 13, "looting": 14, "efficiency": 15,
	"silk_touch": 16, "unbreaking": 17, "fortune": 18, "power": 19, "punch": 20,
	"flame": 21, "infinity": 22, "luck_of_the_sea": 23, "lure": 24,
	"frost_walker": 25, "mending": 26, "binding_curse": 27, "vanishing_curse": 28,
	"impaling": 29, "riptide": 30, "loyalty": 31, "channeling": 32, "multishot": 33,
	"piercing": 34, "quick_charge": 35, "soul_speed": 36, "swift_sneak": 37,
}

// enchantID 解析附魔键
func enchantID(key string) (int, bool) {
	k := strings.TrimPrefix(strings.TrimSpace(key), "minecraft:")
	if k == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(k); err == nil {
		return n, true
	}
	if id, ok := enchantByName[k]; ok {
		return id, true
	}
	return 0, false
}

// containerIDOf 方块名 -> 协议容器 ID（ItemStackRequest 里定位槽位用）
func containerIDOf(blockName string) byte {
	base := strings.TrimPrefix(blockName, "minecraft:")
	if i := strings.IndexAny(base, "[ "); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "barrel":
		return contBarrel
	case "shulker_box", "undyed_shulker_box",
		"white_shulker_box", "orange_shulker_box", "magenta_shulker_box", "light_blue_shulker_box",
		"yellow_shulker_box", "lime_shulker_box", "pink_shulker_box", "gray_shulker_box",
		"light_gray_shulker_box", "cyan_shulker_box", "purple_shulker_box", "blue_shulker_box",
		"brown_shulker_box", "green_shulker_box", "red_shulker_box", "black_shulker_box":
		return contShulkerBox
	case "furnace", "lit_furnace":
		return contFurnace
	case "blast_furnace", "lit_blast_furnace":
		return contBlastFurnace
	case "smoker", "lit_smoker":
		return contSmoker
	case "brewing_stand":
		return contBrewingStand
	case "anvil", "chipped_anvil", "damaged_anvil":
		// 铁砧走 renameInAnvil 的专用容器 ID（0 = AnvilInput），不参与通用摆放，
		// 给一个不会与任何真实容器撞车的值。
		return 0xFF
	}
	return contGeneric
}

// parseBlockTarget 把 minecraft:chest["facing_direction"=3] 拆成名字 + 状态表
//
// 状态表只用来查 NEMC 运行时 ID（服务端校验客户端看到的世界是否一致）。
func parseBlockTarget(name string) containerTarget {
	t := containerTarget{Name: name, States: map[string]any{}}
	open := strings.Index(name, "[")
	if open < 0 {
		return t
	}
	t.Name = name[:open]
	body := strings.TrimSuffix(name[open+1:], "]")
	for _, part := range strings.Split(body, ",") {
		part = strings.TrimSpace(part)
		eq := strings.Index(part, "=")
		if eq <= 0 {
			continue
		}
		k := strings.Trim(strings.TrimSpace(part[:eq]), `"`)
		v := strings.Trim(strings.TrimSpace(part[eq+1:]), `"`)
		if k == "" {
			continue
		}
		t.States[k] = v
	}
	return t
}

// -- 窗口 ---------------------------------------------------------

// OpenContainer 右键点开 (pos) 处的容器，返回服务端分配的窗口 ID。
//
// 内部先把自己摆到方块旁对准（服务端要校验视线与触及距离），再走官方的
// 「按下 -> 交互 -> 抬起」点击，等 ContainerOpen。每次 1.5s，最多 5 次，换面试。
//
// target 可选：传了就能填准 BlockRuntimeID（按状态区分的运行时 ID）
// 与容器 ID（箱子 7 / 木桶 58 / 潜影盒 30 ...）。
func (c *Conn) OpenContainer(pos protocol.BlockPos, target ...containerTarget) (uint32, error) {
	if c.Dead() {
		return 0, fmt.Errorf("连接已断开")
	}
	t := containerTarget{}
	if len(target) > 0 {
		t = target[0]
	}
	t = withDefaultTarget(t)
	c.startPositionSync()
	if os.Getenv("NC_USE_EXISTING") == "" && os.Getenv("NC_BLIND_HOTBAR") == "" {
		if err := c.clearHand(); err != nil {
			return 0, err
		}
	}

	st := c.state()
	var lastErr error
	faces := []int32{horizontalFaces[0], horizontalFaces[1], horizontalFaces[2], horizontalFaces[3]}
	if strings.EqualFold(strings.TrimPrefix(t.Name, "minecraft:"), "anvil") {
		// 先试官方抓包 rec1518 成功的 Face4；首个事务仍手持真实铁砧64的干净投影，
		// 若先点其他面，服务端背包重同步会把主手清空，后续 Face4 已丢失官方姿态。
		faces = []int32{4, 3, 2, 5, 0}
	}
	for i := 0; i < len(faces); i++ {
		face := faces[i]
		// 丢掉上一次遗留的 ContainerOpen
		for {
			select {
			case <-st.cont:
				continue
			default:
			}
			break
		}
		if err := c.clickAt(pos, face, t); err != nil {
			return 0, err
		}
		if os.Getenv("NC_ASSUME_OPEN") != "" {
			const assumedWin = 5 // 官方铁砧 ContainerClose 抓包里的 WindowID=5
			// 不登记假窗口（st.winBlock），保留窗口 0 的背包跟踪，让 give 的结果能被 waitNewStack 看到。
			c.netLog("假定容器已打开（NC_ASSUME_OPEN）：(%d,%d,%d) face=%d window=%d", pos.X(), pos.Y(), pos.Z(), face, assumedWin)
			return assumedWin, nil
		}
		win, ok := c.waitContainerOpen(pos, clickTimeout)
		if ok {
			st.mu.Lock()
			st.winBlock[win] = t
			st.mu.Unlock()
			c.netLog("容器已打开 (%d,%d,%d) window=%d 容器ID=%d",
				pos.X(), pos.Y(), pos.Z(), win, containerIDOf(t.Name))
			return win, nil
		}
		lastErr = fmt.Errorf("服务端没有回 ContainerOpen（(%d,%d,%d) face=%d 第 %d 次）",
			pos.X(), pos.Y(), pos.Z(), face, i+1)
		c.netLog("%v", lastErr)
	}
	return 0, lastErr
}

// CloseContainer 关闭已打开的容器
func (c *Conn) CloseContainer(windowID uint32) error {
	if err := c.writeOut(&packet.ContainerClose{
		WindowID:   byte(windowID),
		ServerSide: false,
	}); err != nil {
		return fmt.Errorf("关闭容器失败: %w", err)
	}
	c.netLog("-> ContainerClose window=%d", windowID)
	return nil
}

// waitContainerOpen 等坐标匹配的 ContainerOpen
func (c *Conn) waitContainerOpen(pos protocol.BlockPos, timeout time.Duration) (uint32, bool) {
	st := c.state()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev := <-st.cont:
			if ev.Position != (protocol.BlockPos{}) && ev.Position != pos {
				continue
			}
			return ev.WindowID, true
		case <-timer.C:
			return 0, false
		}
	}
}

// withDefaultTarget 方块名缺失时补一个（拿不到状态就不填运行时 ID）
func withDefaultTarget(t containerTarget) containerTarget {
	if t.Name == "" {
		t.Name = "minecraft:chest"
	}
	if t.States == nil {
		t.States = map[string]any{}
	}
	return t
}

// containerIDForWindow 反查已打开窗口的协议容器 ID
func (c *Conn) containerIDForWindow(windowID uint32) byte {
	st := c.state()
	st.mu.Lock()
	t, ok := st.winBlock[windowID]
	st.mu.Unlock()
	if !ok {
		return contGeneric
	}
	return containerIDOf(t.Name)
}

// -- ItemStackRequest 基础件 ---------------------------------------

// nextRequestID 取一个 ItemStackRequest 的请求 ID（服务端按它回包）
func (c *Conn) nextRequestID() int32 {
	st := c.state()
	st.mu.Lock()
	st.reqID++
	id := st.reqID
	st.mu.Unlock()
	return id
}

// sri 构造一个槽位坐标
func sri(container, slot byte, netID int32) protocol.StackRequestSlotInfo {
	return protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: container},
		Slot:           slot,
		StackNetworkID: netID,
	}
}

// takeAction / placeAction 构造转移类动作。
//
// gophertunnel 的 transferStackRequestAction 是未导出结构体，复合字面量里不能写
// 提升字段（Count/Source/Destination），只能先建空结构再赋值 -- 与
// cmd/anvil/main.go 里的写法一致。
func takeAction(count byte, from, to protocol.StackRequestSlotInfo) *protocol.TakeStackRequestAction {
	a := &protocol.TakeStackRequestAction{}
	a.Count, a.Source, a.Destination = count, from, to
	return a
}

func placeAction(count byte, from, to protocol.StackRequestSlotInfo) *protocol.PlaceStackRequestAction {
	a := &protocol.PlaceStackRequestAction{}
	a.Count, a.Source, a.Destination = count, from, to
	return a
}

// stackRequest 发一条 ItemStackRequest 并等这条请求的响应。
//
// 返回的响应 Status 一定是 OK（否则带错误返回），调用方从
// ContainerInfo 里取新的 StackNetworkID。
func (c *Conn) stackRequest(req protocol.ItemStackRequest, timeout time.Duration) (protocol.ItemStackResponse, error) {
	st := c.state()
	ch := make(chan protocol.ItemStackResponse, 1)
	st.mu.Lock()
	st.isr[req.RequestID] = ch
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.isr, req.RequestID)
		st.mu.Unlock()
	}()

	// 官方 1.21.130 Windows 抓包：ItemStackRequest(147) 与 PlayerAuthInput(144)
	// 在同一个压缩批次中发出；不能逐包 writeOut，否则收包循环可能在中间刷新。
	isr := &packet.ItemStackRequest{
		Requests: []protocol.ItemStackRequest{req},
	}
	var err error
	if c.sink != nil {
		// 离线单测保持只观察业务包。
		err = c.writeOut(isr)
	} else {
		err = c.writeBatchOut([]packet.Packet{isr, c.buildOfficialAuthTick()})
	}
	if err != nil {
		return protocol.ItemStackResponse{}, fmt.Errorf("发 ItemStackRequest 失败: %w", err)
	}
	c.netLog("-> ItemStackRequest req=%d actions=%s", req.RequestID, describeActions(req.Actions))

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.Status != protocol.ItemStackResponseStatusOK {
			return r, fmt.Errorf("服务端拒绝 ItemStackRequest req=%d：status=%d（%s）",
				req.RequestID, r.Status, stackStatusName(r.Status))
		}
		return r, nil
	case <-timer.C:
		return protocol.ItemStackResponse{}, fmt.Errorf("等 ItemStackResponse 超时（req=%d）", req.RequestID)
	}
}

// moveStack 用 Place 动作把一批物品从一个槽挪到另一个槽
func (c *Conn) moveStack(count byte, src, dst protocol.StackRequestSlotInfo) (protocol.ItemStackResponse, error) {
	return c.stackRequest(protocol.ItemStackRequest{
		RequestID: c.nextRequestID(),
		Actions: []protocol.StackRequestAction{
			placeAction(count, src, dst),
		},
	}, stackReqTimeout)
}

// -- 取物 / 附魔 / 改名 -------------------------------------------

// giveItem 用 give 拿物品（只有 give 会带真实 StackNetworkID）
func (c *Conn) giveItem(name string, count, data int) error {
	if count <= 0 {
		count = 1
	}
	item := strings.TrimSpace(name)
	if item == "" {
		return fmt.Errorf("物品名为空")
	}
	// give 的 item 参数不能带 minecraft: 前缀，写实际名字（diamond_sword）。
	item = strings.TrimPrefix(item, "minecraft:")
	return c.sendCmd(fmt.Sprintf("give @s %s %d %d", item, count, data))
}

// waitNewStack 等背包里出现一个「之前没有的」物品栈
//
// before 是 give 之前的快照：同槽位 netID 没变就不算新物品。
func (c *Conn) waitNewStack(before map[byte]protocol.ItemInstance, timeout time.Duration) (byte, protocol.ItemInstance, bool) {
	deadline := time.Now().Add(timeout)
	for {
		if slot, it, ok := c.diffNewStack(before); ok {
			return slot, it, true
		}
		if time.Now().After(deadline) {
			return 0, protocol.ItemInstance{}, false
		}
		time.Sleep(80 * time.Millisecond)
	}
}

// diffNewStack 找出快照里新出现 / 变化过的物品栈（优先热栏）
func (c *Conn) diffNewStack(before map[byte]protocol.ItemInstance) (byte, protocol.ItemInstance, bool) {
	now := c.Inventory()
	check := func(slot byte) (byte, protocol.ItemInstance, bool) {
		it, ok := now[slot]
		if !ok || it.Stack.Count == 0 || it.StackNetworkID == 0 {
			return 0, protocol.ItemInstance{}, false
		}
		if b, had := before[slot]; had && b.StackNetworkID == it.StackNetworkID {
			return 0, protocol.ItemInstance{}, false
		}
		return slot, it, true
	}
	for slot := byte(0); slot < hotbarSize; slot++ {
		if s, it, ok := check(slot); ok {
			return s, it, true
		}
	}
	for slot := byte(hotbarSize); slot < inventorySize; slot++ {
		if s, it, ok := check(slot); ok {
			return s, it, true
		}
	}
	return 0, protocol.ItemInstance{}, false
}

// enchantHeld 对当前手持物品附魔（/enchant 只对「手持」生效，必须先选中该槽）
func (c *Conn) enchantHeld(enchants map[string]int) error {
	if len(enchants) == 0 {
		return nil
	}
	for key, lvl := range enchants {
		if lvl <= 0 {
			lvl = 1
		}
		id, ok := enchantID(key)
		if !ok {
			c.netLog("跳过无法识别的附魔 %q", key)
			continue
		}
		if err := c.sendCmd(fmt.Sprintf("enchant @s %d %d", id, lvl)); err != nil {
			return fmt.Errorf("附魔命令失败（%s=%d）: %w", key, lvl, err)
		}
		c.netLog("-> enchant @s %d %d（%s）", id, lvl, key)
	}
	time.Sleep(200 * time.Millisecond)
	return nil
}

// refreshStack 等某个槽位的 netID 变化（附魔 / 改名之后服务端会推新 netID）
func (c *Conn) refreshStack(slot byte, oldNetID int32, timeout time.Duration) (protocol.ItemInstance, bool) {
	deadline := time.Now().Add(timeout)
	for {
		it, ok := c.slotOf(0, slot)
		if ok && it.Stack.Count > 0 && it.StackNetworkID != 0 && it.StackNetworkID != oldNetID {
			return it, true
		}
		if time.Now().After(deadline) {
			if ok && it.Stack.Count > 0 {
				return it, true
			}
			return protocol.ItemInstance{}, false
		}
		time.Sleep(80 * time.Millisecond)
	}
}

// prepareItem 把一件物品弄进背包（give + 附魔 + 可选铁砧改名），返回它最终所在槽位与物品栈。
//
// anvilWin 非 0 表示铁砧窗口已经开着（改名直接用这个窗口，省一次开关）。
// 目标槽位固定为热栏 0：give 落进第一个空槽，我们把 0 号槽留空就能保证这一点。
func (c *Conn) prepareItem(it ContainerItem, anvilWin uint32) (byte, protocol.ItemInstance, error) {
	count := it.Count
	if count <= 0 {
		count = 1
	}
	var slot byte
	var inst protocol.ItemInstance
	if os.Getenv("NC_BLIND_HOTBAR") != "" {
		// 盲操作：不读服务端背包快照，直接用指令把物品放到快捷栏 0 号槽（Container 29 / Slot 0）。
		nm := strings.TrimPrefix(it.Name, "minecraft:")
		cmd := fmt.Sprintf("replaceitem entity @s slot.hotbar 0 minecraft:%s %d %d", nm, count, it.Data)
		if err := c.sendCmd(cmd); err != nil {
			return 0, protocol.ItemInstance{}, err
		}
		time.Sleep(500 * time.Millisecond)
		slot = 0
		// 钻石剑 NetworkID=348，Count=1；StackNetworkID 先填 0，看服务端 ItemStackResponse 是否接受。
		inst = protocol.ItemInstance{Stack: protocol.ItemStack{
			ItemType: protocol.ItemType{NetworkID: 348},
			Count:    1,
			NBTData:  map[string]any{},
		}}
		if v := os.Getenv("NC_BLIND_SN"); v != "" {
			var sn int
			if _, err := fmt.Sscanf(v, "%d", &sn); err == nil {
				inst.StackNetworkID = int32(sn)
			}
		}
		c.netLog("盲操作：已把 %s 放到热栏 0（29/0），StackNetworkID=%d", nm, inst.StackNetworkID)
	} else if os.Getenv("NC_USE_EXISTING") != "" {
		// 官方客户端“打开背包”抓包：Interact{ActionType:6, TargetEntityRuntimeID:自己}。
		// 发它之后服务端会下发 InventoryContent/InventorySlot 背包信息。
		if os.Getenv("NC_OPEN_INV_PACKET") != "" {
			if err := c.writeOut(&packet.Interact{ActionType: 6, TargetEntityRuntimeID: c.runtimeID()}); err != nil {
				return 0, protocol.ItemInstance{}, fmt.Errorf("发送打开背包 Interact 失败: %w", err)
			}
			time.Sleep(1000 * time.Millisecond)
			c.netLog("已发送打开背包 Interact(ActionType=6)")
		}
		// 直接使用背包里已有的物品（例如用户先手动/命令放好的钻石剑），不再 clear/give。
		s, got, ok := c.FindItem()
		if !ok {
			return 0, protocol.ItemInstance{}, fmt.Errorf("NC_USE_EXISTING：背包里找不到可用物品")
		}
		slot, inst = s, got
		c.netLog("使用背包已有物品：槽 %d netID=%d count=%d", slot, inst.StackNetworkID, inst.Stack.Count)
	} else {
		before := c.Inventory()
		if os.Getenv("NC_USE_REPLACEITEM_HOTBAR") != "" {
			// 直接放进热栏 0 号槽，避免 give 到背包任意位置后再用 ItemStackRequest 挪（假定窗口打开时可能无效）。
			nm := strings.TrimPrefix(it.Name, "minecraft:")
			cmd := fmt.Sprintf("replaceitem entity @s slot.hotbar 0 minecraft:%s %d %d", nm, count, it.Data)
			if err := c.sendCmd(cmd); err != nil {
				return 0, protocol.ItemInstance{}, err
			}
		} else if err := c.giveItem(it.Name, count, it.Data); err != nil {
			return 0, protocol.ItemInstance{}, err
		}
		var ok bool
		slot, inst, ok = c.waitNewStack(before, giveTimeout)
		if !ok {
			return 0, protocol.ItemInstance{}, fmt.Errorf("give 之后没等到物品进背包（%s x%d）", it.Name, count)
		}
	}
	// 不在热栏就先挪到 0 号槽（/enchant 只能作用在手握的槽）
	if slot >= hotbarSize {
		resp, err := c.moveStack(byte(inst.Stack.Count),
			sri(contInventory, slot, inst.StackNetworkID),
			sri(contInventory, 0, 0))
		if err != nil {
			return 0, protocol.ItemInstance{}, fmt.Errorf("挪到热栏失败: %w", err)
		}
		inst = instFromResponse(resp, 0, inst)
		slot = 0
	}
	if err := c.selectHotbar(slot, inst); err != nil {
		return 0, protocol.ItemInstance{}, err
	}
	time.Sleep(120 * time.Millisecond)

	if err := c.enchantHeld(it.Enchants); err != nil {
		return 0, protocol.ItemInstance{}, err
	}
	if len(it.Enchants) > 0 {
		if fresh, ok := c.refreshStack(slot, inst.StackNetworkID, 1500*time.Millisecond); ok {
			inst = fresh
			if err := c.selectHotbar(slot, inst); err != nil {
				return 0, protocol.ItemInstance{}, err
			}
		} else {
			c.netLog("附魔之后没收到新的物品栈（槽 %d），沿用 netID=%d", slot, inst.StackNetworkID)
		}
	}

	if it.needsRename() {
		if anvilWin == 0 {
			return 0, protocol.ItemInstance{}, fmt.Errorf("需要改名但没有打开的铁砧窗口（%s -> %q）", it.Name, it.CustomName)
		}
		renamed, err := c.renameInAnvil(anvilWin, slot, inst, it.CustomName)
		if err != nil {
			return 0, protocol.ItemInstance{}, err
		}
		inst = renamed
	}
	return slot, inst, nil
}

// instFromResponse 从 ItemStackResponse 里取某槽位改动后的物品栈
func instFromResponse(resp protocol.ItemStackResponse, slot byte, fallback protocol.ItemInstance) protocol.ItemInstance {
	for _, ci := range resp.ContainerInfo {
		for _, si := range ci.SlotInfo {
			if si.Slot == slot && si.Count > 0 {
				out := fallback
				out.StackNetworkID = si.StackNetworkID
				out.Stack.Count = uint16(si.Count)
				return out
			}
		}
	}
	return fallback
}

// renameInAnvil 用已打开的铁砧把 slot 处的物品改名，改完放回原槽。
//
// 包序（与 cmd/anvil/main.go 在本服验证过的一致）：
//
//	#1 Take  背包槽 -> 铁砧输入槽（容器 0 / 槽 1）
//	#2 CraftRecipeOptional(RecipeNetworkID=0, FilterStringIndex=0)
//	   + Consume(铁砧输入槽) + Place(产出槽 60/50 -> 背包槽)
//	   FilterStrings = [新名字]
func (c *Conn) renameInAnvil(anvilWin uint32, slot byte, inst protocol.ItemInstance, name string) (protocol.ItemInstance, error) {
	count := byte(inst.Stack.Count)
	// 最新官方抓包 capture_all_c2s rec2076：剑已在快捷栏 0（Container 29/Slot0）时，
	// 官方直接发 Place(29/slot -> 0/1 铁砧输入槽)，不必经过 60 光标容器。
	if _, err := c.stackRequest(protocol.ItemStackRequest{
		RequestID: c.nextRequestID(),
		Actions: []protocol.StackRequestAction{
			placeAction(count,
				sri(29, slot, inst.StackNetworkID),
				sri(contAnvilInput, anvilInputSlot, 0)),
		},
	}, stackReqTimeout); err != nil {
		return protocol.ItemInstance{}, fmt.Errorf("把物品放进铁砧输入槽失败: %w", err)
	}
	// 官方抓包 rec2077：Place 到铁砧输入槽成功后紧跟
	// Interact{ActionType:4} + MobEquipment(NewItem=空, InventorySlot/HotBarSlot=原热栏槽)。
	_ = c.writeOut(&packet.Interact{ActionType: 4})
	_ = c.writeOut(&packet.MobEquipment{
		EntityRuntimeID: c.runtimeID(),
		NewItem:         protocol.ItemInstance{},
		InventorySlot:   slot,
		HotBarSlot:      slot,
		WindowID:        0,
	})

	// 铁砧里的物品（服务端会推窗口内容；没推就用我们自己算的 netID 兜底）
	inAnvil, ok := c.slotOf(anvilWin, anvilInputSlot)
	if !ok || inAnvil.Stack.Count == 0 || inAnvil.StackNetworkID == 0 {
		inAnvil = inst
	}

	// #2 改名并取回背包
	reqID := c.nextRequestID()
	resp, err := c.stackRequest(protocol.ItemStackRequest{
		RequestID: reqID,
		Actions: []protocol.StackRequestAction{
			&protocol.CraftRecipeOptionalStackRequestAction{
				RecipeNetworkID:   0,
				FilterStringIndex: 0,
			},
			&protocol.ConsumeStackRequestAction{
				DestroyStackRequestAction: protocol.DestroyStackRequestAction{
					Count:  byte(inAnvil.Stack.Count),
					Source: sri(contAnvilInput, anvilInputSlot, inAnvil.StackNetworkID),
				},
			},
			// 产出槽的 netID 用本次请求 ID -- 与官方客户端 / PhoenixBuilder 一致
			placeAction(byte(inAnvil.Stack.Count),
				sri(contCreatedOutput, createdOutputSlot, reqID),
				sri(contInventory, slot, 0)),
		},
		FilterStrings: []string{name},
		FilterCause:   3, // 官方改名请求实测：FilterStrings=[新名字]、FilterCause=3
	}, stackReqTimeout)
	if err != nil {
		return protocol.ItemInstance{}, fmt.Errorf("铁砧改名失败（%q）: %w", name, err)
	}
	out := instFromResponse(resp, slot, inAnvil)
	out.Stack.Count = uint16(count)
	c.netLog("铁砧改名完成：槽 %d -> %q（netID=%d）", slot, name, out.StackNetworkID)
	return out, nil
}

// -- 摆放阶段 -----------------------------------------------------

// putStack 把背包 slot 处的物品放进容器槽 containerSlot
func (c *Conn) putStack(windowID uint32, containerSlot int, slot byte, inst protocol.ItemInstance) error {
	contID := c.containerIDForWindow(windowID)
	// 目标槽里原本的东西（空槽 netID = 0）
	destNetID := int32(0)
	if dst, ok := c.slotOf(windowID, byte(containerSlot)); ok && dst.Stack.Count > 0 {
		destNetID = dst.StackNetworkID
	}
	_, err := c.moveStack(byte(inst.Stack.Count),
		sri(contInventory, slot, inst.StackNetworkID),
		sri(contID, byte(containerSlot), destNetID),
	)
	if err != nil {
		return fmt.Errorf("把物品放进容器槽 %d 失败: %w", containerSlot, err)
	}
	return nil
}

// -- 对外：单件 ---------------------------------------------------

// PutItem 把一件（可改名 / 可附魔的）物品放进指定容器的指定槽。
//
// 链路：give 取物 ->（有附魔）/enchant ->（有自定义名）铁砧改名 -> ItemStackRequest Place。
// 需要改名时会在容器 / 机器人上方临时搭一个铁砧（见 anvilSpot），用完拆掉。
func (c *Conn) PutItem(windowID uint32, slot int, itemName string, count int, customName string, enchants map[string]int) error {
	it := ContainerItem{
		Name:       itemName,
		Count:      count,
		Slot:       slot,
		CustomName: customName,
		Enchants:   enchants,
	}
	return c.putContainerItem(windowID, it, protocol.BlockPos{})
}

// putContainerItem 单件摆放（near 用于定位临时铁砧；零值表示用机器人当前位置）
func (c *Conn) putContainerItem(windowID uint32, it ContainerItem, near protocol.BlockPos) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	c.startPositionSync()
	defer c.stopPositionSync()

	anvilWin := uint32(0)
	cleanup := func() {}
	if it.needsRename() {
		win, done, err := c.openAnvil(near)
		if err != nil {
			return err
		}
		anvilWin, cleanup = win, done
	}
	defer cleanup()

	slot, inst, err := c.prepareItem(it, anvilWin)
	if err != nil {
		return err
	}
	if anvilWin != 0 {
		_ = c.CloseContainer(anvilWin)
	}
	return c.putStack(windowID, it.Slot, slot, inst)
}

// -- 对外：整容器 -------------------------------------------------

// FillContainer 把一批物品填进 (pos) 处的容器。
//
// 分批（每批 fillBatch 件）来做，每批只在开头开一次铁砧、一次容器：
//
//	阶段一：clear -> 开铁砧 -> 逐件 give/附魔/改名（改名后的先塞进背包 9..35）
//	阶段二：开容器 -> 逐件 Place（背包槽 -> 容器槽）
//
// 这样 27 格的箱子只需要 2 次开窗点击，而不是每件物品两次。
func (c *Conn) FillContainer(pos protocol.BlockPos, blockName string, items []ContainerItem) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	if len(items) == 0 {
		return nil
	}
	target := parseBlockTarget(blockName)
	c.startPositionSync()
	defer c.stopPositionSync()

	if os.Getenv("NC_USE_EXISTING") != "" {
		// 开铁砧前先把服务端的当前热栏槽切到已有物品所在的槽（官方客户端也是先手持该物品再点铁砧）。
		if s, it, ok := c.FindItem(); ok {
			if err := c.selectHotbar(s, it); err != nil {
				return fmt.Errorf("选中已有物品热栏失败: %w", err)
			}
			c.netLog("开窗前选中热栏槽 %d（netID=%d count=%d）", s, it.StackNetworkID, it.Stack.Count)
		}
	}

	if os.Getenv("NC_USE_EXISTING") == "" {
		if err := c.clearHand(); err != nil {
			return err
		}
		// 清空背包：既让 give 稳定落进 0 号槽，也免得残留物品干扰 netID 判断
		if err := c.sendCmd("clear @s"); err != nil {
			return fmt.Errorf("清空背包失败: %w", err)
		}
		time.Sleep(200 * time.Millisecond)
	}

	for start := 0; start < len(items); start += fillBatch {
		end := start + fillBatch
		if end > len(items) {
			end = len(items)
		}
		if err := c.fillBatchAt(pos, target, items[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// fillBatchAt 处理一批（≤ fillBatch 件）
func (c *Conn) fillBatchAt(pos protocol.BlockPos, target containerTarget, batch []ContainerItem) error {
	// 阶段一：需要改名的先统一改名，塞进背包 9..35（把热栏 0 空出来给下一件 give）
	held := make(map[int]byte, len(batch)) // 批内下标 -> 背包槽
	stacks := make(map[int]protocol.ItemInstance, len(batch))
	needRename := false
	for _, it := range batch {
		if it.needsRename() {
			needRename = true
			break
		}
	}
	preSlot := map[int]byte{}
	preInst := map[int]protocol.ItemInstance{}
	if needRename {
		if os.Getenv("NC_PRESTOCK") != "" {
			// 按用户说明的顺序：点击铁砧之前先把要改名的物品 give 进背包（不在开窗后 give）。
			for i, it := range batch {
				if !it.needsRename() {
					continue
				}
				count := it.Count
				if count <= 0 {
					count = 1
				}
				before := c.Inventory()
				if err := c.giveItem(it.Name, count, it.Data); err != nil {
					return err
				}
				slot, inst, ok := c.waitNewStack(before, giveTimeout)
				if !ok {
					return fmt.Errorf("点击前 give 后没等到物品进背包（%s x%d）", it.Name, count)
				}
				preSlot[i] = slot
				preInst[i] = inst
				c.netLog("预放物品进背包：%s -> 槽 %d netID=%d", it.Name, slot, inst.StackNetworkID)
			}
		}
		win, cleanup, err := c.openAnvil(pos)
		if err != nil {
			return err
		}
		defer cleanup()
		nextFree := byte(hotbarSize)
		for i, it := range batch {
			if !it.needsRename() {
				continue
			}
			var slot byte
			var inst protocol.ItemInstance
			if pre, ok := preInst[i]; ok {
				slot = preSlot[i]
				inst = pre
				inst, err = c.renameInAnvil(win, slot, inst, it.CustomName)
			} else {
				slot, inst, err = c.prepareItem(it, win)
			}
			if err != nil {
				return err
			}
			if nextFree < inventorySize {
				resp, err2 := c.moveStack(byte(inst.Stack.Count),
					sri(contInventory, slot, inst.StackNetworkID),
					sri(contInventory, nextFree, 0))
				if err2 == nil {
					inst = instFromResponse(resp, nextFree, inst)
					held[i] = nextFree
					stacks[i] = inst
					nextFree++
					continue
				}
				c.netLog("改名后挪槽失败（保持原槽 %d）: %v", slot, err2)
			}
			held[i] = slot
			stacks[i] = inst
		}
		_ = c.CloseContainer(win)
	}

	// 阶段二：开容器，逐件放进去
	win, err := c.OpenContainer(pos, target)
	if err != nil {
		return err
	}
	defer func() { _ = c.CloseContainer(win) }()

	for i, it := range batch {
		if slot, ok := held[i]; ok {
			if err := c.putStack(win, it.Slot, slot, stacks[i]); err != nil {
				return err
			}
			continue
		}
		// 不用改名的：现场 give（+附魔），直接放进容器
		slot, inst, err := c.prepareItem(it, 0)
		if err != nil {
			return err
		}
		if err := c.putStack(win, it.Slot, slot, inst); err != nil {
			return err
		}
	}
	return nil
}

// -- 临时铁砧 -----------------------------------------------------

// anvilOffset 临时铁砧搭在容器上方多少格（默认 30，避开建筑本体）
func anvilOffset() int32 {
	if v := os.Getenv("NC_ANVIL_Y_OFFSET"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return int32(n)
		}
	}
	return 30
}

// anvilSpot 临时铁砧的位置：目标方块正上方 anvilOffset 格
func anvilSpot(near protocol.BlockPos) protocol.BlockPos {
	if near == (protocol.BlockPos{}) {
		return near
	}
	return protocol.BlockPos{near.X(), near.Y() + anvilOffset(), near.Z()}
}

// openAnvil 在目标上方搭一个临时铁砧并右键打开，返回窗口 ID 与清理函数。
//
// 为什么不用容器旁边的位置：铁砧是重力方块，必须有承重；而容器旁边往往是
// 建筑本体，改了要还原，风险大。定在 +30 格高空搭一块 5x5 石台最省事，
// 用完 fill air 拆掉（那高度基本是空气，不碰建筑）。
func (c *Conn) openAnvil(near protocol.BlockPos) (uint32, func(), error) {
	spot := anvilSpot(near)
	if spot == (protocol.BlockPos{}) {
		// 没有参照物：用机器人脚下往上一格搭
		x, y, z := c.Position()
		spot = protocol.BlockPos{int32(x), int32(y) + 2, int32(z)}
	}
	cx, cy, cz := spot.X(), spot.Y(), spot.Z()
	cleanup := func() {
		_ = c.sendCmd(fmt.Sprintf("setblock %d %d %d air", cx, cy, cz))
		_ = c.sendCmd(fmt.Sprintf("fill %d %d %d %d %d %d air",
			cx-2, cy-1, cz-2, cx+2, cy-1, cz+2))
	}
	// 5x5 石台 + 台中央的铁砧
	if err := c.sendCmd(fmt.Sprintf("fill %d %d %d %d %d %d stone",
		cx-2, cy-1, cz-2, cx+2, cy-1, cz+2)); err != nil {
		return 0, cleanup, fmt.Errorf("搭铁砧承重台失败: %w", err)
	}
	if err := c.sendCmd(fmt.Sprintf("setblock %d %d %d air", cx, cy, cz)); err != nil {
		return 0, cleanup, fmt.Errorf("清空铁砧位失败: %w", err)
	}
	if err := c.sendCmd(fmt.Sprintf("setblock %d %d %d anvil", cx, cy, cz)); err != nil {
		return 0, cleanup, fmt.Errorf("放置铁砧失败: %w", err)
	}
	time.Sleep(300 * time.Millisecond)

	win, err := c.OpenContainer(spot, containerTarget{Name: "minecraft:anvil", States: map[string]any{}})
	if err != nil {
		cleanup()
		return 0, func() {}, fmt.Errorf("打开临时铁砧失败: %w", err)
	}
	return win, cleanup, nil
}

// -- 排障 ---------------------------------------------------------

// stackStatusName ItemStackResponse 的状态码 -> 人话（只列常见的）
func stackStatusName(code uint8) string {
	switch code {
	case protocol.ItemStackResponseStatusOK:
		return "OK"
	case protocol.ItemStackResponseStatusError:
		return "通用错误"
	case protocol.ItemStackResponseStatusInvalidRequestActionType:
		return "动作类型非法"
	case protocol.ItemStackResponseStatusActionRequestNotAllowed:
		return "该动作不被允许"
	case protocol.ItemStackResponseStatusInvalidItemNetId:
		return "物品 netID 与服务端不一致"
	case protocol.ItemStackResponseStatusMissingCreatedOutputContainer:
		return "缺 CreatedOutput 容器（铁砧没开？）"
	case protocol.ItemStackResponseStatusFailedToSetCreatedItemOutputSlot:
		return "设置产出槽失败"
	case protocol.ItemStackResponseStatusRequestAlreadyInProgress:
		return "上一条请求还没处理完"
	case protocol.ItemStackResponseStatusInvalidCraftRequest:
		return "合成请求非法"
	case protocol.ItemStackResponseStatusFailedToEnchant:
		return "附魔失败"
	case protocol.ItemStackResponseStatusMissingInputItem:
		return "输入槽没有物品"
	case protocol.ItemStackResponseStatusCannotPlaceItem:
		return "放不进去（目标槽不可用）"
	case protocol.ItemStackResponseStatusDstContainerAndSlotEqualToSrcContainerAndSlot:
		return "源与目标是同一个槽"
	case protocol.ItemStackResponseStatusInvalidSourceContainer:
		return "源容器非法（容器 ID 不对）"
	}
	return "未知状态"
}

// describeActions 把动作列表压成一行（NC_LOG_NET 排障用）
func describeActions(actions []protocol.StackRequestAction) string {
	parts := make([]string, 0, len(actions))
	for _, a := range actions {
		switch v := a.(type) {
		case *protocol.TakeStackRequestAction:
			parts = append(parts, fmt.Sprintf("Take(%d,%d/%d->%d/%d)",
				v.Count, v.Source.Container.ContainerID, v.Source.Slot,
				v.Destination.Container.ContainerID, v.Destination.Slot))
		case *protocol.PlaceStackRequestAction:
			parts = append(parts, fmt.Sprintf("Place(%d,%d/%d->%d/%d)",
				v.Count, v.Source.Container.ContainerID, v.Source.Slot,
				v.Destination.Container.ContainerID, v.Destination.Slot))
		case *protocol.ConsumeStackRequestAction:
			parts = append(parts, fmt.Sprintf("Consume(%d,%d/%d)",
				v.Count, v.Source.Container.ContainerID, v.Source.Slot))
		case *protocol.CraftRecipeOptionalStackRequestAction:
			parts = append(parts, fmt.Sprintf("CraftRecipeOptional(%d,%d)",
				v.RecipeNetworkID, v.FilterStringIndex))
		default:
			parts = append(parts, fmt.Sprintf("%T", a))
		}
	}
	return strings.Join(parts, " ")
}

// OpenContainerByName 按方块名打开容器（给 REPL / 上层用的便捷入口）。
//
// 内部就是 OpenContainer + containerTarget{Name:name}，
// 把未导出的 containerTarget 包起来，外部不用关心细节。
func (c *Conn) OpenContainerByName(pos protocol.BlockPos, name string) (uint32, error) {
	return c.OpenContainer(pos, containerTarget{Name: name})
}
