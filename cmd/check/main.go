// check —— 批量解析检查工具
//
// 目的只有一个：验证 nc 的解析器能不能吃下各种建筑文件，不碰服务器。
//
// 用法：
//
//	check                交互模式，问你要目录
//	check <目录>         直接给目录
//	check <目录> -v      每个文件都打印细节
//	check <目录> -j 4    四个并发（默认串行，省内存）
//
// 扫描规则：
//
//	递归所有子目录，按扩展名认文件
//	.mcworld .schematic .schem .mcstructure .bdx .litematic .nbt
//
// 输出：
//
//	终端一份汇总（成功几个、失败几个、慢的几个）
//	失败的话在同目录生成 check-失败-<时间>.log，里面有每个文件的完整错误
package main

import (
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nc/internal/building"
)

// 认哪些扩展名
//
// 只做这四种：nc 实际导入时能吃的就是它们。
// .mcstructure / .litematic / .nbt 是解析器里顺手带的，不在这条链路上，
// 扫进来只会制造噪音。
var extensions = []string{
	".mcworld", ".mcworld.zip",
	".schematic", ".schem",
	".bdx",
}

// 单个文件的超时。大文件（几百万方块）解析要几十秒，给足余量。
const perFileTimeout = 5 * time.Minute

// 内存保护参数。
//
// 完整解析会为每个方块建一个 int32 索引（Index 字段），也就是
// 「解压后的方块数 × 4 字节」。一个 120 MB 的压缩 schematic 解压后
// 可能是十亿方块级，单文件就要 4 GB；并发几个就吃光内存。
//
// 实测踩过：16 并发跑 06-大型未分类 直接打满 47 GB。
const (
	// 超过这个大小的文件不走完整解析，改用 OpenStat（只数方块，不建索引）
	bigFileBytes = 6 << 20 // 6 MB

	// 每个并发估算要占的内存（保守值），用来反推安全的并发数
	perJobBudgetBytes = 2 << 30 // 2 GB
)

// result 一个文件的解析结果
type result struct {
	Path    string
	Size    int64
	Elapsed time.Duration
	Err     error

	// 解析成功时的信息
	W, H, L int
	Format  string
	Blocks  int64
	NBT     int
	Kinds   string // 方块种类摘要
	Notice  string // 降级说明（比如大文件走了统计模式）
}

func (r result) ok() bool { return r.Err == nil }

func main() {
	verbose := flag.Bool("v", false, "每个文件都打印细节")
	jobs := flag.Int("j", 0, "并发数（0 = 按 CPU 核心数自动，上限 16）")
	timeout := flag.Duration("timeout", perFileTimeout, "单文件解析超时")
	fast := flag.Bool("fast", true, "只统计方块数，不建索引（默认开；-fast=false 才建完整索引）")
	headOnly := flag.Bool("head-only", false, "只看文件头判断格式，不解析内容（秒级完成，但查不出深层解析错误）")
	flag.Parse()

	// Go 的 flag 包遇到第一个非 flag 参数就停止解析，
	// 所以 `check <目录> -j 1` 里的 -j 1 会被当成普通参数丢掉 ——
	// 实测踩过这个坑：一直以为并发没生效，其实参数压根没被解析。
	// 这里把剩下的参数再扫一遍，支持参数放在任意位置。
	var root string
	rest := flag.Args()
	var leftover []string
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") {
			leftover = append(leftover, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		val := ""
		if k := strings.IndexByte(name, '='); k >= 0 {
			val = name[k+1:]
			name = name[:k]
		}
		switch name {
		case "j", "timeout":
			if val == "" && i+1 < len(rest) {
				val = rest[i+1]
				i++
			}
			if name == "j" {
				if v, err := strconv.Atoi(val); err == nil {
					*jobs = v
				}
			} else {
				if d, err := time.ParseDuration(val); err == nil {
					*timeout = d
				}
			}
		case "v":
			*verbose = true
		case "fast":
			*fast = true
		case "head-only":
			*headOnly = true
		}
	}
	if len(leftover) > 0 {
		root = leftover[0]
	} else {
		root = askDir()
	}
	if root == "" {
		fmt.Println("没给路径，退出")
		os.Exit(1)
	}

	root = strings.Trim(root, `"`)
	abs, err := filepath.Abs(root)
	if err == nil {
		root = abs
	}
	fi, err := os.Stat(root)
	if err != nil {
		fmt.Printf("路径打不开：%v\n", err)
		os.Exit(1)
	}
	if !fi.IsDir() {
		// 直接给了单个文件也支持
		files := []string{root}
		run(files, *verbose, 1, *timeout, *fast, *headOnly)
		return
	}

	fmt.Printf("扫描 %s\n", root)
	files, err := scan(root)
	if err != nil {
		fmt.Printf("扫描失败：%v\n", err)
		os.Exit(1)
	}
	if len(files) == 0 {
		fmt.Println("这个目录里没找到建筑文件")
		fmt.Printf("认这些扩展名：%s\n", strings.Join(extensions, " "))
		os.Exit(0)
	}
	fmt.Printf("找到 %d 个建筑文件\n\n", len(files))
	run(files, *verbose, *jobs, *timeout, *fast, *headOnly)
}

// askDir 交互式问路径
func askDir() string {
	fmt.Println("nc 解析检查")
	fmt.Println()
	fmt.Println("给一个目录，会把里面（含子目录）所有建筑文件逐个解析一遍。")
	fmt.Println("只读取和解析，不连服务器，不改任何东西。")
	fmt.Println()
	fmt.Printf("建筑目录：")
	var s string
	fmt.Scanln(&s)
	return s
}

// scan 递归找建筑文件
func scan(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			// 某个子目录没权限就跳过，不中断整轮
			return nil
		}
		if d.IsDir() {
			// 跳过明显的无关目录
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".probe" {
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(p)
		for _, ext := range extensions {
			if strings.HasSuffix(low, ext) {
				out = append(out, p)
				return nil
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// run 逐個解析
func run(files []string, verbose bool, jobs int, timeout time.Duration, fast, headOnly bool) {
	if jobs <= 0 {
		// 自动：按核数，但有上限。
		//
		// 解析是 CPU 密集（解压、NBT 解码、方块转换），核多的机器收益明显；
		// 但并发太高会抢磁盘 IO，实测超过 16 就不再涨了，反而抖动。
		jobs = runtime.NumCPU()
		if jobs > 16 {
			jobs = 16
		}
		if jobs < 1 {
			jobs = 1
		}
	}
	// 再按内存预算压一道：没降级的大文件仍会建索引，
	// 并发太多会直接把内存吃光（实测 47 GB 被打满过）。
	if avail := availableMemory(); avail > 0 {
		maxByMem := int(avail / perJobBudgetBytes)
		if maxByMem < 1 {
			maxByMem = 1
		}
		if jobs > maxByMem {
			fmt.Printf("按可用内存限制并发：%d → %d（可用 %.1f GB）\n", jobs, maxByMem, float64(avail)/(1<<30))
			jobs = maxByMem
		}
	}
	total := len(files)
	results := make([]result, total)
	start := time.Now()

	// 并发数 >= 文件数时退化成一次性全开，不用信号量
	if jobs > total {
		jobs = total
	}

	if jobs == 1 {
		for i, f := range files {
			results[i] = parseOne(f, timeout, fast, headOnly)
			printProgress(i+1, total, results[i], verbose)
		}
	} else {
		fmt.Printf("用 %d 个并发解析（-j 1 可退回串行）\n\n", jobs)
		// 判断 stdout 是不是终端：终端里用 \r 原地刷新，重定向时每行一条
		isTTY := false
		if fi, err := os.Stdout.Stat(); err == nil {
			isTTY = fi.Mode()&os.ModeCharDevice != 0
		}
		sem := make(chan struct{}, jobs)
		var wg sync.WaitGroup
		var done int64
		var lastPrint int64
		// 并发时每完成一个就打印文件名是灾难（顺序乱、还刷屏），
		// 只按百分比打点，详情放到最后的 report 里。
		for i, f := range files {
			wg.Add(1)
			go func(i int, f string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[i] = parseOne(f, timeout, fast, headOnly)
				n := atomic.AddInt64(&done, 1)
				// 每 50 个强制回收一次。
				// 解析大文件时堆会涨到 GB 级，Go 默认 GOGC=100 要等翻倍才回收，
				// 并发跑大库时很容易撑爆。主动 GC 慢一点，但内存稳。
				if n%50 == 0 {
					runtime.GC()
				}
				// 单行原地刷新，显示刚解析完的建筑名（带后缀）。
				// 并发时按完成顺序打印，所以顺序不是文件列表的顺序，
				// 但「正在处理什么」比「进度百分比」更有用。
				name := filepath.Base(f)
				if len(name) > 52 {
					name = name[:25] + "…" + name[len(name)-26:]
				}
				mark := "OK  "
				if results[i].Err != nil {
					mark = "FAIL"
				}
				prev := atomic.LoadInt64(&lastPrint)
				if atomic.CompareAndSwapInt64(&lastPrint, prev, n) {
					line := fmt.Sprintf("[%d/%d] %s %-56s", n, total, mark, name)
					if isTTY {
						// 终端里原地刷新，不刷屏
						fmt.Printf("\r%s", line)
					} else {
						// 重定向到文件时每行一条，方便事后看
						fmt.Println(line)
					}
				}
			}(i, f)
		}
		wg.Wait()
		if isTTY {
			// 清掉最后一行残留，让汇总从新行开始
			fmt.Printf("\r%s\r\n", strings.Repeat(" ", 78))
		}
	}

	elapsed := time.Since(start)
	report(files, results, elapsed)
}

// sniff 看文件头，识别「文件本身有问题」的情况。
//
// 有些文件的扩展名和内容对不上：改名的 mcworld、被当成文本处理过一遍的
// 二进制（非法字节全变成 U+FFFD）、截断的 gzip。这类问题应该在解析之前
// 就报出来，否则只会得到一句「unknown tag 80」，看不出是文件坏了。
func sniff(path string, deep bool) error {
	f, err := os.Open(path)
	if err != nil {
		return nil // 打不开交给后面报
	}
	defer f.Close()
	// 读 16 字节：后面要判断 "<!DOCTYPE"（9 字节），只读 8 会被 n>=9 挡住
	head := make([]byte, 16)
	n, _ := f.Read(head)
	head = head[:n]
	if n < 2 {
		return fmt.Errorf("文件不到 2 字节，内容不完整")
	}

	// zip：多半是 .mcworld 改了扩展名
	if n >= 4 && head[0] == 0x50 && head[1] == 0x4b && head[2] == 0x03 && head[3] == 0x04 {
		low := strings.ToLower(path)
		if !strings.HasSuffix(low, ".mcworld") && !strings.HasSuffix(low, ".mcworld.zip") {
			return fmt.Errorf("文件头是 ZIP（PK\\x03\\x04），但扩展名不是 .mcworld；可能是存档改名了")
		}
		return nil
	}

	// gzip 头 1f 8b
	if head[0] == 0x1f {
		if head[1] != 0x8b {
			// 1f ef bf bd 是「非法字节被替换成 U+FFFD」的典型特征
			if n >= 4 && head[1] == 0xef && head[2] == 0xbf && head[3] == 0xbd {
				return fmt.Errorf("文件已损坏：gzip 头的第二个字节变成了 U+FFFD（EF BF BD），" +
					"多半是二进制文件被当成文本处理过一遍")
			}
			return fmt.Errorf("gzip 头不完整（1f %02x ...），文件可能被截断", head[1])
		}
		return nil
	}

	// BDX：BD@（brotli）或 BDX\0（未压缩）
	if n >= 3 && head[0] == 0x42 && head[1] == 0x44 {
		return nil
	}

	// 未压缩 NBT：首字节应该是 0x0a（TAG_Compound）
	if head[0] == 0x0a {
		return nil
	}

	// gzip 解压后看里面是什么。
	//
	// deep=false 时跳过：gzip.NewReader 对每个文件要几十毫秒（要读头部字典），
	// 一千多个文件就是半分钟。只判断「是不是 gzip 的 BDX」不需要这一步。
	if deep && head[0] == 0x1f && head[1] == 0x8b {
		// 前面已经读了 8 字节，要退回去才能解压
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil
		}
		zr, err := gzip.NewReader(f)
		if err == nil {
			inner := make([]byte, 8)
			nn, _ := zr.Read(inner)
			zr.Close()
			inner = inner[:nn]
			if len(inner) >= 4 {
				switch {
				case string(inner[:4]) == "BDX\x00":
					return nil // 裸 gzip 的 BDX，能解析
				case string(inner[:4]) == "MCAC":
					return fmt.Errorf("文件是 ACME 的 MCAC 格式（gzip 里是 MCAC），不是 BDX；扩展名错了")
				}
			}
		}
	}

	// UTF-8 文本：首字节是中文或 BOM，说明这压根不是二进制文件
	if n >= 3 && head[0] == 0xef && head[1] == 0xbb && head[2] == 0xbf {
		return fmt.Errorf("文件是 UTF-8 文本（带 BOM），不是建筑文件；扩展名错了")
	}
	// HTML：多半是下载失败，服务器返回了错误页
	if n >= 9 && (string(head[:9]) == "<!DOCTYPE" || string(head[:9]) == "<!doctype") {
		return fmt.Errorf("文件是 HTML 网页（开头 <!DOCTYPE），不是建筑文件；多半是下载时服务器返回了错误页")
	}
	if n >= 5 && (string(head[:5]) == "<html" || string(head[:5]) == "<HTML") {
		return fmt.Errorf("文件是 HTML 网页（开头 <html），不是建筑文件")
	}
	if n >= 1 && head[0] == '<' {
		return fmt.Errorf("文件以 '<' 开头，看起来是文本（HTML/XML），不是二进制建筑文件")
	}

	// U+FFFD（EF BF BD）说明二进制被当成文本处理过，非法字节全替换了
	if n >= 3 && head[0] == 0xef && head[1] == 0xbf && head[2] == 0xbd {
		return fmt.Errorf("文件已损坏：开头就是 U+FFFD（EF BF BD），二进制内容被当成文本处理过")
	}
	if head[0] >= 0xe4 && head[0] <= 0xe9 {
		// 三字节 UTF-8 中文的开头
		return fmt.Errorf("文件内容是中文文本（首字节 %02x），不是建筑文件；扩展名错了", head[0])
	}

	// 纯文本：ASCII 可打印字符占绝大多数，且以数字/字母开头
	// （实测有 "20:47 2023/7/18\r..." 这种日志被存成 .schematic）
	if n >= 4 {
		textLike := true
		for _, c := range head[:n] {
			if c != '\r' && c != '\n' && c != '\t' && (c < 0x20 || c > 0x7e) {
				textLike = false
				break
			}
		}
		if textLike {
			show := string(head[:n])
			if len(show) > 24 {
				show = show[:24]
			}
			return fmt.Errorf("文件是纯文本（开头 %q），不是建筑文件", show)
		}
	}

	return nil
}

// parseOne 解析单个文件，带超时
func parseOne(path string, timeout time.Duration, fast, headOnly bool) result {
	r := result{Path: path}
	if st, err := os.Stat(path); err == nil {
		r.Size = st.Size()
	}
	// 只读文件头：不走解析器，秒级扫完整个库。
	// 用途是先看清楚「有哪些格式」「哪些扩展名骗人」，
	// 再决定要不要跑完整解析。
	if headOnly {
		t0 := time.Now()
		err := sniff(path, false)
		r.Elapsed = time.Since(t0)
		if err != nil {
			r.Err = err
			return r
		}
		r.Format = "（只看了文件头）"
		return r
	}

	t0 := time.Now()

	// 用 goroutine + 超时，防止某个畸形文件卡死整轮
	type out struct {
		v   *building.Volume
		err error
	}
	ch := make(chan out, 1)
	go func() {
		defer func() {
			// 解析器内部 panic 不能带崩整个检查
			if p := recover(); p != nil {
				ch <- out{err: fmt.Errorf("解析器 panic：%v", p)}
			}
		}()
		var v *building.Volume
		var err error
		// 大文件自动降级：只统计不建索引，避免吃光内存
		if fast || r.Size > bigFileBytes {
			if r.Size > bigFileBytes && !fast {
				r.Notice = "大文件，改用统计模式（不建索引）"
			}
			// 快速模式：只数方块，不建索引。
			// 目的是验证「能不能解析」，不关心具体有哪些方块。
			v, err = building.OpenStat(path)
			if err != nil {
				// OpenStat 只覆盖 .schematic/.schem 和 .bdx。
				// 别的格式（mcworld）没有「只数不建」的入口：
				// 小文件照常完整解析，大文件直接报错，不冒险建几 GB 的索引。
				if r.Size > bigFileBytes {
					ch <- out{v: nil, err: fmt.Errorf("格式不支持统计模式，且文件 %.1f MB 超过 %.0f MB 阈值；"+
						"要用完整解析请加 -fast=false（会占大量内存）",
						float64(r.Size)/1048576, float64(bigFileBytes)/1048576)}
					return
				}
				v, err = building.Open(path)
			}
		} else {
			v, err = building.Open(path)
		}
		ch <- out{v: v, err: err}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	select {
	case o := <-ch:
		r.Elapsed = time.Since(t0)
		if o.err != nil {
			// 解析失败后再看文件头，能给出更准确的原因（改名/损坏/格式不对）。
			// 放在这里而不是解析前，是因为每个文件只要读一次 ——
			// 解析成功的文件（绝大多数）不用多开一次文件。
			if sErr := sniff(path, true); sErr != nil {
				r.Err = sErr
			} else {
				r.Err = o.err
			}
			return r
		}
		if o.v == nil {
			r.Err = errors.New("解析返回了空结果，但没有报错")
			return r
		}
		r.W, r.H, r.L = o.v.Width, o.v.Height, o.v.Length
		r.Format = o.v.Format
		r.Blocks = o.v.Blocks()
		r.NBT = o.v.NBTCount()
		r.Kinds = kindsOf(o.v)
		// 只要这几个数字，Volume（含 Index 索引）用完就该走。
		// 显式置空，别让编译器把引用留到函数返回之后。
		o.v = nil
		return r
	case <-ctx.Done():
		r.Elapsed = time.Since(t0)
		r.Err = fmt.Errorf("解析超时（%v），文件可能太大或有结构问题", timeout)
		return r
	}
}

// kindsOf 统计有几种不同的方块名
func kindsOf(v *building.Volume) string {
	seen := make(map[string]struct{}, len(v.Palette))
	for _, n := range v.Palette {
		if n != "" {
			seen[n] = struct{}{}
		}
	}
	return fmt.Sprintf("%d 种", len(seen))
}

// printProgress 一行一个文件
func printProgress(i, total int, r result, verbose bool) {
	rel := r.Path
	if verbose {
		rel = shortPath(r.Path)
	} else {
		rel = filepath.Base(r.Path)
	}
	if len(rel) > 46 {
		rel = "…" + rel[len(rel)-45:]
	}
	if r.ok() {
		note := ""
		if r.Notice != "" {
			note = "  [" + r.Notice + "]"
		}
		fmt.Printf("[%d/%d] OK   %-46s %dx%dx%d  %d 方块  %d NBT  %s  %v%s\n",
			i, total, rel, r.W, r.H, r.L, r.Blocks, r.NBT, r.Kinds, r.Elapsed.Round(time.Millisecond), note)
	} else {
		fmt.Printf("[%d/%d] FAIL %-46s %v\n", i, total, rel, r.Err)
	}
}

// shortPath 相对当前目录的路径
func shortPath(p string) string {
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, p); err == nil {
			return rel
		}
	}
	return p
}

// report 汇总 + 失败日志
func report(files []string, results []result, elapsed time.Duration) {
	var okList, failList []result
	var totalBlocks int64
	var slowest []result
	for _, r := range results {
		if r.ok() {
			okList = append(okList, r)
			totalBlocks += r.Blocks
			slowest = append(slowest, r)
		} else {
			failList = append(failList, r)
		}
	}
	sort.Slice(slowest, func(i, j int) bool { return slowest[i].Elapsed > slowest[j].Elapsed })

	fmt.Println()
	fmt.Println(strings.Repeat("-", 72))
	fmt.Printf("总计 %d 个文件，用时 %v\n", len(results), elapsed.Round(time.Millisecond))
	fmt.Printf("  成功 %d\n", len(okList))
	if len(failList) > 0 {
		fmt.Printf("  失败 %d\n", len(failList))
	}
	if len(okList) > 0 {
		fmt.Printf("  累计解析 %d 个方块\n", totalBlocks)
	}

	// 最慢的三个，用来发现性能问题
	if len(slowest) >= 1 {
		fmt.Println()
		fmt.Println("最慢的几个：")
		n := 3
		if len(slowest) < n {
			n = len(slowest)
		}
		for i := 0; i < n; i++ {
			fmt.Printf("  %8v  %s\n", slowest[i].Elapsed.Round(time.Millisecond), shortPath(slowest[i].Path))
		}
	}

	if len(failList) == 0 {
		fmt.Println()
		fmt.Println("全部通过")
		return
	}

	// 写失败日志
	fmt.Println()
	fmt.Println("失败清单：")
	for _, r := range failList {
		fmt.Printf("  %s\n", shortPath(r.Path))
		fmt.Printf("      %v\n", r.Err)
	}

	logPath := failLogPath()
	if err := writeFailLog(logPath, failList, len(results), elapsed); err != nil {
		fmt.Printf("\n写日志失败：%v\n", err)
	} else {
		fmt.Printf("\n详情已写入 %s\n", logPath)
	}
	os.Exit(1)
}

// failLogPath 日志放在当前目录
func failLogPath() string {
	return fmt.Sprintf("check-失败-%s.log", time.Now().Format("20060102-150405"))
}

// writeFailLog 详细日志
func writeFailLog(path string, fails []result, total int, elapsed time.Duration) error {
	var b strings.Builder
	fmt.Fprintf(&b, "nc 解析检查报告\n")
	fmt.Fprintf(&b, "生成时间：%s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "运行环境：%s/%s  Go %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Fprintf(&b, "总计 %d 个文件，失败 %d 个，用时 %v\n", total, len(fails), elapsed.Round(time.Millisecond))
	fmt.Fprintf(&b, "\n%s\n\n", strings.Repeat("=", 72))

	for i, r := range fails {
		fmt.Fprintf(&b, "【%d】%s\n", i+1, r.Path)
		fmt.Fprintf(&b, "  大小：%d 字节（%.2f MB）\n", r.Size, float64(r.Size)/1048576)
		fmt.Fprintf(&b, "  用时：%v\n", r.Elapsed.Round(time.Millisecond))
		fmt.Fprintf(&b, "  错误：%v\n", r.Err)
		// 错误类型也打一下，方便归类
		fmt.Fprintf(&b, "  类型：%T\n", r.Err)
		fmt.Fprintf(&b, "\n%s\n\n", strings.Repeat("-", 72))
	}

	// 失败按错误文本归类，看是不是同一个原因
	type stat struct {
		msg   string
		count int
		files []string
	}
	byMsg := map[string]*stat{}
	for _, r := range fails {
		k := r.Err.Error()
		if len(k) > 60 {
			k = k[:60]
		}
		s, ok := byMsg[k]
		if !ok {
			s = &stat{msg: k}
			byMsg[k] = s
		}
		s.count++
		s.files = append(s.files, filepath.Base(r.Path))
	}
	fmt.Fprintf(&b, "按错误归类\n%s\n\n", strings.Repeat("=", 72))
	type kv struct {
		k string
		v *stat
	}
	var arr []kv
	for k, v := range byMsg {
		arr = append(arr, kv{k, v})
	}
	sort.Slice(arr, func(i, j int) bool { return arr[i].v.count > arr[j].v.count })
	for _, e := range arr {
		fmt.Fprintf(&b, "%d 个：%s\n", e.v.count, e.v.msg)
		for _, f := range e.v.files {
			fmt.Fprintf(&b, "    %s\n", f)
		}
		fmt.Fprintln(&b)
	}

	return os.WriteFile(path, []byte(b.String()), 0o644)
}
