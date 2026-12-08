package main

import (
	"testing"
	"time"

	"nc/internal/building"
)

// TestParseRange 补导参数解析
func TestParseRange(t *testing.T) {
	x1, y1, z1, x2, y2, z2, err := parseRange([]string{"100", "64", "200"})
	if err != nil {
		t.Fatalf("三个数字应该解析成 16³：%v", err)
	}
	if x1 != 100 || y1 != 64 || z1 != 200 {
		t.Fatalf("起点错：%d %d %d", x1, y1, z1)
	}
	if x2 != 115 || y2 != 79 || z2 != 215 {
		t.Fatalf("终点应为 +15：%d %d %d", x2, y2, z2)
	}

	// 六个数字 = 范围
	x1, y1, z1, x2, y2, z2, err = parseRange([]string{"0", "0", "0", "31", "31", "31"})
	if err != nil || x2 != 31 || y2 != 31 || z2 != 31 {
		t.Fatalf("范围解析错：%v %d %d %d", err, x2, y2, z2)
	}

	// 反过来写也要能纠正
	x1, y1, z1, x2, y2, z2, err = parseRange([]string{"50", "50", "50", "10", "10", "10"})
	if err != nil || x1 != 10 || x2 != 50 {
		t.Fatalf("反向范围没纠正：%d..%d", x1, x2)
	}

	// 非法参数
	if _, _, _, _, _, _, err := parseRange([]string{"a", "b"}); err == nil {
		t.Fatal("非数字应该报错")
	}
	if _, _, _, _, _, _, err := parseRange([]string{"1", "2"}); err == nil {
		t.Fatal("两个数字应该报错")
	}
}

// TestClampToWorld 世界 Y 范围夹取
func TestClampToWorld(t *testing.T) {
	if y1, y2 := clampToWorld(-200, 400); y1 != -64 || y2 != 320 {
		t.Fatalf("夹取错：%d %d", y1, y2)
	}
	if y1, y2 := clampToWorld(0, 100); y1 != 0 || y2 != 100 {
		t.Fatalf("不该改动：%d %d", y1, y2)
	}
}

// TestSpeedTracker 多路速率统计
func TestSpeedTracker(t *testing.T) {
	st := newSpeedTracker()
	if snap := st.Snapshot(); snap.Cmds != 0 || snap.PlanCells != 0 {
		t.Fatal("初始应为 0")
	}
	for i := 0; i < 10; i++ {
		st.AddCommand(100) // 10 条命令 x 100 方块 = 1000
	}
	st.AddFail()
	snap := st.Snapshot()
	if snap.Cmds != 10 {
		t.Fatalf("命令数应为 10，实际 %d", snap.Cmds)
	}
	if snap.PlanCells != 1000 {
		t.Fatalf("计划方块应为 1000，实际 %d", snap.PlanCells)
	}
	if snap.FailCmds != 1 {
		t.Fatalf("失败数应为 1，实际 %d", snap.FailCmds)
	}
	if snap.FailRatio <= 0 || snap.FailRatio > 0.2 {
		t.Fatalf("失败比例异常：%v", snap.FailRatio)
	}
	// 成功速率应略低于计划速率
	if snap.OkRate > snap.PlanRate {
		t.Fatalf("成功速率不该高于计划速率：%v > %v", snap.OkRate, snap.PlanRate)
	}

	// 采样两个点，BestRate 应该有值
	st.Tick()
	time.Sleep(20 * time.Millisecond)
	st.AddCommand(500)
	st.Tick()
	if r := st.Snapshot().BestRate(); r <= 0 {
		t.Fatalf("BestRate 应该有值，实际 %v", r)
	}
}

// TestSpeedSnapshotETA ETA 计算
func TestSpeedSnapshotETA(t *testing.T) {
	s := speedSnapshot{WindowRate: 100}
	if eta := s.ETA(0, 1000); eta <= 0 || eta != 10 {
		t.Fatalf("1000-0 块 / 100 块每秒 应为 10 秒，实际 %v", eta)
	}
	if eta := s.ETA(1000, 1000); eta != -1 {
		t.Fatalf("已完成应返回 -1，实际 %v", eta)
	}
	zero := speedSnapshot{}
	if eta := zero.ETA(0, 100); eta != -1 {
		t.Fatalf("速率 0 应返回 -1，实际 %v", eta)
	}
}

// TestCropVolume 从 Volume 抠一块
func TestCropVolume(t *testing.T) {
	v := &building.Volume{
		Width: 4, Height: 4, Length: 4,
		Palette: []string{"", "minecraft:stone"},
		Index:   make([]int32, 4*4*4),
	}
	// (1,1,1) 放一块石头
	v.Index[(1*4+1)*4+1] = 1
	// NBT 也放一个在范围内
	v.NBT = []building.BlockNBT{{X: 1, Y: 1, Z: 1, Kind: "command_block"}}

	out, err := cropVolume(v, 1, 1, 1, 2, 2, 2)
	if err != nil {
		t.Fatalf("抠块失败：%v", err)
	}
	if out.Width != 2 || out.Height != 2 || out.Length != 2 {
		t.Fatalf("尺寸错：%dx%dx%d", out.Width, out.Height, out.Length)
	}
	if out.Blocks() != 1 {
		t.Fatalf("方块数应为 1，实际 %d", out.Blocks())
	}
	if len(out.NBT) != 1 || out.NBT[0].X != 0 || out.NBT[0].Y != 0 || out.NBT[0].Z != 0 {
		t.Fatalf("NBT 应被搬到相对坐标 0,0,0：%+v", out.NBT)
	}

	// 越界要报错
	if _, err := cropVolume(v, 0, 0, 0, 9, 9, 9); err == nil {
		t.Fatal("越界应该报错")
	}
}
