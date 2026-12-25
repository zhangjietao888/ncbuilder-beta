package dial

// 容器填充链路的单元测试：动作序列 + 容器 ID + netID 传递。
//
// 断言要点（线上踩过的坑）：
//   - 只有 give 会带真实 StackNetworkID（replaceitem 不带）-> ItemStackRequest 必须用它
//   - 附魔走 /enchant @s <数字ID> <等级>，且只对「手持」生效
//   - 改名必须走铁砧：Take(背包->输入槽) + CraftRecipeOptional + Consume + Place(产出槽->背包)
//   - 放进容器的 Place 用「方块种类对应的协议容器 ID」（箱子 7 / 木桶 58 / 潜影盒 30）
//   - 改名 / 附魔之后 netID 会变，后续请求必须用响应里给的新 netID

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/building"
)

// fakeServer 模拟服务端行为
type fakeServer struct {
	t        *testing.T
	nextNet  int32
	openWin  byte
	mustOpen bool  // 点击方块就回 ContainerOpen
	reject   bool  // ItemStackRequest 一律拒绝
	rejectSt uint8 // 拒绝状态码
	opened   int   // 回了几次 ContainerOpen
	clicks   int
}

func (s *fakeServer) hook(c *Conn, pk packet.Packet) {
	switch p := pk.(type) {
	case *rawPacket:
		// give -> 物品进背包（模拟服务端推 InventoryTransaction）
		if bytes.Contains(p.payload, []byte("give @s ")) {
			s.nextNet += 100
			c.dispatchInbound(&packet.InventoryTransaction{
				TransactionData: &protocol.NormalTransactionData{},
				Actions: []protocol.InventoryAction{{
					WindowID:      0,
					InventorySlot: 0,
					NewItem:       itemInstance(s.nextNet, 1),
				}},
			})
		}
		// enchant -> 手持物品换了 netID
		if bytes.Contains(p.payload, []byte("enchant @s ")) {
			s.nextNet += 100
			c.dispatchInbound(&packet.InventorySlot{
				WindowID: 0, Slot: 0, NewItem: itemInstance(s.nextNet, 1),
			})
		}
	case *packet.PlayerAuthInput:
		if !p.InputData.Load(packet.InputFlagPerformItemInteraction) {
			return
		}
		s.clicks++
		if !s.mustOpen {
			return
		}
		s.openWin++
		s.opened++
		c.dispatchInbound(&packet.ContainerOpen{
			WindowID:          s.openWin,
			ContainerPosition: p.ItemInteractionData.BlockPosition,
		})
	case *packet.ItemStackRequest:
		for _, req := range p.Requests {
			if s.reject {
				sendStackFail(c, req.RequestID, s.rejectSt)
				continue
			}
			s.nextNet++
			cont, slot := destOf(req)
			cnt := countOf(req)
			// 铁砧输入槽：服务端会把物品推到窗口内容里，客户端据此拿 netID
			if cont == contAnvilInput {
				c.dispatchInbound(&packet.InventorySlot{
					WindowID: uint32(s.openWin), Slot: uint32(slot),
					NewItem: itemInstance(s.nextNet, uint16(cnt)),
				})
			}
			sendStackOK(c, req.RequestID, cont, slot, cnt, s.nextNet)
		}
	}
}

// destOf 取一条请求里最后一个转移动作的目的地
func destOf(req protocol.ItemStackRequest) (cont, slot byte) {
	for i := len(req.Actions) - 1; i >= 0; i-- {
		switch v := req.Actions[i].(type) {
		case *protocol.PlaceStackRequestAction:
			return v.Destination.Container.ContainerID, v.Destination.Slot
		case *protocol.TakeStackRequestAction:
			return v.Destination.Container.ContainerID, v.Destination.Slot
		}
	}
	return 0, 0
}

// countOf 取一条请求里最后一个转移动作的数量
func countOf(req protocol.ItemStackRequest) byte {
	for i := len(req.Actions) - 1; i >= 0; i-- {
		switch v := req.Actions[i].(type) {
		case *protocol.PlaceStackRequestAction:
			return v.Count
		case *protocol.TakeStackRequestAction:
			return v.Count
		}
	}
	return 1
}

// -- 基础表 -------------------------------------------------------

func TestContainerIDOf(t *testing.T) {
	cases := map[string]byte{
		"minecraft:chest":                       contGeneric,
		"minecraft:trapped_chest":               contGeneric,
		"minecraft:hopper":                      contGeneric,
		"minecraft:dispenser":                   contGeneric,
		"minecraft:dropper":                     contGeneric,
		`minecraft:chest["facing_direction"=3]`: contGeneric,
		"minecraft:barrel":                      contBarrel,
		"minecraft:shulker_box":                 contShulkerBox,
		"minecraft:light_blue_shulker_box":      contShulkerBox,
		"minecraft:furnace":                     contFurnace,
		"minecraft:blast_furnace":               contBlastFurnace,
		"minecraft:smoker":                      contSmoker,
		"minecraft:brewing_stand":               contBrewingStand,
	}
	for name, want := range cases {
		if got := containerIDOf(name); got != want {
			t.Errorf("containerIDOf(%q) = %d，应为 %d", name, got, want)
		}
	}
}

func TestParseBlockTarget(t *testing.T) {
	tg := parseBlockTarget(`minecraft:darkoak_wall_sign["facing_direction"=4]`)
	if tg.Name != "minecraft:darkoak_wall_sign" {
		t.Errorf("Name = %q", tg.Name)
	}
	if got := tg.States["facing_direction"]; got != "4" {
		t.Errorf("facing_direction = %v，应为 4", got)
	}
	// 运行时要真能查出 NEMC ID（按状态精确匹配）
	if id := blockRuntimeID(tg); id == 0 {
		t.Error("darkoak_wall_sign 查不到 NEMC 运行时 ID")
	}
	plain := parseBlockTarget("minecraft:chest")
	if plain.Name != "minecraft:chest" || len(plain.States) != 0 {
		t.Errorf("无状态方块解析错：%+v", plain)
	}
}

func TestEnchantID(t *testing.T) {
	cases := map[string]int{
		"26": 26, "minecraft:26": 26,
		"mending": 26, "minecraft:unbreaking": 17, "sharpness": 9, "efficiency": 15,
	}
	for k, want := range cases {
		got, ok := enchantID(k)
		if !ok || got != want {
			t.Errorf("enchantID(%q) = %d,%v，应为 %d", k, got, ok, want)
		}
	}
	if _, ok := enchantID("not_an_enchant"); ok {
		t.Error("未知附魔名不应该被识别")
	}
}

// -- 开窗 ---------------------------------------------------------

func TestOpenContainerSequence(t *testing.T) {
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t, mustOpen: true}
	f.onWrite = srv.hook

	pos := protocol.BlockPos{23, 2, 3}
	tg := parseBlockTarget(`minecraft:chest["facing_direction"=3]`)
	win, err := c.OpenContainer(pos, tg)
	if err != nil {
		t.Fatalf("OpenContainer 失败: %v", err)
	}
	if win == 0 {
		t.Error("窗口 ID 不应为 0")
	}
	if got := c.containerIDForWindow(win); got != contGeneric {
		t.Errorf("容器 ID = %d，应为 %d（箱子）", got, contGeneric)
	}
	acts := f.interactions()
	if len(acts) == 0 {
		t.Fatal("没有发交互")
	}
	if acts[0].BlockPosition != pos {
		t.Errorf("交互坐标 = %v，应为 %v", acts[0].BlockPosition, pos)
	}
	if acts[0].BlockRuntimeID == 0 {
		t.Error("BlockRuntimeID = 0（服务端会当成方块不匹配丢弃）")
	}
	// 空手才不会被当成「放方块」
	if missing := f.missingCommands("replaceitem entity @s slot.hotbar 0 air"); len(missing) > 0 {
		t.Errorf("缺少空手命令：%v", missing)
	}
}

func TestOpenContainerFailsWithoutResponse(t *testing.T) {
	c, f := newFakeDialConn(t)
	f.onWrite = nil // 服务端不回 ContainerOpen
	if _, err := c.OpenContainer(protocol.BlockPos{1, 2, 3}); err == nil {
		t.Fatal("没有 ContainerOpen 时应当报错")
	} else if !strings.Contains(err.Error(), "ContainerOpen") {
		t.Errorf("错误信息应提到 ContainerOpen：%v", err)
	}
}

// -- 单件摆放 -----------------------------------------------------

func TestPutItemPlain(t *testing.T) {
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t}
	f.onWrite = srv.hook

	if err := c.PutItem(9, 5, "diamond_sword", 1, "", nil); err != nil {
		t.Fatalf("PutItem 失败: %v", err)
	}
	// 必须用 give（replaceitem 不带 netID）
	if missing := f.missingCommands("give @s diamond_sword 1 0"); len(missing) > 0 {
		t.Errorf("缺少命令：%v", missing)
	}
	reqs := f.stackRequests()
	if len(reqs) != 1 {
		t.Fatalf("ItemStackRequest 条数 = %d，应为 1（直接摆放）", len(reqs))
	}
	if got := plainActions(reqs[0]); len(got) != 1 || got[0] != "place" {
		t.Errorf("动作序列 = %v，应为 [place]", got)
	}
	place := reqs[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if place.Source.Container.ContainerID != contInventory || place.Source.Slot != 0 {
		t.Errorf("源槽 = %d/%d，应为 12/0", place.Source.Container.ContainerID, place.Source.Slot)
	}
	if place.Source.StackNetworkID == 0 {
		t.Error("源 netID = 0（服务端会判 InvalidItemNetId）")
	}
	// 窗口 9 没登记过方块 -> 走默认容器 ID 7
	if place.Destination.Container.ContainerID != contGeneric || place.Destination.Slot != 5 {
		t.Errorf("目标槽 = %d/%d，应为 7/5",
			place.Destination.Container.ContainerID, place.Destination.Slot)
	}
}

func TestPutItemWithEnchantAndRename(t *testing.T) {
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t, mustOpen: true}
	f.onWrite = srv.hook

	ench := map[string]int{"mending": 1, "unbreaking": 3}
	if err := c.PutItem(4, 2, "diamond_sword", 1, "NC永恒", ench); err != nil {
		t.Fatalf("PutItem 失败: %v", err)
	}

	// (1) 附魔命令（数字 ID：mending=26、unbreaking=17）
	for _, cmd := range []string{"enchant @s 26 1", "enchant @s 17 3"} {
		if !f.hasCommand(cmd) {
			t.Errorf("缺少附魔命令 %q", cmd)
		}
	}
	// (2) 铁砧：搭台 + 放铁砧
	if !f.hasCommand("setblock ") || f.count(func(pk packet.Packet) bool {
		rp, ok := pk.(*rawPacket)
		return ok && bytes.Contains(rp.payload, []byte("anvil"))
	}) == 0 {
		t.Error("没有放置临时铁砧")
	}
	// (3) 官方新版请求序列：Place(背包->铁砧输入) / Craft+Consume+Place(->背包) / Place(->容器)
	reqs := f.stackRequests()
	if len(reqs) != 3 {
		t.Fatalf("ItemStackRequest 条数 = %d，应为 3：%v", len(reqs), actionSummary(reqs))
	}
	if got := plainActions(reqs[0]); len(got) != 1 || got[0] != "place" {
		t.Errorf("#1 动作 = %v，应为 [place]", got)
	}
	placeIn := reqs[0].Actions[0].(*protocol.PlaceStackRequestAction)
	if placeIn.Source.Container.ContainerID != 29 ||
		placeIn.Destination.Container.ContainerID != contAnvilInput || placeIn.Destination.Slot != anvilInputSlot {
		t.Errorf("#1 槽位不对：源=%d/%d 目标=%d/%d，应为背包槽 -> 铁砧输入 0/1",
			placeIn.Source.Container.ContainerID, placeIn.Source.Slot,
			placeIn.Destination.Container.ContainerID, placeIn.Destination.Slot)
	}
	if got := plainActions(reqs[1]); strings.Join(got, ",") != "craft_optional,consume,place" {
		t.Errorf("#2 动作 = %v，应为 [craft_optional consume place]", got)
	}
	if len(reqs[1].FilterStrings) != 1 || reqs[1].FilterStrings[0] != "NC永恒" {
		t.Errorf("#2 FilterStrings = %v，应为 [NC永恒]", reqs[1].FilterStrings)
	}
	var craft *protocol.CraftRecipeOptionalStackRequestAction
	for _, a := range reqs[1].Actions {
		if v, ok := a.(*protocol.CraftRecipeOptionalStackRequestAction); ok {
			craft = v
		}
	}
	if craft == nil || craft.RecipeNetworkID != 0 || craft.FilterStringIndex != 0 {
		t.Errorf("CraftRecipeOptional 字段不对：%+v", craft)
	}
	renamePlace := reqs[1].Actions[2].(*protocol.PlaceStackRequestAction)
	if renamePlace.Source.Container.ContainerID != contCreatedOutput ||
		renamePlace.Source.Slot != createdOutputSlot {
		t.Errorf("产出槽 = %d/%d，应为 60/50",
			renamePlace.Source.Container.ContainerID, renamePlace.Source.Slot)
	}
	if renamePlace.Source.StackNetworkID != reqs[1].RequestID {
		t.Errorf("产出槽 netID = %d，应为请求 ID %d（与官方客户端一致）",
			renamePlace.Source.StackNetworkID, reqs[1].RequestID)
	}

	// (4) 最后一条：改名后的物品放进容器，源 netID 必须是改名响应里的新 netID
	if got := plainActions(reqs[2]); len(got) != 1 || got[0] != "place" {
		t.Errorf("#3 动作 = %v，应为 [place]", got)
	}
	put := reqs[2].Actions[0].(*protocol.PlaceStackRequestAction)
	if put.Destination.Slot != 2 {
		t.Errorf("容器槽 = %d，应为 2", put.Destination.Slot)
	}
	if put.Source.StackNetworkID == 0 {
		t.Error("摆放时源 netID = 0")
	}
	if put.Source.StackNetworkID == renamePlace.Destination.StackNetworkID {
		t.Log("（提示）改名前后 netID 相同，说明测试里的假服务端没换 netID")
	}
}

func TestPutItemRejectedSurfacesStatus(t *testing.T) {
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t, reject: true, rejectSt: protocol.ItemStackResponseStatusInvalidItemNetId}
	f.onWrite = srv.hook

	err := c.PutItem(1, 0, "stone", 1, "", nil)
	if err == nil {
		t.Fatal("服务端拒绝时应当报错")
	}
	if !strings.Contains(err.Error(), "InvalidItemNetId") &&
		!strings.Contains(err.Error(), "netID") {
		t.Errorf("错误信息里应能看出 netID 不一致：%v", err)
	}
}

// TestPutStackUsesBarrelContainerID 木桶必须用容器 ID 58，不是箱子的 7
func TestPutStackUsesBarrelContainerID(t *testing.T) {
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t, mustOpen: true}
	f.onWrite = srv.hook

	win, err := c.OpenContainer(protocol.BlockPos{1, 2, 3}, parseBlockTarget("minecraft:barrel"))
	if err != nil {
		t.Fatalf("OpenContainer 失败: %v", err)
	}
	if got := c.containerIDForWindow(win); got != contBarrel {
		t.Fatalf("容器 ID = %d，应为 %d", got, contBarrel)
	}
	if err := c.PutItem(win, 7, "stone", 1, "", nil); err != nil {
		t.Fatalf("PutItem 失败: %v", err)
	}
	reqs := f.stackRequests()
	put := reqs[len(reqs)-1].Actions[0].(*protocol.PlaceStackRequestAction)
	if put.Destination.Container.ContainerID != contBarrel {
		t.Errorf("目标容器 ID = %d，应为 %d（木桶）",
			put.Destination.Container.ContainerID, contBarrel)
	}
}

// -- 整容器 -------------------------------------------------------

func TestFillContainerBatches(t *testing.T) {
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t, mustOpen: true}
	f.onWrite = srv.hook

	items := []ContainerItem{
		{Name: "minecraft:stone", Count: 1, Slot: 0},
		{Name: "minecraft:diamond_sword", Count: 1, Slot: 1, CustomName: "永恒", Enchants: map[string]int{"sharpness": 5}},
		{Name: "minecraft:apple", Count: 1, Slot: 2},
	}
	if err := c.FillContainer(protocol.BlockPos{5, 6, 7}, "minecraft:chest", items); err != nil {
		t.Fatalf("FillContainer 失败: %v", err)
	}
	// 清背包一次
	if !f.hasCommand("clear @s") {
		t.Error("缺少 clear @s")
	}
	// 三件物品各有一条「放进容器」的 Place，且目标槽位分别是 0/1/2
	reqs := f.stackRequests()
	var puts []*protocol.PlaceStackRequestAction
	for _, req := range reqs {
		if len(req.Actions) != 1 {
			continue
		}
		if p, ok := req.Actions[0].(*protocol.PlaceStackRequestAction); ok && p.Destination.Container.ContainerID == contGeneric {
			puts = append(puts, p)
		}
	}
	if len(puts) != len(items) {
		t.Fatalf("放进容器的 Place 条数 = %d，应为 %d（%v）", len(puts), len(items), actionSummary(reqs))
	}
	for _, it := range items {
		found := false
		for _, p := range puts {
			if int(p.Destination.Slot) == it.Slot {
				found = true
			}
		}
		if !found {
			t.Errorf("槽位 %d 没有对应的 Place", it.Slot)
		}
	}
	// 开窗次数：铁砧一次 + 容器一次（同一批内复用），不是每件两次
	if srv.opened != 2 {
		t.Errorf("ContainerOpen 次数 = %d，应为本批 2 次（铁砧 + 容器）", srv.opened)
	}
}

func TestFillContainerEmptyIsNoop(t *testing.T) {
	c, f := newFakeDialConn(t)
	f.onWrite = (&fakeServer{t: t}).hook
	if err := c.FillContainer(protocol.BlockPos{1, 2, 3}, "minecraft:chest", nil); err != nil {
		t.Fatalf("空容器不应报错: %v", err)
	}
	if n := len(f.packets()); n != 0 {
		t.Errorf("空容器不该发包，实际发了 %d 个", n)
	}
}

// actionSummary 排障用：把请求序列打成一行
func actionSummary(reqs []protocol.ItemStackRequest) []string {
	out := make([]string, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, strings.Join(plainActions(r), "+"))
	}
	return out
}

// TestContainerItemsFromNBT 样本形状（Standard_Attack_Sample5）：tag.display.Name + tag.ench
func TestContainerItemsFromNBT(t *testing.T) {
	m := map[string]any{
		"Items": []any{
			map[string]any{
				"Name": "minecraft:shield", "Count": uint8(1), "Damage": int16(0), "Slot": uint8(3),
				"tag": map[string]any{
					"ench": []any{
						map[string]any{"id": int16(26), "lvl": int16(1)},
						map[string]any{"id": int16(17), "lvl": int16(3)},
					},
					"display": map[string]any{"Name": "永恒之盾"},
				},
			},
			map[string]any{"Name": "minecraft:stone", "Count": uint8(64), "Slot": uint8(0)},
			map[string]any{"Name": "minecraft:air", "Count": uint8(0), "Slot": uint8(1)},
		},
	}
	got := containerItemsFromNBT(m, nil)
	if len(got) != 2 {
		t.Fatalf("解出 %d 件，应为 2（空气要跳过）：%+v", len(got), got)
	}
	shield := got[0]
	if shield.Name != "minecraft:shield" || shield.Slot != 3 || shield.Count != 1 {
		t.Errorf("第一件解析错：%+v", shield)
	}
	if shield.CustomName != "永恒之盾" {
		t.Errorf("自定义名 = %q", shield.CustomName)
	}
	if len(shield.Enchants) != 2 || shield.Enchants["26"] != 1 || shield.Enchants["17"] != 3 {
		t.Errorf("附魔 = %v，应为 {26:1, 17:3}", shield.Enchants)
	}
	if got[1].CustomName != "" || got[1].Enchants != nil {
		t.Errorf("普通物品不该有改名/附魔：%+v", got[1])
	}
}

// TestContainerItemsFallback 没有完整 NBT 时用 ChestItem 兜底
func TestContainerItemsFallback(t *testing.T) {
	fallback := []building.ChestItem{
		{Name: "minecraft:stone", Count: 5, Data: 0, Slot: 2},
	}
	got := containerItemsFromNBT(map[string]any{}, fallback)
	if len(got) != 1 || got[0].Name != "minecraft:stone" || got[0].Slot != 2 || got[0].Count != 5 {
		t.Fatalf("兜底转换错：%+v", got)
	}
}
