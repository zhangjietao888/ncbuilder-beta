package main

// 导入断线自动重连 + 断点续传（按 32x32 完整区块记账）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nc/internal/building"
	"nc/internal/importer"
	"nc/internal/naccount"
)

// 重连与断点的粒度
const (
	// blockSize 断点记账的区块边长：只有整块 32x32 导完才记进去
	blockSize = 32
	// reconnectCooldown 断线后先冷却这么久再尝试重连
	reconnectCooldown = 60 * time.Second
	// importReconnectEvery 导入期间主动重连的间隔
	importReconnectEvery = 4 * time.Hour
	// importReconnectCooldown 主动重连前的冷却
	importReconnectCooldown = 60 * time.Second
)

// importCheckpoint 断点信息
type importCheckpoint struct {
	// File 建筑文件绝对路径
	File string `json:"file"`
	// Origin 世界落点
	Origin [3]int `json:"origin"`
	// Size 分段导入时的片大小（全量导入为 0）
	Size [3]int `json:"size"`
	// Tile 第几片（1 开始；全量导入为 1）
	Tile int `json:"tile"`
	// Job 片内已完成到第几个任务（兼容旧格式）
	Job int `json:"job"`
	// Total 片内任务总数
	Total int `json:"total"`
	// Done32 已完整导完的 32x32 区块（键 "x,z"，世界坐标对齐到 32）
	Done32 []string `json:"done32,omitempty"`
	// Algo 历史兼容标识：旧存档可能为 "load"/""/"load1"；公开入口已统一为 load/标准导入。
	// 保留字段用于读取旧断点，不再表示可切换两套公开算法。
	Algo string `json:"algo,omitempty"`
	// Tiles 片总数（算法不同切法不同，续导时按这个校验）
	Tiles int `json:"tiles,omitempty"`
	// Rate 这条任务用的速度上限（块/秒）；续导时继承，不再退回 18000
	Rate float64 `json:"rate,omitempty"`
	// Server 这份任务是在哪个租赁服上跑的；换服就不能拿它续导
	Server string `json:"server,omitempty"`
	// PrefillOff 本次导入是否跳过每片的 stone→air 预清空。
	// 缺省 false 兼容旧断点：旧任务继续按原行为执行预清空。
	PrefillOff bool `json:"prefill_off,omitempty"`
	// 以下字段仅在批量队列执行期间保存，用于启动时准确区分“批量的当前一栋”与单栋导入。
	// 批量队列本身仍只在内存中；旧断点缺省 false，按普通单栋续导提示。
	InBatch      bool `json:"in_batch,omitempty"`
	BatchTotal   int  `json:"batch_total,omitempty"`
	BatchDone    int  `json:"batch_done,omitempty"`
	BatchOK      int  `json:"batch_ok,omitempty"`
	BatchFailed  int  `json:"batch_failed,omitempty"`
	BatchPending int  `json:"batch_pending,omitempty"`
	// UpdatedAt 最后更新时间
	UpdatedAt time.Time `json:"updated_at"`
}

// checkpointPath 断点文件路径
func checkpointPath() string {
	return filepath.Join(naccount.ConfigDir(), "import_state.json")
}

// saveCheckpoint 落盘
func saveCheckpoint(cp importCheckpoint) {
	// 断点可能由批量中的某一栋写入：同时记下当时批次的快照，
	// 让下次启动不再把这一栋误显示成完整的单栋“上次任务”。
	if running, total, done, ok, failed, pending := batchSnapshot(); running && total > 0 {
		cp.InBatch = true
		cp.BatchTotal, cp.BatchDone, cp.BatchOK = total, done, ok
		cp.BatchFailed, cp.BatchPending = failed, pending
	}
	cp.UpdatedAt = time.Now()
	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(naccount.ConfigDir(), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(checkpointPath(), raw, 0o600)
}

// loadCheckpoint 读取断点（不存在返回 nil）
func loadCheckpoint() *importCheckpoint {
	raw, err := os.ReadFile(checkpointPath())
	if err != nil {
		return nil
	}
	var cp importCheckpoint
	if json.Unmarshal(raw, &cp) != nil {
		return nil
	}
	return &cp
}

// clearCheckpoint 导入完成后删掉
func clearCheckpoint() {
	_ = os.Remove(checkpointPath())
}

// matches 断点是否属于这次导入
func (cp *importCheckpoint) matches(file string, origin, size [3]int) bool {
	// 相对路径原样比较，不做绝对路径解析（Linux/Termux/Windows 可迁移）
	return cp.File == filepath.Clean(file) && cp.Origin == origin && cp.Size == size
}

// blockKey 任务所属的 32x32 区块键（按世界坐标对齐）
func blockKey(j building.Job) string {
	x := j.WX0 / blockSize * blockSize
	z := j.WZ0 / blockSize * blockSize
	return fmt.Sprintf("%d,%d", x, z)
}

// runJobsWithResume 执行任务列表
//
// 断线时的策略（按用户要求）：
//  1. 立刻停止导入
//  2. 保存进度 -- 只记到「上一个完整 32x32 区块」
//  3. 冷却 60 秒再重连
//  4. 重连失败 -> 用保存的账号密码登录（仅邮箱账号）
//  5. 还失败 -> 回到最初的登录引导
func (a *App) runJobsWithResume(v *building.Volume, jobs []building.Job, origin, size [3]int,
	tile int, cp *importCheckpoint, prog progressHook) error {

	cp.File = filepath.Clean(cp.File)
	cp.Origin = origin
	cp.Size = size
	cp.Tile = tile
	cp.Total = len(jobs)

	// 每个 32x32 区块包含多少个任务，以及已经完成了多少个
	totalOf := make(map[string]int, 64)
	for _, j := range jobs {
		totalOf[blockKey(j)]++
	}
	doneOf := make(map[string]int, len(totalOf))
	doneBlocks := make(map[string]bool, len(cp.Done32))
	for _, k := range cp.Done32 {
		doneBlocks[k] = true
		doneOf[k] = totalOf[k] // 标记为整块完成
	}
	if len(doneBlocks) > 0 {
		a.info("  (restart) 断点续传：已有 %d 个 32x32 区块导完，跳过它们\n", len(doneBlocks))
	}

	deadAt := time.Time{}
	if v := os.Getenv("NC_FORCE_DEAD_AFTER"); v != "" {
		if sec, err := strconv.Atoi(v); err == nil && sec > 0 {
			deadAt = time.Now().Add(time.Duration(sec) * time.Second)
			fmt.Printf("  [测试] %d 秒后强制断线\n", sec)
		}
	}

	lastReconnect := time.Now()

	// handleBreak 断线后的统一处理：停 -> 存 -> 冷却 -> 重连
	handleBreak := func(i int, why string) error {
		a.info("\n  %s，已停止导入\n", why)
		cp.Job = i
		saveCheckpoint(*cp)
		a.info("  进度已保存（已完整导完 %d 个 32x32 区块）\n", len(cp.Done32))
		countdownSleep(reconnectCooldown)
		if rerr := a.reconnect(); rerr != nil {
			a.info("  重连失败：%v\n", rerr)
			return rerr
		}
		a.info("  已重连，继续补导\n")
		lastReconnect = time.Now()
		return nil
	}

	for i := 0; i < len(jobs); i++ {
		// 每处理一个任务前查一次：用户按了 stop 就保存进度退出
		if importCancelled() {
			cp.Job = i
			saveCheckpoint(*cp)
			a.info("\n  已按 stop 中止；进度已保存（第 %d/%d 个任务）\n", i, len(jobs))
			return errCancelled
		}
		key := blockKey(jobs[i])
		// 这个 32x32 区块已经整块导完，跳过
		if doneBlocks[key] {
			continue
		}

		// 定时重连：连续导入满 4 小时主动换一条连接
		if time.Since(lastReconnect) >= importReconnectEvery {
			fmt.Printf("\n  已连续导入 %v，冷却 %v 后主动重连\n",
				importReconnectEvery, importReconnectCooldown)
			countdownSleep(importReconnectCooldown)
			if rerr := a.reconnect(); rerr != nil {
				fmt.Printf("  定时重连失败：%v（继续用旧连接）\n", rerr)
			} else {
				fmt.Println("  定时重连完成，继续导入")
			}
			lastReconnect = time.Now()
		}

		if !deadAt.IsZero() && time.Now().After(deadAt) {
			deadAt = time.Time{}
			fmt.Println("  [测试] 现在把连接标记为断开")
			a.conn.MarkDead()
		}

		// 断线检测：连接死掉或 30 秒没收到包
		if a.conn == nil || a.conn.Dead() || a.conn.IdleFor() > 30*time.Second {
			if a.conn == nil {
				cp.Job = i
				saveCheckpoint(*cp)
				return fmt.Errorf("连接已丢失且无法恢复，需要重新登录（已完成 %d 个区块）", len(cp.Done32))
			}
			if err := handleBreak(i, fmt.Sprintf("连接已断（dead=%v 静默 %v）",
				a.conn.Dead(), a.idleText())); err != nil {
				return err
			}
		}

		if err := a.runOneJob(v, jobs[i]); err != nil {
			// 用户按了 stop：这不是故障，不该走断线重连那套
			// （原来会当成普通错误 -> handleBreak -> 冷却 60 秒 -> 重连，
			//  表现就是「stop 之后卡在冷却里，任务还在跑」）
			if isCancelled(err) {
				cp.Job = i
				saveCheckpoint(*cp)
				a.info("\n  已按 stop 中止；进度已保存（第 %d/%d 个任务）\n", i, len(jobs))
				return errCancelled
			}
			if ferr := handleBreak(i, fmt.Sprintf("导入中断：%v", err)); ferr != nil {
				return ferr
			}
			i-- // 重试当前任务
			continue
		}

		// 任务完成：区块记账
		doneOf[key]++
		if doneOf[key] >= totalOf[key] && !doneBlocks[key] {
			doneBlocks[key] = true
			cp.Done32 = append(cp.Done32, key)
			// 整块完成才落盘 -- 保证断点永远停在完整区块边界
			cp.Job = i + 1
			saveCheckpoint(*cp)
		}
		if prog != nil {
			prog(jobs[i])
		}
	}
	return nil
}

// countdownSleep 带倒计时的等待（每 10 秒提示一次）
func countdownSleep(d time.Duration) {
	if d <= 0 {
		return
	}
	left := d
	for left > 0 {
		step := 10 * time.Second
		if left < step {
			step = left
		}
		fmt.Printf("  冷却中... 还剩 %v\n", left.Round(time.Second))
		time.Sleep(step)
		left -= step
	}
}

// progressHook 每完成一个任务回调一次
type progressHook func(building.Job)

// runOneJob 执行单个任务
//
// 常加载区块按「一个任务一个」来：先建、导完立刻删。
func (a *App) runOneJob(v *building.Volume, j building.Job) error {
	opt := a.importOptions()
	mover := &connMover{conn: a.conn}
	sender := &connSender{conn: a.conn}

	if !opt.DryRun && a.tickingPerJob {
		if err := a.addTickingAreaForJob(j); err == nil {
			defer a.removeTickingAreaForJob(j)
		}
	}

	st, err := importer.Run(a.ctx(), v, []building.Job{j}, mover, sender, opt, nil)
	if os.Getenv("NC_LOG_JOB") != "" {
		fmt.Fprintf(os.Stderr, "[job %d] 世界(%d,%d,%d) 计划 %d 块 -> 命令 %d 条 / 覆盖 %d 块 / 传送 %d 次\n",
			j.Index, j.WX0, j.WY0, j.WZ0, j.Blocks, st.Commands, st.Cells, st.Teleports)
	}
	return err
}

// tickingAreaName 这个任务用的常加载区域名字
func tickingAreaName(j building.Job) string {
	return fmt.Sprintf("ncj%d_%d_%d", j.WX0, j.WY0, j.WZ0)
}

// addTickingAreaForJob 只给当前任务建一个常加载区域
func (a *App) addTickingAreaForJob(j building.Job) error {
	name := tickingAreaName(j)
	cmd := fmt.Sprintf("tickingarea add %d %d %d %d %d %d %s",
		j.WX0, j.WY0, j.WZ0, j.WX1-1, j.WY1-1, j.WZ1-1, name)

	// 必须确认「建成功」再往下导。
	//
	// 原来只发命令 + 睡 120ms，不看回执，于是「发了」被当成「建好了」。
	// 实测后果：56 个任务里有 12 个的常加载没真正建起来（租赁服对
	// tickingarea 数量有限制），这些任务的区块不加载 -> fill/setblock
	// 全部落空，而日志只显示「建 44 个」，看不出少了 12 个。
	// 这就是 load 缺 27% 方块的真正原因。
	//
	// 现在的做法：等回执确认；失败就先 remove_all 清干净再重试一次。
	msg, ok, hasResult, _ := a.conn.SendCommandResult(cmd, 1500*time.Millisecond)
	if hasResult && ok {
		a.tickingAdded++
		// 回执到就说明建好了，不再额外 sleep。
		// 原来固定睡 120ms，几千个任务累起来就是几分钟。
		return nil
	}

	// 先清掉同名残留（上一个任务删失败会占名额）。
	// 按名字删而不是 remove_all：服里可能有别人建的常加载区，别一起清了。
	_ = a.conn.SendCommand("tickingarea remove " + name)
	time.Sleep(300 * time.Millisecond)
	msg2, ok2, hasResult2, _ := a.conn.SendCommandResult(cmd, 1500*time.Millisecond)
	if hasResult2 && ok2 {
		a.tickingAdded++
		return nil
	}

	a.info("  任务 #%d 的常加载区域建不起来（%s / %s），这块可能丢方块\n",
		j.Index, strings.TrimSpace(msg), strings.TrimSpace(msg2))
	return fmt.Errorf("tickingarea add 失败：%s", strings.TrimSpace(msg2))
}

// removeTickingAreaForJob 导完立刻删掉，把名额还回去
func (a *App) removeTickingAreaForJob(j building.Job) {
	// 不等回执、不 sleep：remove 失败的最坏后果是留了个空区域，
	// 下一个 add 用同名会覆盖；而每条 80ms 在几千个任务上就是几分钟。
	_ = a.conn.SendCommand("tickingarea remove " + tickingAreaName(j))
	a.tickingRemoved++
}

// tileProgressPath 分段导入的片进度文件
func tileProgressPath() string {
	return filepath.Join(naccount.ConfigDir(), "import_tiles.json")
}

// advanceTileProgress 只前进不后退的片进度写入。
//
// 为什么需要：自检补导（repair）会以 pendingTiles 只重导个别片，
// 那些片的序号可能很小；如果直接 saveTileProgress(key, ti+1)，
// 会把"已经导完 1848 片"的计数改回几十片。以后续导就得从头再跑。
func advanceTileProgress(file string, done int) {
	if done <= loadTileProgress(file) {
		return
	}
	saveTileProgress(file, done)
	// 同步更新 importCheckpoint 里的片号。
	//
	// 片计数器（import_tiles.json）和断点（import_checkpoint.json）是两份文件：
	// 前者给 load 自己用来跳过已完成的片，后者给 startup/reload 用。
	// 以前只写前者，于是「导到一半被关掉 -> 重开」时 startup 读到的
	// checkpoint 还停在很靠前的位置（或者根本没有），续导自然接不上。
	if cp := loadCheckpoint(); cp != nil && filepath.Clean(cp.File) == filepath.Clean(file) {
		cp.Tile = done + 1
		if cp.Algo == "" {
			cp.Algo = "load"
		}
		saveCheckpoint(*cp)
	}
}

// loadTileProgress 已完成的片数（同一文件才算）
func loadTileProgress(file string) int {
	raw, err := os.ReadFile(tileProgressPath())
	if err != nil {
		return 0
	}
	var m map[string]int
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	return m[file]
}

// saveTileProgress 记录已完成到第几片
func saveTileProgress(file string, done int) {
	m := map[string]int{}
	if raw, err := os.ReadFile(tileProgressPath()); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	if m == nil {
		m = map[string]int{}
	}
	m[file] = done
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(naccount.ConfigDir(), 0o700)
	_ = os.WriteFile(tileProgressPath(), raw, 0o600)
}

// clearTileProgress 整份导完后清掉
func clearTileProgress(file string) {
	m := map[string]int{}
	if raw, err := os.ReadFile(tileProgressPath()); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	if m == nil {
		return
	}
	delete(m, file)
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(tileProgressPath(), raw, 0o600)
}

// cmdReload1 续导上一份任务：从磁盘断点读回文件与落点，接着导，不重头来。
//
//	reload1        （无参数）读断点续导
//	续导           中文别名
//
// 被踢是常态，所以自带「重连 + 重试」：每轮先自动重连再接着跑 runLoad，
// runLoad 内部会按 import_tiles.json / checkpoint 跳过已完成的片和区块。
func (a *App) cmdReload1(args []string) error {
	if len(args) > 0 {
		// reload1 只认一个可选参数：本次续导的速度（块/秒）
		if f, err := strconv.ParseFloat(strings.TrimSpace(args[0]), 64); err == nil && f > 0 {
			a.rateOverride = f
			fmt.Printf("  本次续导速度：%.0f 块/秒（来自命令参数）\n", f)
		} else {
			fmt.Println("  （reload1 只接受一个可选的数字：导入速度，比如 reload1 12000）")
		}
	}
	cp := loadCheckpoint()
	if ok, why := checkpointUsable(cp, a.serverCode); !ok {
		return fmt.Errorf("不能续导：%s（换服/换任务请用 load 重新起一份）", why)
	} else if why != "" {
		fmt.Printf("  %s\n", why)
	}
	if _, err := os.Stat(cp.File); err != nil {
		return fmt.Errorf("断点里记的文件不在了：%s", cp.File)
	}
	// 公开入口统一为标准导入；旧断点里的 algo 仅作为兼容标识读取
	// 速度：命令行给了就用命令行的；没给则按服务器延迟自适应。
	// 断点里存的 rate 是旧版本写死的 18000，不能再继承 -- 否则 reload1 会绕过
	// 自适应、继续按固定速率猛灌，然后被服务端掐断（实测每轮只能推进十来片）。
	// 断点里记的 rate 视为「服务端上次能接受的上限」，只用来给自适应封顶
	if cp.Rate > 0 {
		a.learnedCap = cp.Rate
		fmt.Printf("  服务端上限（来自断点）：%.0f 块/秒\n", cp.Rate)
	}
	// 旧 load 算法已删除：无论断点里写的是 load、空值还是 load1，
	// reload1/补导都统一使用标准导入实现（内部沿用 cmdLoad1 名称）。
	algo := "load1"

	// 切片源（大 .schematic 走流式：解压到临时文件后按片读，内存不随文件增长）
	src, err := building.OpenTileSource(cp.File)
	if err != nil {
		return fmt.Errorf("解析失败：%w", err)
	}
	if c, ok := src.(interface{ Close() error }); ok {
		defer c.Close()
	}
	w, _, l := src.Size()

	key := tileKeyFor(algo, cp.File, cp.Origin)
	total := tileTotalFor(algo, w, l)

	// -- 维度 1：片计数器 --
	counter := loadTileProgress(key)
	// -- 维度 2：断点里记的片号（1 开始）--
	cpDone := 0
	if cp.Tile > 0 {
		cpDone = cp.Tile - 1
	}
	// -- 维度 3：机器人进服坐标落在哪一片 --
	botDone, botAt := -1, ""
	if a.conn != nil {
		x, y, z := (&connMover{conn: a.conn}).Position()
		if idx := tileIndexAt(algo, w, l, cp.Origin, int(x), int(z)); idx >= 0 {
			botDone = idx
			botAt = fmt.Sprintf("%.0f %.0f %.0f -> 第 %d 片", x, y, z, idx+1)
		}
	}

	// 多重判定：取三者里最保守的（宁可重导一片，不跳过没导的）
	// 但切法变了（片数不同）时，旧片号指向的已不是同一块区域，必须作废。
	if cp.Tiles > 0 && cp.Tiles != total {
		fmt.Printf("  切法变了：断点记的是 %d 片，现在是 %d 片 -> 旧片号作废，按机器人位置重新判定\n", cp.Tiles, total)
		counter, cpDone = 0, 0
	}
	start, botClamped := mergeResumeStart(counter, cpDone, botDone, total)
	if botClamped {
		fmt.Printf("    机器人位置比进度落后太多（第 %d 片），超出回退上限 %d 片 -> 忽略这一维\n",
			botDone+1, botMaxBackfill())
	}

	fmt.Printf("  (restart) 续导 %s（标准导入）\n", baseName(cp.File))
	fmt.Printf("    落点 %v   共 %d 片\n", cp.Origin, total)
	fmt.Printf("    (1) 片计数器      %d/%d 片\n", counter, total)
	fmt.Printf("    (2) 断点片号      %d/%d 片\n", cpDone, total)
	if botDone >= 0 {
		fmt.Printf("    (3) 机器人位置    %s\n", botAt)
	} else {
		fmt.Printf("    (3) 机器人位置    取不到（或不在建筑范围内），略过这一维\n")
	}
	// 断线重进服后倒推几片重导，防止"片号说导完了、实际有块没落"。
	start, back := applyBackoff(start)
	if back > 0 {
		fmt.Printf("    (4) 倒推防丢：回退 %d 片，从第 %d 片重导\n", back, start+1)
	}

	fmt.Printf("    => 判定从第 %d 片继续（%d 片已完成）\n", start+1, start)

	// 只更新断点里的片号；**不要**把倒推后的 start 写回片计数器 ——
	// 机器人位置可能被出生点/传送带偏，一旦据此把计数器改小，
	// 真实进度就被永久改掉了（下次只能重导那几十片）。
	// 从哪片开始通过 startOverride 传给 runLoad1。
	cp.Tile = start + 1
	cp.Algo = algo
	cp.Tiles = total
	saveCheckpoint(*cp)

	for attempt := 1; attempt <= 10; attempt++ {
		if importCancelled() {
			a.resumePending.Store(false)
			return errCancelled
		}
		// 每次重试都按「最新片进度」重算起点：
		// 上一轮已经导完的片不能在下一次重试里又从头导一遍
		// （倒推 start 只在第一次 attempt 用，之后交给实时进度）。
		startAttempt := start
		if attempt > 1 {
			if next := loadCheckpoint(); next != nil {
				cp = next
			}
			cpDone2 := 0
			if cp.Tile > 0 {
				cpDone2 = cp.Tile - 1
			}
			s2, _ := mergeResumeStart(loadTileProgress(key), cpDone2, -1, total)
			s2, _ = applyBackoff(s2)
			startAttempt = s2
		}
		// 第一轮也要检查连接：拿着一条已经断掉的会话去跑 load1，
		// 第一条命令就报"连接已断开"，进度条只会停在基准百分比上。
		if attempt > 1 || a.conn == nil || a.conn.Dead() {
			fmt.Printf("  ... 续导第 %d 次尝试：先自动重连\n", attempt)
			if err := a.reconnect(); err != nil {
				fmt.Printf("  重连没成：%v（%v 后再试）\n", err, reconnectCooldown)
				if sleepCancelable(reconnectCooldown) {
					a.resumePending.Store(false)
					return errCancelled
				}
				continue
			}
		}
		runErr := a.runLoad1From(cp.File, cp.Origin, true, startAttempt, src)
		if runErr == nil {
			clearCheckpoint()
			clearTileProgress(key)
			a.resumePending.Store(false)
			fmt.Println("  续导完成")
			return nil
		}
		if !fatalImportError(runErr) {
			return runErr
		}
		a.resumePending.Store(true) // 连接层打断：登记，等看门狗重连后自动续导
		fmt.Printf("  中途被打断：%v\n", runErr)
		if next := loadCheckpoint(); next != nil {
			cp = next
		}
	}
	return fmt.Errorf("续导重试次数用完；断点还在，再发一次 reload1 接着导")
}

// shouldAutoResume 看门狗重连后是否要自动续导。
//
//	触发条件：(1) 导入确实是被异常断开打断的（pending=true）
//	          (2) 手上有断点，且断点属于当前这个服
//	单纯残留一份没导完的断点、或者导到一半用户自己停掉，都不会触发。
func shouldAutoResume(pending bool, cp *importCheckpoint, curServer string) bool {
	if !pending {
		return false
	}
	ok, _ := checkpointUsable(cp, curServer)
	return ok
}

// checkpointUsable 判断这份断点能不能在当前会话上续导。
//
//	没有断点          -> 说明手上没有导入任务，不能 reload1
//	断点记了别的服     -> 拒绝，避免把 A 服的进度套到 B 服
//	断点没记服务器     -> 允许，但提示一句（老版本写的断点）
func checkpointUsable(cp *importCheckpoint, curServer string) (bool, string) {
	if cp == nil || cp.File == "" {
		return false, "当前没有导入任务在身（断点是空的，先 load 起一份）"
	}
	if cp.Server == "" {
		return true, "断点里没记服务器，按当前服处理"
	}
	if curServer == "" {
		return true, "当前服务器未知，跳过校验"
	}
	if cp.Server != curServer {
		return false, fmt.Sprintf("断点属于租赁服 %s，当前连的是 %s", cp.Server, curServer)
	}
	return true, ""
}

// inheritRate 续导时的速度来源：命令行优先，其次断点里记的。
// 返回 (速度, 是否继承自断点)。
func inheritRate(current float64, cp *importCheckpoint) (float64, bool) {
	if current > 0 || cp == nil || cp.Rate <= 0 {
		return current, false
	}
	return cp.Rate, true
}

// applyBackoff 把续导起点往回退若干片（防丢块），返回新起点和实际回退片数。
// 默认回退 3 片；NC_RELOAD_BACKOFF_TILES 可调（0 = 不回退）。只回退、不前进。
func applyBackoff(start int) (int, int) {
	back := 3
	if v := os.Getenv("NC_RELOAD_BACKOFF_TILES"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 0 {
			back = n
		}
	}
	if back > start {
		back = start
	}
	if back < 0 {
		back = 0
	}
	return start - back, back
}

// tileKeyFor 片进度的键。
//
// 必须把**落点**算进去：同一份蓝图导到不同坐标是完全独立的两份任务，
// 只按文件路径记账的话，换个落点再导会读到别人的片数，表现就是
// "新建筑一开局就从第 12 片开始"。
func tileKeyFor(algo, file string, origin [3]int) string {
	o := fmt.Sprintf("%d,%d,%d", origin[0], origin[1], origin[2])
	if algo == "load" {
		return fmt.Sprintf("%s|%s", file, o)
	}
	return fmt.Sprintf("%s|%s|%d|%s", file, algo, load1Tile, o)
}

// tileTotalFor 按算法算片数
func tileTotalFor(algo string, w, l int) int {
	if algo == "load" {
		nx := (w + tileW - 1) / tileW
		nz := (l + tileL - 1) / tileL
		return nx * nz
	}
	return len(building.MidSplitRects(w, l, load1Tile))
}

// tileIndexAt 世界坐标落在第几片（0 开始，-1 表示不在建筑范围内）
func tileIndexAt(algo string, w, l int, origin [3]int, x, z int) int {
	lx, lz := x-origin[0], z-origin[2]
	if lx < 0 || lz < 0 || lx >= w || lz >= l {
		return -1
	}
	if algo == "load" {
		// 和 load1 保持同一种顺序：X 外层、Z 内层
		return (lx/tileW)*((l+tileL-1)/tileL) + (lz / tileL)
	}
	for i, r := range building.MidSplitRects(w, l, load1Tile) {
		if lx >= r.X0 && lx < r.X1 && lz >= r.Z0 && lz < r.Z1 {
			return i
		}
	}
	return -1
}

// botMaxBackfill 允许「按机器人位置回退」的最大片数。
//
// 为什么需要上限：机器人位置只是辅助判据。重连后它可能正站在出生点、
// 或上一轮被 tp 到别的片，若它在建筑范围内但离真实进度很远，
// 无上限回退会让续导从很靠前的位置重来（大建筑可能白跑几十分钟）。
// 默认最多回退 16 片，NC_RELOAD_BOT_MAX_BACK 可调（0 表示不启用该维度）。
func botMaxBackfill() int {
	const def = 16
	v := os.Getenv("NC_RELOAD_BOT_MAX_BACK")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}

// mergeResumeStart 合并三个进度维度，返回最终起始片（0 开始）以及
// 「机器人维度是否因为回退过大被忽略」。
//
//   - counter / cpDone 取较小值（保守）
//   - 机器人在其之前时再取更小值，但回退幅度不超过 botMaxBackfill 片
//   - 结果夹在 [0, total]
func mergeResumeStart(counter, cpDone, botDone, total int) (start int, botClamped bool) {
	start = counter
	if cpDone < start {
		start = cpDone
	}
	if botDone >= 0 && botDone < start {
		maxBack := botMaxBackfill()
		if start-botDone > maxBack {
			botClamped = true
		} else {
			start = botDone
		}
	}
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	return start, botClamped
}
