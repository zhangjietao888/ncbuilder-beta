// Package importer 执行导入：按任务遍历，必要时先传送，再下发命令。
//
// 传送规则（按需求固定）：
//
//	若某个导入区块在机器人半径 R（默认 32）以外，就先传送到该区块上方，Y 固定 350
//
// 为什么按「最远角」判距离：服务端限制的是**每一格**与玩家的距离。
// 用区块中心判会漏掉远端的角（中心 30 格、对角却 45 格），那些格会被拒；
// 用最远角判则保证整块都在半径内。
package importer

import (
	"context"
	"fmt"
	"math"
	"time"

	"nc/internal/building"
	"os"
	"strings"
)

// Mover 机器人自己的位置与移动能力
type Mover interface {
	// Position 返回当前坐标
	Position() (x, y, z float64)
	// Teleport 传送到整数坐标
	Teleport(x, y, z int) error
}

// Sender 下发命令的通道
type Sender interface {
	// SendCommand 下发一条命令（不带前导斜杠）
	SendCommand(cmd string) error
}

// Options 执行参数
type Options struct {
	// Radius 半径，超出就传送（默认 32）
	Radius float64
	// TeleportY 传送高度（默认 350）
	TeleportY int
	// Rate 每秒最多下发多少条命令（0 = 不限速）。开了 AdaptiveRate 时这是**起始速率**。
	Rate float64
	// AdaptiveRate 动态调速：按链路延迟/发送阻塞自动升降速
	AdaptiveRate bool
	// RateMin / RateMax 自适应调速的上下限
	RateMin float64
	RateMax float64
	// NBTWriter 写 NBT 方块用（nil = 不写）
	NBTWriter BlockNBTWriter
	// TeleportEveryJob 每个任务前都传送一次（保证区块已加载，
	// 否则 fill/setblock 会静默失败，建筑就残缺）
	TeleportEveryJob bool
	// TeleportSettle 传送后等多久让区块加载（默认 120ms）
	TeleportSettle time.Duration
	// TickingArea 导入前先建一个覆盖整个建筑的常加载区域。
	//
	// 为什么必须这么做：这个账号是「AI 伙伴」实体，服务端会不断把它拉回原位，
	// tp 维持不住，远处区块因此不会加载 -- fill/setblock 会静默失败（建筑残缺）。
	// tickingarea 不依赖玩家位置，是唯一可靠的办法。
	TickingArea bool
	// TwoPhase 分两趟放置：先铺普通方块，再补依附型方块
	// （拉杆/告示牌/藤蔓/梯子/按钮...放早了会变成掉落物）
	TwoPhase bool
	// Latency 反馈：返回当前链路 RTT（可为 nil）
	Latency func() time.Duration
	// DryRun 只算不发（用于测试与预先检查）
	DryRun bool
	// IncludeY 距离判定是否把 Y 也算进去（默认只看 XZ）
	IncludeY bool
}

// DefaultOptions 默认：半径 32、高度 350
func DefaultOptions() Options {
	// TeleportY 会被 TeleportTarget 夹到 -60..315，这里给 300 更直观
	return Options{Radius: 32, TeleportY: 300, TeleportEveryJob: true,
		// 传送后等 1 秒就开工，不做任何区块加载探测。
		//
		// 客户端拿不到「区块到底加载完没有」的信号 —— 服务端根本不发这种包，
		// 以前是靠 testforblock 试探 + 猜，既慢又不可靠。固定等 1 秒，
		// 服务器实际下发区块基本都在这个窗口内。
		TeleportSettle: 1000 * time.Millisecond}
}

// BlockNBTWriter 写带方块实体数据（NBT）的方块：命令方块、告示牌、容器等。
//
// 这类方块没法用一条文本命令写完，必须放好方块后再发包（CommandBlockUpdate /
// BlockActorData），所以单独一个接口。
type BlockNBTWriter interface {
	SendBlockNBT(nb building.BlockNBT, worldX, worldY, worldZ int) error
}

// EventKind 事件类型
type EventKind string

const (
	// EventTeleport 因为超距而传送
	EventTeleport EventKind = "teleport"
	// EventJob 一个任务下发完成
	EventJob EventKind = "job"
	// EventRate 自适应调速改变了速率（Commands 字段放当前速率）
	EventRate EventKind = "rate"
)

// Event 执行过程中的事件（进度显示用）
type Event struct {
	Kind EventKind
	// Index / Total 任务序号
	Index, Total int
	Job          building.Job
	// From 传送前位置
	From [3]float64
	// To 传送目标
	To [3]int
	// Distance 判定用的最远角距离
	Distance float64
	// Commands / Cells 本任务下发的命令数与覆盖格数
	Commands, Cells int
	// Note 附加说明（调速日志等）
	Note string
}

// Stats 汇总
type Stats struct {
	Jobs      int
	Teleports int
	Commands  int
	Cells     int
	Blocks    int64
	// NBT 写入的带方块实体数据的方块数
	NBT     int
	Elapsed time.Duration
}

// DistanceToJob 机器人到任务区块的距离（默认只算 XZ 水平距离）。
//
// 两个刻意的选择：
//
//  1. **只看 XZ**：服务端限制的是水平范围内的编辑权限；而且传送目标是 y=350，
//     若把 Y 算进去，地面方块永远隔着 300 多格，每个区块都会被迫传送，
//     规则就永远命中、毫无意义。
//  2. 取**最远角**而不是中心：中心在半径内、远端角却超出时，那些角的方块会被拒。
//     按最远角判能保证整块都合法（宁可多传一次，也不要放一半被拒）。
//
// 需要 3D 距离时把 opt.IncludeY 打开即可。
func DistanceToJob(pos [3]float64, j building.Job, includeY bool) float64 {
	var worst float64
	for _, x := range []int{j.WX0, j.WX1} {
		for _, z := range []int{j.WZ0, j.WZ1} {
			dx := float64(x) - pos[0]
			dz := float64(z) - pos[2]
			d := dx*dx + dz*dz
			if includeY {
				for _, y := range []int{j.WY0, j.WY1} {
					dy := float64(y) - pos[1]
					if dd := d + dy*dy; dd > worst {
						worst = dd
					}
				}
				continue
			}
			if d > worst {
				worst = d
			}
		}
	}
	return math.Sqrt(worst)
}

// TeleportTarget 传送到该区块上方：XZ 取区块中心，Y 固定
func TeleportTarget(j building.Job, y int) [3]int {
	// 世界高度是 -64..320，超出范围的 tp 会静默失败（机器人原地不动），
	// 区块也就不会加载 -- 表现就是「建筑残缺」。
	const minY, maxY = -60, 315
	// 负值 = 相对任务底部偏移（-60 表示站到建筑下方 60 格）
	if y < 0 {
		y = j.WY0 + y
	}
	if y > maxY {
		y = maxY
	}
	if y < minY {
		y = minY
	}
	return [3]int{(j.WX0 + j.WX1) / 2, y, (j.WZ0 + j.WZ1) / 2}
}

// NeedsTeleport 判断是否需要传送
func NeedsTeleport(pos [3]float64, j building.Job, opt Options) (bool, float64) {
	d := DistanceToJob(pos, j, opt.IncludeY)
	r := opt.Radius
	if r <= 0 {
		r = 32
	}
	return d > r, d
}

// Run 执行导入。
//
// mover 为 nil 时跳过传送判断（DryRun 下也需要位置，所以 DryRun 也建议给一个）。
// onEvent 可为 nil。
func Run(ctx context.Context, v *building.Volume, jobs []building.Job, mover Mover, sender Sender, opt Options, onEvent func(Event)) (Stats, error) {
	if opt.Radius <= 0 {
		opt.Radius = 32
	}
	// TeleportY 语义：
	//   > 0        固定用这个高度
	//   == 0       默认 350（老行为）
	//   < 0        跟随任务底部（j.WY0 + TeleportY，夹到 -60..315）
	//
	// 为什么要「跟随」：固定 300 时，建筑在 y=60..300 的大工程会让机器人
	// 停在顶上方 100+ 格，客户端只加载玩家附近的垂直段，底下那截区块没数据，
	// fill 就静默失败。贴着自己要放的那一层，命中率最高。
	if opt.TeleportY == 0 {
		opt.TeleportY = 350
	}
	if opt.DryRun {
		if sender != nil {
			return Stats{}, fmt.Errorf("DryRun 与 sender 不能同时设置")
		}
	}

	var st Stats
	start := time.Now()

	// 常加载区域：跟着 job 走，同一时间只留一个。
	//
	// 原来是把整个建筑范围按 64x64 网格一次铺满 —— 一个 200x200 的建筑
	// 就是 4x4 = 16 个，而服务端常加载区上限只有 10 个。
	// 超出上限的那些 add 会失败，那片区块不加载，fill 全被静默丢弃。
	// 注释里自己都写了"上限 10 个"，但代码没做任何规避。
	//
	// 现在改成按 64x64 的 XZ 格滚动：进一个新格子前先清掉上一个，
	// 同一时刻最多 1 个。tp 过去固定等 1 秒就开始导，不做任何探测
	// （客户端拿不到"区块加载完"的信号）。
	taSender, _ := sender.(interface{ SendCommand(string) error })
	curTAx, curTAz := 1<<30, 1<<30
	taSwitch := func(j building.Job) error {
		if !opt.TickingArea || opt.DryRun || taSender == nil {
			return nil
		}
		tx, tz := j.WX0&^63, j.WZ0&^63
		if tx == curTAx && tz == curTAz {
			return nil
		}
		if curTAx != 1<<30 {
			_ = taSender.SendCommand("tickingarea remove ncbuild")
		}
		cmd := fmt.Sprintf("tickingarea add %d 0 %d %d 200 %d ncbuild", tx, tz, tx+63, tz+63)
		if err := taSender.SendCommand(cmd); err != nil {
			return fmt.Errorf("建常加载区域失败: %w", err)
		}
		curTAx, curTAz = tx, tz
		time.Sleep(1000 * time.Millisecond)
		return nil
	}
	defer func() {
		if taSender != nil && curTAx != 1<<30 {
			_ = taSender.SendCommand("tickingarea remove ncbuild")
		}
	}()
	st.Jobs = len(jobs)

	var lastSend time.Time
	minGap := time.Duration(0)
	if opt.Rate > 0 {
		minGap = time.Duration(float64(time.Second) / opt.Rate)
	}
	// 自适应调速器（关掉时就是恒定速率）
	var rc *RateController
	if opt.AdaptiveRate {
		rc = NewRateController(opt.Rate, opt.RateMin, opt.RateMax)
	}

	phases := []building.Phase{building.PhaseAll}
	if opt.TwoPhase {
		phases = []building.Phase{building.PhaseNormal, building.PhaseAttached}
	}
	// 每趟统计：计划多少块、实际发了多少条命令
	type phaseStatT struct{ Jobs, Cmds, Cells int }
	phaseStat := map[building.Phase]*phaseStatT{}
	for _, ph := range phases {
		phaseStat[ph] = &phaseStatT{}
	}
	for _, phase := range phases {
		for i, j := range jobs {
			// 本阶段没有可放的方块就跳过（省传送）
			if phase != building.PhaseAll && len(building.BuildJobCommandsPhase(v, j, phase)) == 0 {
				continue
			}
			select {
			case <-ctx.Done():
				st.Elapsed = time.Since(start)
				return st, ctx.Err()
			default:
			}

			// 进新的大区块就先切换常加载区：删掉上一个、建这一个、等 1 秒。
			// 同一时间只留一个，永远不会撞服务端的数量上限。
			if err := taSwitch(j); err != nil {
				return st, err
			}

			// (1) 先判距离，超了就传送。
			// 干跑时也要走这段 -- 传送策略本身就是干跑要验证的东西，
			// 只是 mover 是假实现，不会真的动。
			if mover != nil {
				px, py, pz := mover.Position()
				pos := [3]float64{px, py, pz}
				if need, d := NeedsTeleport(pos, j, opt); need || opt.TeleportEveryJob {
					// TeleportEveryJob：即使距离够近也传一次，
					// 目的不是移动，而是让服务端把这一块的区块加载出来 --
					// 区块没加载时 fill/setblock 会静默失败，建筑就残缺。
					to := TeleportTarget(j, opt.TeleportY)
					if err := mover.Teleport(to[0], to[1], to[2]); err != nil {
						return st, fmt.Errorf("任务 #%d 传送失败: %w", j.Index, err)
					}
					st.Teleports++
					settle := opt.TeleportSettle
					if settle <= 0 {
						settle = 120 * time.Millisecond
					}
					select {
					case <-ctx.Done():
						st.Elapsed = time.Since(start)
						return st, ctx.Err()
					case <-time.After(settle):
					}
					if onEvent != nil {
						onEvent(Event{Kind: EventTeleport, Index: i + 1, Total: len(jobs),
							Job: j, From: pos, To: to, Distance: d})
					}
				}
			}

			// (2) 生成并下发本任务的命令
			cmds := building.BuildJobCommandsPhase(v, j, phase)
			n, cells, _ := building.SummarizeCommands(cmds)
			if ps := phaseStat[phase]; ps != nil {
				ps.Jobs++
				ps.Cmds += n
				ps.Cells += cells
			}
			dumpMatch := os.Getenv("NC_DUMP_MATCH")
			dumped := 0
			for _, c := range cmds {
				if dumpMatch != "" && dumped < 400 && strings.Contains(c.Text, dumpMatch) {
					fmt.Fprintf(os.Stderr, "[cmd] %s\n", c.Text)
					dumped++
				}
				if opt.DryRun {
					continue
				}
				// 动态调速：每次下发前都取最新间隔
				if rc != nil {
					minGap = rc.Gap()
				}
				if minGap > 0 {
					if wait := minGap - time.Since(lastSend); wait > 0 {
						select {
						case <-ctx.Done():
							st.Elapsed = time.Since(start)
							return st, ctx.Err()
						case <-time.After(wait):
						}
					}
				}
				if err := sender.SendCommand(c.Text); err != nil {
					return st, fmt.Errorf("任务 #%d 下发失败（%s）: %w", j.Index, c.Text, err)
				}
				lastSend = time.Now()

				// 反馈：只用链路 RTT + 达成率（发送耗时是本地压缩开销，不作判据）
				if rc != nil {
					var lat time.Duration
					if opt.Latency != nil {
						lat = opt.Latency()
					}
					if _, msg := rc.Observe(lat); msg != "" && onEvent != nil {
						onEvent(Event{Kind: EventRate, Index: i + 1, Total: len(jobs), Job: j, Note: msg})
					}
				}
			}

			// (3) NBT 方块统一在最后独立的一趟里写（见函数末尾），
			// 这里不再处理 -- 否则会和那一趟重复写。

			st.Commands += n
			st.Cells += cells
			// 两趟时方块数只在第一趟统计，避免翻倍
			if phase == building.PhaseAll || phase == building.PhaseNormal {
				st.Blocks += j.Blocks
			}
			if onEvent != nil {
				onEvent(Event{Kind: EventJob, Index: i + 1, Total: len(jobs),
					Job: j, Commands: n, Cells: cells})
			}
		}

	}

	// -- NBT 趟：所有方块都放好之后，再统一写命令方块/告示牌/容器的数据 --
	if opt.NBTWriter != nil && len(v.NBT) > 0 {
		for _, j := range jobs {
			select {
			case <-ctx.Done():
				st.Elapsed = time.Since(start)
				return st, ctx.Err()
			default:
			}
			has := false
			for _, nb := range v.NBT {
				if nb.X >= j.X0 && nb.X < j.X1 && nb.Y >= j.Y0 && nb.Y < j.Y1 &&
					nb.Z >= j.Z0 && nb.Z < j.Z1 {
					has = true
					break
				}
			}
			if !has {
				continue
			}
			if mover != nil {
				to := TeleportTarget(j, opt.TeleportY)
				if err := mover.Teleport(to[0], to[1], to[2]); err != nil {
					return st, fmt.Errorf("NBT 趟 任务 #%d 传送失败: %w", j.Index, err)
				}
				st.Teleports++
				settle := opt.TeleportSettle
				if settle <= 0 {
					settle = 120 * time.Millisecond
				}
				select {
				case <-ctx.Done():
					st.Elapsed = time.Since(start)
					return st, ctx.Err()
				case <-time.After(settle):
				}
			}
			for _, nb := range v.NBT {
				if nb.X < j.X0 || nb.X >= j.X1 || nb.Y < j.Y0 || nb.Y >= j.Y1 ||
					nb.Z < j.Z0 || nb.Z >= j.Z1 {
					continue
				}
				wx := j.WX0 + (nb.X - j.X0)
				wy := j.WY0 + (nb.Y - j.Y0)
				wz := j.WZ0 + (nb.Z - j.Z0)
				if err := opt.NBTWriter.SendBlockNBT(nb, wx, wy, wz); err != nil {
					return st, fmt.Errorf("NBT 趟 任务 #%d 写 (%d,%d,%d) %s 失败: %w",
						j.Index, wx, wy, wz, nb.Name, err)
				}
				st.NBT++
			}
		}
	}

	st.Elapsed = time.Since(start)
	// 诊断：每趟的计划量（NC_LOG_PHASE=1 时打印）
	if os.Getenv("NC_LOG_PHASE") != "" {
		for _, ph := range phases {
			if ps := phaseStat[ph]; ps != nil {
				fmt.Fprintf(os.Stderr, "[phase %v] 任务 %d，命令 %d 条，计划 %d 块\n",
					ph, ps.Jobs, ps.Cmds, ps.Cells)
			}
		}
		total := 0
		for _, ps := range phaseStat {
			total += ps.Cells
		}
		fmt.Fprintf(os.Stderr, "[phase 合计] 计划覆盖 %d 块（源非空气 %d 块）\n", total, v.Blocks())
	}
	return st, nil
}
