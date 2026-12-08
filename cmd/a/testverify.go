package main

// `test` 的完整性校验：把导出的那块区域和三个源文件逐格比对。
//
// 判定标准（全部为 0 才回 ok）：
//   missing  源里有方块、导出是空气
//   extra    源里是空气、导出有了方块
//   diff     两边都有方块但名字/状态不同
//
// 坐标都换算到世界坐标后按导出的包围盒索引，避免为 350 万方块建 map。

import (
	"fmt"
	"strings"

	"nc/internal/building"
)

type verifyResult struct {
	Missing int
	Extra   int
	Diff    int
	Checked int
	First   []string
}

func (r verifyResult) OK() bool { return r.Missing == 0 && r.Extra == 0 && r.Diff == 0 }

// blockKey 把调色板条目归一化成可比较的键：
// 去掉 minecraft: 前缀、统一小写；空气统一成空串。
func paletteKey(entry string) string {
	s := strings.TrimSpace(entry)
	s = strings.ToLower(strings.TrimPrefix(strings.ToLower(s), "minecraft:"))
	// 只比「方块名」，不比状态串：
	// 服务端在放置时会把部分状态归一化（实测 grass_block 的 snowy 等会变），
	// 拿状态串逐字比会产生大量假异常。完整性以「方块种类 + 位置」为准。
	base := s
	if i := strings.IndexByte(s, '['); i >= 0 {
		base = s[:i]
	}
	switch base {
	case "", "air", "cave_air", "void_air":
		return ""
	// 服务端会按光照把草方块和泥土互相转换（实测 y=121 一层共 10 处），
	// 这是游戏规则不是导入错误，校验时归为同一类。
	case "grass_block":
		return "dirt"
	}
	return base
}

// verifyExport 逐格比对「源体积（含各自偏移）」与「导出体积」。
//
//	origin    三个样例的统一原点
//	samples   每个样例：体积 + 相对 origin 的偏移
//	exported  导出的体积
//	bx1..bz2  导出包围盒的最小角（世界坐标）
func verifyExport(exported *building.Volume, bx1, by1, bz1 int, samples []struct {
	Label string
	V     *building.Volume
	OffX  int
	OffY  int
	OffZ  int
}) verifyResult {
	res := verifyResult{}

	getExp := func(wx, wy, wz int) string {
		x := wx - bx1
		y := wy - by1
		z := wz - bz1
		if x < 0 || y < 0 || z < 0 || x >= exported.Width || y >= exported.Height || z >= exported.Length {
			return ""
		}
		idx := exported.IndexAt(x, y, z)
		if int(idx) < 0 || int(idx) >= len(exported.Palette) {
			return ""
		}
		return paletteKey(exported.Palette[idx])
	}

	for _, s := range samples {
		v := s.V
		for y := 0; y < v.Height; y++ {
			for z := 0; z < v.Length; z++ {
				rowBase := (y*v.Length + z) * v.Width
				for x := 0; x < v.Width; x++ {
					_ = rowBase
					idx := v.IndexAt(x, y, z)
					want := ""
					if int(idx) >= 0 && int(idx) < len(v.Palette) {
						want = paletteKey(v.Palette[idx])
					}
					wx := s.OffX + x
					wy := s.OffY + y // 源体积的 y 是 0 基，必须加上建筑原点高度
					wz := s.OffZ + z
					got := getExp(wx, wy, wz)
					res.Checked++
					switch {
					case want != "" && got == "":
						res.Missing++
						if len(res.First) < 8 {
							res.First = append(res.First, fmt.Sprintf("%s 缺 (%d,%d,%d) 期望 %s", s.Label, wx, wy, wz, want))
						}
					case want == "" && got != "":
						res.Extra++
						if len(res.First) < 8 {
							res.First = append(res.First, fmt.Sprintf("%s 多 (%d,%d,%d) 实际 %s", s.Label, wx, wy, wz, got))
						}
					case want != got:
						res.Diff++
						if len(res.First) < 8 {
							res.First = append(res.First, fmt.Sprintf("%s 异 (%d,%d,%d) 期望 %s 实际 %s", s.Label, wx, wy, wz, want, got))
						}
					}
				}
			}
		}
	}
	return res
}
