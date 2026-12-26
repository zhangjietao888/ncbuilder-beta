package main

// 导入任务的后台化与控制（新增 `stop`、`test` 两个命令的基础设施）。
//
// 背景：原来的 load/load1 是**同步**跑的，一跑起来 REPL 就被占住，
// 想中途打个命令（比如 /tp、/gamerule）都打不进去，更不能中途停。
// 这里把导入挪到后台 goroutine，REPL 继续读输入：
//   . 输入以 "/" 开头的行 -> 直接当 MC 命令发出去（原有逻辑不变）
//   . 输入 stop           -> 取消这次导入（机器人连接不受影响，仍在游戏里）
//   . 导入跑完/被停        -> 自动清理状态，可以马上再开始下一次

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

var (
	impMu     sync.Mutex
	impCtx    context.Context
	impCancel context.CancelFunc
	impActive bool
	impName   string
)

// importRunning 是否有导入在跑（给 stop/status 用）
func importRunning() bool {
	impMu.Lock()
	defer impMu.Unlock()
	return impActive
}

// startImport 把一次导入放到后台跑，立刻把 REPL 还给用户。
// 返回 false 表示已有任务在跑、这次没启动（看门狗用它判断要不要保留自动续导标记）。
func (a *App) startImport(name string, fn func() error) bool {

	if !beginTask(name) {
		return false
	}

	if !strings.HasPrefix(name, "load1 ") && !strings.HasPrefix(name, "load ") {
		fmt.Printf("   导入已在后台开始（%s）；输入 /命令 可照常执行，输入 stop 可中止\n", name)
	}
	quietLoad := strings.HasPrefix(name, "load1 ") || strings.HasPrefix(name, "load ")

	go func() {
		defer endTask()
		showPrompt := false
		defer func() {
			// REPL 仍在 ask() 等待输入；后台导入完成后必须重画提示符，
			// 否则光标停在“导入结束”后面，看起来像卡住，要按回车才出现 nc>。
			// stop 分支不重画：用户敲完 stop 后 REPL 自己已经会进入下一轮提示符。
			if showPrompt && !a.quitting.Load() {
				uiPrompt("  \x1b[32mnc>\x1b[0m ")
			}
		}()
		if err := fn(); err != nil {
			if isCancelled(err) {
				devLogf("IMPORT", "CANCELLED task=%q err=%v", name, err)
				fmt.Println("  导入已中止")
				return
			}
			devLogf("IMPORT", "ERROR task=%q err=%v", name, err)
			fmt.Println("  导入失败：" + err.Error())
			showPrompt = true
			return
		}
		devLogf("IMPORT", "OK task=%q", name)
		if !quietLoad {
			fmt.Println("  导入结束")
		}
		showPrompt = true
	}()
	return true
}

// stopImport 中止正在进行的导入。机器人连接与游戏内状态不受影响。
func (a *App) stopImport() {
	impMu.Lock()
	active := impActive
	name := impName
	cancel := impCancel
	impMu.Unlock()
	if !active || cancel == nil {
		fmt.Println("  当前没有正在进行的导入")
		return
	}
	fmt.Printf("  正在中止导入（%s）...\n", name)
	// 先置原子标志：热路径（每条命令）读的是它，立刻就能看到
	impCancelledFlag.Store(true)
	// 再 cancel ctx：让 importer.Run 内部的 select 也醒过来
	cancel()
	fmt.Println("  已发送中止信号；机器人仍在游戏内，连接不受影响")
}
