package building

import "fmt"

// 导入计划。
//
// 下发单位（按需求固定）：
//
//	XZ 一个切块（≤16x16） x Y 一层（≤20 格）= 一次导入
//
// 也就是每个任务最多 16x20x16 的一小段柱子。为什么 Y 要分批：
// 服务端对单次操作的范围有限制，一次灌整根柱子（199 高）会被拒。
//
// 坐标系：
//
//	世界坐标 = 目标点 + 本地坐标
//
// 目标点由调用方给（测试用 0,0,0）。文件自带的 WEOffset 默认不参与 --
// 它是"结构角相对内容最小点"的偏移，只在需要让结构角落落在目标点时才减。
// 这里加一个 AlignOffset 开关，默认关，测试用不到。

// Job 是一次导入任务
type Job struct {
	// Index 从 1 开始的任务序号（进度显示用）
	Index int
	// Tile 第几个切块（1 开始）
	Tile int
	// YLayer 第几层（0 开始，从下往上）
	YLayer int

	// 本地范围（半开），对应建筑文件里的坐标
	X0, X1 int
	Y0, Y1 int
	Z0, Z1 int

	// 世界范围（半开），由目标点平移得到
	WX0, WX1 int
	WY0, WY1 int
	WZ0, WZ1 int

	// Blocks 这个任务范围内的非空气方块数
	Blocks int64
}

// DX / DY / DZ 任务尺寸
func (j Job) DX() int { return j.X1 - j.X0 }
func (j Job) DY() int { return j.Y1 - j.Y0 }
func (j Job) DZ() int { return j.Z1 - j.Z0 }

// String 一行可读描述
func (j Job) String() string {
	return fmt.Sprintf("#%d 块%d 层%d  本地 x %d..%d y %d..%d z %d..%d -> 世界 x %d..%d y %d..%d z %d..%d  (%dx%dx%d, %d 方块)",
		j.Index, j.Tile, j.YLayer,
		j.X0, j.X1, j.Y0, j.Y1, j.Z0, j.Z1,
		j.WX0, j.WX1, j.WY0, j.WY1, j.WZ0, j.WZ1,
		j.DX(), j.DY(), j.DZ(), j.Blocks)
}

// PlanConfig 计划参数
type PlanConfig struct {
	// Target 切块目标边长（XZ），默认 16
	Target int
	// YStep 每层 Y 高度，默认 20
	YStep int
	// Origin 目标点（世界坐标），测试用 0,0,0
	Origin [3]int
	// AlignOffset 是否把文件自带的 WEOffset 减掉（让结构角落落在 Origin）
	AlignOffset bool
	// SkipEmpty 跳过空任务（整个 16x20x16 里一个方块都没有）。
	// 建筑上面大半是空的，实测 5120 个任务里有 3417 个是空的，
	// 真下发时全跳过能省掉三分之二的往返。
	SkipEmpty bool
}

// DefaultPlanConfig 默认参数
func DefaultPlanConfig() PlanConfig {
	return PlanConfig{Target: Target, YStep: 20, Origin: [3]int{0, 0, 0}}
}

// PlanImport 生成导入计划（只算不发）。
//
// onJob 在每个任务生成后调用一次（progress: 当前/总数），可为 nil。
func PlanImport(v *Volume, cfg PlanConfig, onJob func(Job, int, int)) []Job {
	if cfg.Target <= 0 {
		cfg.Target = Target
	}
	if cfg.YStep <= 0 {
		cfg.YStep = 20
	}

	tiles := SliceXZ(v.Width, v.Length, cfg.Target, nil)
	yLayers := (v.Height + cfg.YStep - 1) / cfg.YStep
	total := len(tiles) * yLayers
	if total == 0 {
		return nil
	}

	// 文件偏移（可选对齐）
	offX, offY, offZ := 0, 0, 0
	if cfg.AlignOffset {
		offX, offY, offZ = v.Offset[0], v.Offset[1], v.Offset[2]
	}

	jobs := make([]Job, 0, total)
	for ti, t := range tiles {
		for layer := 0; layer < yLayers; layer++ {
			y0 := layer * cfg.YStep
			y1 := y0 + cfg.YStep
			if y1 > v.Height {
				y1 = v.Height
			}

			// 逐格统计（范围很小，16x20x16 顶多 5120 格）
			var n int64
			for y := y0; y < y1; y++ {
				for z := t.Z0; z < t.Z1; z++ {
					for x := t.X0; x < t.X1; x++ {
						if !v.Air(x, y, z) {
							n++
						}
					}
				}
			}
			if cfg.SkipEmpty && n == 0 {
				continue
			}

			jobs = append(jobs, Job{
				Tile: ti + 1, YLayer: layer,
				X0: t.X0, X1: t.X1, Y0: y0, Y1: y1, Z0: t.Z0, Z1: t.Z1,
				WX0:    cfg.Origin[0] + t.X0 - offX,
				WX1:    cfg.Origin[0] + t.X1 - offX,
				WY0:    cfg.Origin[1] + y0 - offY,
				WY1:    cfg.Origin[1] + y1 - offY,
				WZ0:    cfg.Origin[2] + t.Z0 - offZ,
				WZ1:    cfg.Origin[2] + t.Z1 - offZ,
				Blocks: n,
			})
		}
	}

	// 过滤完才知道最终总数，所以序号和回调放在最后统一做
	finalTotal := len(jobs)
	for i := range jobs {
		jobs[i].Index = i + 1
		if onJob != nil {
			onJob(jobs[i], i+1, finalTotal)
		}
	}
	return jobs
}

// CountJobs 预扫任务数（和 PlanImport 规则一致）
func CountJobs(v *Volume, cfg PlanConfig) int {
	if cfg.Target <= 0 {
		cfg.Target = Target
	}
	if cfg.YStep <= 0 {
		cfg.YStep = 20
	}
	tiles := CountTiles(v.Width, v.Length, cfg.Target)
	yLayers := (v.Height + cfg.YStep - 1) / cfg.YStep
	return tiles * yLayers
}

// CountJobsFilled 预扫「实际会生成多少个任务」。
//
// 和 CountJobs 的区别：这个会把体积真的扫一遍，跳掉空任务。
// 为什么需要：进度条的分母必须是过滤后的数量，否则会出现
// 「分子 1703 / 分母 5120」这种看着永远跑不完的显示。
func CountJobsFilled(v *Volume, cfg PlanConfig) int {
	if cfg.Target <= 0 {
		cfg.Target = Target
	}
	if cfg.YStep <= 0 {
		cfg.YStep = 20
	}
	tiles := SliceXZ(v.Width, v.Length, cfg.Target, nil)
	yLayers := (v.Height + cfg.YStep - 1) / cfg.YStep
	if len(tiles) == 0 || yLayers == 0 {
		return 0
	}
	n := 0
	for _, t := range tiles {
		for layer := 0; layer < yLayers; layer++ {
			y0 := layer * cfg.YStep
			y1 := y0 + cfg.YStep
			if y1 > v.Height {
				y1 = v.Height
			}
			if cfg.SkipEmpty {
				empty := true
				for y := y0; y < y1 && empty; y++ {
					for z := t.Z0; z < t.Z1 && empty; z++ {
						for x := t.X0; x < t.X1; x++ {
							if !v.Air(x, y, z) {
								empty = false
								break
							}
						}
					}
				}
				if empty {
					continue
				}
			}
			n++
		}
	}
	return n
}

// JobStats 汇总
type JobStats struct {
	Jobs    int
	Blocks  int64
	MaxX    int
	MaxY    int
	MaxZ    int
	Empty   int
	MaxFill int64
}

// SummarizeJobs 统计计划
func SummarizeJobs(jobs []Job) JobStats {
	s := JobStats{Jobs: len(jobs)}
	for _, j := range jobs {
		s.Blocks += j.Blocks
		if j.DX() > s.MaxX {
			s.MaxX = j.DX()
		}
		if j.DY() > s.MaxY {
			s.MaxY = j.DY()
		}
		if j.DZ() > s.MaxZ {
			s.MaxZ = j.DZ()
		}
		if j.Blocks == 0 {
			s.Empty++
		}
		if j.Blocks > s.MaxFill {
			s.MaxFill = j.Blocks
		}
	}
	return s
}
