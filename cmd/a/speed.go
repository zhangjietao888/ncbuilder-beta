package main

// 导入速度统计。
//
// 原来的速度只有一个数：已完成方块 / 总用时。这个数有两个问题：
//  1. 断点续传后被基准带偏（一次显示过上百万块/秒）
//  2. 分不清「发出去的」「服务端接受的」「真正落地的」
//
// 这里改成多路计数器 + 多条速率函数，输出更贴近真实的导入速度。

import (
	"sync"
	"sync/atomic"
	"time"
)

// speedTracker 导入速度统计
//
// 统计口径：
//
//	plan   计划方块：我们下发的 fill/setblock 覆盖的方块数
//	echo   回执方块：服务端回了 AfterExecuteCommandEvent 的方块数
//	ok     成功方块：回执里 executeResult=true 的方块数（真正落地）
//	cmds   下发命令条数
//	fail   失败命令条数
type speedTracker struct {
	cmds  atomic.Int64 // 下发命令数
	cells atomic.Int64 // 下发命令覆盖的方块数（计划）
	fail  atomic.Int64 // executeResult=false 的命令数

	mu    sync.Mutex
	start time.Time
	// 每秒采样，最多留 60 个点
	samples []speedSample
	// EWMA 状态
	ewma float64
}

// speedSample 一秒的采样点
type speedSample struct {
	at    time.Time
	cmds  int64
	cells int64
	fail  int64
}

// newSpeedTracker 建一个统计器
func newSpeedTracker() *speedTracker {
	return &speedTracker{start: time.Now()}
}

// AddCommand 记录一条命令（覆盖 cells 个方块）
func (s *speedTracker) AddCommand(cells int) {
	if s == nil {
		return
	}
	s.cmds.Add(1)
	if cells > 0 {
		s.cells.Add(int64(cells))
	}
}

// AddFail 记录一条失败命令
func (s *speedTracker) AddFail() {
	if s == nil {
		return
	}
	s.fail.Add(1)
}

// Tick 每秒调用一次，采集样点并更新 EWMA
func (s *speedTracker) Tick() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := speedSample{
		at:    time.Now(),
		cmds:  s.cmds.Load(),
		cells: s.cells.Load(),
		fail:  s.fail.Load(),
	}
	// 瞬时速率：跟上一个样点比
	if n := len(s.samples); n > 0 {
		prev := s.samples[n-1]
		dt := cur.at.Sub(prev.at).Seconds()
		if dt > 0 {
			inst := float64(cur.cells-prev.cells) / dt
			if s.ewma == 0 {
				s.ewma = inst
			} else {
				s.ewma = 0.3*inst + 0.7*s.ewma
			}
		}
	}
	s.samples = append(s.samples, cur)
	if len(s.samples) > 60 {
		s.samples = s.samples[len(s.samples)-60:]
	}
}

// Snapshot 当前速度指标
type speedSnapshot struct {
	Cmds       int64   // 下发命令数
	PlanCells  int64   // 计划方块数
	FailCmds   int64   // 失败命令数
	Elapsed    float64 // 秒
	PlanRate   float64 // 计划速率（累计）
	OkRate     float64 // 成功速率（累计，按失败命令折算）
	InstRate   float64 // 瞬时速率（最近 1 秒）
	EwmaRate   float64 // 平滑速率（EWMA）
	FailRatio  float64 // 失败比例
	EchoRate   float64 // 回执速率（命令条/秒）
	WindowRate float64 // 最近 10 秒平均速率
}

// Snapshot 取当前指标
func (s *speedTracker) Snapshot() speedSnapshot {
	if s == nil {
		return speedSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	out := speedSnapshot{
		Cmds:      s.cmds.Load(),
		PlanCells: s.cells.Load(),
		FailCmds:  s.fail.Load(),
		Elapsed:   time.Since(s.start).Seconds(),
		EwmaRate:  s.ewma,
	}
	if out.Elapsed > 0.5 {
		out.PlanRate = float64(out.PlanCells) / out.Elapsed
		out.EchoRate = float64(out.Cmds) / out.Elapsed
	}
	if out.Cmds > 0 {
		out.FailRatio = float64(out.FailCmds) / float64(out.Cmds)
	}
	// 成功速率：按失败命令比例折算
	out.OkRate = out.PlanRate * (1 - out.FailRatio)

	// 瞬时速率
	if n := len(s.samples); n >= 2 {
		last, prev := s.samples[n-1], s.samples[n-2]
		if dt := last.at.Sub(prev.at).Seconds(); dt > 0 {
			out.InstRate = float64(last.cells-prev.cells) / dt
		}
	}
	// 最近 10 秒窗口
	if n := len(s.samples); n >= 2 {
		from := 0
		for i := n - 1; i >= 0; i-- {
			if s.samples[n-1].at.Sub(s.samples[i].at) > 10*time.Second {
				from = i + 1
				break
			}
		}
		if from < n-1 {
			dt := s.samples[n-1].at.Sub(s.samples[from].at).Seconds()
			if dt > 0 {
				out.WindowRate = float64(s.samples[n-1].cells-s.samples[from].cells) / dt
			}
		}
	}
	return out
}

// BestRate 综合几条速率函数给出「最可信」的一个
//
// 优先级：10 秒窗口（最稳）＞ EWMA（次稳）＞ 瞬时（抖动大）＞ 累计（受续传影响）
// 都拿不到就返回 0。
func (s speedSnapshot) BestRate() float64 {
	switch {
	case s.WindowRate > 0:
		return s.WindowRate
	case s.EwmaRate > 0:
		return s.EwmaRate
	case s.InstRate > 0:
		return s.InstRate
	default:
		return s.PlanRate
	}
}

// ETA 按给定速率估算剩余时间（秒）
func (s speedSnapshot) ETA(done, total int64) float64 {
	rate := s.BestRate()
	if rate <= 1 || done >= total {
		return -1
	}
	return float64(total-done) / rate
}
