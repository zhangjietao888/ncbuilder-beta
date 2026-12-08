package main

// 命令速率限速（第二道闸）。
//
// 为什么需要它（证据来自 libminecraftpe.so 的字符串表）：
//
//	kickPlayerDueToFlooding
//	%s has been kicked for flooding the chat (via command)
//	ChatFloodingActionTaken
//
// 也就是说服务端是**按命令条数**判定 flooding 的，超过阈值就断开
// （实测断开包里 reason=180，网易自定义码，message 为空）。
//
// 而我们原来的 blockLimiter 只按「块/秒」算配额：
//   lim.wait(int64(c.Blocks))
// 一条 fill 可以覆盖上千块却只算 1 条命令，于是同样的"块/秒"
// 在不同建筑上对应的命令速率能差十倍 -- 这就是为什么有时 8000 块/秒很稳，
// 有时几千块/秒就被踢。
//
// 现在的结构：
//   . 块/秒   -- 控制带宽（原有逻辑，保留）
//   . 命令/秒 -- 控制 flooding 计数（本文件新增，默认 300）
//
// 开关：NC_LOAD1_MAX_CPS=<命令/秒>（<=0 表示不限）

import (
	"os"
	"strconv"
	"time"
)

const (
	// defaultCmdPerSec 默认命令速率上限。
	//
	// 取值依据：实测一片 64x256x64 常包含 1 万~3 万条命令，
	// 按 8000 块/秒下发时命令速率约 8000 条/秒，几乎必然触发 flooding。
	// 800 条/秒 ≈ 8000~12000 块/秒（平均 12~15 块/条命令），
	// 实测不触发 flooding；再高会开始丢块。
	defaultCmdPerSec = 2400.0
	// 下限：再慢就没意义了（一片要跑十几分钟）
	minCmdPerSec = 20.0
	// 上限：给调优留空间
	maxCmdPerSec = 5000.0
)

// cmdPerSecNow 当前应采用的命令速率上限。
func cmdPerSecNow() float64 {
	v := os.Getenv("NC_LOAD1_MAX_CPS")
	if v == "" {
		return defaultCmdPerSec
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return defaultCmdPerSec
	}
	if f <= 0 {
		return 0 // 显式关闭
	}
	if f < minCmdPerSec {
		return minCmdPerSec
	}
	if f > maxCmdPerSec {
		return maxCmdPerSec
	}
	return f
}

// setCmdRate 设置命令速率（<=0 关闭）
func (l *blockLimiter) setCmdRate(rate float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cmdRate = rate
	if rate > 0 && l.cmdNext.Before(time.Now()) {
		l.cmdNext = time.Now()
	}
}

// waitCmd 领取 1 条命令的配额。与 wait(blocks) 相互独立：
// 一个管命令条数（flooding），一个管方块吞吐（带宽）。
func (l *blockLimiter) waitCmd() {
	if l.cmdRate <= 0 {
		return
	}
	l.mu.Lock()
	now := time.Now()
	if l.cmdNext.Before(now) {
		l.cmdNext = now
	}
	at := l.cmdNext
	l.cmdNext = l.cmdNext.Add(time.Duration(float64(time.Second) / l.cmdRate))
	l.mu.Unlock()
	if d := time.Until(at); d > 0 {
		time.Sleep(d)
	}
}
