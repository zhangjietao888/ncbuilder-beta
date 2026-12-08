package importer

import (
	"context"
	"strings"
	"testing"

	"nc/internal/building"
)

// fakeMover 记录传送动作
type fakeMover struct {
	pos        [3]float64
	teleports  [][3]int
	teleportTo [3]float64 // 传送后位置
}

func (m *fakeMover) Position() (float64, float64, float64) {
	return m.pos[0], m.pos[1], m.pos[2]
}

func (m *fakeMover) Teleport(x, y, z int) error {
	m.teleports = append(m.teleports, [3]int{x, y, z})
	m.pos = [3]float64{float64(x), float64(y), float64(z)}
	return nil
}

// fakeSender 记录命令
type fakeSender struct{ cmds []string }

func (s *fakeSender) SendCommand(cmd string) error {
	s.cmds = append(s.cmds, cmd)
	return nil
}

// solidVolume 造一个实心体积（palette 用真名，避免 legacy 占位符）
func solidVolume(w, h, l int) *building.Volume {
	v := &building.Volume{Width: w, Height: h, Length: l, Palette: []string{"", "minecraft:stone"}}
	v.Index = make([]int32, w*h*l)
	for i := range v.Index {
		v.Index[i] = 1
	}
	return v
}

// -- 距离与传送判定 --------------------------------------

func TestDistanceToJobUsesFarthestCorner(t *testing.T) {
	j := building.Job{WX0: 0, WX1: 16, WY0: 0, WY1: 20, WZ0: 0, WZ1: 16}
	// 从原点看：XZ 最远角是 (16,16)
	pos := [3]float64{0, 0, 0}
	d := DistanceToJob(pos, j, false)
	want := sqrt(16*16.0 + 16*16.0)
	if d < want-0.001 || d > want+0.001 {
		t.Fatalf("最远角距离 %v，应为 %v", d, want)
	}
	// 打开 IncludeY 后距离明显变大
	d3 := DistanceToJob(pos, j, true)
	if d3 <= d {
		t.Fatalf("IncludeY 后距离 %v 应大于 XZ 距离 %v", d3, d)
	}
}

// 区块中心在半径内、但远端角超出时，必须传送（这是按中心判会漏的情况）
func TestNeedsTeleportCornerBeyondRadius(t *testing.T) {
	j := building.Job{WX0: 0, WX1: 16, WY0: 0, WY1: 20, WZ0: 0, WZ1: 16}
	// 站在 (0,0,0)：中心 (8,10,8) 距离 ≈ 15.1 < 32，但最远角 ≈ 30.6 -- 仍在 32 内
	opt := DefaultOptions()
	if need, d := NeedsTeleport([3]float64{0, 0, 0}, j, opt); need {
		t.Fatalf("距离 %v 未超 32，不该传送", d)
	}
	// 站在 (-20,0,-20)：最远角距离远超 32
	if need, d := NeedsTeleport([3]float64{-20, 0, -20}, j, opt); !need {
		t.Fatalf("距离 %v 已超 32，应当传送", d)
	}
}

func TestTeleportTargetClampsYToWorldHeight(t *testing.T) {
	j := building.Job{WX0: 100, WX1: 116, WY0: -60, WY1: -40, WZ0: 200, WZ1: 216}
	// 350 超出世界上限（320），必须夹到 315 -- 否则 tp 静默失败，机器人不动
	to := TeleportTarget(j, 350)
	if to != [3]int{108, 315, 208} {
		t.Fatalf("传送目标 %v，应为 (108,315,208)", to)
	}
	// 正常高度保持原值
	if got := TeleportTarget(j, 100); got[1] != 100 {
		t.Fatalf("传送高度 %d，应为 100", got[1])
	}
	// 太低也要夹住
	if got := TeleportTarget(j, -200); got[1] != -60 {
		t.Fatalf("传送高度 %d，应为 -60", got[1])
	}
}

// -- 执行流程 --------------------------------------------

func TestRunTeleportsOnlyWhenNeeded(t *testing.T) {
	v := solidVolume(16, 20, 16) // 单块单层
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)
	if len(jobs) != 1 {
		t.Fatalf("应只有 1 个任务，实际 %d", len(jobs))
	}

	// 默认每个任务都传送（保证区块已加载）
	m := &fakeMover{pos: [3]float64{0, 0, 0}}
	opt := DefaultOptions()
	st, err := Run(context.Background(), v, jobs, m, &fakeSender{}, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Teleports != 1 {
		t.Fatalf("每个任务都应传送（1 个任务 -> 1 次），实际 %d 次", st.Teleports)
	}

	// 关掉 per-job 传送后，近距离就不该传
	opt.TeleportEveryJob = false
	mNear := &fakeMover{pos: [3]float64{0, 0, 0}}
	stNear, err := Run(context.Background(), v, jobs, mNear, &fakeSender{}, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stNear.Teleports != 0 {
		t.Fatalf("关掉 per-job 传送后近距离不该传送，实际 %d 次", stNear.Teleports)
	}

	// 站得很远，必须传送
	m2 := &fakeMover{pos: [3]float64{1000, 0, 1000}}
	st2, err := Run(context.Background(), v, jobs, m2, &fakeSender{}, DefaultOptions(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Teleports != 1 {
		t.Fatalf("远距离应传送 1 次，实际 %d", st2.Teleports)
	}
	if m2.teleports[0][1] != 300 {
		t.Fatalf("传送高度应为默认 300，实际 %d", m2.teleports[0][1])
	}
}

func TestRunTeleportEventCarriesDetails(t *testing.T) {
	v := solidVolume(16, 20, 16)
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)
	m := &fakeMover{pos: [3]float64{500, 64, 500}}

	var events []Event
	_, err := Run(context.Background(), v, jobs, m, &fakeSender{}, DefaultOptions(), func(e Event) {
		events = append(events, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	var tp *Event
	for i := range events {
		if events[i].Kind == EventTeleport {
			tp = &events[i]
		}
	}
	if tp == nil {
		t.Fatal("没有传送事件")
	}
	if tp.To[1] != 300 {
		t.Fatalf("事件里传送高度 %d，应为默认 300", tp.To[1])
	}
	if tp.Distance <= 32 {
		t.Fatalf("事件里距离 %v，应 > 32", tp.Distance)
	}
	if tp.From[0] != 500 {
		t.Fatalf("事件里起点 %v，应为 (500,64,500)", tp.From)
	}
}

// 传送之后，后续相邻任务不该再重复传送（位置已经跟上了）
func TestRunNoRepeatedTeleportAfterMoving(t *testing.T) {
	// 这个测试验证的是「按半径判断」的逻辑，所以要关掉 per-job 传送
	v := solidVolume(32, 20, 16) // XZ 切两半：两块
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)
	if len(jobs) != 2 {
		t.Fatalf("应有 2 个任务，实际 %d", len(jobs))
	}
	m := &fakeMover{pos: [3]float64{500, 64, 500}}
	opt := DefaultOptions()
	opt.TeleportEveryJob = false // 只测按半径判断
	st, err := Run(context.Background(), v, jobs, m, &fakeSender{}, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 第一个任务传送到 (8,300,8)；第二个任务 XZ 最远角 (32,16)，
	// 到 (8,8) 的 XZ 距离 ≈ sqrt(24²+8²) ≈ 25.3 < 32 -> 不该再传。
	// 这条测试固定住「按 XZ 判距离」这个选择：若把 Y 算进去就会变成每次都传。
	if st.Teleports != 1 {
		t.Fatalf("预期 1 次传送（XZ 距离 25.3 < 32），实际 %d", st.Teleports)
	}
}

func TestRunDryRunSendsNothing(t *testing.T) {
	v := solidVolume(16, 20, 16)
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)

	st, err := Run(context.Background(), v, jobs, nil, nil, Options{DryRun: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Commands == 0 {
		t.Fatal("DryRun 也应统计出命令数")
	}
	// DryRun 与 sender 同时给要报错（防止误发）
	if _, err := Run(context.Background(), v, jobs, nil, &fakeSender{}, Options{DryRun: true}, nil); err == nil {
		t.Fatal("DryRun + sender 应当报错")
	}
}

func TestRunCommandCoverage(t *testing.T) {
	v := solidVolume(8, 4, 8)
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)
	s := &fakeSender{}
	st, err := Run(context.Background(), v, jobs, nil, s, Options{DryRun: false}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Cells != 8*4*8 {
		t.Fatalf("覆盖 %d 格，应为 %d", st.Cells, 8*4*8)
	}
	// 实心 8x4x8 应当压成很少的 fill
	if len(s.cmds) == 0 || len(s.cmds) > 3 {
		t.Fatalf("命令数 %d，实心块应能压到 1~3 条", len(s.cmds))
	}
	for _, c := range s.cmds {
		if !strings.HasPrefix(c, "fill ") && !strings.HasPrefix(c, "setblock ") {
			t.Fatalf("命令格式不对: %s", c)
		}
		if strings.Contains(c, "legacy:") {
			t.Fatalf("命令里出现未映射占位符: %s", c)
		}
	}
}

func TestRunRespectsContextCancel(t *testing.T) {
	v := solidVolume(16, 20, 16)
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, v, jobs, nil, &fakeSender{}, Options{}, nil); err == nil {
		t.Fatal("已取消的 ctx 应当返回错误")
	}
}

func TestRunRateLimitNotBlockingZero(t *testing.T) {
	// Rate=0 表示不限速，不该引入等待
	v := solidVolume(4, 2, 4)
	jobs := building.PlanImport(v, building.DefaultPlanConfig(), nil)
	s := &fakeSender{}
	st, err := Run(context.Background(), v, jobs, nil, s, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Elapsed > 100e6 { // 100ms
		t.Fatalf("不限速时耗时 %v，太慢", st.Elapsed)
	}
}

// sqrt 小工具（避免为了一个函数引入 math 到测试顶部）
func sqrt(x float64) float64 {
	if x <= 0 {
		return 0
	}
	// 牛顿迭代，够精确
	z := x
	for i := 0; i < 40; i++ {
		z -= (z*z - x) / (2 * z)
	}
	return z
}
