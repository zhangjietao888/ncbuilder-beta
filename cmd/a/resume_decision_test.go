package main

// 续导起点判定的「多距离」回归测试：
// 三个进度维度（片计数器 / 断点片号 / 机器人位置）在不同距离下怎么合并，
// 以及机器人位置离真实进度太远时是否会被上限拦截。

import (
	"testing"

	"nc/internal/building"
)

func TestMergeResumeStartDistances(t *testing.T) {
	t.Setenv("NC_RELOAD_BOT_MAX_BACK", "16")

	cases := []struct {
		name        string
		counter     int
		cpDone      int
		botDone     int
		total       int
		wantStart   int
		wantClamped bool
	}{
		{"机器人稍靠后（7 片）", 57, 57, 50, 1849, 50, false},
		{"机器人落后 16 片（边界）", 57, 57, 41, 1849, 41, false},
		{"机器人落后 17 片（超界）", 57, 57, 40, 1849, 57, true},
		{"机器人落后 100 片", 200, 200, 100, 1849, 200, true},
		{"机器人在前面", 57, 57, 61, 1849, 57, false},
		{"机器人位置取不到", 57, 57, -1, 1849, 57, false},
		{"断点片号更小", 57, 40, -1, 1849, 40, false},
		{"片计数器更小", 40, 57, -1, 1849, 40, false},
		{"全部为负（异常）", -5, -5, -1, 100, 0, false},
		{"超过总片数", 5000, 5000, -1, 1849, 1849, false},
	}
	for _, c := range cases {
		got, clamped := mergeResumeStart(c.counter, c.cpDone, c.botDone, c.total)
		if got != c.wantStart || clamped != c.wantClamped {
			t.Errorf("%s: got=(%d,%v) want=(%d,%v)", c.name, got, clamped, c.wantStart, c.wantClamped)
		}
	}
}

func TestMergeResumeStartEnvBackfill(t *testing.T) {
	// 上限 0：机器人维度完全不用
	t.Setenv("NC_RELOAD_BOT_MAX_BACK", "0")
	if got, clamped := mergeResumeStart(57, 57, 56, 1000); got != 57 || !clamped {
		t.Fatalf("上限 0 时应忽略机器人位置：got=%d clamped=%v", got, clamped)
	}
	// 上限 5：落后 3 片接受，落后 10 片拒绝
	t.Setenv("NC_RELOAD_BOT_MAX_BACK", "5")
	if got, clamped := mergeResumeStart(57, 57, 54, 1000); got != 54 || clamped {
		t.Fatalf("落后 3 片应接受：got=%d clamped=%v", got, clamped)
	}
	if got, clamped := mergeResumeStart(57, 57, 47, 1000); got != 57 || !clamped {
		t.Fatalf("落后 10 片应拒绝：got=%d clamped=%v", got, clamped)
	}
	// 非法值回退默认 16
	t.Setenv("NC_RELOAD_BOT_MAX_BACK", "abc")
	if got := botMaxBackfill(); got != 16 {
		t.Fatalf("非法环境变量应回退默认 16，实际 %d", got)
	}
}

func TestApplyBackoffDistances(t *testing.T) {
	cases := []struct{ start, wantStart, wantBack int }{
		{0, 0, 0},
		{1, 0, 1},
		{3, 0, 3},
		{4, 1, 3},
		{57, 54, 3},
		{1849, 1846, 3},
	}
	for _, c := range cases {
		t.Setenv("NC_RELOAD_BACKOFF_TILES", "")
		s, b := applyBackoff(c.start)
		if s != c.wantStart || b != c.wantBack {
			t.Errorf("applyBackoff(%d)=(%d,%d)，期望 (%d,%d)", c.start, s, b, c.wantStart, c.wantBack)
		}
	}
	// 环境变量放大/关闭
	t.Setenv("NC_RELOAD_BACKOFF_TILES", "50")
	if s, b := applyBackoff(20); s != 0 || b != 20 {
		t.Fatalf("上限回退应夹到 0：(%d,%d)", s, b)
	}
	t.Setenv("NC_RELOAD_BACKOFF_TILES", "0")
	if s, b := applyBackoff(20); s != 20 || b != 0 {
		t.Fatalf("回退 0 应不动：(%d,%d)", s, b)
	}
}

// TestTileIndexAtDistances 覆盖建筑内不同距离/边界位置的片号判定。
func TestTileIndexAtDistances(t *testing.T) {
	w, l := 192, 128
	origin := [3]int{1000, -60, 2000}
	rects := building.MidSplitRects(w, l, load1Tile)
	if len(rects) < 4 {
		t.Fatalf("测试尺寸应至少切成 4 片，实际 %d", len(rects))
	}
	// 每个片的中心点必须返回自己的下标
	for i, r := range rects {
		cx := (r.X0 + r.X1) / 2
		cz := (r.Z0 + r.Z1) / 2
		got := tileIndexAt("load1", w, l, origin, origin[0]+cx, origin[2]+cz)
		if got != i {
			t.Errorf("片 %d 中心 (%d,%d) 判定为 %d", i, cx, cz, got)
		}
	}
	// 四角边界
	checks := []struct {
		dx, dz int
		want   int
	}{
		{0, 0, tileIndexAt("load1", w, l, origin, origin[0], origin[2])},
		{w - 1, l - 1, tileIndexAt("load1", w, l, origin, origin[0]+w-1, origin[2]+l-1)},
	}
	for _, c := range checks {
		if c.want < 0 {
			t.Errorf("边界点 (%d,%d) 应落在建筑内", c.dx, c.dz)
		}
	}
	// 建筑外各种距离：都应返回 -1
	for _, p := range [][2]int{
		{-1, 0}, {0, -1}, {w, 0}, {0, l}, {w + 100, l + 100}, {-500, -500},
	} {
		if got := tileIndexAt("load1", w, l, origin, origin[0]+p[0], origin[2]+p[1]); got != -1 {
			t.Errorf("建筑外点 (%d,%d) 应返回 -1，实际 %d", p[0], p[1], got)
		}
	}
}

// TestMergeResumeStartMoreExamples 补更多组合，覆盖边界与异常输入。
func TestMergeResumeStartMoreExamples(t *testing.T) {
	t.Setenv("NC_RELOAD_BOT_MAX_BACK", "16")
	cases := []struct {
		counter, cpDone, botDone, total int
		wantStart                       int
		wantClamped                     bool
	}{
		{0, 0, 0, 100, 0, false},
		{0, 0, 50, 100, 0, false},        // 进度 0 时机器人怎么都不影响
		{100, 100, 99, 100, 99, false},   // 落后 1 片
		{100, 100, 84, 100, 84, false},   // 落后 16（正好上限）
		{100, 100, 83, 100, 100, true},   // 落后 17（超上限）
		{100, 90, -1, 100, 90, false},    // cpDone 更小
		{90, 100, -1, 100, 90, false},    // counter 更小（同上镜像）
		{100, 100, 0, 100, 100, true},    // 机器人回到第 1 片 -> 超上限忽略
		{1, 1, -1, 1, 1, false},
		{100, 100, 100, 100, 100, false}, // 机器人在起点之后
		{100, 100, 1000, 100, 100, false},
		{200, 200, 185, 1000, 185, false},
		{200, 200, 180, 1000, 200, true},
	}
	for _, c := range cases {
		got, clamped := mergeResumeStart(c.counter, c.cpDone, c.botDone, c.total)
		if got != c.wantStart || clamped != c.wantClamped {
			t.Errorf("counter=%d cpDone=%d bot=%d total=%d -> (%d,%v)，期望 (%d,%v)",
				c.counter, c.cpDone, c.botDone, c.total, got, clamped, c.wantStart, c.wantClamped)
		}
	}
}

// TestMergeResumeStartInvariants 随机一千组，检查不变量：
//   - 结果夹在 [0,total]
//   - 结果不大于 counter/cpDone 的较小值
//   - 未触发 clamp 时，结果等于「机器人位置」或「较小进度」两者中较小者
//   - 触发 clamp 时，回退幅度不超过上限，且结果不小于 base-上限
func TestMergeResumeStartInvariants(t *testing.T) {
	t.Setenv("NC_RELOAD_BOT_MAX_BACK", "16")
	const maxBack = 16
	seed := uint64(0x12345678)
	rnd := func(n int) int {
		seed = seed*6364136223846793005 + 1442695040888963407
		return int((seed >> 33) % uint64(n))
	}
	for i := 0; i < 1000; i++ {
		total := 1 + rnd(5000)
		counter := rnd(total + 1)
		cpDone := rnd(total + 1)
		bot := -1
		if rnd(4) != 0 {
			bot = rnd(total + 1)
		}
		start, clamped := mergeResumeStart(counter, cpDone, bot, total)
		base := counter
		if cpDone < base {
			base = cpDone
		}
		if start < 0 || start > total {
			t.Fatalf("结果越界: start=%d total=%d", start, total)
		}
		if start > base {
			t.Fatalf("结果不应大于较小进度: start=%d base=%d (counter=%d cpDone=%d)", start, base, counter, cpDone)
		}
		if bot >= 0 && bot < base {
			if !clamped {
				if start != bot {
					t.Fatalf("未 clamp 时应取机器人位置: start=%d bot=%d", start, bot)
				}
			} else {
				if start != base {
					t.Fatalf("clamp 时应保持原进度: start=%d base=%d", start, base)
				}
				if base-bot <= maxBack {
					t.Fatalf("回退幅度 %d 未超上限却 clamp", base-bot)
				}
			}
		}
	}
}

// TestTileIndexAtRandomGrid 随机采样世界坐标，与「逐片矩形扫描」的结果对齐。
func TestTileIndexAtRandomGrid(t *testing.T) {
	w, l := 320, 288
	origin := [3]int{-1200, 60, 3400}
	rects := building.MidSplitRects(w, l, load1Tile)
	brute := func(lx, lz int) int {
		for i, r := range rects {
			if lx >= r.X0 && lx < r.X1 && lz >= r.Z0 && lz < r.Z1 {
				return i
			}
		}
		return -1
	}
	seed := uint64(0xabcdef01)
	next := func(n int) int {
		seed = seed*6364136223846793005 + 1442695040888963407
		return int((seed >> 33) % uint64(n))
	}
	// 先扫遍每个片的矩形边界附近
	for i, r := range rects {
		for _, p := range [][2]int{{r.X0, r.Z0}, {r.X1 - 1, r.Z1 - 1}} {
			if got := tileIndexAt("load1", w, l, origin, origin[0]+p[0], origin[2]+p[1]); got != i {
				t.Fatalf("片 %d 边界点 (%d,%d) 判定为 %d", i, p[0], p[1], got)
			}
		}
	}
	// 随机点与暴力扫描对照
	for i := 0; i < 500; i++ {
		lx := next(w + 200) - 100 // 故意超出边界
		lz := next(l + 200) - 100
		want := brute(lx, lz)
		got := tileIndexAt("load1", w, l, origin, origin[0]+lx, origin[2]+lz)
		if got != want {
			t.Fatalf("点 (%d,%d): got=%d want=%d", lx, lz, got, want)
		}
	}
}
