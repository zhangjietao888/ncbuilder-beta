package main

// probe 命令：判定「点击告示牌之后服务端回了什么包」。
//
// 为什么放在 REPL 里：租赁服同一个账号只允许一个会话，而且 world-enter 给的地址
// 授权窗口很短 -- 想「点一下看回包」最稳的办法是复用已经连着的那条会话，
// 而不是另开一个进程重新登录（会被当成第二个会话掐掉）。
//
// 用法（REPL 里）：
//
//	probe <x> <y> <z>                  只点击，打印 2.5 秒内服务端回了哪些包
//	probe <x> <y> <z> --edit           点击 + 走 EditSignSide 写文字
//	probe <x> <y> <z> --text-file 路径 同上，文字从 UTF-8 文件读
//
// 判定要点：
//   - 出现 OpenSign(303)  -> 点击姿势对，服务端打开了告示牌编辑器
//   - 没有 OpenSign       -> 服务端没认这次点击（视角 / 距离 / 手持物品 / 权限）
//   - 出现 ItemStackResponse(148) / ContainerOpen(46) -> 点击被当成别的交互处理了
//
// 原始字节：NC_GRAB_RAW=<目录> 时，sent_actor_*.bin（我们发出去的）
// 与 actor_*.bin（服务端推回来的）会成对落在该目录，可直接比对文字有没有被存。

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nc/internal/dial"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// probePktName 只给关心的包起名字，其余直接打数字
var probePktName = map[uint32]string{
	packet.IDOpenSign:             "OpenSign",
	packet.IDItemStackResponse:    "ItemStackResponse",
	packet.IDContainerOpen:        "ContainerOpen",
	packet.IDContainerClose:       "ContainerClose",
	packet.IDBlockActorData:       "BlockActorData",
	packet.IDInventoryTransaction: "InventoryTransaction",
	packet.IDInventorySlot:        "InventorySlot",
	packet.IDInventoryContent:     "InventoryContent",
	packet.IDItemStackRequest:     "ItemStackRequest",
	packet.IDPlayerAction:         "PlayerAction",
	packet.IDUpdateBlock:          "UpdateBlock",
	packet.IDUpdateBlockSynced:    "UpdateBlockSynced",
	packet.IDLevelEvent:           "LevelEvent",
	packet.IDActorEvent:           "ActorEvent",
	packet.IDCommandOutput:        "CommandOutput",
	packet.IDSubChunk:             "SubChunk",
	packet.IDLevelChunk:           "LevelChunk",
	packet.IDNetworkStackLatency:  "NetworkStackLatency",
	packet.IDSetActorData:         "SetActorData",
	packet.IDMoveActorDelta:       "MoveActorDelta",
}

func probeName(id uint32) string {
	if n, ok := probePktName[id]; ok {
		return fmt.Sprintf("%d(%s)", id, n)
	}
	return strconv.FormatUint(uint64(id), 10)
}

// cmdProbe 执行 probe 命令
func (a *App) cmdProbe(args []string) error {
	if a.conn == nil {
		return fmt.Errorf("还没连上服务器（进服之后再 probe）")
	}
	if a.conn.Dead() {
		return fmt.Errorf("连接已断开，先 reconnect 再 probe")
	}
	if len(args) < 3 {
		return fmt.Errorf("用法：probe <x> <y> <z> [--edit] [--text-file 路径]")
	}
	var xyz [3]int
	for i := 0; i < 3; i++ {
		v, err := strconv.Atoi(args[i])
		if err != nil {
			return fmt.Errorf("坐标 %q 不是整数", args[i])
		}
		xyz[i] = v
	}
	doEdit := false
	writeOnly := false
	textFile := ""
	fatalder := false
	clickName := ""
	waitOverride := 0
	for i := 3; i < len(args); i++ {
		switch args[i] {
		case "--fatalder":
			fatalder = true
		case "--name":
			if i+1 < len(args) {
				clickName = args[i+1]
				i++
			}
		case "--wait":
			if i+1 < len(args) {
				if n, e := strconv.Atoi(args[i+1]); e == nil && n > 0 {
					waitOverride = n
				}
				i++
			}
		case "--face":
			if i+1 < len(args) {
				if n, e := strconv.Atoi(args[i+1]); e == nil {
					os.Setenv("NC_CLICK_FACE", args[i+1])
					fmt.Printf("  （本次点击 face=%d）\n", n)
				}
				i++
			}
		case "--edit":
			doEdit = true
		case "--write":
			// 不点击，直接发 BlockActorData（只为抓「我们发出去的原始字节」）
			writeOnly = true
		case "--text-file":
			if i+1 < len(args) {
				textFile = args[i+1]
				i++
			}
		}
	}
	_ = writeOnly // 预留：--write 模式暂未实现
	pos := protocol.BlockPos{int32(xyz[0]), int32(xyz[1]), int32(xyz[2])}
	fmt.Printf("  probe：点击 (%d,%d,%d)\n", xyz[0], xyz[1], xyz[2])

	// 记这一段时间里收到的包
	var mu sync.Mutex
	window := map[uint32]int{}
	order := make([]uint32, 0, 64)
	dial.SetPacketTap(func(id uint32, size int) {
		mu.Lock()
		window[id]++
		if len(order) < 2000 {
			order = append(order, id)
		}
		mu.Unlock()
	})
	defer dial.SetPacketTap(nil)

	dump := func(tag string) map[uint32]int {
		mu.Lock()
		cp := make(map[uint32]int, len(window))
		for k, v := range window {
			cp[k] = v
		}
		window = map[uint32]int{}
		mu.Unlock()
		type kv struct {
			id uint32
			n  int
		}
		var list []kv
		for id, n := range cp {
			list = append(list, kv{id, n})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].n > list[j].n })
		if len(list) == 0 {
			fmt.Printf("  [%s] 服务端一条包都没回\n", tag)
			return cp
		}
		var b strings.Builder
		for _, e := range list {
			if b.Len() > 0 {
				b.WriteString("  ")
			}
			b.WriteString(fmt.Sprintf("%sx%d", probeName(e.id), e.n))
		}
		fmt.Printf("  [%s] 收到：%s\n", tag, b.String())
		return cp
	}

	// 先清掉点击前积压的包，基线才有意义
	time.Sleep(300 * time.Millisecond)
	dump("点击前基线")

	if fatalder || os.Getenv("NC_CLICK_FATALDER") != "" {
		name := clickName
		if name == "" {
			name = os.Getenv("NC_CLICK_NAME")
		}
		if name == "" {
			name = "minecraft:chest"
		}
		face := int32(1)
		if v := os.Getenv("NC_CLICK_FACE"); v != "" {
			if n, e := strconv.Atoi(v); e == nil {
				face = int32(n)
			}
		}
		if err := a.conn.ClickBlockFatalder(pos, face, name, nil); err != nil {
			return fmt.Errorf("ClickBlockFatalder 失败: %w", err)
		}
		fmt.Println("  已发 ClickBlockFatalder（Fatalder 姿势：事务 + 两次 AuthInput）")
	} else if err := a.conn.ClickBlock(pos, clickFace()); err != nil {
		return fmt.Errorf("ClickBlock 失败: %w", err)
	}
	fmt.Println("  已发 ClickBlock（face=1 上表面）")
	// 服务端慢的时候 ContainerOpen/OpenSign 可能十几秒才来，等待时间可配
	waitMS := 2500
	if waitOverride > 0 {
		waitMS = waitOverride
	} else if v := os.Getenv("NC_CLICK_WAIT_MS"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n > 0 {
			waitMS = n
		}
	}
	time.Sleep(time.Duration(waitMS) * time.Millisecond)
	got := dump("ClickBlock 之后 2.5s")
	if got[packet.IDOpenSign] > 0 {
		fmt.Println("  服务端回了 OpenSign -- 点击姿势是对的，编辑器被打开了")
	} else {
		fmt.Println("  服务端没有回 OpenSign -- 这次点击没被当成「打开告示牌编辑器」")
	}

	if doEdit {
		text := "NC测试"
		if textFile != "" {
			b, err := os.ReadFile(textFile)
			if err != nil {
				return fmt.Errorf("读文字文件失败: %w", err)
			}
			text = strings.TrimRight(string(b), "\r\n")
		}
		fmt.Printf("  文字=%q（%d 字节 UTF-8）\n", text, len([]byte(text)))
		nbtData := map[string]any{
			"id":        "Sign",
			"isMovable": uint8(1),
			"FrontText": map[string]any{
				"Text":              text,
				"SignTextColor":     int32(-16777216),
				"IgnoreLighting":    uint8(0),
				"HideGlow":          uint8(0),
				"PersistFormatting": uint8(1),
				"TextOwner":         "",
			},
			"BackText": map[string]any{
				"Text":              "",
				"SignTextColor":     int32(-16777216),
				"IgnoreLighting":    uint8(0),
				"HideGlow":          uint8(0),
				"PersistFormatting": uint8(1),
				"TextOwner":         "",
			},
		}
		if err := a.conn.EditSignSide(pos, true, nbtData); err != nil {
			fmt.Printf("  EditSignSide 失败（说明服务端没给编辑器）: %v\n", err)
			// 退回直发：至少让「我们发出去了什么」有原始字节可查
			if werr := a.conn.WritePacket(&packet.BlockActorData{
				Position: pos, NBTData: nbtData,
			}); werr != nil {
				fmt.Printf("  直发 BlockActorData 也失败: %v\n", werr)
			} else {
				fmt.Println("  已退回直发 BlockActorData（NBT 带文字）")
			}
		} else {
			fmt.Println("  EditSignSide 成功（OpenSign -> BlockActorData 走完）")
		}
		time.Sleep(2000 * time.Millisecond)
		dump("写入之后 2s")
	}
	return nil
}

// clickFace 读 NC_CLICK_FACE（0=下 1=上 2=北 3=南 4=西 5=东），默认 1
func clickFace() int32 {
	if v := os.Getenv("NC_CLICK_FACE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return int32(n)
		}
	}
	return 1
}
