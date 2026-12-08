package main

import (
	"fmt"
	"strconv"
	"strings"

	"nc/internal/building"
	"nc/internal/dial"
)

// cmdFixItems 只重写容器物品，不动方块。
//
// 用途：某次导入因为链路问题只写进了部分物品（例如「整箱只剩 1 件」），
// 用它把源文件里这些容器的物品按原样重发一遍，比整份重导快得多。
//
//	fixitems <文件> <originX> <originY> <originZ> [x1 y1 z1 x2 y2 z2]
//
// 坐标是世界坐标；给了范围就只修范围内的容器。
func (a *App) cmdFixItems(args []string) error {
	if len(args) < 4 {
		return fmt.Errorf("用法：fixitems <文件> <originX> <originY> <originZ> [x1 y1 z1 x2 y2 z2]")
	}
	path := strings.Trim(args[0], "\"")
	var org [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(args[i+1])
		if err != nil {
			return fmt.Errorf("原点要是整数：%s", args[i+1])
		}
		org[i] = n
	}
	hasRange := false
	var r [6]int
	if len(args) >= 10 {
		for i := 0; i < 6; i++ {
			n, err := strconv.Atoi(args[4+i])
			if err != nil {
				return fmt.Errorf("范围要是整数：%s", args[4+i])
			}
			r[i] = n
		}
		hasRange = true
	}

	v, err := building.Open(path)
	if err != nil {
		return err
	}

	containers := 0
	items := 0
	failed := 0
	for _, nb := range v.NBT {
		if nb.Kind != "container" {
			continue
		}
		wx, wy, wz := org[0]+nb.X, org[1]+nb.Y, org[2]+nb.Z
		if hasRange {
			if wx < minInt(r[0], r[3]) || wx > maxInt(r[0], r[3]) ||
				wy < minInt(r[1], r[4]) || wy > maxInt(r[1], r[4]) ||
				wz < minInt(r[2], r[5]) || wz > maxInt(r[2], r[5]) {
				continue
			}
		}
		list := dial.ContainerItemsOf(nb)
		if len(list) == 0 {
			continue
		}
		containers++
		for _, it := range list {
			name := strings.TrimSpace(it.Name)
			if name == "" || it.Count <= 0 || name == "air" || strings.HasSuffix(name, ":air") {
				continue
			}
			if !strings.Contains(name, ":") {
				name = "minecraft:" + name
			}
			cmd := fmt.Sprintf("replaceitem block %d %d %d slot.container %d %s %d %d",
				wx, wy, wz, it.Slot, name, it.Count, it.Data)
			if _, ok := a.conn.RunCommandRetry(cmd, 2, dial.CmdTimeout()); !ok {
				failed++
				fmt.Printf("  %s\n", cmd)
				continue
			}
			items++
		}
		fmt.Printf("  (%d,%d,%d) 写入 %d 件\n", wx, wy, wz, len(list))
	}
	fmt.Printf("  完成：容器 %d 个，物品 %d 件，失败 %d 条\n", containers, items, failed)
	if failed > 0 {
		return fmt.Errorf("%d 条没写成功（可能还在限流，稍后重跑）", failed)
	}
	return nil
}
