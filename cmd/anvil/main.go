// anvil -- 用铁砧给物品改名（附魔同一条链路）
//
// 参考 PhoenixBuilder：game_interface/anvil_operations.go + item_renaming.go
//
// 流程：
//
//	gamemode 1 -> tp -> 放石头+铁砧 -> give 物品
//	ClickBlock 打开铁砧（ContainerOpen 给 WindowID）
//	ItemStackRequest#1：背包槽 -> 铁砧输入槽(容器0/槽1)
//	ItemStackRequest#2：CraftRecipeOptional + Consume(输入槽) + Place(虚拟输出槽->背包)
//	                    FilterStrings = [新名字]（铁砧输入框文字）
//
// 容器 ID（Bedrock 全容器名）：
//
//	0  = AnvilInput        1  = AnvilMaterial      2  = AnvilResultPreview
//	12 = CombinedHotBarAndInventory（PB 的 ContainerIDInventory）
//	60 = CreatedOutput（虚拟产出槽，PB 用 0x3c/槽 0x32=50）
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"os"
	"strings"
	"sync"
	"time"

	"nc/internal/auth"
	"nc/internal/blockmap"
	"nc/internal/dial"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	contInventory = 12 // CombinedHotBarAndInventory
	contAnvilIn   = 0  // AnvilInput
	contCreated   = 60 // CreatedOutput
	anvilInSlot   = 1  // 铁砧窗口里的输入槽
	createdSlot   = 50 // 虚拟产出槽
)

var (
	mu          sync.Mutex
	invItems    = map[byte]protocol.ItemInstance{}
	anvilWin    uint32
	anvilOpen   bool
	anvilSlot   = map[byte]protocol.ItemInstance{}
	respList    []protocol.ItemStackResponse
	reqID       int32
	mvCount     int
	ubCount     int
	tickCounter uint64
	// pendingInteract 非 nil 时，下一个 PlayerAuthInput tick 带上这次交互
	pendingInteract *protocol.UseItemTransactionData
	// curPitch/curYaw 当前的朝向
	curPitch float32
	curYaw   float32
	anvilPos [3]int32
	curPos   [3]float32
	hasPos   bool
)

func nextReq() int32 {
	mu.Lock()
	defer mu.Unlock()
	reqID++
	return reqID
}

func sri(container byte, slot byte, netID int32) protocol.StackRequestSlotInfo {
	return protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: container},
		Slot:           slot,
		StackNetworkID: netID,
	}
}

func main() {
	fs := flag.NewFlagSet("anvil", flag.ExitOnError)
	addr := fs.String("addr", "", "服务器地址")
	keyFile := fs.String("key-file", "client_key.pem", "私钥")
	chainFile := fs.String("chain-file", "chain.json", "登录链")
	name := fs.String("name", "", "显示名")
	x := fs.Int("x", 0, "场地 X（机器人会 tp 到这里）")
	y := fs.Int("y", 0, "场地 Y")
	z := fs.Int("z", 0, "场地 Z")
	item := fs.String("item", "diamond_sword", "要改名的物品")
	newName := fs.String("rename", "NC铁砧测试", "新名字")
	timeout := fs.Duration("timeout", 120*time.Second, "超时")
	container := fs.String("container", "anvil", "放什么容器测开窗（anvil/chest）")
	fs.Parse(os.Args[1:])

	key, err := auth.LoadKey(*keyFile)
	if err != nil {
		fmt.Println("读私钥失败:", err)
		return
	}
	raw, err := os.ReadFile(*chainFile)
	if err != nil {
		fmt.Println("读链失败:", err)
		return
	}
	var ch struct {
		Chain []string `json:"chain"`
	}
	if err := json.Unmarshal(raw, &ch); err != nil || len(ch.Chain) == 0 {
		fmt.Println("链格式不对:", err)
		return
	}
	idData, err := auth.ParseIdentity(ch.Chain[len(ch.Chain)-1])
	if err != nil {
		fmt.Println("解析身份失败:", err)
		return
	}
	if *name != "" {
		idData.DisplayName = *name
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	conn, err := dial.Dial(ctx, dial.Options{
		Address: *addr, Identity: idData, ClientKey: key,
		ChainData: strings.TrimSpace(string(raw)), Timeout: *timeout,
		AutoHeartbeat: true, UID: idData.UID, ForceSpawnInit: true, SkipMCPCheck: true,
		PlayDelay: 0, PacketDelay: 200 * time.Millisecond, Logf: func(string, ...any) {},
	})
	if err != nil {
		fmt.Println("连接失败:", err)
		return
	}
	defer conn.Close()

	go func() {
		for {
			pk, err := conn.ReadPacket()
			if err != nil {
				return
			}
			switch p := pk.(type) {
			case *packet.InventoryContent:
				mu.Lock()
				if p.WindowID == 0 {
					for i, it := range p.Content {
						invItems[byte(i)] = it
					}
				} else if p.WindowID == anvilWin {
					for i, it := range p.Content {
						anvilSlot[byte(i)] = it
					}
				}
				mu.Unlock()
			case *packet.InventorySlot:
				mu.Lock()
				if p.WindowID == 0 {
					invItems[byte(p.Slot)] = p.NewItem
				} else if p.WindowID == anvilWin {
					anvilSlot[byte(p.Slot)] = p.NewItem
				}
				mu.Unlock()
			case *packet.UpdateBlock:
				mu.Lock()
				ubCount++
				if ubCount <= 10 {
					fmt.Printf("    [ub] (%d,%d,%d) newBlock=%d\n",
						p.Position.X(), p.Position.Y(), p.Position.Z(), p.NewBlockRuntimeID)
				}
				mu.Unlock()
			case *packet.MovePlayer:
				mu.Lock()
				curPos = [3]float32{p.Position[0], p.Position[1], p.Position[2]}
				hasPos = true
				mvCount++
				if mvCount <= 6 {
					fmt.Printf("    [mv] %.1f %.1f %.1f\n", p.Position[0], p.Position[1], p.Position[2])
				}
				mu.Unlock()
			case *packet.ContainerOpen:
				mu.Lock()
				anvilWin = uint32(p.WindowID)
				anvilOpen = true
				mu.Unlock()
				fmt.Printf("  铁砧已打开 WindowID=%d\n", p.WindowID)
			case *packet.ItemStackResponse:
				mu.Lock()
				respList = append(respList, p.Responses...)
				mu.Unlock()
				for _, r := range p.Responses {
					fmt.Printf("  ItemStackResponse status=%d req=%d\n", r.Status, r.RequestID)
				}
			}
		}
	}()

	say := func(f string, a ...any) { fmt.Printf("  "+f+"\n", a...) }

	// 真实客户端每 tick 都发 PlayerAuthInput；只发一次的话服务端会当成异常包丢掉。
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for range ticker.C {
			mu.Lock()
			tk := tickCounter
			tickCounter++
			px, py3, pz := curPos[0], curPos[1], curPos[2]
			if hasPos {
				px, py3, pz = curPos[0], curPos[1], curPos[2]
			}
			it := pendingInteract
			pendingInteract = nil
			pitch, yaw := curPitch, curYaw
			mu.Unlock()

			flags := protocol.NewBitset(65)
			flags.Set(44) // InputFlagClientAckServerData
			pk := &packet.PlayerAuthInput{
				Pitch:            pitch,
				Yaw:              yaw,
				Position:         mgl32.Vec3{px, py3, pz},
				HeadYaw:          yaw,
				InputData:        flags,
				InputMode:        packet.InputModeMouse,
				PlayMode:         packet.PlayModeScreen,
				InteractionModel: packet.InteractionModelTouch,
				Tick:             tk,
			}
			if it != nil {
				flags.Set(34) // InputFlagPerformItemInteraction
				pk.InputData = flags
				pk.ItemInteractionData = *it
			}
			_ = conn.WritePacket(pk)
		}
	}()

	runtimeID := conn.GameData().EntityRuntimeID
	target := [3]int32{int32(*x), int32(*y), int32(*z)}
	// 场地：先建常加载区域，否则区块没加载、setblock/点击都会时灵时不灵
	// 名字必须唯一，否则第二次 add 会因重名失败
	taName := fmt.Sprintf("nca%d_%d", target[0], target[2])
	_ = conn.SendCommand(fmt.Sprintf("tickingarea add %d 0 %d %d 200 %d %s",
		target[0]-32, target[2]-32, target[0]+32, target[2]+32, taName))
	time.Sleep(800 * time.Millisecond)

	_ = conn.SendCommand("gamemode 1")
	time.Sleep(400 * time.Millisecond)
	_ = conn.SendCommand(fmt.Sprintf("tp %d %d %d", target[0], target[1]+2, target[2]))
	// 同步本地记录的位置（Dial 不会自动跟踪我们发的 tp）
	conn.SetPosition(float64(target[0]), float64(target[1]+2), float64(target[2]))
	time.Sleep(1500 * time.Millisecond)

	// 现在才读位置：此时 tp 已同步到本地记录
	gx, gy, gz := conn.Position()
	botPos := [3]float32{float32(gx), float32(gy), float32(gz)}
	// ticker 用的 curPos 必须同步初始化，否则它会一直上报 (0,0,0)，
	// 服务端就认为机器人不在铁砧旁边，交互全被丢弃。
	mu.Lock()
	curPos = botPos
	hasPos = true
	mu.Unlock()
	anvilPos = [3]int32{int32(botPos[0]) + 2, int32(botPos[1]), int32(botPos[2])}
	say("机器人位置 %.1f %.1f %.1f -> 铁砧放 %v", botPos[0], botPos[1], botPos[2], anvilPos)
	_ = conn.SendCommand(fmt.Sprintf("setblock %d %d %d stone", anvilPos[0], anvilPos[1]-1, anvilPos[2]))
	_ = conn.SendCommand(fmt.Sprintf("setblock %d %d %d air", anvilPos[0], anvilPos[1], anvilPos[2]))
	time.Sleep(600 * time.Millisecond)
	_ = conn.SendCommand(fmt.Sprintf("give @s %s 1 0", *item))
	time.Sleep(1200 * time.Millisecond)
	_ = conn.WritePacket(&packet.MobEquipment{
		EntityRuntimeID: runtimeID,
		NewItem:         protocol.ItemInstance{},
		InventorySlot:   0,
		HotBarSlot:      0,
		WindowID:        0,
	})
	time.Sleep(300 * time.Millisecond)

	// NeoOmega 的 UseHotBarItemOnBlock 要求槽位里**有真实物品**（空槽直接返回
	// "slot is empty"），所以先放一个石头到 0 号栏，再从背包快照取它的物品栈。
	// give 会触发 InventoryTransaction（带真实 StackNetworkID），replaceitem 不会
	_ = conn.SendCommand("give @s stone 1 0")
	time.Sleep(1500 * time.Millisecond)
	heldHand := protocol.ItemInstance{}
	for i := 0; i < 20; i++ { // 等背包快照更新（交易包可能晚到）
		if _, it, ok := conn.FindItem(); ok && it.StackNetworkID != 0 {
			heldHand = it
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if heldHand.Stack.Count == 0 {
		// 快照没更新就用调色板拼
		for _, it := range conn.GameData().Items {
			if it.Name == "minecraft:stone" {
				heldHand.Stack.ItemType.NetworkID = int32(it.RuntimeID)
				heldHand.Stack.Count = 1
				break
			}
		}
	}
	say("手持物品 netID=%d count=%d type=%d", heldHand.StackNetworkID, heldHand.Stack.Count, heldHand.Stack.ItemType.NetworkID)
	_ = conn.WritePacket(&packet.MobEquipment{
		EntityRuntimeID: runtimeID,
		NewItem:         heldHand,
		InventorySlot:   0,
		HotBarSlot:      0,
		WindowID:        0,
	})
	time.Sleep(400 * time.Millisecond)

	// 打开铁砧（失败就重放一次铁砧）
	opened := false
	for try := 1; try <= 6 && !opened; try++ {
		_ = conn.SendCommand(fmt.Sprintf("setblock %d %d %d %s", anvilPos[0], anvilPos[1], anvilPos[2], *container))
		time.Sleep(500 * time.Millisecond)
		_ = conn.WritePacket(&packet.PlayerAction{
			EntityRuntimeID: runtimeID,
			ActionType:      protocol.PlayerActionStartItemUseOn,
			BlockPosition:   protocol.BlockPos{anvilPos[0], anvilPos[1], anvilPos[2]},
		})
		// 把这次交互挂到下一个 tick 上（真实客户端就是在 PlayerAuthInput 里带交互的）
		// 服务端会校验被点击方块的 NEMC 运行时 ID，填 0 的话交互会被丢弃
		blkRTID, found := blockmap.NEMCRuntimeID(*container)
		if !found {
			say("查不到 %s 的 NEMC 运行时 ID", *container)
		}
		useData := protocol.UseItemTransactionData{
			ActionType:     protocol.UseItemActionClickBlock,
			BlockPosition:  anvilPos,
			BlockFace:      faceTo(botPos, anvilPos),
			HotBarSlot:     0,
			HeldItem:       heldHand,
			BlockRuntimeID: blkRTID,
			Position:       mgl32.Vec3{float32(botPos[0]), float32(botPos[1]), float32(botPos[2])},
		}
		mu.Lock()
		curYaw = yawTo(anvilPos, target)
		pendingInteract = &useData
		mu.Unlock()
		_ = conn.WritePacket(&packet.PlayerAction{
			EntityRuntimeID: runtimeID,
			ActionType:      protocol.PlayerActionStopItemUseOn,
			BlockPosition:   protocol.BlockPos{anvilPos[0], anvilPos[1], anvilPos[2]},
		})
		// 等到服务端回报的位置离铁砧足够近，再算这次点击有效
		near := false
		for k := 0; k < 15; k++ {
			mu.Lock()
			haveP := hasPos
			bx2, by2, bz2 := curPos[0], curPos[1], curPos[2]
			ok2 := anvilOpen
			mu.Unlock()
			if ok2 {
				opened = true
				break
			}
			if haveP {
				dx := float32(anvilPos[0]) - bx2
				dy := float32(anvilPos[1]) - by2
				dz := float32(anvilPos[2]) - bz2
				if dx*dx+dy*dy+dz*dz <= 36 { // 6 格内
					near = true
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !near && !opened {
			say("服务端认为机器人不在铁砧附近，重放铁砧并重试")
		}
		time.Sleep(600 * time.Millisecond)
		mu.Lock()
		opened = anvilOpen
		mu.Unlock()
		if !opened {
			say("第 %d 次点击没打开，重试", try)
		}
	}
	if !opened {
		say("铁砧始终没打开")
		return
	}

	// 取物品：优先用 dial 的背包快照（登录阶段 legacy 交易推下来的真实 StackNetworkID）
	srcSlot := byte(0)
	var item0 protocol.ItemInstance
	if s, it, ok := conn.FindItem(); ok {
		srcSlot, item0 = s, it
		say("背包快照：槽 %d netID=%d count=%d type=%d", s, it.StackNetworkID, it.Stack.Count, it.Stack.ItemType.NetworkID)
	} else {
		mu.Lock()
		for i := byte(0); i < 36; i++ {
			if it, ok := invItems[i]; ok && it.Stack.Count > 0 {
				srcSlot, item0 = i, it
				break
			}
		}
		mu.Unlock()
	}
	if item0.Stack.Count == 0 {
		say("背包里没有物品")
		return
	}

	// (1) 背包 -> 铁砧输入槽
	take := &protocol.TakeStackRequestAction{}
	take.Count = byte(item0.Stack.Count)
	take.Source = sri(contInventory, srcSlot, item0.StackNetworkID)
	take.Destination = sri(contAnvilIn, anvilInSlot, 0)
	if err := conn.WritePacket(&packet.ItemStackRequest{
		Requests: []protocol.ItemStackRequest{{RequestID: nextReq(),
			Actions: []protocol.StackRequestAction{take}}},
	}); err != nil {
		say("移动请求发送失败: %v", err)
		return
	}
	time.Sleep(1500 * time.Millisecond)

	mu.Lock()
	var inAnvil protocol.ItemInstance
	for _, it := range anvilSlot {
		if it.Stack.Count > 0 {
			inAnvil = it
			break
		}
	}
	n := len(respList)
	var last protocol.ItemStackResponse
	if n > 0 {
		last = respList[n-1]
	}
	mu.Unlock()
	if inAnvil.Stack.Count == 0 {
		inAnvil = item0
	}
	say("铁砧里物品 netID=%d count=%d（移动响应 status=%d）", inAnvil.StackNetworkID, inAnvil.Stack.Count, last.Status)

	// (2) 改名
	newID := nextReq()
	consume := &protocol.ConsumeStackRequestAction{
		DestroyStackRequestAction: protocol.DestroyStackRequestAction{
			Count:  byte(inAnvil.Stack.Count),
			Source: sri(contAnvilIn, anvilInSlot, inAnvil.StackNetworkID),
		},
	}
	place := &protocol.PlaceStackRequestAction{}
	place.Count = byte(inAnvil.Stack.Count)
	place.Source = sri(contCreated, createdSlot, newID)
	place.Destination = sri(contInventory, srcSlot, 0)

	if err := conn.WritePacket(&packet.ItemStackRequest{
		Requests: []protocol.ItemStackRequest{{
			RequestID: newID,
			Actions: []protocol.StackRequestAction{
				&protocol.CraftRecipeOptionalStackRequestAction{RecipeNetworkID: 0, FilterStringIndex: 0},
				consume, place,
			},
			FilterStrings: []string{*newName},
		}},
	}); err != nil {
		say("改名请求发送失败: %v", err)
		return
	}
	time.Sleep(2500 * time.Millisecond)

	mu.Lock()
	n2 := len(respList)
	var last2 protocol.ItemStackResponse
	if n2 > 0 {
		last2 = respList[n2-1]
	}
	mu.Unlock()
	if n2 == 0 {
		say("没有收到 ItemStackResponse")
	} else if last2.Status == protocol.ItemStackResponseStatusOK {
		say("改名成功：%s", *newName)
	} else {
		say("改名被拒 status=%d", last2.Status)
	}
}

// yawTo 计算从 target 看向 anvilPos 的水平朝向（度）
func yawTo(anvilPos, target [3]int32) float32 {
	dx := float32(anvilPos[0] - target[0])
	dz := float32(anvilPos[2] - target[2])
	const rad2deg = 57.29578
	// Minecraft 的 yaw：0 朝 +Z，顺时针
	y := float32(0)
	if dx == 0 && dz == 0 {
		return 0
	}
	y = float32(math.Atan2(float64(dx), float64(dz))) * rad2deg
	return y
}

// faceTo 算出「方块朝向机器人的那一面」（Bedrock 面编号：0 下 1 上 2 北 3 南 4 西 5 东）
func faceTo(bot [3]float32, blk [3]int32) int32 {
	dx := bot[0] - float32(blk[0])
	dy := bot[1] - float32(blk[1])
	dz := bot[2] - float32(blk[2])
	ax, ay, az := absf(dx), absf(dy), absf(dz)
	if ay >= ax && ay >= az {
		if dy > 0 {
			return 1 // 机器人在上 -> 点上表面
		}
		return 0
	}
	if ax >= az {
		if dx > 0 {
			return 5 // 机器人在东 -> 方块东面
		}
		return 4
	}
	if dz > 0 {
		return 3
	}
	return 2
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
