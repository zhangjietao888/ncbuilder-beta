package main

import (
	"fmt"
	"strconv"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// anvilmint <x> <y> <z> <名字>：只使用已存在的铁砧和背包已有物品，验证改名请求。
func (a *App) cmdAnvilMint(args []string) error {
	if a.conn == nil || a.conn.Dead() {
		return fmt.Errorf("还没连上服务器")
	}
	if len(args) < 4 {
		return fmt.Errorf("用法：anvilmint <x> <y> <z> <名字>")
	}
	x, e1 := strconv.Atoi(args[0])
	y, e2 := strconv.Atoi(args[1])
	z, e3 := strconv.Atoi(args[2])
	if e1 != nil || e2 != nil || e3 != nil {
		return fmt.Errorf("坐标必须是整数")
	}
	name := args[3]
	fmt.Printf("  [anvilmint] 使用现有铁砧 (%d,%d,%d)，目标名称=%q\n", x, y, z, name)
	out, err := a.conn.RenameExistingInAnvil(protocol.BlockPos{int32(x), int32(y), int32(z)}, name)
	if err != nil {
		return err
	}
	fmt.Printf("  [anvilmint] 改名完成：SN=%d count=%d name=%q\n", out.StackNetworkID, out.Stack.Count, name)
	return nil
}
