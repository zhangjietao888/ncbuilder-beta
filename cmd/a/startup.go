package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nc/internal/naccount"
)

// algoLabel 给人看的导入方式名称。load1 只是历史断点/内部兼容标识，
// 对用户统一显示“标准导入”，不再把已删除的旧/新算法名称带到启动提示。
func algoLabel(algo string) string {
	switch algo {
	case "", "load", "load1":
		return "标准导入"
	default:
		return "标准导入"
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
	if hasPendingSilentBatchRecovery() {
		a.reuseLast = true
		fmt.Println()
		fmt.Println("  检测到上次批量导入因服务器静默断开中断；在途队列已保存在磁盘。")
		fmt.Println("  进服后将自动从当前建筑断点继续，并执行剩余队列，不需要再回答单栋续导询问。")
		fmt.Println()
		return
	}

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
	isBatch := cp.InBatch && cp.BatchTotal > 0
	if isBatch {
		fmt.Println("  上次执行的是批量导入，批次没有完整结束：")
		fmt.Printf("    批次快照    计划 %d 项，此前已完成 %d 项（成功 %d，异常 %d）\n",
			cp.BatchTotal, cp.BatchDone, cp.BatchOK, cp.BatchFailed)
		fmt.Printf("    当前建筑    批次第 %d 项，其后还有 %d 项未执行\n", cp.BatchDone+1, cp.BatchPending)
		fmt.Println("    说明        批量队列只保存在内存中，重启后不会自动恢复整批；")
		fmt.Println("                下面只询问是否续导断点里的当前这一栋，不代表继续整个批次。")
	} else {
		fmt.Println("  上次未完成的导入任务：")
	}
	fmt.Printf("    蓝图        %s\n", filepath.Base(cp.File))
	fmt.Printf("    落点        %v   方式 %s   进度 %d/%d 片\n", cp.Origin, algoLabel(cp.Algo), done, cp.Tiles)
	if isBatch {
		fmt.Print("  是否只续导断点里的当前这一栋？（y/n，回车 = n）：")
	} else {
		fmt.Print("  是否继续这个任务？（y/n，回车 = y）：")
	}

	answer := strings.ToLower(strings.TrimSpace(a.ask()))
	switch answer {
	case "", "y", "yes":
		if isBatch && answer == "" {
			// 批量中断时默认不续：避免用户把“续导当前一栋”误当成恢复整个批次。
			a.reuseLast = true
			fmt.Println()
			fmt.Println("  OK：只进服，不续导（要只续当前这一栋时手动输入 reload1）")
			fmt.Println()
			return
		}
		a.pendingResume = cp
		a.reuseLast = true
		// 关键：把"用户明确选了续导"记下来。
		// 不记的话，连上后 main.go 会认为没加 -auto-resume 就当成"不要续导"，
		// 把 pendingResume 清掉，什么都不做。
		a.resumeConfirmed = true
		fmt.Println()
		if isBatch {
			fmt.Printf("  OK：进服后只续导当前这一栋（从第 %d 片继续；其余批量队列不恢复）\n", done+1)
		} else {
			fmt.Printf("  OK：进服后自动续导（从第 %d 片继续）\n", done+1)
		}
	default:
		a.reuseLast = true
		fmt.Println()
		fmt.Println("  OK：只进服，不续导（要续时手动输入 reload1）")
	}
	fmt.Println()
}
