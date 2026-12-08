package building

import (
	"reflect"
	"testing"
)

// 用合成体积做计划测试：40x45x40，全部实心
func solidVolume(w, h, l int) *Volume {
	v := &Volume{Width: w, Height: h, Length: l, Palette: []string{"", "stone"}}
	v.Index = make([]int32, w*h*l)
	for i := range v.Index {
		v.Index[i] = 1
	}
	return v
}

func TestPlanJobSizes(t *testing.T) {
	v := solidVolume(40, 45, 40)
	cfg := DefaultPlanConfig() // 16x16 XZ, Y 20, 原点 0,0,0
	jobs := PlanImport(v, cfg, nil)

	if len(jobs) == 0 {
		t.Fatal("没有生成任务")
	}
	for _, j := range jobs {
		if j.DX() > 16 || j.DZ() > 16 {
			t.Fatalf("XZ 超过 16：%s", j)
		}
		if j.DY() > 20 {
			t.Fatalf("Y 超过 20：%s", j)
		}
		if j.DX() <= 0 || j.DY() <= 0 || j.DZ() <= 0 {
			t.Fatalf("尺寸非正：%s", j)
		}
	}
}

func TestPlanJobCount(t *testing.T) {
	v := solidVolume(40, 45, 40)
	cfg := DefaultPlanConfig()

	wantTiles := CountTiles(40, 40, 16) // XZ 切块数
	wantLayers := (45 + 20 - 1) / 20    // = 3
	want := wantTiles * wantLayers

	jobs := PlanImport(v, cfg, nil)
	if len(jobs) != want {
		t.Fatalf("任务数 %d，应为 %d（%d 块 x %d 层）", len(jobs), want, wantTiles, wantLayers)
	}
	if got := CountJobs(v, cfg); got != want {
		t.Fatalf("CountJobs %d，应为 %d", got, want)
	}
}

// 任务必须精确铺满整个体积：每格恰好属于一个任务
func TestPlanCoversExactly(t *testing.T) {
	const w, h, l = 40, 45, 40
	v := solidVolume(w, h, l)
	jobs := PlanImport(v, DefaultPlanConfig(), nil)

	seen := make(map[[3]int]int, w*h*l)
	for _, j := range jobs {
		for y := j.Y0; y < j.Y1; y++ {
			for z := j.Z0; z < j.Z1; z++ {
				for x := j.X0; x < j.X1; x++ {
					seen[[3]int{x, y, z}]++
				}
			}
		}
	}
	if len(seen) != w*h*l {
		t.Fatalf("覆盖 %d 格，应为 %d", len(seen), w*h*l)
	}
	for k, n := range seen {
		if n != 1 {
			t.Fatalf("格 %v 被覆盖 %d 次", k, n)
		}
	}
}

func TestPlanWorldCoords(t *testing.T) {
	v := solidVolume(40, 45, 40)

	// 原点 0,0,0
	jobs := PlanImport(v, DefaultPlanConfig(), nil)
	for _, j := range jobs {
		if j.WX0 != j.X0 || j.WY0 != j.Y0 || j.WZ0 != j.Z0 {
			t.Fatalf("原点 0,0,0 时世界坐标应等于本地坐标：%s", j)
		}
	}

	// 平移到 100,-60,200
	cfg := DefaultPlanConfig()
	cfg.Origin = [3]int{100, -60, 200}
	jobs = PlanImport(v, cfg, nil)
	for _, j := range jobs {
		if j.WX0 != 100+j.X0 || j.WY0 != -60+j.Y0 || j.WZ0 != 200+j.Z0 {
			t.Fatalf("平移不对：%s", j)
		}
	}
}

func TestPlanBlocksSum(t *testing.T) {
	const w, h, l = 40, 45, 40
	v := solidVolume(w, h, l)
	jobs := PlanImport(v, DefaultPlanConfig(), nil)

	var sum int64
	for _, j := range jobs {
		sum += j.Blocks
	}
	if sum != v.Blocks() {
		t.Fatalf("任务方块和 %d ≠ 体积方块 %d", sum, v.Blocks())
	}
	if v.Blocks() != int64(w*h*l) {
		t.Fatalf("体积方块 %d，应为 %d", v.Blocks(), w*h*l)
	}
}

func TestPlanYLayerOrdering(t *testing.T) {
	v := solidVolume(16, 45, 16) // 单块，3 层
	jobs := PlanImport(v, DefaultPlanConfig(), nil)
	if len(jobs) != 3 {
		t.Fatalf("应有 3 层，实际 %d", len(jobs))
	}
	// 从下往上：Y0 应当递增，最后一层截断到 45
	wantY := [][2]int{{0, 20}, {20, 40}, {40, 45}}
	for i, j := range jobs {
		if j.Y0 != wantY[i][0] || j.Y1 != wantY[i][1] {
			t.Fatalf("第 %d 层 Y 范围 %d..%d，应为 %d..%d", i, j.Y0, j.Y1, wantY[i][0], wantY[i][1])
		}
		if j.YLayer != i {
			t.Fatalf("第 %d 个任务 YLayer=%d", i, j.YLayer)
		}
	}
}

func TestPlanProgressCallback(t *testing.T) {
	v := solidVolume(40, 45, 40)
	var seen []int
	total := 0
	PlanImport(v, DefaultPlanConfig(), func(j Job, cur, tot int) {
		if tot != CountJobs(v, DefaultPlanConfig()) {
			t.Fatalf("回调 total=%d，应为 %d", tot, CountJobs(v, DefaultPlanConfig()))
		}
		seen = append(seen, cur)
		total = tot
	})
	if len(seen) != total {
		t.Fatalf("回调 %d 次，应为 %d", len(seen), total)
	}
	for i, c := range seen {
		if c != i+1 {
			t.Fatalf("第 %d 次回调 cur=%d，应连续递增", i, c)
		}
	}
}

func TestPlanEmptyVolume(t *testing.T) {
	v := &Volume{Width: 0, Height: 0, Length: 0}
	if jobs := PlanImport(v, DefaultPlanConfig(), nil); jobs != nil {
		t.Fatal("空体积应返回 nil")
	}
	if n := CountJobs(v, DefaultPlanConfig()); n != 0 {
		t.Fatalf("空体积任务数应为 0，实际 %d", n)
	}
}

// 上半空、下半实心：SkipEmpty 应当把空任务全过滤掉
func TestPlanSkipEmpty(t *testing.T) {
	const w, h, l = 16, 40, 16
	v := &Volume{Width: w, Height: h, Length: l, Palette: []string{"", "stone"}}
	v.Index = make([]int32, w*h*l)
	for y := 0; y < 20; y++ { // 只有 y<21 是实心的
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				v.Index[(y*l+z)*w+x] = 1
			}
		}
	}

	cfg := DefaultPlanConfig() // Y 层 20 -> 2 层：0..20 有方块，20..40 全空
	all := PlanImport(v, cfg, nil)
	if len(all) != 2 {
		t.Fatalf("不跳过时空任务应有 2 个，实际 %d", len(all))
	}

	cfg.SkipEmpty = true
	kept := PlanImport(v, cfg, nil)
	if len(kept) != 1 {
		t.Fatalf("跳过空任务后应剩 1 个，实际 %d", len(kept))
	}
	if kept[0].Blocks == 0 {
		t.Fatal("保留下来的任务不该是空的")
	}
	// 序号要重排
	if kept[0].Index != 1 {
		t.Fatalf("重排后 Index 应为 1，实际 %d", kept[0].Index)
	}
	if kept[0].Y1 != 20 {
		t.Fatalf("保留的任务 Y 范围应是 0..20，实际 %d..%d", kept[0].Y0, kept[0].Y1)
	}
}

// 跳过空任务后，回调的 total 必须是过滤后的数量
func TestPlanSkipEmptyProgressTotal(t *testing.T) {
	const w, h, l = 16, 40, 16
	v := &Volume{Width: w, Height: h, Length: l, Palette: []string{"", "stone"}}
	v.Index = make([]int32, w*h*l)
	for y := 0; y < 20; y++ {
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				v.Index[(y*l+z)*w+x] = 1
			}
		}
	}
	cfg := DefaultPlanConfig()
	cfg.SkipEmpty = true

	var lastTotal, count int
	PlanImport(v, cfg, func(j Job, cur, tot int) {
		lastTotal = tot
		count++
	})
	if count != 1 || lastTotal != 1 {
		t.Fatalf("回调 %d 次、total=%d，应为 1 次、total=1", count, lastTotal)
	}
}

func TestSummarizeJobs(t *testing.T) {
	v := solidVolume(40, 45, 40)
	jobs := PlanImport(v, DefaultPlanConfig(), nil)
	s := SummarizeJobs(jobs)

	if s.Jobs != len(jobs) {
		t.Fatalf("Jobs %d", s.Jobs)
	}
	if s.MaxX > 16 || s.MaxZ > 16 || s.MaxY > 20 {
		t.Fatalf("最大尺寸超限：%+v", s)
	}
	if s.MaxFill > 16*20*16 {
		t.Fatalf("单任务方块上限超了：%d", s.MaxFill)
	}
	if s.Blocks != v.Blocks() {
		t.Fatalf("汇总方块 %d ≠ %d", s.Blocks, v.Blocks())
	}
	if reflect.ValueOf(s).IsZero() {
		t.Fatal("unreachable")
	}
}
