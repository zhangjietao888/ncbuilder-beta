package main

// export 命令：把服务端世界的一块区域导出成 .mcworld。
//
// 用法（REPL 里）：
//
//	export <文件名> <x1> <y1> <z1> <x2> <y2> <z2> [保存目录]
//	export 我的建筑 0 64 0 63 127 63
//	export 我的建筑 0 64 0 63 127 63 D:\备份
//
// 文件名不带扩展名也行，统一补 .mcworld。
// 不给保存目录时，存到程序所在目录。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nc/internal/dial"
	"nc/internal/mcworld"
)

// exportUsage 用法提示
const exportUsage = "用法：export <文件名> <x1> <y1> <z1> <x2> <y2> <z2> [保存目录]"

// exportSpec 解析后的 export 参数
type exportSpec struct {
	name string // 已补好 .mcworld
	from [3]int // 小角
	to   [3]int // 大角
	dir  string // 保存目录（空 = exe 所在目录）
}

// parseExportSpec 解析 export 参数
//
// 文件名里可能有空格，所以从**第一组连续 6 个整数**的位置切：
// 前面是文件名，后面（若还有）是保存目录（目录里也可以有空格）。
func parseExportSpec(args []string) (exportSpec, error) {
	var spec exportSpec
	if len(args) < 7 {
		return spec, errors.New(exportUsage)
	}
	idx := -1
	for i := 1; i+5 < len(args); i++ {
		ok := true
		for j := 0; j < 6; j++ {
			if _, err := strconv.Atoi(args[i+j]); err != nil {
				ok = false
				break
			}
		}
		if ok {
			idx = i
			break
		}
	}
	if idx < 0 {
		return spec, fmt.Errorf("没找到六个坐标数字。%s", exportUsage)
	}
	name := strings.TrimSpace(strings.Join(args[:idx], " "))
	if name == "" {
		return spec, errors.New("缺少文件名")
	}
	var vals [6]int
	for j := 0; j < 6; j++ {
		v, err := strconv.Atoi(args[idx+j])
		if err != nil {
			return spec, fmt.Errorf("坐标 %q 不是整数", args[idx+j])
		}
		vals[j] = v
	}
	spec.from = [3]int{vals[0], vals[1], vals[2]}
	spec.to = [3]int{vals[3], vals[4], vals[5]}
	spec.dir = strings.TrimSpace(strings.Join(args[idx+6:], " "))

	// 文件名：补扩展名，顺手拦掉路径分隔符（目录请写在 savepath 里）
	if strings.ContainsAny(name, `/\:`) {
		return spec, fmt.Errorf("文件名里不能带路径分隔符（目录请写在最后的保存目录参数里）：%q", name)
	}
	if !strings.HasSuffix(strings.ToLower(name), ".mcworld") {
		name += ".mcworld"
	}
	spec.name = name
	return spec, nil
}

// isExportFilePath savepath 写成了 .mcworld 文件（而不是目录）
func isExportFilePath(s string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(s)), ".mcworld")
}

// exportTargetPath 决定最终写到哪个文件
//
//	savepath 为空          -> exeDir/文件名
//	savepath 是 .mcworld   -> 直接用它（文件名以 savepath 为准）
//	savepath 是别的        -> 当目录：savepath/文件名
func exportTargetPath(spec exportSpec, exeDir string) string {
	dir := strings.TrimSpace(spec.dir)
	if dir != "" && isExportFilePath(dir) {
		return filepath.Clean(dir)
	}
	if dir == "" {
		dir = exeDir
	}
	return filepath.Join(dir, spec.name)
}

// cmdExport 执行导出
func (a *App) cmdExport(args []string) error {
	spec, err := parseExportSpec(args)
	if err != nil {
		return err
	}
	if a.conn == nil {
		return errors.New("还没连上服务器（进服之后再导出）")
	}
	if a.conn.Dead() {
		return errors.New("连接已断开，先 reconnect 再导出")
	}

	// 坐标顺序自动纠正
	x1, x2 := spec.from[0], spec.to[0]
	if x1 > x2 {
		x1, x2 = x2, x1
	}
	y1, y2 := spec.from[1], spec.to[1]
	if y1 > y2 {
		y1, y2 = y2, y1
	}
	z1, z2 := spec.from[2], spec.to[2]
	if z1 > z2 {
		z1, z2 = z2, z1
	}

	// 保存位置：
	//   没给 savepath   -> 程序所在目录
	//   savepath 是目录 -> 目录 + 文件名
	//   savepath 是 .mcworld 文件 -> 直接用它（文件名以它为准）
	exeDir := ""
	if spec.dir == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("取客户端所在目录失败: %w", err)
		}
		exeDir = filepath.Dir(exe)
	}
	path := exportTargetPath(spec, exeDir)
	// 文件名不带 @[范围] 时自动补上：nc 的 load 只认「名字@[x,y,z]~[x,y,z].mcworld」
	if !strings.Contains(spec.name, "@[") && os.Getenv("NC_EXPORT_KEEP_NAME") != "1" {
		base := strings.TrimSuffix(spec.name, ".mcworld")
		spec.name = fmt.Sprintf("%s@[%d,%d,%d]~[%d,%d,%d].mcworld", base, x1, y1, z1, x2, y2, z2)
		path = exportTargetPath(spec, exeDir)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建保存目录失败: %w", err)
	}

	fmt.Printf("  导出区域 %d,%d,%d ~ %d,%d,%d（%dx%dx%d）\n",
		x1, y1, z1, x2, y2, z2, x2-x1+1, y2-y1+1, z2-z1+1)

	// 抓取期间别让看门狗插一脚
	a.busy.Store(true)
	defer a.busy.Store(false)

	// 导出期间关回执（与导入一致）。
	//
	// 导出过程里会不断 tp 到区块中心，每一条 tp 都会回一条事件；
	// feedback 开着时这些回执和区块数据抢同一条链路，既拖慢又刷屏。
	// 导出结束（含出错）统一恢复，用 defer 保证不漏。
	// 导出的 ctx 挂在任务 ctx 下：用户按 stop 时 impCtx 被 cancel，
	// GrabRegionNBT 内部的 select 会读到 ctx.Done() 立刻返回，
	// 不用等整个区域抓完。
	parent := a.ctx()
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()

	start := time.Now()
	blocks, entities, err := a.conn.GrabRegionNBT(ctx, x1, y1, z1, x2, y2, z2, printExportProgress)
	printExportProgressDone()
	elapsed := time.Since(start)
	if err != nil {
		if isCancelled(err) {
			return errCancelled
		}
		return err
	}

	// 偶发「一个方块都没抓到」的重试。
	//
	// 实测同一个坐标区域：第一次报「子区块 100 个但解出 0 块」，
	// 重跑一次就是 10903 块（子区块 1375）。子区块解析支持 v8/v9，
	// 版本不匹配会明确报错，所以这不是格式问题 -- 是导出时区块数据还没到齐。
	// 这里最多补两次：先把机器人往上抬 8 格（换加载视角）再重新抓。
	if len(blocks) == 0 {
		for attempt := 1; attempt <= 2; attempt++ {
			fmt.Printf("  区域为空，%d 秒后重试（第 %d 次）...\n", 4*attempt, attempt)
			if sleepCancelable(time.Duration(4*attempt) * time.Second) {
				return errCancelled
			}
			_ = a.conn.SendCommand(fmt.Sprintf("tp %d %d %d", (x1+x2)/2, (y1+y2)/2+8+attempt*4, (z1+z2)/2))
			if sleepCancelable(4 * time.Second) {
				return errCancelled
			}
			ctx2, cancel2 := context.WithTimeout(a.ctx(), 10*time.Minute)
			b2, e2, err2 := a.conn.GrabRegionNBT(ctx2, x1, y1, z1, x2, y2, z2, printExportProgress)
			cancel2()
			printExportProgressDone()
			if err2 == nil && len(b2) > 0 {
				blocks, entities = b2, e2
				fmt.Printf("  重试成功：抓到 %d 个方块\n", len(blocks))
				break
			}
		}
	}
	if len(blocks) == 0 {
		return errors.New("区域为空：重试 2 次后仍一个方块都没抓到")
	}

	levelName := strings.TrimSuffix(spec.name, filepath.Ext(spec.name))

	// 默认写「网易布局」--nc 自己的 load / 导入器（building.Open）能直接读；
	// 需要标准基岩布局时设 NC_EXPORT_FORMAT=standard。
	layout := "netease"
	var n, entN int
	if strings.EqualFold(strings.TrimSpace(os.Getenv("NC_EXPORT_FORMAT")), "standard") {
		layout = "standard"
		n, err = mcworld.Write(path, levelName, blocks)
	} else {
		n, entN, err = mcworld.WriteNeteaseFull(path, levelName, blocks, entities)
	}
	if err != nil {
		return fmt.Errorf("写 .mcworld 失败: %w", err)
	}

	var size int64
	if info, err := os.Stat(path); err == nil {
		size = info.Size()
	}
	fmt.Printf("  导出完成：方块 %d 个（写出 %d），带 NBT 的方块实体 %d 个（写出 %d），耗时 %s\n",
		len(blocks), n, len(entities), entN, elapsed.Round(time.Millisecond))
	fmt.Printf("    文件：%s（%s，%s布局）\n", path, humanSize(size), layoutLabel(layout))
	// 排障：确认原始载荷落盘开关真的生效了（NC_GRAB_RAW=<目录>）
	if rdir, nsub, nactor, nsign, npkt, nsent := dial.RawDumpStats(); rdir != "" {
		fmt.Printf("    原始载荷：%s（子区块 %d / 方块实体 %d / OpenSign %d / 入站包 %d / 发出 %d）\n",
			rdir, nsub, nactor, nsign, npkt, nsent)
	}
	return nil
}

// layoutLabel 布局的中文描述
func layoutLabel(layout string) string {
	if layout == "standard" {
		return "标准基岩"
	}
	return "网易"
}

// exportProgressShown 上一次进度条占了多宽（终端原地刷新用）
var exportProgressShown int

// exportLastPct 已经打印过的百分比档位（每 10% 打一行，日志不刷屏）
var exportLastPct = -1
var exportStartAt time.Time

// printExportProgress 导出进度。
//
// 与导入一致的做法：
//
//	. 终端（有 TTY）用 \r 原地刷新，一行到底
//	. 输出被重定向到文件时，改成每 10% 打一行 -- 否则每个 \r 都变成新行，
//	  日志里就是几十行「导出中 0%（区块 0/36）」，看起来像刷屏
func printExportProgress(done, total int) {
	// 终端只维护一条进度行（由 uibar 仲裁）；非终端（重定向/管道/日志）
	// 一律不刷进度，避免日志被填满，最后看 cmdExport 的汇总行即可。
	if total <= 0 || !uiTTY {
		return
	}
	if exportStartAt.IsZero() {
		exportStartAt = time.Now()
	}
	pct := done * 100 / total
	el := time.Since(exportStartAt).Round(time.Second)
	uiTakeover("export", "  导出中 %3d%%（区块 %d/%d，已用 %v）", pct, done, total, el)
}

// printExportProgressDone 收尾
func printExportProgressDone() {
	uiClearLine("export")
	exportProgressShown = 0
	exportLastPct = -1
	exportStartAt = time.Time{}
}

// isTerminal 判断是否为交互终端（不是重定向到文件/管道）
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// humanSize 人类可读的文件大小
func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n)
	for _, u := range units {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}
	return fmt.Sprintf("%.1f PB", v/1024)
}
