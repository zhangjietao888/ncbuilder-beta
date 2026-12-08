package building

import (
	"testing"
)

func TestMidSplitRects(t *testing.T) {
	cases := []struct{ w, l, max int }{
		{243, 274, 64},
		{130, 70, 64},
		{64, 64, 64},
		{1, 1, 64},
		{300, 30, 64},
	}
	for _, c := range cases {
		rs := MidSplitRects(c.w, c.l, c.max)
		area := 0
		seen := map[[2]int]bool{}
		for _, r := range rs {
			if r.X1-r.X0 > c.max || r.Z1-r.Z0 > c.max {
				t.Fatalf("%dx%d max=%d: 片 %+v 超过上限", c.w, c.l, c.max, r)
			}
			if r.X0 < 0 || r.Z0 < 0 || r.X1 > c.w || r.Z1 > c.l {
				t.Fatalf("%dx%d: 片越界 %+v", c.w, c.l, r)
			}
			area += (r.X1 - r.X0) * (r.Z1 - r.Z0)
			for x := r.X0; x < r.X1; x++ {
				for z := r.Z0; z < r.Z1; z++ {
					if seen[[2]int{x, z}] {
						t.Fatalf("%dx%d: 格 %d,%d 重复", c.w, c.l, x, z)
					}
					seen[[2]int{x, z}] = true
				}
			}
		}
		if area != c.w*c.l {
			t.Fatalf("%dx%d: 覆盖 %d != %d", c.w, c.l, area, c.w*c.l)
		}
		t.Logf("%dx%d max=%d -> %d 片", c.w, c.l, c.max, len(rs))
	}
}

// 整份体积切片：内容、调色板、越界钳制
func TestSliceVolume(t *testing.T) {
	v := &Volume{
		Width: 5, Height: 3, Length: 4,
		Palette: []string{"", "minecraft:stone", "minecraft:glass"},
		Index:   make([]int32, 5*3*4),
	}
	for y := 0; y < 3; y++ {
		for z := 0; z < 4; z++ {
			for x := 0; x < 5; x++ {
				if y == 1 && z == 2 && x == 3 {
					v.Index[(y*4+z)*5+x] = 2
				} else if x == 0 {
					v.Index[(y*4+z)*5+x] = 1
				}
			}
		}
	}
	// 切 2..4 / 0..2 / 1..3
	sub, err := SliceVolume(v, Region{X0: 2, Y0: 0, Z0: 1, W: 3, H: 2, L: 3})
	if err != nil {
		t.Fatalf("切片失败：%v", err)
	}
	if sub.Width != 3 || sub.Height != 2 || sub.Length != 3 {
		t.Fatalf("尺寸错：%dx%dx%d", sub.Width, sub.Height, sub.Length)
	}
	// 原 (3,1,2) -> 新 (1,1,1)
	if got := sub.IndexAt(1, 1, 1); got != 2 {
		t.Fatalf("玻璃格没切对：%d", got)
	}
	if len(sub.Palette) != len(v.Palette) {
		t.Fatal("调色板应共用")
	}
	// 越界钳制
	sub2, err := SliceVolume(v, Region{X0: 3, Y0: 0, Z0: 2, W: 10, H: 10, L: 10})
	if err != nil {
		t.Fatalf("越界切片应被钳制：%v", err)
	}
	if sub2.Width != 2 || sub2.Height != 3 || sub2.Length != 2 {
		t.Fatalf("钳制尺寸错：%dx%dx%d", sub2.Width, sub2.Height, sub2.Length)
	}
}

func TestBuildTypeGroups(t *testing.T) {
	// 8x4x8：下半石、上半玻璃，外加一个依附型（火把）
	v := &Volume{
		Width: 8, Height: 4, Length: 8,
		Palette: []string{"", "minecraft:stone", "minecraft:glass", "minecraft:torch"},
		Index:   make([]int32, 8*4*8),
	}
	for y := 0; y < 4; y++ {
		for z := 0; z < 8; z++ {
			for x := 0; x < 8; x++ {
				p := int32(1)
				if y >= 2 {
					p = 2
				}
				v.Index[(y*8+z)*8+x] = p
			}
		}
	}
	v.Index[(3*8+0)*8+0] = 3 // 顶上一个火把（依附型）

	j := Job{X0: 0, X1: 8, Y0: 0, Y1: 4, Z0: 0, Z1: 8, WX0: 100, WY0: -60, WZ0: 200}
	gs := BuildTypeGroups(v, j)
	if len(gs) != 3 {
		t.Fatalf("期望 3 组，得到 %d: %+v", len(gs), gs)
	}
	// 依附型必须排最后
	if gs[len(gs)-1].Name != "minecraft:torch" {
		t.Fatalf("依附型没排最后：%+v", gs)
	}
	// 普通方块按最低 Y 从下往上：stone(-60) 在 glass(-58) 前
	if gs[0].Name != "minecraft:stone" || gs[0].MinY != -60 {
		t.Fatalf("第一组应为 stone@-60，得到 %s@%d", gs[0].Name, gs[0].MinY)
	}
	if gs[1].Name != "minecraft:glass" || gs[1].MinY != -58 {
		t.Fatalf("第二组应为 glass@-58，得到 %s@%d", gs[1].Name, gs[1].MinY)
	}
	// 石头是 8x2x8 一整块 -> 一条 fill 就够
	if len(gs[0].Commands) != 1 {
		t.Fatalf("stone 应压成 1 条 fill，得到 %d 条：%+v", len(gs[0].Commands), gs[0].Commands)
	}
	t.Logf("%s", gs[0].Commands[0].Text)
	if gs[0].Cells != 128 {
		t.Fatalf("stone 格数应为 128，得到 %d", gs[0].Cells)
	}
}
