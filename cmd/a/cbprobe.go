// cbprobe：复现 v5.6 里验证过的命令方块写入流程
//
// v5.6 的进度存档记着这一步能成：
//
//	① setblock 12000 10 12000 repeating_command_block
//	② CommandBlockUpdate 写入 /scoreboard objectives add NCVERIFY dummy
//	③ 循环方块常开 → 命令自动执行 → 创建记分板目标
//	④ gamerule sendcommandfeedback true 后 /scoreboard objectives list
//	→ 输出里出现 NCVERIFY
//
// 但现在的 BDX 批量导入走同一条分支，方块在、命令文本却是空壳。
// 这个命令把 v5.6 的流程原样跑一遍，用来区分是「包本身不能用」还是
// 「批量导入时某个前提没满足」。
//
// 用法：cbprobe <x> <y> <z> [命令文本]
package main

import (
	"fmt"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/dial"
)

func (a *App) cmdCBProbe(args []string) {
	if a.conn == nil || a.conn.Dead() {
		fmt.Println("  还没连上服务器")
		return
	}
	if len(args) < 3 {
		fmt.Println("  用法：cbprobe <x> <y> <z> [命令文本]")
		return
	}
	var x, y, z int
	fmt.Sscanf(args[0], "%d", &x)
	fmt.Sscanf(args[1], "%d", &y)
	fmt.Sscanf(args[2], "%d", &z)
	cmd := "scoreboard objectives add NCPROBE dummy"
	if len(args) >= 4 {
		cmd = args[3]
	}
	var pos protocol.BlockPos
	fmt.Printf("  目标 %d %d %d\n", x, y, z)

	// ⓪ 先传送到目标附近。
	// 命令只在机器人附近生效：远处坐标的 setblock 会被服务端拒掉
	// （区块没加载 / 距离限制），而 SendCommand 不带回执看不出来。
	// 先确认回执真的打开了。
	// 裸发一条 gamerule 不够 —— 那条命令本身走 fire-and-forget，
	// 而且服务端可能还在初始化。ensureFeedbackOn 会发查询确认收到回复。
	if !a.ensureFeedbackOn() {
		fmt.Println("  sendcommandfeedback 没确认成功，回执可能只有 executeResult")
	}
	// tp 要等确认。裸发一条 fire-and-forget 的 tp，服务端还没更新位置时
	// 后面用 ~ 相对坐标就会算到旧位置上去。
	if m, ok, _, _ := a.conn.SendCommandResult(
		fmt.Sprintf("tp %d %d %d", x, y+1, z), dial.CmdTimeout()); ok {
		fmt.Printf("  tp → %q\n", m)
	} else {
		fmt.Printf("  tp 没回执\n")
	}
	// 位置同步还要一点时间（服务端 → 客户端回写）
	a.conn.SetPosition(float64(x)+0.5, float64(y+1), float64(z)+0.5)
	// 等区块加载完。命令在远处失败是因为区块没加载，而区块加载要时间。
	time.Sleep(3 * time.Second)

	// ① 用相对坐标放方块（机器人脚下），一定在已加载区块内
	if m, ok, _, _ := a.conn.SendCommandResult(
		"setblock ~ ~-1 ~ repeating_command_block", dial.CmdTimeout()); ok {
		fmt.Printf("  setblock → %q\n", m)
	} else {
		fmt.Printf("  setblock 没回执\n")
	}
	time.Sleep(800 * time.Millisecond)

	// 从客户端位置算出方块的绝对坐标（tp 后位置已更新）
	px, py, pz := a.conn.Position()
	x, y, z = int(px), int(py)-1, int(pz)
	pos = protocol.BlockPos{int32(x), int32(y), int32(z)}
	fmt.Printf("  实际方块坐标 %d %d %d（客户端位置 %.1f %.1f %.1f）\n", x, y, z, px, py, pz)

	// ② 发 CommandBlockUpdate
	pk := &packet.CommandBlockUpdate{
		Block:              true,
		Position:           pos,
		Mode:               packet.CommandBlockRepeating,
		NeedsRedstone:      false,
		Conditional:        false,
		Command:            cmd,
		LastOutput:         "",
		Name:               "",
		FilteredName:       "",
		ShouldTrackOutput:  false,
		TickDelay:          0,
		ExecuteOnFirstTick: true,
	}
	if err := a.conn.WritePacket(pk); err != nil {
		fmt.Printf("  CommandBlockUpdate 发送失败: %v\n", err)
		return
	}
	fmt.Printf("  已发 CommandBlockUpdate（Mode=repeating, auto=1, Command=%q）\n", cmd)
	time.Sleep(1200 * time.Millisecond)

	// ③ 打开回执，让命令方块执行命令时能产生可见结果
	_ = a.conn.SendCommand("gamerule sendcommandfeedback true")
	time.Sleep(300 * time.Millisecond)

	// ④ 查询
	msg, ok, hasRes, elapsed := a.conn.SendCommandResult("scoreboard objectives list", dial.CmdTimeout())
	fmt.Printf("  scoreboard objectives list → ok=%v hasResult=%v 用时 %v\n", ok, hasRes, elapsed.Round(time.Millisecond))
	fmt.Printf("  返回: %q\n", msg)

	// 再看一眼方块还在不在、是不是命令方块
	if m2, ok2, _, _ := a.conn.SendCommandResult(
		fmt.Sprintf("testforblock %d %d %d command_block", x, y, z), dial.CmdTimeout()); ok2 {
		fmt.Printf("  testforblock command_block → %q\n", m2)
	} else if m3, ok3, _, _ := a.conn.SendCommandResult(
		fmt.Sprintf("testforblock %d %d %d repeating_command_block", x, y, z), dial.CmdTimeout()); ok3 {
		fmt.Printf("  testforblock repeating_command_block → %q\n", m3)
	} else {
		fmt.Printf("  testforblock 两种都失败\n")
	}

	// 不在这里关 feedback：cbprobe 是排查命令，留着方便继续观察
}
