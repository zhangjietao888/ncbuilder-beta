package main

// 导入后的自检与补导。
//
// 为什么需要（实测数据）：
//
//	一份 357 万块的 schematic，load1 跑完 88 片、日志显示「整份完成」，
//	导出后只落地 268 万块（缺 24.7%）。
//	原因是 load1 属于 fire-and-forget：命令发出去就记账，
//	服务端因为限流/配额没执行也不会回报错。
//
// 做法：
//  1. 整份导完后，导出该区域并与源文件逐格比对
//  2. 把缺失格子映射回「第几片」，只重导这些片
//  3. 循环，直到缺失为 0 或连续两轮不再下降
//
// 开关：
//
//	NC_LOAD1_VERIFY=0          关闭自检（默认开启）
//	NC_LOAD1_VERIFY_ROUNDS=3   最多补导几轮
//
// 注意：这一步全程走命令通道，不需要任何交互能力。

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nc/internal/building"
)

// pendingTiles 只导指定的片（nil = 全部）。由 verifyAndRepair 设置。
var pendingTiles map[int]bool

func verifyEnabled() bool {
	return os.Getenv("NC_LOAD1_VERIFY") != "0"
}

func verifyRounds() int {
	if v := os.Getenv("NC_LOAD1_VERIFY_ROUNDS"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n > 0 && n <= 10 {
			return n
		}
	}
	return 3
}

// verifyAndRepair 导出 -> 比对 -> 只补缺失的片 -> 再比对。
//
// origin 是本次导入用的世界原点（load1 已把 X/Z 对齐到 16）。
func (a *App) verifyAndRepair(path string, origin [3]int) error {
	src, err := building.Open(path)
	if err != nil {
		return fmt.Errorf("自检打开源失败: %w", err)
	}
	w, h, l := src.Width, src.Height, src.Length

	// 体积过大时不做全量自检。
	//
	// 自检的做法是「导出整个区域 -> 逐格比对」，代价与体积线性相关。
	// 实测 356 万块的建筑（481x256x700）触发过一次：导出要跑几十分钟，
	// 还没导完就拿不到完整数据，于是判定「缺失」并触发补导重跑，
	// 看起来像是「导完又从头来」。
	// 这里设一个阈值：超过 200 万格就跳过，提示用户手工抽查。
	const maxSelfCheckCells = 2_000_000
	if w*h*l > maxSelfCheckCells {
		fmt.Printf("  建筑体积 %d 格（%dx%dx%d）超过自检上限 %d，跳过全量自检。\n",
			w*h*l, w, h, l, maxSelfCheckCells)
		fmt.Printf("    需要验证时手工抽查一块：export chk <x1 y1 z1> <x2 y2 z2> <目录>\n")
		return nil
	}

	x0, y0, z0 := origin[0], origin[1], origin[2]
	x1, y1, z1 := x0+w-1, y0+h-1, z0+l-1

	rounds := verifyRounds()
	prevMissing := -1
	for round := 1; round <= rounds; round++ {
		// 导出前把机器人送到区域中心：服务端只给"玩家附近"的区块发子区块，
		// 否则导出会失败（实测：收到 5025 个 LevelChunk 但零个子区块）。
		cx := x0 + w/2
		cz := z0 + l/2
		cy := y0 + h + 4
		_ = a.conn.SendCommand(fmt.Sprintf("tp %d %d %d", cx, cy, cz))
		a.conn.SetPosition(float64(cx), float64(cy), float64(cz))
		time.Sleep(4000 * time.Millisecond)
		fmt.Printf("  自检：已传送到区域中心 (%d,%d,%d)，等区块加载\n", cx, cy, cz)

		dir, err := os.MkdirTemp("", "nc-verify-")
		if err != nil {
			return err
		}
		// 自检用的导出只是中间产物，任务结束（或这里返回）时删掉，
		// 否则每轮自检都在 /tmp 留一份 nc-verify-* 和 .mcworld。
		defer os.RemoveAll(dir)
		name := fmt.Sprintf("selfcheck%d", round)
		if err := a.cmdExport([]string{name,
			strconv.Itoa(x0), strconv.Itoa(y0), strconv.Itoa(z0),
			strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(z1), dir}); err != nil {
			return fmt.Errorf("自检导出失败: %w", err)
		}
		outPath := filepath.Join(dir, name+".mcworld")
		if _, e := os.Stat(outPath); e != nil {
			ents, _ := os.ReadDir(dir)
			for _, f := range ents {
				if strings.HasSuffix(strings.ToLower(f.Name()), ".mcworld") {
					outPath = filepath.Join(dir, f.Name())
					break
				}
			}
		}
		exp, err := building.Open(outPath)
		if err != nil {
			return fmt.Errorf("自检打开导出失败: %w", err)
		}

		missing, extra, diff, tiles := compareForRepair(src, exp, x0, y0, z0)
		fmt.Printf("\n  自检第 %d 轮：缺失 %d  多出 %d  不同 %d（涉及 %d 片）\n",
			round, missing, extra, diff, len(tiles))
		if missing == 0 && diff == 0 {
			fmt.Println("  自检通过：落地与源文件一致")
			return nil
		}
		if prevMissing >= 0 && missing >= prevMissing {
			fmt.Printf("  缺失没有下降（上轮 %d -> 本轮 %d），停止补导\n", prevMissing, missing)
			return fmt.Errorf("自检未通过（缺失 %d，已停止）", missing)
		}
		prevMissing = missing
		if len(tiles) == 0 {
			return fmt.Errorf("自检未通过（缺失 %d，但定位不到片）", missing)
		}

		fmt.Printf("  (restart) 补导 %d 个片...\n", len(tiles))
		pendingTiles = tiles
		err = a.runLoad1(path, origin, true)
		pendingTiles = nil
		if err != nil {
			return fmt.Errorf("补导失败: %w", err)
		}
	}
	return fmt.Errorf("自检 %d 轮后仍未通过", rounds)
}

// compareForRepair 逐格比对源与导出，返回缺失/多出/不同数量，
// 以及缺失格子落在哪些片（用于只补那几片）。
//
// 坐标系：源用本地坐标 (0..w,0..h,0..l)，导出用相对导出窗口原点的坐标，
// 两者窗口原点相同（都从 origin 开始），因此可以直接对位。
func compareForRepair(src, exp *building.Volume, x0, y0, z0 int) (missing, extra, diff int, tiles map[int]bool) {
	tiles = map[int]bool{}
	w, h, l := src.Width, src.Height, src.Length
	for y := 0; y < h; y++ {
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				want := ""
				if i := src.IndexAt(x, y, z); int(i) >= 0 && int(i) < len(src.Palette) {
					want = paletteKey(src.Palette[i])
				}
				got := ""
				if x < exp.Width && y < exp.Height && z < exp.Length {
					if i := exp.IndexAt(x, y, z); int(i) >= 0 && int(i) < len(exp.Palette) {
						got = paletteKey(exp.Palette[i])
					}
				}
				if want == got {
					continue
				}
				switch {
				case want != "" && got == "":
					missing++
				case want == "" && got != "":
					extra++
					continue
				default:
					diff++
				}
				// 用世界坐标算片号（tileIndexAt 期望世界坐标）
				if t := tileIndexAt("load1", w, l, [3]int{x0, y0, z0}, x0+x, z0+z); t >= 0 {
					tiles[t] = true
				}
			}
		}
	}
	return
}
