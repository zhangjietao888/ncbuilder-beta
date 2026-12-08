package main

import (
	"fmt"
	"strconv"
	"time"

	"nc/internal/dial"
)

// cmdClear 把一块区域填成空气（或指定方块）。
//
// 为什么要专门做这个命令：/fill 一次最多 32768 格，超了服务端直接 executeResult=false，
// 而且命令通道被限流时完全没有回执 -- 所以这里按体积自动分段，并逐段重试。
//
//	clear <x1> <y1> <z1> <x2> <y2> <z2> [方块名]
func (a *App) cmdClear(args []string) error {
	if len(args) < 6 {
		return fmt.Errorf("用法：clear <x1> <y1> <z1> <x2> <y2> <z2> [方块名]")
	}
	var v [6]int
	for i := 0; i < 6; i++ {
		n, err := strconv.Atoi(args[i])
		if err != nil {
			return fmt.Errorf("坐标要是整数：%s", args[i])
		}
		v[i] = n
	}
	block := "air"
	if len(args) >= 7 {
		block = args[6]
	}
	x1, y1, z1 := minInt(v[0], v[3]), minInt(v[1], v[4]), minInt(v[2], v[5])
	x2, y2, z2 := maxInt(v[0], v[3]), maxInt(v[1], v[4]), maxInt(v[2], v[5])

	const maxCells = 32000
	// 按 y 分段：每段的 x/z 覆盖全范围，只切 y
	total := (x2 - x1 + 1) * (y2 - y1 + 1) * (z2 - z1 + 1)
	fmt.Printf("  清空 (%d,%d,%d)~(%d,%d,%d) -> %s，共 %d 格\n", x1, y1, z1, x2, y2, z2, block, total)

	perLayer := (x2 - x1 + 1) * (z2 - z1 + 1)
	layersPerBatch := maxCells / perLayer
	if layersPerBatch < 1 {
		return fmt.Errorf("单层就超过 %d 格（%d），请自己再切小一点", maxCells, perLayer)
	}
	okCount, failCount := 0, 0
	for y := y1; y <= y2; y += layersPerBatch {
		ye := y + layersPerBatch - 1
		if ye > y2 {
			ye = y2
		}
		cmd := fmt.Sprintf("fill %d %d %d %d %d %d %s", x1, y, z1, x2, ye, z2, block)
		msg, ok := a.conn.RunCommandRetry(cmd, 3, dial.CmdTimeout())
		if ok {
			okCount++
			fmt.Printf("  %s（%s）\n", cmd, msg)
		} else {
			failCount++
			fmt.Printf("  %s（没回执：%s）\n", cmd, msg)
		}
	}
	fmt.Printf("  完成：成功 %d 段，失败 %d 段\n", okCount, failCount)
	if failCount > 0 {
		return fmt.Errorf("%d 段没成功（命令通道可能在限流，过一会儿重跑）", failCount)
	}
	return nil
}

// cmdWaitReady 等命令通道恢复：反复发一条无副作用的查询命令，
// 直到拿到回执（服务端限流时能省掉一堆无效的导入/清空尝试）。
//
//	waitready [最多等多少秒，默认 600]
func (a *App) cmdWaitReady(args []string) error {
	limit := 600
	if len(args) >= 1 {
		if n, err := strconv.Atoi(args[0]); err == nil && n > 0 {
			limit = n
		}
	}
	deadline := time.Now().Add(time.Duration(limit) * time.Second)
	try := 0
	for time.Now().Before(deadline) {
		try++
		msg, ok, hasResult, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout())
		if hasResult && ok {
			fmt.Printf("  命令通道已恢复（第 %d 次尝试，%s）\n", try, msg)
			return nil
		}
		left := int(time.Until(deadline).Seconds())
		fmt.Printf("  ... 还没恢复（第 %d 次），剩余 %ds\n", try, left)
		time.Sleep(10 * time.Second)
	}
	return fmt.Errorf("等了 %d 秒命令通道仍无回执（服务端限流），过一会儿再来", limit)
}
