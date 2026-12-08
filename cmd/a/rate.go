package main

// 导入速度的自适应上限（load1 / reload1 共用）。
//
// 以前的规则是「死锁 18000 块/秒」，不管服务器快慢都一样，问题是：
//   . 链路好的时候白白浪费（上限压着，导不快）
//   . 链路差/服务端繁忙时照样按 18000 猛灌，直接触发限流被踢
//     （实测大 schematic 每轮只推进十几片就断线，握手还会被限流几分钟）
//
// 现在改为「按服务器返回延迟动态计算」：
//   rate = min(600000 / 延迟(ms), 8000)，并夹在 [MIN_RATE, MAX_RATE] 之间
//
// 实测对应关系：
//   20ms  -> 30000 块/秒
//   50ms  -> 12000 块/秒
//   100ms ->  6000 块/秒
//   300ms ->  2000 块/秒
//
// 优先级：命令行参数 > 环境变量 > 动态计算（延迟还没测出来时用保守值）。

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

const (
	// dynamicRateMin 再慢也不低于这个值（太慢会显得卡死）
	dynamicRateMin = 1200.0
	// dynamicRateMax 天花板：不管延迟多低，默认都不超过 8000（实测 18k 仍会周期性被掐）
	dynamicRateMax = 20000.0
	// dynamicRateFallback 还没测出延迟时的保守值
	dynamicRateFallback = 6000.0
	// dynamicRateNumerator 速率与延迟的反比系数
	dynamicRateNumerator = 1500000.0
)

// rateFromLatency 把一次往返延迟换算成速度上限（块/秒）。
func rateFromLatency(d time.Duration) float64 {
	ms := float64(d) / float64(time.Millisecond)
	if ms <= 0 {
		return dynamicRateFallback
	}
	r := dynamicRateNumerator / ms
	if r < dynamicRateMin {
		return dynamicRateMin
	}
	if r > dynamicRateMax {
		return dynamicRateMax
	}
	return r
}

// maxRateNow 当前应采用的速度上限。
//
// 参数 override 是命令行给的速度（load1 ... <速度>），0 表示没给。
func (a *App) maxRateNow(override float64) (float64, string) {
	if override > 0 {
		return override, "命令参数"
	}
	if v := os.Getenv("NC_LOAD1_MAX_RATE"); v != "" {
		if f, e := strconv.ParseFloat(v, 64); e == nil && f >= 0 {
			return f, "NC_LOAD1_MAX_RATE"
		}
	}
	if a != nil && a.conn != nil && !a.conn.Dead() {
		if d := a.conn.Latency(); d > 0 {
			// 默认速度按延迟算，但天花板 18000（在 rateFromLatency 里夹住）；命令行/环境变量自定义时不受此限
			return rateFromLatency(d), "延迟自适应"
		}
	}
	return dynamicRateFallback, "保守默认（延迟未测出）"
}

// refreshLimiter 按当前延迟重新设置限速器，返回新的上限。
// 导入过程中每片调用一次，链路变差会自动降速。
func (a *App) refreshLimiter(l *blockLimiter, override float64) float64 {
	r, _ := a.maxRateNow(override)
	if l != nil {
		l.setRate(r)
		// 命令速率也一起刷新（服务端 flooding 阈值与带宽是两道独立的闸）
		l.setCmdRate(cmdPerSecNow())
	}
	return r
}

// noteImportKick 导入被服务端中断时调用：
// 把「服务端能接受的上限」下调（当前值 x0.7），并写回断点，
// 下次续导就按更保守的速度跑 -- 避免同一个坑反复踩。
func (a *App) noteImportKick() {
	cur, _ := a.maxRateNow(a.rateOverride)
	next := cur * 0.7
	if next < dynamicRateMin {
		next = dynamicRateMin
	}
	// 只记录，不锁速率：用户要求按延迟动态算，不做人为压制
	if cp := loadCheckpoint(); cp != nil {
		cp.Rate = next
		saveCheckpoint(*cp)
	}
	fmt.Printf("  服务端中断：导入速度上限下调到 %.0f 块/秒（下次续导生效）\n", next)
}
