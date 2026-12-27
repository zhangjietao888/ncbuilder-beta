package main

// 标准导入实现（`load` 命令；load1 仅保留为内部实现名、环境变量前缀和旧断点兼容键）。
//
//	load <文件> [set] <x> <y> <z> [速度] [--prefill=on|off]
//
// 统一的导入流程（旧 load / load1 两套公开入口已合并，只保留 load）：
//  1. 切块用中线切（XZ 对半切到 ≤64），Y 一刀不切，整列一次构建；
//  2. 每片按方块种类分组：同种方块压成一串 fill 连续发包，
//     不同种类之间并发下发（NC_LOAD1_WORKERS 控制并发数，默认 8）；
//  3. 优先级：普通方块先、依附型方块后；同阶段内按该种类在片内的最低 Y
//     从下往上。
//
// 断点：按片记在 import_tiles.json 里，键是「绝对路径|load1」，这是兼容历史
// 存档的内部格式，不代表还有 load1 公开命令。重发 load 是新任务；续导用 reload1。

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nc/internal/building"
	"nc/internal/naccount"
)

// load1Tile 片的水平边长。
//
// 默认 64。实测大建筑（16 片）导入后一个方块都没落地，1 片的小建筑能成，
// 所以这里改成可配，方便把大建筑压成 1 片来定位问题。
// NC_LOAD1_TILE=256 就只切 1 片。
var load1Tile = func() int {
	if v := os.Getenv("NC_LOAD1_TILE"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 16 {
			return n
		}
	}
	return 64
}()

// parseLoadTail 从命令行末尾解析 [set] <x> <y> <z> [速度]。
//
//	load a.schem 764345 -60 -872435            -> 坐标，速度走默认
//	load a.schem 764345 -60 -872435 12000      -> 坐标 + 本次导入速度（块/秒）
//	load a.schem set 764345 -60 -872435 12000  -> 同上，set 可省
//
// 速度是"坐标后面再空一格的那个数字"，用同一个空格分隔即可。
func parseLoadTail(args []string) (rest []string, origin [3]int, speed float64, hasOrigin bool) {
	num := func(i int) (float64, bool) {
		if i < 0 || i >= len(args) {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(args[i]), 64)
		return v, err == nil
	}
	isIntLike := func(f float64) bool { return f == float64(int64(f)) }
	n := len(args)
	// 先按「坐标 + 速度」四个数试
	if n >= 4 {
		sp, ok1 := num(n - 1)
		z, ok2 := num(n - 2)
		y, ok3 := num(n - 3)
		x, ok4 := num(n - 4)
		if ok1 && ok2 && ok3 && ok4 && sp > 0 && isIntLike(x) && isIntLike(y) && isIntLike(z) {
			return args[:n-4], [3]int{int(x), int(y), int(z)}, sp, true
		}
	}
	// 再按「只有坐标」三个数试
	if n >= 3 {
		z, ok1 := num(n - 1)
		y, ok2 := num(n - 2)
		x, ok3 := num(n - 3)
		if ok1 && ok2 && ok3 && isIntLike(x) && isIntLike(y) && isIntLike(z) {
			return args[:n-3], [3]int{int(x), int(y), int(z)}, 0, true
		}
	}
	return args, [3]int{}, 0, false
}

// loadInlineOptions 是与 load 命令写在同一行的显式选项。
//
// 预清空默认开启（保持旧行为）。不需要任何交互式追问，用户可在命令任意位置写：
//
//	--no-prefill / --prefill=off  跳过整片 stone→air 预清空
//	--prefill / --prefill=on      显式开启（默认值）
type loadInlineOptions struct {
	prefill         bool
	prefillExplicit bool
}

func parseLoadInlineOptions(args []string) ([]string, loadInlineOptions, error) {
	opt := loadInlineOptions{prefill: true}
	clean := make([]string, 0, len(args))
	for _, arg := range args {
		low := strings.ToLower(strings.TrimSpace(arg))
		switch low {
		case "--no-prefill", "--prefill=off", "--prefill=0", "--prefill=false", "--prefill=no":
			opt.prefill, opt.prefillExplicit = false, true
		case "--prefill", "--prefill=on", "--prefill=1", "--prefill=true", "--prefill=yes":
			opt.prefill, opt.prefillExplicit = true, true
		default:
			if strings.HasPrefix(low, "--prefill=") {
				return nil, opt, fmt.Errorf("无效预清空选项 %q：用 --prefill=on 或 --prefill=off", arg)
			}
			clean = append(clean, arg)
		}
	}
	return clean, opt, nil
}

// cmdLoad1 解析参数后交给 runLoad1
func (a *App) cmdLoad1(args []string) error {
	return a.cmdLoad1Policy(args, importRetrySingle)
}

type importRetryMode int

const (
	importRetrySingle importRetryMode = iota // 单栋 load：最多10次尝试
	importRetrySkip                          // 批量默认：本栋掉线/异常计数后跳过，下一栋重新等待连接
)

// cmdLoad1Policy 是单栋/批量共用的导入入口。批量默认使用 importRetrySkip：
// 任一本栋掉线、发送失败或解析/状态异常，立即返回给批量调度器记异常并跳过；
// 调度器在下一栋开始前等待/执行重连，不会在同一条坏连接上连续跳过后面所有栋。
func (a *App) cmdLoad1Policy(args []string, mode importRetryMode) error {
	if len(args) < 1 {
		return fmt.Errorf("用法：load <文件> [set] <x> <y> <z> [速度] [--prefill=on|off]")
	}
	var opt loadInlineOptions
	var err error
	args, opt, err = parseLoadInlineOptions(args)
	if err != nil {
		return err
	}
	a.prefillOff = !opt.prefill
	args, origin, speed, _ := parseLoadTail(args)
	if len(args) > 1 && strings.EqualFold(args[len(args)-1], "set") {
		args = args[:len(args)-1]
	}
	path := strings.Join(args, " ")
	if path == "" {
		return fmt.Errorf("没有文件名")
	}
	if speed > 0 {
		a.rateOverride = speed
		load1Info("  本次导入速度：%.0f 块/秒（来自命令参数）\n", speed)
	} else {
		a.rateOverride = 0
	}
	if a.prefillOff {
		load1Info("  预清空：关闭（--no-prefill / --prefill=off）\n")
	} else {
		load1Info("  预清空：开启（stone → air replace stone）\n")
	}
	// 被踢是常态：这里自动重连再接着导，runLoad1 会按片进度续跑
	a.resumePending.Store(false) // 这是新任务，清掉旧的"待自动续导"状态
	var lastErr error
	for attempt := 1; ; attempt++ {
		if importCancelled() {
			a.resumePending.Store(false)
			a.info("\n  已按 stop 中止\n")
			return errCancelled
		}
		if attempt > 1 {
			// 退避：第 2 次 60s、第 3 次 120s、第 4 次 180s...封顶 300s。
			// 频繁重连会让服务端把配额越收越紧（实测连发三次后单次可发量从 123 万降到 13 万），
			// 所以宁可慢一点，也要让每次连接活得久。
			backoff := reconnectCooldown * time.Duration(attempt-1)
			if backoff > 5*time.Minute {
				backoff = 5 * time.Minute
			}
			load1Info("  ... 导入第 %d 次尝试：先等 %v 再重连\n", attempt, backoff)
			if sleepCancelable(backoff) {
				a.resumePending.Store(false)
				a.info("\n  已按 stop 中止（等待重连时被取消）\n")
				return errCancelled
			}
			if rerr := a.reconnect(); rerr != nil {
				lastErr = rerr
				load1Info("  重连没成：%v\n", rerr)
				if importCancelled() {
					a.resumePending.Store(false)
					a.info("\n  已按 stop 中止\n")
					return errCancelled
				}
				continue
			}
		}
		// 第 2 次起必须带 resume=true：否则每次重连都从第 1 片重来，永远导不完
		err := a.runLoad1(path, origin, attempt > 1)
		if err == nil {
			a.resumePending.Store(false)
			return nil
		}
		// 用户按了 stop：不是故障，直接结束，别走「重连 + 退避重试」。
		// 否则 stop 之后会按 60s/120s/... 重试 10 次（累计 40 分钟），
		// 表现就是「stop 没反应、任务一直占着」。
		if isCancelled(err) {
			a.resumePending.Store(false)
			a.info("\n  已按 stop 中止\n")
			return errCancelled
		}
		// 只有「认证类」错误才直接放弃；连接被踢 / 写入失败属于导入常态，
		// 继续走重连 + 断点续导（原来这里是反的：非致命错误直接 return，长导入一被踢就整份作废）。
		if fatalImportError(err) {
			return err
		}
		lastErr = err
		devLogf("IMPORT_RETRY", "task=%q attempt=%d err=%v", path, attempt, err)
		a.noteImportKick()
		a.resumePending.Store(true) // 连接层打断：登记，重连后可自动续导
		if mode == importRetrySkip {
			a.resumePending.Store(false)
			devLogf("BATCH_SKIP", "job=%q attempt=%d err=%v", path, attempt, err)
			fmt.Printf("  [批量] 本栋已跳过，准备重连后继续下一栋：%v\n", err)
			return fmt.Errorf("当前建筑异常/掉线，已跳过: %w", err)
		}
		load1Info("  导入中途被打断：%v\n", err)
		if attempt >= 10 {
			break
		}
	}
	return fmt.Errorf("load 重试次数用完（断点还在，重发 load 会接着导）：%v", lastErr)
}

// runLoad1 标准导入主流程：中线切 -> 逐片按种类并发下发 -> 方块实体 NBT 补写
func (a *App) runLoad1(path string, origin [3]int, resume bool) error {
	return a.runLoad1From(path, origin, resume, -1, nil)
}

// runLoad1From 同 runLoad1，但允许指定续导起始片（-1 表示按断点/计数器算），
// 以及复用已经解析好的建筑源（避免 reload1 把同一个大文件解析两遍）。
//
// 为什么不直接改片计数器：机器人位置只是辅助判据，据此回退后不应该
// 把真实进度永久改小；起始片作为参数传入即可。
func load1Verbose() bool { return os.Getenv("NC_LOAD1_VERBOSE") != "" }

func load1Info(format string, args ...any) {
	if load1Verbose() {
		fmt.Printf(format, args...)
	}
}

// prefillLoad1Tile fills the tile bounding box with stone, then replaces that
// stone with air, in bounded batches before actual placement starts.
func prefillLoad1Tile(a *App, lim *blockLimiter, x0, y0, z0, x1, y1, z1 int) {
	if y0 < -64 {
		y0 = -64
	}
	if y1 > 319 {
		y1 = 319
	}
	for xx := x0; xx <= x1; xx += 16 {
		xe := xx + 15
		if xe > x1 {
			xe = x1
		}
		for zz := z0; zz <= z1; zz += 16 {
			ze := zz + 15
			if ze > z1 {
				ze = z1
			}
			for yy := y0; yy <= y1; yy += 20 {
				ye := yy + 19
				if ye > y1 {
					ye = y1
				}
				lim.waitCmd()
				_ = a.conn.SendCommand(fmt.Sprintf("fill %d %d %d %d %d %d stone", xx, yy, zz, xe, ye, ze))
			}
		}
	}
	for xx := x0; xx <= x1; xx += 16 {
		xe := xx + 15
		if xe > x1 {
			xe = x1
		}
		for zz := z0; zz <= z1; zz += 16 {
			ze := zz + 15
			if ze > z1 {
				ze = z1
			}
			for yy := y0; yy <= y1; yy += 20 {
				ye := yy + 19
				if ye > y1 {
					ye = y1
				}
				lim.waitCmd()
				_ = a.conn.SendCommand(fmt.Sprintf("fill %d %d %d %d %d %d air replace stone", xx, yy, zz, xe, ye, ze))
			}
		}
	}
	// command ordering is FIFO on the same connection; give the server a short
	// window to finish the final clear before placement commands arrive.
	time.Sleep(120 * time.Millisecond)
}

func (a *App) runLoad1From(path string, origin [3]int, resume bool, startOverride int, preSrc building.TileSource) error {
	if a.conn == nil || a.conn.Dead() {
		load1Log("启动失败：连接不可用")
		return fmt.Errorf("连接已断开（当前没有可用会话），先重连再续导")
	}
	prevQuiet := a.quiet
	a.quiet = true
	defer func() { a.quiet = prevQuiet }()

	a.busy.Store(true)
	defer a.busy.Store(false)
	if importCancelled() {
		return errCancelled
	}
	if resume {
		if cp := loadCheckpoint(); cp != nil {
			// 续导沿用该断点原来的预清空选择；旧断点没有字段时为 false，仍按旧行为预清空。
			a.prefillOff = cp.PrefillOff
		}
	}

	// 每 30 秒清理一次掉落物。
	//
	// 大量 fill 覆盖原有方块时会掉出物品实体，实体越堆越多会拖慢服务端，
	// 久了还会卡 tick。用 kill @e[type=item] 定时清掉。
	// 间隔可用 NC_KILL_ITEM_INTERVAL 覆盖（测试时给个 5s 方便验证）。
	killInterval := 30 * time.Second
	if v := os.Getenv("NC_KILL_ITEM_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			killInterval = d
		}
	}
	killCtx, killStop := context.WithCancel(context.Background())
	defer killStop()
	go func() {
		t := time.NewTicker(killInterval)
		defer t.Stop()
		for {
			select {
			case <-killCtx.Done():
				return
			case <-t.C:
				if a.conn == nil || a.conn.Dead() {
					return
				}
				if err := a.conn.SendCommand("kill @e[type=item]"); err != nil {
					load1Log("清理掉落物失败: %v", err)
					continue
				}
				load1Log("已执行 kill @e[type=item]（每 %v 一次）", killInterval)
			}
		}
	}()

	var src building.TileSource
	if preSrc != nil {
		// reload1 已经为了算片数解析过一遍，直接复用，不再解析第二次
		src = preSrc
	} else {
		var err error
		src, err = building.OpenTileSource(path)
		if err != nil {
			return fmt.Errorf("解析失败：%w", err)
		}
		// 流式源会解压到临时文件，用完必须关掉（删临时文件）
		if c, ok := src.(interface{ Close() error }); ok {
			defer c.Close()
		}
	}
	w, h, l := src.Size()
	nonAir, _ := src.Stat()
	origin = [3]int{origin[0] &^ 15, origin[1], origin[2] &^ 15}

	if importCancelled() {
		// 解析已经花了几十秒，用户在这期间按了 stop：直接结束，
		// 不去铺常加载区、也不进片循环。
		return errCancelled
	}

	// 常加载区：每片设一个，导完就删，不一次铺满整个建筑。
	//
	// 以前是开工前把整个建筑范围按 64x64 网格全铺一遍 —— 一个 200x200 的建筑
	// 就是 16 个常加载区，几百格的大地图能铺出几十上百个。服务端的常加载区
	// 数量有上限，铺多了后面加不进去，而且建/删本身要花时间。
	//
	// 现在改成跟着片走：进片时在片中心设一个，出片时删掉。
	// 同一时间只有 1 个常加载区。
	//
	// 另外：客户端拿不到「区块到底加载完没有」的信号 —— 服务端不发这种包，
	// 我们之前是靠 testforblock 试探 + 猜。所以这里不做任何探测，
	// tp 过去固定等 NC_LOAD1_TP_SETTLE_MS（默认 1 秒）就开始导。
	_ = w
	_ = l
	load1Info("  %s  源尺寸 %dx%dx%d（非空气 %d）\n", filepath.Base(path), w, h, l, nonAir)

	// 不做绝对路径解析：用户给的相对路径原样保存，
	// 这样断点/片进度在 Linux/Termux/Windows 之间可迁移。
	absPath := filepath.Clean(path)
	key := tileKeyFor("load1", absPath, origin)
	// load1 = 新任务，永远从第 1 片开始；要接着上次导用 reload1。
	// （以前这里无条件读片进度，结果"同一个文件、同一个坐标"再发一次 load1
	// 会悄悄续导上一次的进度，看起来就像没有新建任务。）
	done := 0
	if pendingTiles != nil {
		// 自检补导轮次：只补缺失的片，不能沿用整份的已完成进度。
		// 之前这里沿用 loadTileProgress（整份已完成 → done=1），循环里的
		// ti < done 把要补的片也跳过了，补导变成「0 片，0 块」，
		// 自检永远过不了。advanceTileProgress 只增不减，重跑这些片是安全的。
		done = 0
	} else if resume {
		if startOverride >= 0 {
			done = startOverride
		} else {
			done = resumeStart(true, loadTileProgress(key))
		}
	} else {
		clearTileProgress(key)
	}

	rects := building.MidSplitRects(w, l, load1Tile)
	load1Info("  中线切 -> %d 片，每片 ≤%dx%dx%d，Y 整列一次构建\n", len(rects), load1Tile, h, load1Tile)
	if pendingTiles != nil {
		load1Info("  (restart) 自检补导：只重导缺失的 %d/%d 片\n", len(pendingTiles), len(rects))
	} else if resume && done > 0 {
		load1Info("  (restart) 续导：上次已导完 %d/%d 片，从第 %d 片继续\n", done, len(rects), done+1)
	} else if !resume {
		load1Info("%s\n", "  全新导入：从第 1 片开始（要接着上次导用 reload1）")
	}
	// 速度上限：命令参数 > 环境变量 > 默认 18000 块/秒（先定下来，断点要存）
	maxRate, rateFrom := a.maxRateNow(a.rateOverride)
	lim := newBlockLimiter(maxRate)
	if maxRate > 0 {
		load1Info("  速度上限 %.0f 块/秒（来自 %s，0 = 不限）\n", maxRate, rateFrom)
		if cps := cmdPerSecNow(); cps > 0 {
			load1Info("  命令速率上限 %.0f 条/秒（防 flooding；NC_LOAD1_MAX_CPS 可调）\n", cps)
		} else {
			load1Info("%s\n", "  命令速率不限（NC_LOAD1_MAX_CPS<=0）-- 大建筑很容易被服务端判定 flooding")
		}
	}

	// 断点：记下兼容算法标识、片总数、当前片、速度与预清空选择；reload1 统一按标准导入续导
	saveCheckpoint(importCheckpoint{
		File:       absPath,
		Origin:     origin,
		Tile:       done + 1,
		Rate:       maxRate,
		Server:     a.serverCode,
		Algo:       "load1",
		Tiles:      len(rects),
		PrefillOff: a.prefillOff,
	})

	workers := 8
	if v := os.Getenv("NC_LOAD1_WORKERS"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n > 0 {
			workers = n
		}
	}
	var pace time.Duration
	if v := os.Getenv("NC_LOAD1_PACE_MS"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 0 {
			pace = time.Duration(n) * time.Millisecond
		}
	}

	var sent int64
	var mu sync.Mutex
	start := time.Now()

	// 游戏内进度（actionbar）+ 终端进度条。
	// 续导时把已完成片折算成起始量，进度条才不会从头开始。
	base := int64(0)
	if done > 0 && len(rects) > 0 {
		base = int64(float64(nonAir) * float64(done) / float64(len(rects)))
	}
	prog := newProgress(int64(nonAir), start, a.conn, a.notifyTarget, a.noNotify, a.notifyFormat, a.speed)
	prog.setDone(base)
	defer prog.stop()
	if !a.noNotify {
		load1Info("  游戏内进度 -> %s actionbar（-no-notify 可关）\n", a.notifyTarget)
	}

	// 每片开始前把机器人传送到这一片中心：区块不加载服务端会直接吞掉 fill
	mover := &connMover{conn: a.conn}
	// 传送高度：默认落在建筑顶部上方 20 格，但不超过 200。
	//
	// 原来是写死 300 —— 实测有问题：网易租赁服的世界高度到 256 左右，
	// tp 到 300 要么失败、要么落在世界外，结果那一片的区块根本没加载，
	// 后面发的 fill 全被服务端静默吞掉。表现就是「load1 报完成 N 块、
	// 导出却是 0 方块」。
	// 落在建筑顶上 8 格，但不能超过 250（世界限高 256 左右，
	// 超过会被服务端拒绝，那一片区块就不加载了，fill 全被吞）。
	tpY := origin[1] + h + 8
	if tpY > 250 {
		tpY = 250
	}
	// 万一建筑本身就顶到 250，退到建筑下沿以下 8 格，别把 bot 埋进去
	if tpY >= origin[1] && tpY < origin[1]+h {
		tpY = origin[1] - 8
		if tpY < 2 {
			tpY = origin[1] + h + 8
		}
	}
	if tpY < origin[1]+2 && tpY > origin[1] {
		tpY = origin[1] + 2
	}
	if v := os.Getenv("NC_LOAD1_TP_Y"); v != "" {
		if n, e := strconv.Atoi(v); e == nil {
			tpY = n
		}
	}
	// 等区块加载：原来 200ms 太短，tp 过去区块还没下发就开始 fill，
	// 服务端直接吞。给 1.5 秒，稳一点。
	settle := 1000 * time.Millisecond
	if v := os.Getenv("NC_LOAD1_TP_SETTLE_MS"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 0 {
			settle = time.Duration(n) * time.Millisecond
		}
	}
	// 片间间隔默认 0：上一片下完立刻去下一片。
	// 服务端如果开始丢块/积压，再设 NC_LOAD1_TILE_GAP_MS=1000 留出缓冲。
	tileGap := tileGapFromEnv()
	load1Info("  传送：每片 tp 到 (片中心, %d)，等区块加载 %v\n", tpY, settle)
	// 预取窗口：内存里最多放 10 片；当窗口内只剩 2 片时再补 10 片。
	// 建筑很大时不一次性解析全部，也不每片都现场读盘。
	regions := make([]building.Region, len(rects))
	for i, rr := range rects {
		regions[i] = building.Region{X0: rr.X0, Y0: 0, Z0: rr.Z0, W: rr.X1 - rr.X0, H: h, L: rr.Z1 - rr.Z0}
	}
	prefetch := make(map[int]*building.Volume)
	refill := func(cur int) error {
		future := 0
		for i := cur + 1; i < len(regions); i++ {
			if _, ok := prefetch[i]; ok {
				future++
			}
		}
		if future > 2 {
			return nil
		}
		added := 0
		for i := cur + 1; i < len(regions) && added < 10; i++ {
			if _, ok := prefetch[i]; ok {
				continue
			}
			v, err := src.Region(regions[i])
			if err != nil {
				return fmt.Errorf("预取第 %d 片失败：%w", i+1, err)
			}
			prefetch[i] = v
			added++
		}
		return nil
	}
	if err := refill(-1); err != nil {
		return err
	}

	for ti, r := range rects {
		// 每片开始前查一次：用户按了 stop 就保存断点退出
		if importCancelled() {
			// ti 之前的片都已完成，记 ti（第 1..ti 片）；
			// 原来记 ti-1 会让续导把上一片重导一遍。
			advanceTileProgress(key, ti)
			a.info("\n  已按 stop 中止；进度已保存（第 %d/%d 片）\n", ti, len(rects))
			return errCancelled
		}
		// 每片按最新延迟重算一次速度（服务端变慢就自动降速，避免被限流踢掉）
		if r2 := a.refreshLimiter(lim, a.rateOverride); r2 > 0 && ti > 0 && ti%8 == 0 {
			load1Log("速度自适应：当前上限 %.0f 块/秒（延迟 %v）", r2, a.conn.Latency())
		}
		// 只补导指定片（自检补缺用）
		if pendingTiles != nil && !pendingTiles[ti] {
			continue
		}
		if ti < done {
			continue
		}
		v, ok := prefetch[ti]
		if !ok {
			var err error
			v, err = src.Region(building.Region{X0: r.X0, Y0: 0, Z0: r.Z0, W: r.X1 - r.X0, H: h, L: r.Z1 - r.Z0})
			if err != nil {
				return fmt.Errorf("切第 %d 片失败：%w", ti+1, err)
			}
		} else {
			delete(prefetch, ti)
		}
		building.PrepareSupportBlocks(v)
		if err := refill(ti); err != nil {
			return err
		}
		job := building.Job{
			Index: ti + 1,
			X0:    0, X1: v.Width,
			Y0: 0, Y1: v.Height,
			Z0: 0, Z1: v.Length,
			WX0: origin[0] + r.X0, WY0: origin[1], WZ0: origin[2] + r.Z0,
		}
		groups := append(building.SupportGroups(v, job), building.BuildTypeGroups(v, job)...)
		groups = building.SortAttachedLast(groups)
		if len(groups) == 0 {
			_ = a.conn.SendCommand("tickingarea remove_all")
			advanceTileProgress(key, ti+1)
			continue
		}

		// 这一片先传送过去：机器人不跟着区块走，服务端就没加载这片区块，
		// fill 会被静默丢掉（表现就是"游戏内什么都没出现"）。
		cx := origin[0] + (r.X0+r.X1)/2
		cz := origin[2] + (r.Z0+r.Z1)/2

		// 本片唯一的常加载区：覆盖这一片的实际范围，导完立刻删。
		// 只留一个的好处是永远不会撞服务端的数量上限。
		taX0 := origin[0] + r.X0
		taZ0 := origin[2] + r.Z0
		taX1 := origin[0] + r.X1 - 1
		taZ1 := origin[2] + r.Z1 - 1
		// 先清掉上一片可能残留的常加载区。批量里上一栋已结束，机器人可能还
		// 停在上一栋；必须先 tp 到新建筑，再为新建筑创建常加载区，最后才开始
		// 预清空和放置。原来的 add→tp 顺序会在机器人尚未到达新址时先占区，
		// 出现旧地点/新区域初始化竞态。
		_ = a.conn.SendCommand("tickingarea remove ncbuild")
		if err := mover.Teleport(cx, tpY, cz); err != nil {
			// 传送失败不中止：继续在这片用当前站位下发
			load1Info("\n  第 %d 片传送失败（%v），沿用当前站位\n", ti+1, err)
		} else {
			// 等坐标真的落在目标附近，最多 2 秒
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				x, _, z := mover.Position()
				if absf(x-float64(cx)) <= 2 && absf(z-float64(cz)) <= 2 {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		if settle > 0 {
			time.Sleep(settle)
		}
		// tp 已经发出并等待落点稳定；现在才为新址建立常加载区。
		_ = a.conn.SendCommand(fmt.Sprintf("tickingarea add %d 0 %d %d 200 %d ncbuild", taX0, taZ0, taX1, taZ1))
		time.Sleep(250 * time.Millisecond)
		// 统一预处理：本片范围内先用 stone fill 填满，再用 air replace stone 清空；
		// 分批受命令限额保护，之后才开始真正的建筑方块放置。
		if a.prefillOff {
			load1Log("片 %d：已通过命令行选项关闭预清空，跳过 stone→air", ti+1)
		} else {
			prefillLoad1Tile(a, lim, taX0, origin[1], taZ0, taX1, origin[1]+h-1, taZ1)
		}
		// 每 25 片的落盘日志走 load1Log（文件），终端只留一条进度条，
		// 不再打印会打断进度行的「第 N 片」。
		// 落盘日志：终端进度条一直在刷，出错那行容易被冲掉，事后排查看这个
		load1Log("片 %d/%d 开始：%dx%dx%d 区域，%d 组 / %d 条命令，tp(%d,300,%d)",
			ti+1, len(rects), r.X1-r.X0, h, r.Z1-r.Z0, len(groups), countCmds(groups), cx, cz)
		tileStart := time.Now()

		// 两阶段下发：先普通方块，等它们全部发完，再发依附型方块。
		//
		// 为什么必须分两阶段：比较器/中继器/拉杆/告示牌这类方块要有支撑面才能放，
		// 只做「排序」不够 -- 组是并发消费的，排在后面的组可能先被别的 worker 取走。
		// 实测：只排序时仍剩 1 块 powered_comparator 变空气；分阶段后归零。
		var normalGroups, attachedGroups, upperGroups []building.TypeGroup
		for _, g := range groups {
			if building.IsAttached(g.Name) {
				if building.NeedsAttachedSupport(g.Name) {
					upperGroups = append(upperGroups, g)
				} else {
					attachedGroups = append(attachedGroups, g)
				}
			} else {
				normalGroups = append(normalGroups, g)
			}
		}
		runGroups := func(gs []building.TypeGroup) error {
			if len(gs) == 0 {
				return nil
			}
			jobs := make(chan building.TypeGroup, len(gs))
			errCh := make(chan error, workers)
			var wg sync.WaitGroup
			k := workers
			if k > len(gs) {
				k = len(gs)
			}
			for i := 0; i < k; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for g := range jobs {
						for _, c := range g.Commands {
							// 每条命令前查一次取消：stop 之后最多再发一条就停
							if importCancelled() {
								select {
								case errCh <- errCancelled:
								default:
								}
								return
							}
							// 先领命令配额（防 flooding），再领方块配额（控带宽）
							lim.waitCmd()
							lim.wait(int64(c.Blocks))
							mu.Lock()
							e := a.conn.SendCommand(c.Text)
							mu.Unlock()
							if e != nil {
								select {
								case errCh <- e:
								default:
								}
								return
							}
							atomic.AddInt64(&sent, int64(c.Blocks))
							prog.advance(int64(c.Blocks))
							if pace > 0 {
								time.Sleep(pace)
							}
						}
					}
				}()
			}
			for _, g := range gs {
				jobs <- g
			}
			close(jobs)
			wg.Wait()
			select {
			case e := <-errCh:
				load1Log("片 %d 下发中断：%v（已发 %d 块）", ti+1, e, atomic.LoadInt64(&sent))
				return fmt.Errorf("第 %d 片下发中断：%w", ti+1, e)
			default:
			}
			return nil
		}
		if err := runGroups(normalGroups); err != nil {
			load1Info("\n  第 %d 片下发中断（普通方块）: %v\n", ti+1, err)
			return err
		}
		// SendCommand 只确认写出，不等待服务端执行完该批命令。给支撑层留出
		// 处理时间，避免依附方块到达时地面尚未生成而弹出为掉落物。
		if len(attachedGroups)+len(upperGroups) > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		// 依附型必须在支撑方块落地之后再发
		if err := runGroups(attachedGroups); err != nil {
			load1Info("\n  第 %d 片下发中断（依附型）: %v\n", ti+1, err)
			return err
		}
		if len(upperGroups) > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		// 门上半、床头、高草上半必须在对应的下半/床脚落地之后发送。
		if err := runGroups(upperGroups); err != nil {
			load1Info("\n  第 %d 片下发中断（依附型上半）: %v\n", ti+1, err)
			return err
		}
		load1Log("片 %d 完成：%d 块，用时 %v", ti+1, cellSum(groups), time.Since(tileStart).Round(time.Millisecond))
		if tileGap > 0 {
			time.Sleep(tileGap)
		}

		// 片导完：先拆掉这一片的常加载区，再前移进度。
		// 按名字删（ncbuild），不用 remove_all —— 免得把服里别人建的也清了。
		_ = a.conn.SendCommand("tickingarea remove ncbuild")
		advanceTileProgress(key, ti+1)
		// 自检补导轮次不写断点：补的可能是中间某一片，把 Tile 写成 ti+2
		// 会把原来的续导进度改小。断点保持主流程完成时的状态。
		if pendingTiles == nil {
			saveCheckpoint(importCheckpoint{
				File:       absPath,
				Origin:     origin,
				Tile:       ti + 2,
				Rate:       maxRate,
				Server:     a.serverCode,
				Algo:       "load1",
				Tiles:      len(rects),
				PrefillOff: a.prefillOff,
			})
		}
	}

	// 进度条收尾到 100%。
	//
	// 进度条的 total 是「解析出的非空气方格数」，而 advance 只统计真正发出去的块。
	// 两者天然不等：依附型方块要分阶段、有些片会整片跳过、空气格不计。
	// 结果就是进度条卡在 80~90% 然后被 uiEndLine 清掉，看起来像「没解析完」。
	// 这里在收尾时把它顶到 total，百分比才反映「解析是全的」。
	prog.setDone(int64(nonAir))

	el := time.Since(start).Seconds()
	tilesDone := len(rects) - done
	if pendingTiles != nil {
		tilesDone = len(pendingTiles)
	}
	// 结束进度行（清干净），再打汇总；否则进度条会留在汇总行上面
	_ = tilesDone
	uiEndLine("  导入完成：%d 块，%.1f 秒，%.0f 块/秒",
		atomic.LoadInt64(&sent), el, float64(atomic.LoadInt64(&sent))/nonNeg(el))
	load1Log("整份完成：%d 块，%.1f 秒，%.0f 块/秒", atomic.LoadInt64(&sent), el, float64(atomic.LoadInt64(&sent))/nonNeg(el))
	// 注意：断点/片进度**要等 NBT 趟和自检都成功后再清**。
	// 以前在这里就清了，结果 NBT/自检阶段掉线重试时读到片计数=0，
	// 会把整份建筑从头再导一遍（几小时白跑）。
	// 片已全部发完：导入进度条到此为止。后面的 NBT 趟、自检导出
	// 共用同一个终端行，先把这里停掉，避免两条进度互相覆盖。
	prog.stop()

	// -- NBT 趟：load1 只摆方块，命令方块/告示牌/容器这些方块实体数据要单独补 --
	// 不做这一步，导入出来的建筑就是「有壳没内容」：命令方块没命令、箱子没物品。
	//
	// 补导轮次（pendingTiles != nil）跳过这一趟：NBT 在第一轮已经写过，
	// 重写只会拖慢收敛（实测补 2 片要额外跑 899 个实体，几十秒）。
	degradedActorsBefore, degradedItemsBefore := a.conn.NBTDegradedActors(), a.conn.NBTDegradedItems()
	stagedBefore, unconfirmedBefore := a.conn.NBTCommandStaged(), a.conn.NBTUnconfirmed()
	if pendingTiles != nil {
		load1Log("补导轮次：跳过 NBT 趟")
	} else if n, err := a.writeAllNBT(path, origin, func(done, total int) {
		if load1Verbose() {
			uiRender("nbt", "  [NBT] %d/%d", done, total)
		}
	}); err != nil {
		uiRelease("nbt")
		if load1Verbose() {
			fmt.Println()
		}
		return fmt.Errorf("NBT 趟失败（%d 个已写）: %w", n, err)
	} else if n > 0 {
		if load1Verbose() {
			uiEndLine("  NBT 趟完成：%d 个方块实体", n)
		}
	} else {
		uiRelease("nbt")
	}
	if pendingTiles == nil {
		// 只报告本趟实际走纯 replaceitem 并丢掉复杂 item tag 的容器。
		// 成功的 FillContainer/整份 BlockActorData 实验通道不计入。
		degradedActors := a.conn.NBTDegradedActors() - degradedActorsBefore
		degradedItems := a.conn.NBTDegradedItems() - degradedItemsBefore
		if degradedActors < 0 { // 本趟发生重连，新连接计数器从零开始
			degradedActors = a.conn.NBTDegradedActors()
			degradedItems = a.conn.NBTDegradedItems()
		}
		if degradedActors > 0 {
			msg := fmt.Sprintf("  NBT 降级：%d 个容器的 %d 件复杂物品仅恢复ID/数量/Damage（自定义名/附魔/Lore/嵌套NBT等未恢复）", degradedActors, degradedItems)
			uiEndLine("%s", msg)
			load1Log("%s", msg)
		}
		staged := a.conn.NBTCommandStaged() - stagedBefore
		unconfirmed := a.conn.NBTUnconfirmed() - unconfirmedBefore
		if staged < 0 { // 重连后计数器重置
			staged = a.conn.NBTCommandStaged()
		}
		if unconfirmed < 0 {
			unconfirmed = a.conn.NBTUnconfirmed()
		}
		if staged > 0 {
			msg := fmt.Sprintf("  命令方块安全staging：%d 个已改为需红石、不首tick执行；原自动设置未照搬", staged)
			uiEndLine("%s", msg)
			load1Log("%s", msg)
		}
		if unconfirmed > 0 {
			msg := fmt.Sprintf("  NBT 待核验：%d 个方块实体仅确认写包返回，尚无服务端读回确认", unconfirmed)
			uiEndLine("%s", msg)
			load1Log("%s", msg)
		}
	}

	// 自动导出检查已按要求删除：load1 只执行方块/NBT 发送，不再调用
	// verifyAndRepair，也不因为导出器旧 NEMC 表而触发补导或报错。
	// 整份完成（含 NBT 趟）：现在才清断点。
	// 补导轮次（pendingTiles != nil）不清，外层还等着用。
	if pendingTiles == nil {
		clearTileProgress(key)
		clearCheckpoint()
	}
	return nil
}

func nonNeg(f float64) float64 {
	if f <= 0 {
		return 1
	}
	return f
}

// resolveMaxRate 决定本次导入的速度上限。
//
//	命令参数（load ... <速度>）给了就以它为准，**不再受 18000 的默认限制**，
//	但实际速度不会超过这个数字；没给才看 NC_LOAD1_MAX_RATE，再没给就 18000。
//	返回 0 表示完全不限速。
func resolveMaxRate(override float64) (float64, string) {
	if override > 0 {
		return override, "命令参数"
	}
	if v := os.Getenv("NC_LOAD1_MAX_RATE"); v != "" {
		if f, e := strconv.ParseFloat(v, 64); e == nil && f >= 0 {
			return f, "NC_LOAD1_MAX_RATE"
		}
	}
	return 18000, "默认"
}

// resumeStart 决定从第几片开始：
//   - load/load1 内部实现 resume=false 永远是 0，即新任务从第 1 片开始；
//   - reload1（resume=true）才用存档里的片数。
//
// 这条区分是必须的：同一个文件、同一个坐标再发一次 load 应该是"重导一遍"，
// 不是"接着上次导"。
func resumeStart(resume bool, stored int) int {
	if !resume || stored < 0 {
		return 0
	}
	return stored
}

// tileGapFromEnv 片间间隔，默认 0（片与片之间不再停顿）。
// 需要留间隙防服务端积压时设 NC_LOAD1_TILE_GAP_MS=1000。
// 默认 400ms：实测片与片之间毫无间隔时，服务端会周期性掐断连接；
// 留一小段间隙能显著拉长单次连接的存活时间（重连次数明显减少）。
func tileGapFromEnv() time.Duration {
	if v := os.Getenv("NC_LOAD1_TILE_GAP_MS"); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n >= 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	// 默认不再人为停顿：16x8x16 小片每片睡眠 400ms 会把吞吐直接压到
	// 约 5000 块/秒以下（实际还叠加传送/等待），达不到 1800 块/秒硬指标。
	// 需要保守限速时显式设置 NC_LOAD1_TILE_GAP_MS。
	return 0
}

// absf 绝对值（少引一个 math）
func absf(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// countCmds / cellSum 统计一个片的工作量
func countCmds(gs []building.TypeGroup) int {
	n := 0
	for _, g := range gs {
		n += len(g.Commands)
	}
	return n
}

func cellSum(gs []building.TypeGroup) int {
	n := 0
	for _, g := range gs {
		n += g.Cells
	}
	return n
}

// load1Log 追加一行到兼容路径 %APPDATA%\a\load1.log（日志文件名沿用历史格式）。
// 进度条每秒刷屏，出错的提示很容易被顶掉，所以单独落盘。
func load1Log(f string, args ...any) {
	p := filepath.Join(naccount.ConfigDir(), "load1.log")
	fh, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer fh.Close()
	fmt.Fprintf(fh, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(f, args...))
}

// blockLimiter 按「块/秒」限速。
//
// 用 GCRA（虚拟时钟）而不是令牌桶：令牌桶的容量一旦小于单条命令的方块数
// （fill 动辄几千块）就会永远等不到配额，直接死循环。GCRA 只推进一个
// next 时间点，天然没有这个问题。
type blockLimiter struct {
	mu   sync.Mutex
	rate float64   // 块/秒，<=0 表示不限
	next time.Time // 块配额的下一次可用时间点

	// 命令配额：服务端按命令条数判定 flooding（见 cmdspeed.go）
	cmdRate float64
	cmdNext time.Time
}

func newBlockLimiter(rate float64) *blockLimiter {
	l := &blockLimiter{rate: rate}
	if rate > 0 {
		l.next = time.Now()
	}
	l.cmdRate = cmdPerSecNow()
	if l.cmdRate > 0 {
		l.cmdNext = time.Now()
	}
	return l
}

// setRate 运行时改速率（自适应降速/提速用）。
func (l *blockLimiter) setRate(rate float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rate = rate
	if rate > 0 && l.next.Before(time.Now()) {
		l.next = time.Now()
	}
}

// wait 领到 n 块的配额才返回；不限速时直接返回
func (l *blockLimiter) wait(n int64) {
	if l.rate <= 0 || n <= 0 {
		return
	}
	cost := time.Duration(float64(n) / l.rate * float64(time.Second))

	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now // 空闲久了不累积，最多从现在开始算
	}
	l.next = l.next.Add(cost)
	d := l.next.Sub(now)
	l.mu.Unlock()

	if d > 0 {
		time.Sleep(d)
	}
}
