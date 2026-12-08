// 按 Fatalder（开源、在网易租赁服上验证可用）的点击姿势发交互。
//
// 关键差别（对比我们之前的实现）：
//  1. 先发 InventoryTransaction(ClickBlock)，HeldItem 用**真实热栏快照**、BlockRuntimeID 用真实运行时 ID；
//  2. 之后**必须补两次 PlayerAuthInput**，每次之前先「等一次变更同步」（网易的空 AI 命令回执）；
//  3. PlayerAuthInput 只填 InputData 的一个标志位 + Position（不要塞 yaw/camera 等一堆字段）。
//
// 参考实现：Fatalder / modules/FunShuttler/game_control/game_interface/bot_click.go
package dial

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// awaitChanges 等一次变更同步：发一条空 AI 命令并等回执（对应 Fatalder 的 AwaitChangesGeneral）
func (c *Conn) awaitChanges(timeout time.Duration) error {
	msg, ok, hasResult, _ := c.SendCommandResult("", timeout)
	if !hasResult {
		return fmt.Errorf("空命令没有回执")
	}
	_ = msg
	_ = ok
	return nil
}

// ClickBlockFatalder 按 Fatalder 的姿势点击方块（这是能在网易租赁服上打开告示牌/容器的写法）
func (c *Conn) ClickBlockFatalder(pos protocol.BlockPos, face int32, blockName string, blockStates map[string]any) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	if len(blockStates) == 0 {
		blockStates = parseStatesEnv(os.Getenv("NC_CLICK_STATES"))
	}
	rtid := blockRuntimeID(containerTarget{Name: blockName, States: blockStates})
	if rtid == 0 {
		return fmt.Errorf("查不到 %s %v 的运行时 ID", blockName, blockStates)
	}
	if os.Getenv("NC_CLICK_NO_TP") == "" {
		// 本服是客户端权威移动：PlayerAuthInput 一律 reason=180，位置同步也不要用它。
		// 想回到旧行为设 NC_CLICK_AUTH=1。
		if os.Getenv("NC_CLICK_AUTH") != "" {
			c.startPositionSync()
		}
		if err := c.standAndAim(pos, face); err != nil {
			return err
		}
	} else {
		c.netLog("(NC_CLICK_NO_TP=1：不传送、不对准，直接用当前位置点击)")
	}

	// 关键：点击前先同步背包。网易反作弊会校验「客户端声称的手持物品」，
	// 不一致就直接 reason=180 踢线（实测点击后服务端连发 5 条 InventoryContent 再断开）。
	if os.Getenv("NC_SKIP_INV_SYNC") == "" {
		if ok := c.SyncHand(6 * time.Second); ok {
			c.netLog("(已同步手持，随后点击)")
		}
	}

	x, y, z := c.Position()
	// 手动指定交互位置：/tp 之后本地位置可能还是旧的（服务端已经把你挪过去了），
	// 事务里带上旧位置会被判「位置不一致」-> reason=180。
	if v := os.Getenv("NC_CLICK_POS"); v != "" {
		parts := strings.Split(v, ",")
		if len(parts) == 3 {
			var f [3]float64
			ok := true
			for i := 0; i < 3; i++ {
				n, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
				if err != nil {
					ok = false
					break
				}
				f[i] = n
			}
			if ok {
				x, y, z = f[0], f[1], f[2]
				c.netLog("(用 NC_CLICK_POS 指定交互位置 %.1f,%.1f,%.1f)", x, y, z)
			}
		}
	}
	held := c.heldStack()
	c.netLog("-> [Fatalder] 点击 (%d,%d,%d) face=%d rtid=%d held(net=%d,count=%d) pos=(%.1f,%.1f,%.1f)",
		pos.X(), pos.Y(), pos.Z(), face, rtid, held.StackNetworkID, held.Stack.Count, x, y, z)

	// NC_CLICK_MODE=pairaction：PlayerAction 按下/抬起 包住事务，不发 AuthInput
	if os.Getenv("NC_CLICK_MODE") == "pairaction" {
		rid := c.runtimeID()
		_ = c.writeOut(&packet.PlayerAction{
			EntityRuntimeID: rid, ActionType: protocol.PlayerActionStartItemUseOn, BlockPosition: pos,
		})
		time.Sleep(60 * time.Millisecond)
		// 客户端权威移动：先把「我站在这里」报给服务端，再发事务，
		// 否则服务端眼里我们还在老位置，交互会被判越距/非法而不执行。
		if os.Getenv("NC_CLICK_AUTH") == "" {
			if err := c.SendMovePlayerAt(x, y, z); err != nil {
				return fmt.Errorf("发 MovePlayer(定位) 失败: %w", err)
			}
			time.Sleep(150 * time.Millisecond)
		}

		if err := c.writeOut(&packet.InventoryTransaction{
			Actions: []protocol.InventoryAction{},
			TransactionData: &protocol.UseItemTransactionData{
				ActionType:     protocol.UseItemActionClickBlock,
				BlockPosition:  pos,
				BlockFace:      face,
				HotBarSlot:     0,
				HeldItem:       c.heldStack(),
				Position:       mgl32.Vec3{float32(x), float32(y), float32(z)},
				BlockRuntimeID: rtid,
			},
		}); err != nil {
			return fmt.Errorf("发 InventoryTransaction 失败: %w", err)
		}
		time.Sleep(60 * time.Millisecond)
		_ = c.writeOut(&packet.PlayerAction{
			EntityRuntimeID: rid, ActionType: protocol.PlayerActionStopItemUseOn, BlockPosition: pos,
		})
		return nil
	}

	if os.Getenv("NC_AUTH_ONLY") != "" {
		// 只发 AuthInput，不发事务：用来判断「踢线」是 AuthInput 还是事务引起的
		for i := 0; i < 2; i++ {
			if os.Getenv("NC_NO_AWAIT") == "" {
				_ = c.awaitChanges(2 * time.Second)
			}
			flags := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
			flags.Set(packet.InputFlagClientAckServerData)
			// Tick 必须单调递增（服务端会校验，0 或倒退都直接 reason=180）
			_ = c.writeOut(&packet.PlayerAuthInput{
				InputData: flags,
				Position:  mgl32.Vec3{float32(x), float32(y), float32(z)},
				Tick:      c.nextAuthTick(),
			})
			time.Sleep(120 * time.Millisecond)
		}
		return nil
	}

	if err := c.writeOut(&packet.InventoryTransaction{
		Actions: []protocol.InventoryAction{},
		TransactionData: &protocol.UseItemTransactionData{
			ActionType:     protocol.UseItemActionClickBlock,
			BlockPosition:  pos,
			BlockFace:      face,
			HotBarSlot:     0,
			HeldItem:       held,
			Position:       mgl32.Vec3{float32(x), float32(y), float32(z)},
			BlockRuntimeID: rtid,
		},
	}); err != nil {
		return fmt.Errorf("发 InventoryTransaction(ClickBlock) 失败: %w", err)
	}

	if os.Getenv("NC_TXN_ONLY") != "" {
		return nil
	}

	// 本服是客户端权威移动（MovePlayer 被接受、PlayerAuthInput 一律 reason=180），
	// 所以点击后的「提交」用 MovePlayer 而不是 AuthInput。
	// 默认走 MovePlayer（实测本服接受 MovePlayer、拒绝 PlayerAuthInput）
	if os.Getenv("NC_CLICK_AUTH") == "" {
		for i := 0; i < 2; i++ {
			if err := c.SendMovePlayerOnce(); err != nil {
				return fmt.Errorf("发 MovePlayer #%d 失败: %w", i+1, err)
			}
			time.Sleep(150 * time.Millisecond)
		}
		return nil
	}

	// 两次「等变更 -> 补 PlayerAuthInput」
	nTimes := 2
	if os.Getenv("NC_AUTH_ONCE") != "" {
		nTimes = 1
	}
	for i := 0; i < nTimes; i++ {
		// NC_NO_AWAIT=1：跳过「空命令 flush」。空命令在网易端可能被判非法，
		// 实测点击后紧跟空命令 + AuthInput 会 reason=180 断线。
		if os.Getenv("NC_NO_AWAIT") == "" {
			if err := c.awaitChanges(3 * time.Second); err != nil {
				c.netLog("(awaitChanges #%d 失败: %v)", i+1, err)
			}
		}
		// NC_AUTH_INTERACT=1：AuthInput 里带上 ItemInteractionData（真客户端都这么发）。
		// 只发事务、AuthInput 里不带交互声明，服务端可能判「事务没有对应交互」-> 180。
		if os.Getenv("NC_AUTH_INTERACT") != "" {
			interact := &protocol.UseItemTransactionData{
				ActionType:     protocol.UseItemActionClickBlock,
				BlockPosition:  pos,
				BlockFace:      face,
				HotBarSlot:     0,
				HeldItem:       held,
				Position:       mgl32.Vec3{float32(x), float32(y), float32(z)},
				BlockRuntimeID: rtid,
			}
			if err := c.sendAuthTick(interact); err != nil {
				return fmt.Errorf("发 PlayerAuthInput(带交互) #%d 失败: %w", i+1, err)
			}
			continue
		}
		// NC_AUTH_FULL=1：用完整字段的 AuthInput（sendAuthTick），对照最小写法是否都会踢
		if os.Getenv("NC_AUTH_FULL") != "" {
			if err := c.sendAuthTick(nil); err != nil {
				return fmt.Errorf("发 PlayerAuthInput(完整) #%d 失败: %w", i+1, err)
			}
			continue
		}
		flags := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
		flags.Set(packet.InputFlagClientAckServerData)
		// Tick 必须单调递增：之前这里留 0，而位置同步的 AuthInput 在涨，
		// 服务端看到 tick 倒退就 reason=180 踢线（实测「发 PlayerAuthInput #2 失败」）。
		if err := c.writeOut(&packet.PlayerAuthInput{
			InputData: flags,
			Position:  mgl32.Vec3{float32(x), float32(y), float32(z)},
			Tick:      c.nextAuthTick(),
		}); err != nil {
			return fmt.Errorf("发 PlayerAuthInput #%d 失败: %w", i+1, err)
		}
	}
	return nil
}

// parseStatesEnv 解析 NC_CLICK_STATES（形如 ground_sign_direction=13,facing_direction=4）
func parseStatesEnv(v string) map[string]any {
	if v == "" {
		return nil
	}
	m := map[string]any{}
	for _, kv := range strings.Split(v, ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(kv[:i])
		val := strings.TrimSpace(kv[i+1:])
		if n, err := strconv.Atoi(val); err == nil {
			m[k] = int32(n)
			continue
		}
		if val == "true" || val == "false" {
			m[k] = val == "true"
			continue
		}
		m[k] = val
	}
	return m
}
