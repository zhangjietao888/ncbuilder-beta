package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nc/internal/naccount"
)

// algoLabel 给人看的算法名
func algoLabel(algo string) string {
	switch algo {
	case "load":
		return "旧算法 load"
	case "":
		return "load1（断点没记，按默认）"
	default:
		return "新算法 load1"
	}
}

// askReuseLast 启动时的两问：要不要进上次的服务器、要不要继续上次的任务。
//
// 分成两个问题而不是一个问题，是因为两件事互相独立：
//
//	. 只想回上次的服看看，不想再导一遍 -> 第一问 y、第二问 n
//	. 换个服但接着导同一份蓝图     -> 第一问 n、第二问要重新指定落点（跳过）
//
// 任务已经导完时**不问第二问**（断点在完成时就清了，这里再兜一层：
// 万一断点还在但 Tile > Tiles，也当成已完成）。
func (a *App) askReuseLast() {
	if a.reuseLast || a.relogin {
		return
	}
	// 命令行已经把服务器/任务指定了，就别再问
	if a.serverCode != "" || len(a.loads) > 0 || a.multiBotMode || a.resolveOnly || a.bots > 0 {
		return
	}

	saved := naccount.LoadCredential()
	if saved == nil || saved.ServerCode == "" {
		return
	}

	// 断点：蓝图被移走就当没有
	cp := loadCheckpoint()
	if cp != nil {
		if _, err := os.Stat(cp.File); err != nil {
			cp = nil
		}
	}
	// 已经导完的断点不算「未完成任务」
	if cp != nil && cp.Tiles > 0 && cp.Tile > cp.Tiles {
		cp = nil
	}

	// -- 第一问：上次的服务器 -----------------------------
	fmt.Println("  上次登录的服务器：")
	fmt.Printf("    租赁服      %s\n", saved.ServerCode)
	fmt.Print("  是否进入上次的服务器？（y/n，回车 = y）：")

	useServer := false
	switch strings.ToLower(strings.TrimSpace(a.ask())) {
	case "", "y", "yes":
		useServer = true
		a.cred = saved
		a.serverCode = saved.ServerCode
	default:
		fmt.Println()
		fmt.Println("  OK：走常规流程（重新选服）")
		fmt.Println()
		return
	}
	_ = useServer

	// -- 第二问：上次未完成的任务（只在有断点时问）----------
	if cp == nil {
		a.reuseLast = true
		fmt.Println()
		fmt.Println("  OK：自动进上次的服（没有未完成的导入任务）")
		fmt.Println()
		return
	}

	done := cp.Tile - 1
	if done < 0 {
		done = 0
	}
	fmt.Println()
	fmt.Println("  上次未完成的导入任务：")
	fmt.Printf("    蓝图        %s\n", filepath.Base(cp.File))
	fmt.Printf("    落点        %v   算法 %s   进度 %d/%d 片\n", cp.Origin, algoLabel(cp.Algo), done, cp.Tiles)
	fmt.Print("  是否继续这个任务？（y/n，回车 = y）：")

	switch strings.ToLower(strings.TrimSpace(a.ask())) {
	case "", "y", "yes":
		a.pendingResume = cp
		a.reuseLast = true
		// 关键：把"用户明确选了续导"记下来。
		// 不记的话，连上后 main.go 会认为没加 -auto-resume 就当成"不要续导"，
		// 把 pendingResume 清掉，什么都不做。
		a.resumeConfirmed = true
		fmt.Println()
		fmt.Printf("  OK：进服后自动续导（从第 %d 片继续）\n", done+1)
	default:
		a.reuseLast = true
		fmt.Println()
		fmt.Println("  OK：只进服，不续导（要续时手动输入 reload1）")
	}
	fmt.Println()
}
