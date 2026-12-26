package main

// 导入/导出的中止支持。
//
// 背景：原来 stop 只是 cancel 了一个 ctx，但导入函数从头到尾没读它 ——
// 信号发出去没人听，进度条照跑。这里补上「谁在听」。
//
// 性能注意：检查点下沉到了「每条命令」这一级（一个任务几千条命令），
// 所以 importCancelled() 必须是**无锁**的。第一版用 impMu 加锁读 ctx，
// 结果每条命令抢一次互斥锁，速度从 365 块/秒掉到 20 块/秒。
// 现在改用原子标志，读一次就是一条 load 指令。

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// errCancelled 用户主动中止
var errCancelled = errors.New("已按 stop 中止")

// impCancelledFlag 取消标志（无锁读，给热路径用）
var impCancelledFlag atomic.Bool

// importCancelled 当前是否有取消请求。无锁，可以每条命令调用。
func importCancelled() bool {
	return impCancelledFlag.Load()
}

// checkCancel 在循环里调一行，需要中止时返回 errCancelled。
func checkCancel() error {
	if impCancelledFlag.Load() {
		return errCancelled
	}
	return nil
}

// isCancelled 判断一个错误是不是「用户按了 stop」。
//
// 两种来源都要认：
//   - 我们自己的 errCancelled（循环里主动返回的）
//   - context.Canceled（importer.Run 内部的 select 读到 ctx.Done() 后返回的）
func isCancelled(err error) bool {
	return errors.Is(err, errCancelled) || errors.Is(err, context.Canceled)
}

// beginTask 登记一次新的导入/导出，返回 false 表示已有任务在跑。
//
// 同时清掉上一轮的取消标志 —— 不这么做的话，用户 stop 过一次，
// 下一次导入刚启动就会被自己判成「已取消」。
func beginTask(name string) bool {
	impMu.Lock()
	defer impMu.Unlock()
	if impActive {
		if impName != "" {
			fmt.Printf("  已有任务在进行（%s）；先输入 stop 再开新的\n", impName)
		} else {
			fmt.Println("  已有任务在进行；先输入 stop 再开新的")
		}
		return false
	}
	impCtx, impCancel = context.WithCancel(context.Background())
	impActive = true
	impName = name
	impCancelledFlag.Store(false)
	return true
}

// endTask 任务结束，清状态
func endTask() {
	impMu.Lock()
	impActive = false
	impCtx = nil
	impCancel = nil
	impName = ""
	impMu.Unlock()
	impCancelledFlag.Store(false)
}

// startExport 把一次导出放到后台跑，REPL 立刻可用。
//
// 与 startImport 共用同一套状态，所以导入导出互斥，stop 对两者都有效。
func (a *App) startExport(name string, fn func() error) {
	if !beginTask(name) {
		return
	}
	fmt.Printf("   导出已在后台开始（%s）；输入 stop 可中止\n", name)
	go func() {
		defer endTask()
		if err := fn(); err != nil {
			if isCancelled(err) {
				devLogf("EXPORT", "CANCELLED task=%q err=%v", name, err)
				fmt.Println("  导出已中止")
				return
			}
			devLogf("EXPORT", "ERROR task=%q err=%v", name, err)
			fmt.Println("  导出失败：" + err.Error())
			return
		}
		devLogf("EXPORT", "OK task=%q", name)
		fmt.Println("  导出结束")
	}()
}

// sleepCancelable 分片睡眠 d，期间每 250ms 查一次取消标志。
//
// 为什么需要：重试退避动辄 60 秒~5 分钟，用户按了 stop 之后如果还在
// time.Sleep 里，任务状态迟迟不结束（beginTask 占着），表现就是
// 「stop 了但不能马上开新任务」。返回 true 表示被取消。
func sleepCancelable(d time.Duration) bool {
	if d <= 0 {
		return importCancelled()
	}
	deadline := time.Now().Add(d)
	for {
		if importCancelled() {
			return true
		}
		left := time.Until(deadline)
		if left <= 0 {
			return false
		}
		step := 250 * time.Millisecond
		if left < step {
			step = left
		}
		time.Sleep(step)
	}
}
