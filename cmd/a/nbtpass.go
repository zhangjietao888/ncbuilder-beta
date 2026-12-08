package main

// 导入后的 NBT 补写：命令方块 / 示牌 / 容器等方块实体数据。
//
// 为什么需要单独一趟：
//   load1（新算法）只把方块摆上去，**不写方块实体 NBT**；
//   旧的 load 路径走 importer.Run，那里有 NBT 趟（opt.NBTWriter）。
//   结果：用 load1 导入后，命令方块没命令、箱子没物品。
//
// 这一趟的关键前提（实测出来的）：
//   服务端的命令只作用于「已加载的区块」。远处 setblock / replaceitem 一律
//   executeResult=false。所以先铺一层 tickingarea 把整片区域常加载，写完再清掉。

import (
	"fmt"
	"os"
	"strings"
	"time"

	"nc/internal/building"
	"nc/internal/nbtx"
)

// writeAllNBT 把 src 里所有方块实体按 origin 偏移写进世界。
func (a *App) writeAllNBT(path string, origin [3]int, progress func(done, total int)) (int, error) {
	v, err := building.Open(path)
	if err != nil {
		return 0, err
	}
	if len(v.NBT) == 0 {
		return 0, nil
	}

	// (2) 逐个方块实体写入
	done := 0
	total := len(v.NBT)
	lastTP := [3]int{1 << 30, 0, 0}
	for _, nb := range v.NBT {
		wx, wy, wz := origin[0]+nb.X, origin[1]+nb.Y, origin[2]+nb.Z
		dx, dy, dz := wx-lastTP[0], wy-lastTP[1], wz-lastTP[2]
		if dx*dx+dy*dy+dz*dz > 12*12 {
			_ = a.conn.SendCommand(fmt.Sprintf("tp %d %d %d", wx, wy+1, wz))
			a.conn.SetPosition(float64(wx), float64(wy+1), float64(wz))
			lastTP = [3]int{wx, wy, wz}
			time.Sleep(60 * time.Millisecond)
		}
		if err := a.conn.SendBlockNBT(nb, wx, wy, wz); err != nil {
			return done, fmt.Errorf("写 NBT (%d,%d,%d) 失败: %w", wx, wy, wz, err)
		}
		// 酿造台的燃料槽（slot.container 4）服务端不会随 BlockActorData 落库，
		// 必须单独用 replaceitem 补一次。实测：不补的话每台都缺 1 个 blaze_powder。
		a.brewSlot4Fix(nb, wx, wy, wz)
		done++
		if os.Getenv("NC_NBT_FAST") == "" {
			time.Sleep(18 * time.Millisecond)
		}
		if progress != nil && done%64 == 0 {
			progress(done, total)
		}
	}
	if progress != nil {
		progress(done, total)
	}
	return done, nil
}

// brewSlot4Fix 给酿造台补燃料槽（slot.container 4）。
//
// 为什么要单独补：BlockActorData 里带的 Items 数组包含 slot 4，
// 但服务端写入时只落 0/1/2 三个药水槽，燃料槽永远是空的
// （实测 24 台酿造台各缺 1 个 blaze_powder）。
// 用 replaceitem 单独写一次就能落地，导出可见。
func (a *App) brewSlot4Fix(nb building.BlockNBT, wx, wy, wz int) {
	if nb.Kind != "container" {
		return
	}
	name := strings.ToLower(nb.Name)
	if !strings.Contains(name, "brewing_stand") || strings.Contains(name, "brewing_stand_block") {
		// 只处理方块本身的酿造台，不处理容器里的"酿造台物品"
		if !strings.Contains(name, "minecraft:brewing_stand") {
			return
		}
	}
	m, err := nbtx.DecodeLittleEndian(nb.Raw)
	if err != nil {
		return
	}
	mm, _ := m.(map[string]any)
	if mm == nil {
		return
	}
	items, _ := mm["Items"].([]any)
	for _, it := range items {
		im, _ := it.(map[string]any)
		if im == nil {
			continue
		}
		slot, _ := toInt(im["Slot"])
		if slot != 4 {
			continue
		}
		name2, _ := im["Name"].(string)
		if name2 == "" {
			continue
		}
		cnt, _ := toInt(im["Count"])
		if cnt <= 0 {
			cnt = 1
		}
		// brewSlot4Fix 需要先把机器人送到位：replaceitem 是**命令**，
		// 只对「玩家附近且已加载」的方块生效（BlockActorData 没这个限制）。
		// 实测：不显式 tp 的话，这批补槽命令会静默失败，导出仍然缺 24 个燃料槽。
		_ = a.conn.SendCommand(fmt.Sprintf("tp %d %d %d", wx, wy+1, wz))
		a.conn.SetPosition(float64(wx), float64(wy+1), float64(wz))
		time.Sleep(150 * time.Millisecond)
		_ = a.conn.SendCommand(fmt.Sprintf(
			"replaceitem block %d %d %d slot.container 4 %s %d", wx, wy, wz, name2, cnt))
		time.Sleep(60 * time.Millisecond)
		return // 一个酿造台只有一个燃料槽
	}
}

// toInt 把 NBT 里的数值统一转成 int
func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case int8:
		return int(t), true
	case uint8:
		return int(t), true
	case int16:
		return int(t), true
	case uint16:
		return int(t), true
	case int32:
		return int(t), true
	case uint32:
		return int(t), true
	case int64:
		return int(t), true
	case uint64:
		return int(t), true
	case int:
		return t, true
	}
	return 0, false
}
