package importer

import (
	"context"
	"os"
	"testing"
	"time"

	"nc/internal/building"
)

// 只测客户端这边的节奏开销（假 sender 立即回、假 mover 立即到），
// 用来对比「每任务传送 + 500ms 等待」和「按半径传送 + 150ms 等待」的差距。
// 真实块/秒还要叠加服务端回执，但对不上 3900 时先看这里。
func TestBenchPlanPacing(t *testing.T) {
	// 基准测试用的建筑文件，从环境变量取，没设就跳过
	path := os.Getenv("NC_BENCH_SCHEM")
	if path == "" {
		t.Skip("没设 NC_BENCH_SCHEM，跳过（这是本地基准，需要一个真实建筑文件）")
	}
	src, err := building.OpenSchemSource(path)
	if err != nil {
		t.Skipf("打不开样本: %v", err)
	}
	v, err := src.Region(building.Region{})
	if err != nil {
		t.Fatalf("切整份: %v", err)
	}
	cfg := building.PlanConfig{Origin: [3]int{73614, -60, 73197}, Target: 16, YStep: 20, SkipEmpty: true}
	jobs := building.PlanImport(v, cfg, nil)
	cmds := 0
	for _, j := range jobs {
		c := building.BuildJobCommandsPhase(v, j, building.PhaseAll)
		cmds += len(c)
	}
	t.Logf("样本 %dx%dx%d  非空任务 %d  计划命令 %d", v.Width, v.Height, v.Length, len(jobs), cmds)

	run := func(name string, opt Options) {
		s := &fakeSender{}
		m := &fakeMover{pos: [3]float64{73614, 100, 73197}}
		start := time.Now()
		st, err := Run(context.Background(), v, jobs, m, s, opt, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		el := time.Since(start)
		t.Logf("%-28s 用时 %6.2fs  传送 %4d 次  命令 %5d  块/秒 %8.0f",
			name, el.Seconds(), st.Teleports, st.Commands, float64(st.Cells)/el.Seconds())
	}

	base := DefaultOptions()
	base.Rate = 4000
	base.AdaptiveRate = false

	old := base
	old.TeleportEveryJob = true
	old.TeleportSettle = 500 * time.Millisecond
	old.Radius = 32
	run("每任务传送 + 500ms", old)

	mid := base
	mid.TeleportEveryJob = true
	mid.TeleportSettle = 150 * time.Millisecond
	mid.Radius = 32
	run("每任务传送 + 150ms", mid)

	fast := base
	fast.TeleportEveryJob = false
	fast.TeleportSettle = 150 * time.Millisecond
	fast.Radius = 64
	run("按半径传送 + 150ms", fast)
}
