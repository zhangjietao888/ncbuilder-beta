package main

// 补导：载入完成后玩家在终端报缺失区块，机器人只补那一块/那个范围。
//
// 命令：
//
//	reload <x> <y> <z>                     补导 16x16x16 一个区块
//	reload <x1> <y1> <z1> <x2> <y2> <z2>   补导这个范围
//	补导 ...                                 同上（中文别名）
//
// 坐标都是世界坐标。机器人用上一次导入的源数据（SchemSource / Volume）按坐标切出来再导一遍。

import (
	"fmt"
	"math"
	"strings"

	"nc/internal/building"
)

// patchSize 单块补导的边长
const patchSize = 16

// lastImport 记录上一次导入的源，供补导使用
type lastImport struct {
	// origin 世界落点（已对齐 16）
	origin [3]int
	// src 分段导入时的源（大 schematic）
	// src 流式源（大 schematic 只按片读，不整份进内存）
	src building.TileSource
	// vol 一次性导入时的 Volume
	vol *building.Volume
	// file 文件路径
	file string
}

// hasSource 有没有可用于补导的源
func (li *lastImport) hasSource() bool { return li != nil && (li.src != nil || li.vol != nil) }

// describe 打印当前可用于补导的源
func (li *lastImport) describe() string {
	if !li.hasSource() {
		return "没有可补导的源（先做一次导入）"
	}
	if li.src != nil {
		w, h, l := li.src.Size()
		return fmt.Sprintf("%s  世界落点 %v  原尺寸 %dx%dx%d", baseName(li.file), li.origin, w, h, l)
	}
	return fmt.Sprintf("%s  世界落点 %v  原尺寸 %dx%dx%d",
		baseName(li.file), li.origin, li.vol.Width, li.vol.Height, li.vol.Length)
}

// baseName 取文件名
func baseName(p string) string {
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// parseRange 解析补导参数：3 个数字 = 单块；6 个数字 = 范围
func parseRange(args []string) (x1, y1, z1, x2, y2, z2 int, err error) {
	nums := make([]int, 0, 6)
	for _, a := range args {
		var v int
		if c, _ := fmt.Sscanf(a, "%d", &v); c != 1 {
			return 0, 0, 0, 0, 0, 0, fmt.Errorf("坐标必须是整数：%q", a)
		}
		nums = append(nums, v)
	}
	switch len(nums) {
	case 3:
		x1, y1, z1 = nums[0], nums[1], nums[2]
		x2, y2, z2 = x1+patchSize-1, y1+patchSize-1, z1+patchSize-1
	case 6:
		x1, y1, z1 = nums[0], nums[1], nums[2]
		x2, y2, z2 = nums[3], nums[4], nums[5]
	default:
		return 0, 0, 0, 0, 0, 0,
			fmt.Errorf("用法：reload <x y z>（补 16³）或 reload <x1 y1 z1 x2 y2 z2>（补范围）")
	}
	// 保证 x1<=x2 之类
	if x1 > x2 {
		x1, x2 = x2, x1
	}
	if y1 > y2 {
		y1, y2 = y2, y1
	}
	if z1 > z2 {
		z1, z2 = z2, z1
	}
	return x1, y1, z1, x2, y2, z2, nil
}

// clampToWorld 把 Y 范围夹到世界内
func clampToWorld(y1, y2 int) (int, int) {
	const lo, hi = -64, 320
	if y1 < lo {
		y1 = lo
	}
	if y2 > hi {
		y2 = hi
	}
	return y1, y2
}

// extractRegion 从上次导入的源里切出世界坐标 [x1..x2] 这块
func (li *lastImport) extractRegion(x1, y1, z1, x2, y2, z2 int) (*building.Volume, error) {
	if !li.hasSource() {
		return nil, fmt.Errorf("没有可补导的源，请先做一次导入")
	}
	// 世界坐标 -> 文件局部坐标
	lx1 := x1 - li.origin[0]
	ly1 := y1 - li.origin[1]
	lz1 := z1 - li.origin[2]
	lx2 := x2 - li.origin[0]
	ly2 := y2 - li.origin[1]
	lz2 := z2 - li.origin[2]
	if lx1 < 0 || ly1 < 0 || lz1 < 0 {
		return nil, fmt.Errorf("坐标落在建筑范围外（建筑起点 %v）", li.origin)
	}

	if li.src != nil {
		w, h, l := li.src.Size()
		if lx2 >= w || ly2 >= h || lz2 >= l {
			return nil, fmt.Errorf("坐标超出建筑范围：建筑 %dx%dx%d，请求到 %d,%d,%d",
				w, h, l, lx2, ly2, lz2)
		}
		return li.src.Region(building.Region{
			X0: lx1, Y0: ly1, Z0: lz1,
			W: lx2 - lx1 + 1, H: ly2 - ly1 + 1, L: lz2 - lz1 + 1,
		})
	}

	// 一次性 Volume：直接按格子抠
	return cropVolume(li.vol, lx1, ly1, lz1, lx2, ly2, lz2)
}

// cropVolume 从 Volume 里抠一块出来
func cropVolume(v *building.Volume, x1, y1, z1, x2, y2, z2 int) (*building.Volume, error) {
	if v == nil {
		return nil, fmt.Errorf("体积为空")
	}
	if x1 < 0 || y1 < 0 || z1 < 0 || x2 >= v.Width || y2 >= v.Height || z2 >= v.Length {
		return nil, fmt.Errorf("坐标超出建筑范围：%dx%dx%d", v.Width, v.Height, v.Length)
	}
	w := x2 - x1 + 1
	h := y2 - y1 + 1
	l := z2 - z1 + 1
	out := &building.Volume{
		Width: w, Height: h, Length: l,
		Format:  v.Format + "（补导片段）",
		Palette: v.Palette, // 共用调色板
		Index:   make([]int32, w*h*l),
	}
	for y := 0; y < h; y++ {
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				src := ((y1+y)*v.Length + (z1 + z)) * v.Width
				if src < 0 || src+(x1+x) >= len(v.Index) {
					continue
				}
				out.Index[(y*l+z)*w+x] = v.Index[src+x1+x]
			}
		}
	}
	// NBT 也挑出来
	for _, nb := range v.NBT {
		if nb.X >= x1 && nb.X <= x2 && nb.Y >= y1 && nb.Y <= y2 && nb.Z >= z1 && nb.Z <= z2 {
			nb.X -= x1
			nb.Y -= y1
			nb.Z -= z1
			out.NBT = append(out.NBT, nb)
		}
	}
	return out, nil
}

// runReload 执行一次补导
func (a *App) runReload(args []string) error {
	x1, y1, z1, x2, y2, z2, err := parseRange(args)
	if err != nil {
		return err
	}
	y1, y2 = clampToWorld(y1, y2)

	fmt.Printf("  补导范围：(%d,%d,%d) ~ (%d,%d,%d)  共 %dx%dx%d\n",
		x1, y1, z1, x2, y2, z2, x2-x1+1, y2-y1+1, z2-z1+1)

	v, err := a.last.extractRegion(x1, y1, z1, x2, y2, z2)
	if err != nil {
		return err
	}
	if v.Blocks() == 0 {
		fmt.Println("  这个范围里没有非空气方块，跳过")
		return nil
	}
	fmt.Printf("  片内方块 %d 个\n", v.Blocks())

	// 起点已经在世界坐标上，直接导
	return a.importVolume(v, [3]int{x1 &^ 15, y1, z1 &^ 15})
}

// remindPatch 导入完成后提示玩家可以补导
func remindPatch(n int) {
	if n <= 0 {
		return
	}
	fmt.Printf("  提示：发现有 %d 处可能没导上，可输入 reload <x> <y> <z> 补一个 16³ 区块，"+
		"或 reload <x1 y1 z1 x2 y2 z2> 补一个范围\n", n)
	_ = math.MaxInt // 占位，保持 import 使用
}
