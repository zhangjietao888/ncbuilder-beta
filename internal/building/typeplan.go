package building

import "sort"

// 新的导入算法（load1）用的切块与分组。
//
// 和 PlanImport 的区别：
//   - 切块用「中线切」：XZ 从中点反复对半切，直到两块都 ≤64；Y 完全不切。
//   - 切完的每一片按「方块种类」分组，一种方块一串命令（fill 只合并同种方块），
//     组内从下往上发，组间按该种类在片内的最低 Y 排序。

// Rect 一个切块的 XZ 范围（半开，建筑内坐标）
type Rect struct {
	X0, X1 int
	Z0, Z1 int
}

// MidSplitRects 按 max 整格切块：每片都是 maxxmax，最后一行/列取余数。
//
// 之前是"把长度均匀分成 ceil(w/max) 段"，2700 会切成 62~63 格--比 64 小，
// 机器人一口气构建的范围看起来就"没到 64x64"。现在固定 64 的步长，
// 2700 -> 43 段，前 42 段都是 64，最后一段 12。
func MidSplitRects(w, l, max int) []Rect {
	if max <= 0 {
		max = 64
	}
	if w <= 0 || l <= 0 {
		return nil
	}
	nx := (w + max - 1) / max
	nz := (l + max - 1) / max
	out := make([]Rect, 0, nx*nz)
	for i := 0; i < nx; i++ {
		x0 := i * max
		x1 := x0 + max
		if x1 > w {
			x1 = w
		}
		for j := 0; j < nz; j++ {
			z0 := j * max
			z1 := z0 + max
			if z1 > l {
				z1 = l
			}
			out = append(out, Rect{X0: x0, X1: x1, Z0: z0, Z1: z1})
		}
	}
	return out
}

// TypeGroup 一种方块在一个片里的全部命令
type TypeGroup struct {
	// Name 方块名（Bedrock 名）
	Name string
	// MinY 该种方块在片内的世界最低 Y（排序用）
	MinY int
	// Cells 这条组覆盖的非空气格数
	Cells int
	// Commands 该种方块的命令，已按 Y 从下往上排
	Commands []Command
}

// BuildTypeGroups 把任务范围内的方块按种类分组，各自压成 fill/setblock。
//
// 组内扫描顺序是 Y->Z->X，所以命令天然从下往上；合并只在同种方块之间做
// （neverMerge 的方块照样单独发包）。
func BuildTypeGroups(v *Volume, j Job) []TypeGroup {
	w, h, l := j.X1-j.X0, j.Y1-j.Y0, j.Z1-j.Z0
	if w <= 0 || h <= 0 || l <= 0 {
		return nil
	}
	names := make([]string, len(v.Palette))
	for i := range names {
		names[i] = paletteName(v, i)
	}
	at := func(x, y, z int) string {
		p := int(v.IndexAt(j.X0+x, j.Y0+y, j.Z0+z))
		if p <= 0 || p >= len(names) {
			return ""
		}
		n := names[p]
		if isAirName(n) { // 调色板把 air 编到非 0 位置时也要跳过
			return ""
		}
		return n
	}

	// 第一遍：按种类收集格子下标（扫描顺序 = YZX，天然自下而上）
	cells := make(map[string][]int, 32)
	minY := make(map[string]int, 32)
	for y := 0; y < h; y++ {
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				n := at(x, y, z)
				if n == "" {
					continue
				}
				i := (y*l+z)*w + x
				if _, ok := cells[n]; !ok {
					minY[n] = y
				}
				cells[n] = append(cells[n], i)
			}
		}
	}

	covered := make([]bool, w*h*l)
	same := func(x, y, z int, name string) bool {
		if x < 0 || y < 0 || z < 0 || x >= w || y >= h || z >= l {
			return false
		}
		if covered[(y*l+z)*w+x] {
			return false
		}
		return at(x, y, z) == name
	}

	groups := make([]TypeGroup, 0, len(cells))
	for name, idxs := range cells {
		g := TypeGroup{Name: name, MinY: j.WY0 + minY[name]}
		for _, i := range idxs {
			if covered[i] {
				continue
			}
			x := i % w
			z := (i / w) % l
			y := i / (w * l)

			// (1) +X
			x1 := x
			for !neverMerge(name) && x1+1 < w && same(x1+1, y, z, name) {
				x1++
			}
			// (2) +Z
			z1 := z
			for !neverMerge(name) && z1+1 < l {
				ok := true
				for xx := x; xx <= x1; xx++ {
					if !same(xx, y, z1+1, name) {
						ok = false
						break
					}
				}
				if !ok {
					break
				}
				z1++
			}
			// (3) +Y
			y1 := y
			for !neverMerge(name) && y1+1 < h {
				ok := true
				for zz := z; zz <= z1 && ok; zz++ {
					for xx := x; xx <= x1; xx++ {
						if !same(xx, y1+1, zz, name) {
							ok = false
							break
						}
					}
				}
				if !ok {
					break
				}
				y1++
			}

			for yy := y; yy <= y1; yy++ {
				for zz := z; zz <= z1; zz++ {
					for xx := x; xx <= x1; xx++ {
						covered[(yy*l+zz)*w+xx] = true
					}
				}
			}

			wx0, wy0, wz0 := j.WX0+x, j.WY0+y, j.WZ0+z
			wx1, wy1, wz1 := j.WX0+x1, j.WY0+y1, j.WZ0+z1
			n := (x1 - x + 1) * (y1 - y + 1) * (z1 - z + 1)
			g.Cells += n
			if n == 1 {
				g.Commands = append(g.Commands, Command{
					Text:   fill("setblock", wx0, wy0, wz0, wx1, wy1, wz1, name),
					Blocks: 1,
				})
				continue
			}
			g.Commands = append(g.Commands, Command{
				Text:   fill("fill", wx0, wy0, wz0, wx1, wy1, wz1, name),
				Blocks: n,
			})
		}
		if len(g.Commands) > 0 {
			groups = append(groups, g)
		}
	}

	// 组间：普通方块先、依附型（告示牌/拉杆/藤蔓...）后；同阶段按最低 Y 从下往上
	sort.SliceStable(groups, func(a, b int) bool {
		aa, ab := IsAttached(groups[a].Name), IsAttached(groups[b].Name)
		if aa != ab {
			return !aa
		}
		if groups[a].MinY != groups[b].MinY {
			return groups[a].MinY < groups[b].MinY
		}
		return groups[a].Name < groups[b].Name
	})
	return groups
}

// SortAttachedLast 把「依附型方块」的组排到最后。
//
// 为什么需要：比较器/中继器/拉杆/告示牌这类方块必须先有支撑面才能放，
// 否则 setblock 会失败（实测：一排 powered_comparator 全部变成空气）。
// load1 按组并发下发，组之间没有顺序保证，所以要显式把依附型组压到最后，
// 让普通方块（尤其是支撑方块）先落地。
func SortAttachedLast(groups []TypeGroup) []TypeGroup {
	normal := make([]TypeGroup, 0, len(groups))
	attached := make([]TypeGroup, 0, len(groups))
	for _, g := range groups {
		if IsAttached(g.Name) {
			attached = append(attached, g)
		} else {
			normal = append(normal, g)
		}
	}
	return append(normal, attached...)
}
