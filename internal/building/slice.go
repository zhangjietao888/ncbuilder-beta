package building

// XZ 平面四叉切分。
//
// 规则（按需求固定下来）：
//
//  1. Minecraft 的坐标是 X、Z 构成水平面，Y 是高度轴；
//     所以切块只在 XZ 上做，每块都是**整根 Y 柱子**，Y 不参与切分。
//  2. 每一刀把当前矩形横竖各切一次 -> 4 块（中线切）。若只有一边超过目标尺寸，
//     就只切那一边（另一边切出来会是 0 宽，没有意义）。
//  3. 递归切到每块 X ≤ 16 且 Z ≤ 16 为止。16x16 是目标，边缘块可以更小。
//  4. **每一刀都回调一次**，作为客户端进度增量。
//
// 用半开区间 [X0,X1) x [Z0,Z1)，这样相邻块不会重叠，也不会有 off-by-one。

import (
	"fmt"
	"time"
)

// Target 默认目标尺寸（XZ 平面上的格数）
const Target = 16

// Tile 是一块叶子区域（半开区间，Y 方向贯穿整个体积）
type Tile struct {
	X0, Z0, X1, Z1 int
	// Depth 切了几刀到这个块（0 = 原始尺寸就 ≤ 目标）
	Depth int
	// Blocks 该块内的非空气方块数（由调用方填，切片器不碰体积）
	Blocks int64
}

// W 返回 X 方向宽度
func (t Tile) W() int { return t.X1 - t.X0 }

// L 返回 Z 方向长度
func (t Tile) L() int { return t.Z1 - t.Z0 }

// String 便于打印
func (t Tile) String() string {
	return fmt.Sprintf("x %d..%d  z %d..%d (%dx%d)", t.X0, t.X1, t.Z0, t.Z1, t.W(), t.L())
}

// Cut 是一次切分的进度事件
type Cut struct {
	// Step 第几刀（从 1 开始）
	Step int
	// Total 总刀数（预扫得出，用于百分比）
	Total int
	// Depth 当前深度（0 = 第一刀）
	Depth int
	// 被切的矩形
	X0, Z0, X1, Z1 int
	// Children 这一刀产出几块（2 或 4）
	Children int
}

// Percent 进度百分比
func (c Cut) Percent() float64 {
	if c.Total <= 0 {
		return 0
	}
	return 100 * float64(c.Step) / float64(c.Total)
}

// SliceXZ 把 wxl 的 XZ 矩形切成若干 ≤target 的块。
//
// onCut 每刀调用一次（可以为 nil）；返回叶子块列表。
func SliceXZ(w, l, target int, onCut func(Cut)) []Tile {
	if target <= 0 {
		target = Target
	}
	if w <= 0 || l <= 0 {
		return nil
	}

	total := CountCuts(w, l, target)
	step := 0
	var tiles []Tile

	var walk func(x0, z0, w, l, depth int)
	walk = func(x0, z0, w, l, depth int) {
		needX := w > target
		needZ := l > target
		if !needX && !needZ {
			tiles = append(tiles, Tile{X0: x0, Z0: z0, X1: x0 + w, Z1: z0 + l, Depth: depth})
			return
		}

		// 中线切：左/上取 (n+1)/2，保证两边都 ≥1
		var xs, zs []int // 半开区间边界
		if needX {
			m := (w + 1) / 2
			xs = []int{x0, x0 + m, x0 + w}
		} else {
			xs = []int{x0, x0 + w}
		}
		if needZ {
			m := (l + 1) / 2
			zs = []int{z0, z0 + m, z0 + l}
		} else {
			zs = []int{z0, z0 + l}
		}

		children := (len(xs) - 1) * (len(zs) - 1)
		step++
		if onCut != nil {
			onCut(Cut{
				Step: step, Total: total, Depth: depth,
				X0: x0, Z0: z0, X1: x0 + w, Z1: z0 + l,
				Children: children,
			})
		}

		for i := 0; i+1 < len(xs); i++ {
			cw := xs[i+1] - xs[i]
			if cw <= 0 {
				continue
			}
			for j := 0; j+1 < len(zs); j++ {
				cl := zs[j+1] - zs[j]
				if cl <= 0 {
					continue
				}
				walk(xs[i], zs[j], cw, cl, depth+1)
			}
		}
	}

	walk(0, 0, w, l, 0)
	return tiles
}

// CountCuts 预扫总刀数。
//
// 必须和 SliceXZ 的递归形状**完全一致**，否则进度百分比会飘。
// 所以这里也按「需要切的轴才切」的规则展开，逐个子矩形累加。
func CountCuts(w, l, target int) int {
	if target <= 0 {
		target = Target
	}
	if w <= 0 || l <= 0 {
		return 0
	}
	needX := w > target
	needZ := l > target
	if !needX && !needZ {
		return 0
	}

	// 本刀算 1，再加上所有子矩形的刀数
	n := 1
	xs := []int{w}
	zs := []int{l}
	if needX {
		m := (w + 1) / 2
		xs = []int{m, w - m}
	}
	if needZ {
		m := (l + 1) / 2
		zs = []int{m, l - m}
	}
	for _, cw := range xs {
		for _, cl := range zs {
			n += CountCuts(cw, cl, target)
		}
	}
	return n
}

// CountTiles 预扫最终块数（和 SliceXZ 完全同一套递归规则）
func CountTiles(w, l, target int) int {
	if target <= 0 {
		target = Target
	}
	if w <= 0 || l <= 0 {
		return 0
	}
	needX := w > target
	needZ := l > target
	if !needX && !needZ {
		return 1
	}
	n := 0
	xs := []int{w}
	zs := []int{l}
	if needX {
		m := (w + 1) / 2
		xs = []int{m, w - m}
	}
	if needZ {
		m := (l + 1) / 2
		zs = []int{m, l - m}
	}
	for _, cw := range xs {
		for _, cl := range zs {
			n += CountTiles(cw, cl, target)
		}
	}
	return n
}

// Progress 是进度行的格式：[增量：现在/总] 速度/s
//
// 统一放在这里，切分阶段和逐块统计阶段共用同一种显示，
// 客户端只认这个格式，不用管背后是「切了一刀」还是「算完一块」。
type Progress struct {
	// Unit 单位名，例如「块」「刀」
	Unit string
	// Total 总量
	Total int
	// start 起点，用来算速度
	start time.Time
	// last 上一次输出时间（限流用）
	last time.Time
	// lastCur 上一次输出的进度
	lastCur int
}

// NewProgress 开一个进度计数器
func NewProgress(unit string, total int) *Progress {
	now := time.Now()
	return &Progress{Unit: unit, Total: total, start: now, last: now}
}

// 速度测量下限：小于这个时长算不出有意义的速率。
//
// 踩过的坑：切分阶段几百刀只花几十微秒，Windows 上 time.Since 可能返回 0，
// 直接相除会得到 0 或被 0 除，界面就显示成 "0.0/s"。
const minElapsed = time.Millisecond

// Speed 当前速度（每秒完成多少单位）；时长太短返回 -1 表示"还没测出来"
func (p *Progress) Speed(cur int) float64 {
	el := time.Since(p.start)
	if el < minElapsed {
		return -1
	}
	return float64(cur) / el.Seconds()
}

// Line 生成一行进度文本：[增量：12/341] 38.4/s
func (p *Progress) Line(cur int) string {
	sp := p.Speed(cur)
	if sp < 0 {
		return fmt.Sprintf("[增量：%d/%d] --/s", cur, p.Total)
	}
	return fmt.Sprintf("[增量：%d/%d] %.1f/s", cur, p.Total, sp)
}

// ShouldEmit 是否该输出（非终端时限流，避免刷屏）
func (p *Progress) ShouldEmit(cur int, live bool) bool {
	if live {
		return true
	}
	// 非终端：每 5% 或每 50 个单位打一行
	if p.Total <= 0 {
		return false
	}
	step := p.Total / 20
	if step < 1 {
		step = 1
	}
	if cur == p.Total || cur-p.lastCur >= step {
		p.lastCur = cur
		return true
	}
	return false
}

// FillBlockCountsWithProgress 逐块统计方块数，按同一格式推进度。
func FillBlockCountsWithProgress(v *Volume, tiles []Tile, onTile func(cur, total int)) {
	for i := range tiles {
		t := &tiles[i]
		var n int64
		for z := t.Z0; z < t.Z1; z++ {
			for x := t.X0; x < t.X1; x++ {
				for y := 0; y < v.Height; y++ {
					if !v.Air(x, y, z) {
						n++
					}
				}
			}
		}
		t.Blocks = n
		if onTile != nil {
			onTile(i+1, len(tiles))
		}
	}
}

// FillBlockCounts 给每个叶子块统计方块数（整根 Y 柱子）。
//
// 这是「解析」真正花时间的一步：每个块的每一列、每一层都要看一眼。
func FillBlockCounts(v *Volume, tiles []Tile) {
	for i := range tiles {
		t := &tiles[i]
		var n int64
		for z := t.Z0; z < t.Z1; z++ {
			for x := t.X0; x < t.X1; x++ {
				for y := 0; y < v.Height; y++ {
					if !v.Air(x, y, z) {
						n++
					}
				}
			}
		}
		t.Blocks = n
	}
}
