package main

// 实验功能：终端内的批量导入对话框。
//
// 队列只在当前进程内保存。对话框打开期间冻结进度行的终端刷新，
// 输入区独立且完整；start 后收起对话框，后台按顺序复用同一条连接执行
// load，只有上一栋（包含 NBT 补写）完全返回后才开始下一栋。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nc/internal/naccount"
)

type batchJob struct {
	Args   []string `json:"args"`
	Label  string   `json:"label"`
	Resume bool     `json:"resume,omitempty"` // 仅崩溃/退出恢复后的当前栋：先尝试 reload1 原断点
}

var (
	batchMu      sync.Mutex
	batchQueue   []batchJob
	batchRunning bool
	batchTotal   int
	batchDone    int
	batchOK      int
	batchFail    int
	batchModal   atomic.Bool
	batchCurrent *batchJob
	batchServer  string
	// batchSilentDrop 仅由看门狗在“批量任务执行中、服务器静默超时”时置真。
	// 它是落盘自动续导的唯一原因标记；stop/正常完成会清除整个恢复现场。
	batchSilentDrop bool
)

const batchStateVersion = 1

type persistedBatchState struct {
	Version             int        `json:"version"`
	Server              string     `json:"server"`
	Total               int        `json:"total"`
	Done                int        `json:"done"`
	OK                  int        `json:"ok"`
	Failed              int        `json:"failed"`
	Current             *batchJob  `json:"current,omitempty"`
	Queue               []batchJob `json:"queue"`
	InterruptedBySilent bool       `json:"interrupted_by_server_silence"`
	SavedAt             time.Time  `json:"saved_at"`
}

func batchStateFile() string {
	return filepath.Join(naccount.ConfigDir(), "batch_resume.json")
}

// saveBatchStateLocked 必须在持有 batchMu 时调用。只在批次运行中写；
// 只含文件、坐标、标签和技术统计，不含账号密码或 token。原子替换避免半份 JSON。
func saveBatchStateLocked() {
	if !batchRunning {
		return
	}
	st := persistedBatchState{
		Version: batchStateVersion, Server: batchServer,
		Total: batchTotal, Done: batchDone, OK: batchOK, Failed: batchFail,
		Queue: append([]batchJob(nil), batchQueue...), InterruptedBySilent: batchSilentDrop, SavedAt: time.Now(),
	}
	if batchCurrent != nil {
		c := *batchCurrent
		c.Args = append([]string(nil), c.Args...)
		st.Current = &c
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		devLogf("BATCH_STATE", "ERROR encode err=%v", err)
		return
	}
	path := batchStateFile()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		devLogf("BATCH_STATE", "ERROR mkdir err=%v", err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		devLogf("BATCH_STATE", "ERROR write err=%v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		devLogf("BATCH_STATE", "ERROR rename err=%v", err)
	}
}

func clearBatchDiskState() {
	if err := os.Remove(batchStateFile()); err != nil && !os.IsNotExist(err) {
		devLogf("BATCH_STATE", "ERROR remove err=%v", err)
	}
}

// hasPendingSilentBatchRecovery 供启动询问阶段判断：是否应跳过普通的单栋续导询问，
// 改由进服后的 restoreSilentInterruptedBatch 自动接管完整队列。
func hasPendingSilentBatchRecovery() bool {
	data, err := os.ReadFile(batchStateFile())
	if err != nil {
		return false
	}
	var st persistedBatchState
	return json.Unmarshal(data, &st) == nil && st.Version == batchStateVersion &&
		st.InterruptedBySilent && st.Total > 0 && (st.Current != nil || len(st.Queue) > 0)
}

// markBatchSilentDisconnect 由看门狗调用：只标记正在执行的批次。
// 停止后的空闲连接静默、单栋导入静默都不写这个标记。
func markBatchSilentDisconnect() bool {
	batchMu.Lock()
	defer batchMu.Unlock()
	if !batchRunning || !importRunning() {
		return false
	}
	batchSilentDrop = true
	saveBatchStateLocked()
	devLogf("BATCH_STATE", "INTERRUPTED_BY_SILENT_DISCONNECT current=%v", batchCurrent != nil)
	return true
}

// parseBatchJobLine 接受与 load 相同的参数，前面的 load 可省略（已移除的 load1 别名不接受）。
func parseBatchJobLine(line string) (batchJob, error) {
	fields := splitArgs(strings.TrimSpace(line))
	if len(fields) > 0 && strings.EqualFold(fields[0], "load") {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return batchJob{}, fmt.Errorf("缺少建筑文件")
	}
	var opt loadInlineOptions
	var err error
	fields, opt, err = parseLoadInlineOptions(fields)
	if err != nil {
		return batchJob{}, err
	}
	rest, origin, speed, hasOrigin := parseLoadTail(fields)
	if !hasOrigin {
		return batchJob{}, fmt.Errorf("缺少坐标：<文件> [set] <x> <y> <z> [速度]")
	}
	if len(rest) > 1 && strings.EqualFold(rest[len(rest)-1], "set") {
		rest = rest[:len(rest)-1]
	}
	path := strings.Join(rest, " ")
	if path == "" {
		return batchJob{}, fmt.Errorf("缺少建筑文件")
	}
	st, err := os.Stat(path)
	if err != nil {
		return batchJob{}, fmt.Errorf("找不到文件：%v", err)
	}
	if st.IsDir() {
		return batchJob{}, fmt.Errorf("这是目录，对话框每行需要一个建筑文件")
	}
	// 保留路径为单个参数；即使原路径包含空格，cmdLoad1 也会按一个文件处理。
	args := []string{path, strconv.Itoa(origin[0]), strconv.Itoa(origin[1]), strconv.Itoa(origin[2])}
	if speed > 0 {
		args = append(args, strconv.FormatFloat(speed, 'f', -1, 64))
	}
	if opt.prefillExplicit {
		if opt.prefill {
			args = append(args, "--prefill=on")
		} else {
			args = append(args, "--prefill=off")
		}
	}
	base := path
	if i := strings.LastIndexAny(base, `\/`); i >= 0 {
		base = base[i+1:]
	}
	label := fmt.Sprintf("%s @ %d,%d,%d", base, origin[0], origin[1], origin[2])
	if !opt.prefill {
		label += " [不预清空]"
	} else if opt.prefillExplicit {
		label += " [预清空]"
	}
	return batchJob{Args: args, Label: label}, nil
}

func batchEnqueue(j batchJob) (int, int) {
	batchMu.Lock()
	defer batchMu.Unlock()
	batchQueue = append(batchQueue, j)
	batchTotal++
	if batchRunning {
		saveBatchStateLocked()
	}
	return len(batchQueue), batchTotal
}

func batchClearPending() int {
	batchMu.Lock()
	defer batchMu.Unlock()
	n := len(batchQueue)
	batchQueue = nil
	if !batchRunning {
		batchTotal, batchDone, batchOK, batchFail = 0, 0, 0, 0
	} else {
		batchTotal -= n
		saveBatchStateLocked()
	}
	return n
}

func batchSnapshot() (running bool, total, done, ok, fail, pending int) {
	batchMu.Lock()
	defer batchMu.Unlock()
	return batchRunning, batchTotal, batchDone, batchOK, batchFail, len(batchQueue)
}

func batchDialogHeader() {
	fmt.Println()
	fmt.Println("  ┌─ 批量导入（实验） ─────────────────────────────────────")
	fmt.Println("  │ 每行加入一个建筑，写法与 load 相同：")
	fmt.Println("  │   <文件> [set] <x> <y> <z> [速度] [--prefill=on|off]")
	fmt.Println("  │   也可以直接粘贴整行 load <文件> <x> <y> <z> [速度]")
	fmt.Println("  │ 对话框内命令：list 查看 / clear 清空 / start 开始 / cancel 退出")
	fmt.Println("  │ 开始后收起对话框；当前建筑完成后，按队列顺序复用同一连接导入。")
	fmt.Println("  │ 某栋导入异常会自动跳过并继续下一栋；nc -dev 可把异常写入日志。")
	fmt.Println("  └──────────────────────────────────────────────────────────")
}

// cmdBatch 打开批量导入对话框。对话框打开时暂停进度行刷新，输入区独立。
func (a *App) cmdBatch(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("用法：batch（打开对话框；建筑在对话框内逐行加入）")
	}
	if batchModal.Swap(true) {
		return fmt.Errorf("批量导入对话框已经打开")
	}
	defer batchModal.Store(false)
	uiModalEnter()
	defer uiModalLeave()

	batchDialogHeader()
	if running, total, done, ok, fail, pending := batchSnapshot(); running || pending > 0 {
		fmt.Printf("  │ 当前队列：运行=%v，已开始 %d/%d，成功 %d，异常 %d，排队 %d\n", running, done, total, ok, fail, pending)
	}
	for {
		fmt.Print("  \x1b[36m批量导入>\x1b[0m ")
		line := strings.TrimSpace(a.ask())
		if a.eof {
			fmt.Println()
			return nil
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			fmt.Println("  │ 对话框只填写建筑任务；游戏命令请在取消对话框后从 nc> 执行。")
			continue
		}
		fields := splitArgs(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "cancel", "quit", "exit":
			if n := len(batchQueue); n > 0 {
				fmt.Printf("  │ 对话框关闭，保留已排队的 %d 个任务。\n", n)
			} else {
				fmt.Println("  │ 已取消批量导入对话框。")
			}
			fmt.Println("  └──────────────────────────────────────────────────────────")
			return nil
		case "list", "ls":
			batchMu.Lock()
			items := append([]batchJob(nil), batchQueue...)
			batchMu.Unlock()
			running, total, done, ok, fail, pending := batchSnapshot()
			fmt.Printf("  │ 已排队 %d 个；状态：运行=%v 已完成 %d/%d 成功 %d 异常 %d\n", len(items), running, done, total, ok, fail)
			for i, it := range items {
				fmt.Printf("  │ %02d. %s\n", i+1, it.Label)
			}
			if pending == 0 && !running {
				fmt.Println("  │ 队列为空。")
			}
		case "clear":
			n := batchClearPending()
			fmt.Printf("  │ 已清空待执行队列 %d 个。\n", n)
		case "start", "run":
			batchMu.Lock()
			n := len(batchQueue)
			batchMu.Unlock()
			if n == 0 {
				running, _, _, _, _, _ := batchSnapshot()
				if running {
					fmt.Println("  │ 当前批次仍在运行，没有新增的待执行任务。")
				} else {
					fmt.Println("  │ 队列为空：先输入建筑文件、坐标，再加入队列。")
				}
				continue
			}
			batchDialogOK(n)
			fmt.Println("  └──────────────────────────────────────────────────────────")
			startBatchDispatcher(a)
			return nil
		default:
			job, err := parseBatchJobLine(line)
			if err != nil {
				fmt.Printf("  │ 未加入：%v\n", err)
				continue
			}
			n, total := batchEnqueue(job)
			fmt.Printf("  │ 已加入 #%d：%s（当前待执行 %d，累计计划 %d）\n", total, job.Label, n, total)
		}
	}
}

// batchDialogOK 仅在对话框层打印一次提示（不参与 UI 进度行）。
func batchDialogOK(n int) {
	fmt.Printf("  │ 队列已确认：共 %d 个待执行任务。现在收起对话框，按顺序导入。\n", n)
}

func startBatchDispatcher(a *App) {
	batchMu.Lock()
	if batchRunning || len(batchQueue) == 0 {
		batchMu.Unlock()
		return
	}
	batchRunning = true
	batchServer = a.serverCode
	batchCurrent = nil
	batchSilentDrop = false
	saveBatchStateLocked()
	batchMu.Unlock()
	go a.runBatchQueue()
}

// runBatchOne 把单栋失败（含意外 panic）收敛成普通 error，队列继续下一栋。
func runBatchOne(a *App, args []string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("批量任务异常 panic: %v", r)
			devLogf("BATCH", "PANIC err=%v stack=%s", err, string(debug.Stack()))
		}
	}()
	return a.cmdLoad1Policy(args, importRetrySkip)
}

// ensureBatchConnection 确保上一栋被跳过以后连接确实恢复，再开始下一栋。
// 不能因为连接已 dead 就直接继续循环，否则下一栋也会在发送时立刻失败，
// 造成整批任务级联跳过。reconnect 内部有互斥与健康复核，可和看门狗安全配合。
func (a *App) ensureBatchConnection() error {
	if a.conn != nil && !a.conn.Dead() {
		return nil
	}
	fmt.Println("  [批量] 上一栋因连接异常跳过；先重连，再开始下一栋")
	for {
		if importCancelled() {
			return errCancelled
		}
		if err := a.reconnect(); err == nil && a.conn != nil && !a.conn.Dead() {
			fmt.Println("  [批量] 重连成功，继续下一栋")
			return nil
		}
		if sleepCancelable(5 * time.Second) {
			return errCancelled
		}
	}
}

// runBatchResumeOne 恢复在途批次时优先沿用当前栋的 checkpoint（同一份已导片进度），
// 而不是把当前栋当作新 load 从头清空。若磁盘断点不可用，调用方回退到保存的 Args。
func runBatchResumeOne(a *App, args []string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("批量恢复当前栋异常 panic: %v", r)
			devLogf("BATCH", "PANIC err=%v stack=%s", err, string(debug.Stack()))
		}
	}()
	cp := loadCheckpoint()
	if cp == nil || len(args) == 0 || filepath.Clean(cp.File) != filepath.Clean(args[0]) {
		return fmt.Errorf("保存的断点不属于当前恢复建筑")
	}
	return a.cmdReload1(nil)
}

// restoreSilentInterruptedBatch 只在新进程进服后调用。
// 必须同时满足：批次仍在执行、看门狗记录了服务器静默断开、服务器一致、队列非空。
// 用户 stop、正常完成、普通退出、单栋导入、普通重连都不触发。
func (a *App) restoreSilentInterruptedBatch() bool {
	path := batchStateFile()
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var st persistedBatchState
	if json.Unmarshal(data, &st) != nil || st.Version != batchStateVersion {
		return false
	}
	if !st.InterruptedBySilent || st.Total <= 0 || (st.Current == nil && len(st.Queue) == 0) {
		return false
	}
	if st.Server != "" && a.serverCode != "" && st.Server != a.serverCode {
		devLogf("BATCH_STATE", "SKIP_RESTORE server_mismatch saved=%s current=%s", st.Server, a.serverCode)
		return false
	}
	jobs := make([]batchJob, 0, len(st.Queue)+1)
	if st.Current != nil {
		cur := *st.Current
		cur.Args = append([]string(nil), cur.Args...)
		cur.Resume = true
		jobs = append(jobs, cur)
	}
	jobs = append(jobs, st.Queue...)
	batchMu.Lock()
	if batchRunning || len(batchQueue) > 0 {
		batchMu.Unlock()
		return false
	}
	batchQueue = jobs
	batchRunning = true
	batchTotal, batchDone, batchOK, batchFail = st.Total, st.Done, st.OK, st.Failed
	batchServer = st.Server
	batchCurrent = nil
	batchSilentDrop = true
	batchMu.Unlock()
	fmt.Printf("\n  [批量恢复] 上次是服务器静默断开时仍在执行的批量任务：已完成 %d/%d（成功 %d，异常 %d），剩余 %d 栋；自动继续导入，当前建筑沿用断点。\n",
		st.Done, st.Total, st.OK, st.Failed, len(jobs))
	devLogf("BATCH_STATE", "RESTORE silent_disconnect total=%d done=%d ok=%d failed=%d remaining=%d", st.Total, st.Done, st.OK, st.Failed, len(jobs))
	go a.runBatchQueue()
	return true
}

func (a *App) runBatchQueue() {
	// 对话框关闭前不抢进度行；当前若已有单栋导入也等它真正结束。
	for batchModal.Load() || importRunning() || a.busy.Load() {
		time.Sleep(200 * time.Millisecond)
	}
	if !beginTask("批量导入") {
		batchMu.Lock()
		batchRunning = false
		batchCurrent = nil
		batchMu.Unlock()
		clearBatchDiskState()
		return
	}
	defer endTask()
	defer func() {
		batchMu.Lock()
		batchRunning = false
		batchMu.Unlock()
		if !a.quitting.Load() {
			uiPrompt("  \x1b[32mnc>\x1b[0m ")
		}
	}()
	for {
		batchMu.Lock()
		running, total, done, ok, fail := batchRunning, batchTotal, batchDone, batchOK, batchFail
		if len(batchQueue) == 0 {
			// 本轮统计已输出完毕，清零；同一个 nc 下一次打开 batch 时从 #1 重新计数。
			batchTotal, batchDone, batchOK, batchFail = 0, 0, 0, 0
			batchMu.Unlock()
			clearBatchDiskState()
			_ = running
			fmt.Printf("  [批量] 队列完成：共 %d 个，成功 %d，异常 %d\n", done, ok, fail)
			return
		}
		job := batchQueue[0]
		batchQueue = batchQueue[1:]
		current := job
		batchCurrent = &current
		saveBatchStateLocked()
		batchMu.Unlock()
		fmt.Printf("\n  [批量] (%d/%d) 开始：%s\n", done+1, total, job.Label)
		devLogf("BATCH", "START index=%d/%d job=%q args=%q", done+1, total, job.Label, job.Args)
		if err := a.ensureBatchConnection(); err != nil {
			if isCancelled(err) {
				batchMu.Lock()
				batchQueue = nil
				batchTotal, batchDone, batchOK, batchFail = 0, 0, 0, 0
				batchCurrent = nil
				batchSilentDrop = false
				batchMu.Unlock()
				clearBatchDiskState()
				fmt.Println("  [批量] 已停止，剩余任务不再执行。")
				return
			}
		}
		a.resumePending.Store(false)
		var err error
		if job.Resume {
			fmt.Println("  [批量恢复] 检测到服务器静默断开的在途批次，先续导当前建筑断点...")
			err = runBatchResumeOne(a, job.Args)
			if err != nil && !isCancelled(err) {
				fmt.Printf("  [批量恢复] 当前断点无法直接续导（%v），改按保存的参数重新导入本栋。\n", err)
				err = runBatchOne(a, job.Args)
			}
		} else {
			err = runBatchOne(a, job.Args)
		}
		if err != nil && isCancelled(err) {
			batchMu.Lock()
			left := len(batchQueue)
			batchQueue = nil
			// stop 是取消整批：不把剩余队列计作未来任务；清空本轮状态，避免
			// 同一进程下一次 batch 的累计计划/已完成继承已取消的旧批次。
			batchTotal, batchDone, batchOK, batchFail = 0, 0, 0, 0
			batchCurrent = nil
			batchSilentDrop = false
			batchMu.Unlock()
			clearBatchDiskState()
			devLogf("BATCH", "CANCELLED index=%d/%d job=%q pending_skipped=%d", done+1, total, job.Label, left)
			fmt.Println("  [批量] 已停止，剩余任务不再执行。")
			return
		}
		batchMu.Lock()
		batchDone++
		batchCurrent = nil
		if err == nil {
			batchOK++
			batchSilentDrop = false
			saveBatchStateLocked()
			batchMu.Unlock()
			devLogf("BATCH", "OK index=%d/%d job=%q", done+1, total, job.Label)
			fmt.Printf("  [批量] 成功：%s\n", job.Label)
		} else {
			batchFail++
			// 本栋已经明确计异常并跳过，不能保留“静默掉线待恢复当前栋”的
			// 标记，否则下次启动可能把已跳过的任务重新放到队首。
			batchSilentDrop = false
			saveBatchStateLocked()
			batchMu.Unlock()
			devLogf("BATCH", "ERROR_SKIP index=%d/%d job=%q err=%v", done+1, total, job.Label, err)
			fmt.Printf("  [批量] 异常：%s —— %v；继续下一条\n", job.Label, err)
		}
		// 给 NBT 收尾与界面释放一点时间；任务返回本身已表示 NBT 完成。
		time.Sleep(350 * time.Millisecond)
	}
}
