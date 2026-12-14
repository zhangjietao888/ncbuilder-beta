package importer

import (
	"fmt"
	"math"
	"sync/atomic"
	"time"
)

// RateController 自适应调速器（AIMD）。
//
// 目标：把发送速率探到「服务端还能顺利处理」的上限，而不是写死一个数。
//
// 反馈用两个信号，都不依赖命令回执（回执是关掉的）：
//
//  1. 链路 RTT。服务端吃紧时 ACK 变慢，RTT 会明显升高。用「历史最小值」做基线。
//  2. 实际达成率 = 这一秒真发出去多少条 / 目标多少条。
//     注意不能用「单次 WritePacket 耗时」当信号 -- 那个耗时主要来自我们这边
//     flate 压缩 + flush 一个大批次（实测 100~200ms），和服务端负载无关，
//     拿它调速会一路降到下限（踩过这个坑）。
//
// 策略：
//
//	RTT 明显高于基线            -> 乘性降速（x0.6）
//	达成率 < 80%                -> 不加速（说明管线已经吃满，加也没用）
//	RTT 平稳且达成率够          -> 缓慢升速（x1.1，每秒最多一次）
type RateController struct {
	cur  atomic.Uint64 // float64 位模式
	base atomic.Uint64 // RTT 基线（纳秒）

	min, max float64

	sent      int       // 本窗口内已发条数
	winStart  time.Time // 窗口起点
	lastRTT   time.Duration
	lastFit   float64 // 上一窗口达成率
	adjusts   int
	lastMsgAt time.Time
}

// NewRateController 建调速器。min <= 0 取 20，max <= 0 取 2000。
func NewRateController(initial, minRate, maxRate float64) *RateController {
	// 速率上下限。
	//
	// load 走的也是 PyRpc 盲发（SendCommand 不阻塞），实测服务端能承受
	// 10000+ 块/秒。上限从 2000 抬到 5000，初始保持 200 —— 起步保守，
	// 让自适应按实际 RTT 慢慢加上去；真跑不满时可以 -rate 5000 直接顶到上限。
	if minRate <= 0 {
		minRate = 20
	}
	if maxRate <= 0 {
		maxRate = 5000
	}
	if initial <= 0 {
		initial = 200
	}
	initial = math.Max(minRate, math.Min(maxRate, initial))
	rc := &RateController{min: minRate, max: maxRate, winStart: time.Now()}
	rc.set(initial)
	rc.base.Store(uint64(50 * time.Millisecond))
	return rc
}

func (rc *RateController) set(v float64) { rc.cur.Store(math.Float64bits(v)) }

// Current 当前速率（条/秒）
func (rc *RateController) Current() float64 { return math.Float64frombits(rc.cur.Load()) }

// Gap 两条命令之间的最小间隔
func (rc *RateController) Gap() time.Duration {
	r := rc.Current()
	if r <= 0 {
		return 0
	}
	return time.Duration(float64(time.Second) / r)
}

// Observe 每发一条命令调用一次。latency 是当前链路 RTT。
// 返回新的速率和一句说明（没有调整时说明为空）。
func (rc *RateController) Observe(latency time.Duration) (float64, string) {
	rc.sent++
	if latency > 0 {
		b := time.Duration(rc.base.Load())
		if latency < b || b == 0 {
			rc.base.Store(uint64(latency))
		}
		rc.lastRTT = latency
	}
	if time.Since(rc.winStart) < time.Second {
		return rc.Current(), ""
	}

	// 一个统计窗口结束
	elapsed := time.Since(rc.winStart).Seconds()
	achieved := float64(rc.sent) / elapsed
	cur := rc.Current()
	fit := 0.0
	if cur > 0 {
		fit = achieved / cur
	}
	rc.sent = 0
	rc.winStart = time.Now()

	b := time.Duration(rc.base.Load())
	if b <= 0 {
		b = 50 * time.Millisecond
	}
	rtt := rc.lastRTT

	// RTT 异常 -> 降速
	if rtt > 3*b && rtt > 150*time.Millisecond {
		next := math.Max(rc.min, cur*0.6)
		rc.set(next)
		rc.adjusts++
		return next, fmt.Sprintf("[调速] %.0f -> %.0f 条/秒（RTT %s 明显偏高，服务端吃紧）",
			cur, next, rtt.Round(time.Millisecond))
	}

	// 达成率不够 -> 说明管线已满，别再往上加
	if fit < 0.8 {
		rc.lastFit = fit
		return cur, ""
	}

	// 平稳且跑到目标 -> 慢慢加
	if cur < rc.max {
		next := cur * 1.1
		if rc.max-next < rc.max*0.05 {
			next = rc.max
		}
		next = math.Min(rc.max, next)
		rc.set(next)
		rc.adjusts++
		rc.lastFit = fit
		return next, fmt.Sprintf("[调速] %.0f -> %.0f 条/秒（RTT %s 平稳，达成率 %.0f%%，尝试加速）",
			cur, next, rtt.Round(time.Millisecond), fit*100)
	}
	rc.lastFit = fit
	return cur, ""
}

// Stats 汇总用
func (rc *RateController) Stats() (current float64, adjusts int) {
	return rc.Current(), rc.adjusts
}
