package main

// 终端进度行仲裁。
//
// 背景：导入进度条、导出进度条、NBT 趟进度、自检导出进度原来是各自
// fmt.Printf("\r...") 抢同一行：两个进度同时跑时会互相覆盖、留下残影，
// 在日志/管道里更是每次刷新都变成一行，直接刷屏。
//
// 这里做两件事：
//   1. 同一时刻只允许一个进度占用终端那一行（owner 互斥）；
//      uiRender 是普通进度（谁先占谁用），uiTakeover 是强制接管
//     （导出/自检优先，其它进度自动让位）；
//   2. 标准输出不是终端（被重定向/管道/日志）时，进度行全部不打印，
//     只保留正常日志，避免日志文件被进度填充。
//
// 结论：终端里所有进度加起来永远只占一行。

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	uiMu    sync.Mutex
	uiOwner string
	uiLast  time.Time
	uiTTY   = isTerminal(os.Stdout)

	// uiPromptShown 提示符当前是否占着一行。
	//
	// 进度条用 \r 原地刷新，如果它跟提示符共用一行，等用户敲命令时
	// 进度条会不停把 "nc> " 覆盖掉 —— 用户看到的是满屏进度，以为
	// 导入期间不能输入命令。这里让进度条在提示符存在时另起一行。
	uiPromptShown bool

	// uiPromptPending 提示符刚打完、还没真正换行，下一帧进度要先换行
	uiPromptPending bool

	// uiModal 为真时处于批量导入对话框：冻结进度行刷新，并暂存后台的
	// 完成行，关闭对话框后再输出，保证输入区完整干净。
	uiModal     bool
	uiModalBack []string
)

// uiTermWidth 终端列数（测试里可替换）。
var uiTermWidth = termWidth

// uiMinInterval 两次进度刷新的最小间隔。
//
// 导出回调是按区块/方块粒度调的，一次自检导出能调几千次；
// 就算只画同一行，几千次转义序列写终端也会拖慢（尤其是 Termux）。
// 这里做 100ms 节流：人眼看不出一秒十次和一秒六十次的区别。
const uiMinInterval = 100 * time.Millisecond

// stripANSI 去掉颜色转义，用于计算显示宽度。
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) {
				c := s[j]
				j++
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
					break
				}
			}
			i = j - 1
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// runeWidth 估算一个字符在终端里的列数（中文/全角算 2）。
func runeWidth(r rune) int {
	if r == 0 {
		return 0
	}
	if r < 0x20 {
		return 0
	}
	switch {
	case r >= 0x1100 && r <= 0x115f,
		r >= 0x2e80 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe6f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1faff:
		return 2
	}
	return 1
}

// displayWidth 一段（可能带 ANSI 的）文本在终端里的显示列数。
func displayWidth(s string) int {
	w := 0
	for _, r := range stripANSI(s) {
		w += runeWidth(r)
	}
	return w
}

// uiFit 保证一行不超过终端宽度，超了按显示宽度截断并补省略号。
// 这是「不刷屏」的最后一道保险：任何进度行都不会折行。
func uiFit(s string) string {
	limit := uiTermWidth() - 1
	if limit < 20 {
		limit = 20
	}
	if displayWidth(s) <= limit {
		return s
	}
	var b strings.Builder
	w := 0
	for _, r := range stripANSI(s) {
		rw := runeWidth(r)
		if w+rw > limit-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String() + "…"
}

// uiThrottled 判断这次刷新是否该跳过（调用方持有 uiMu）。
func uiThrottled() bool {
	return !uiLast.IsZero() && time.Since(uiLast) < uiMinInterval
}

// uiRender 更新进度行。已有别的 owner 占用时直接忽略（让位）。
func uiRender(owner, format string, args ...any) {
	if !uiTTY {
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiModal {
		return
	}
	if uiOwner != "" && uiOwner != owner {
		// 旧进度条超过 2 秒没刷新，视为已结束（例如解析进度完成后
		// 没有显式收尾），让新进度接管，避免一直占着这一行。
		if time.Since(uiLast) < 2*time.Second {
			return
		}
	}
	if uiThrottled() {
		return
	}
	uiOwner = owner
	uiLast = time.Now()
	// 提示符还在等输入：先换行，别覆盖它
	if uiPromptShown && uiPromptPending {
		fmt.Print("\n")
		uiPromptPending = false
	}
	fmt.Printf("\r\x1b[K%s", uiFit(fmt.Sprintf(format, args...)))
}

// uiTakeover 强制接管进度行（导出/自检这类阶段优先显示）。
func uiTakeover(owner, format string, args ...any) {
	if !uiTTY {
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiModal {
		return
	}
	if uiThrottled() {
		return
	}
	uiOwner = owner
	uiLast = time.Now()
	fmt.Printf("\r\x1b[K%s", uiFit(fmt.Sprintf(format, args...)))
}

// uiRelease 释放进度行；只有占用者本人能释放。
func uiRelease(owner string) {
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiOwner == owner {
		uiOwner = ""
	}
}

// uiClearLine 把进度行清干净并释放（导出结束时用，避免残留字符）。
func uiClearLine(owner string) {
	if !uiTTY {
		uiRelease(owner)
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiOwner != owner {
		return
	}
	fmt.Print("\r\x1b[K")
	uiOwner = ""
}

// uiEndLine 结束进度行并输出一行普通文本（自动换行）。
// 不是终端时也照常输出（这行是结果信息，不是进度刷新）。
func uiEndLine(format string, args ...any) {
	uiMu.Lock()
	if uiModal {
		uiModalBack = append(uiModalBack, fmt.Sprintf(format, args...))
		uiMu.Unlock()
		return
	}
	if uiTTY && uiOwner != "" {
		fmt.Print("\r\x1b[K")
	}
	uiOwner = ""
	fmt.Printf(format+"\n", args...)
	uiMu.Unlock()
}

// uiRenderForce 同 uiRender，但跳过节流。
//
// 用于「最后一帧」：解析/导出完成时那一下 100% 必须画出来，
// 否则被 100ms 节流挡掉，用户看到的是停在 99% 然后消失。
func uiRenderForce(owner, format string, args ...any) {
	if !uiTTY {
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiModal {
		return
	}
	uiOwner = owner
	uiLast = time.Now()
	fmt.Printf("\r\x1b[K%s", uiFit(fmt.Sprintf(format, args...)))
}

// uiSuspend 在打印普通输出前调用：把当前进度行清掉并暂停。
//
// 为什么需要：进度条用 \r 原地刷新，如果它下面还有输出（比如 REPL 的
// 提示符行、用户输入的命令回显），刷新时会把那些内容覆盖掉。用户看到
// 的是「输完命令回车，提示符不见了，只剩进度条」。
//
// 用法：
//
//	ok := uiSuspend()     // 清行，返回之前是否有进度在显示
//	fmt.Println("...")   // 正常输出
//	uiResume(ok)         // 有的话重画
func uiSuspend() bool {
	if !uiTTY {
		return false
	}
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiOwner == "" {
		return false
	}
	fmt.Print("\r\x1b[K")
	owner := uiOwner
	uiOwner = ""
	return owner != ""
}

// uiResume 恢复上一个进度行（重新渲染一遍由调用方负责）。
func uiResume(had bool) {
	if !had {
		return
	}
	uiMu.Lock()
	uiLast = time.Time{}
	uiMu.Unlock()
}

// uiPrintln 在进度条存在时先清行再打印，然后留空让下一帧自己重画。
//
// 这是替代裸 fmt.Println 的安全版本：REPL 的回显、命令结果、
// 提示信息都该走它，否则进度条刷新会把它们吃掉。
func uiPrintln(a ...any) {
	had := uiSuspend()
	fmt.Println(a...)
	uiResume(had)
}

// uiPrintf 同 uiPrintln，格式化版本。
func uiPrintf(format string, args ...any) {
	had := uiSuspend()
	fmt.Printf(format, args...)
	uiResume(had)
}

// uiPrompt 打印 REPL 提示符。
//
// 走这里而不是裸 fmt.Print：要让 uibar 知道「这一行现在是提示符」，
// 后续进度刷新会另起一行，不会把提示符盖掉。
func uiPrompt(s string) {
	uiMu.Lock()
	if uiModal {
		uiMu.Unlock()
		return
	}
	uiPromptShown = true
	uiPromptPending = true
	uiMu.Unlock()
	fmt.Print(s)
}

// uiModalEnter 进入独立对话框模式：清掉进度行并暂停所有进度刷新。
func uiModalEnter() {
	uiMu.Lock()
	defer uiMu.Unlock()
	if uiTTY && uiOwner != "" {
		fmt.Print("\r\x1b[K")
	}
	uiOwner = ""
	uiModal = true
}

// uiModalLeave 退出对话框，补出后台完成行，下一帧恢复进度显示。
func uiModalLeave() {
	uiMu.Lock()
	uiModal = false
	lines := uiModalBack
	uiModalBack = nil
	uiLast = time.Time{}
	uiMu.Unlock()
	for _, line := range lines {
		fmt.Println(line)
	}
}

// uiPromptDone 用户已经输入完（回车），提示符不再占位。
func uiPromptDone() {
	uiMu.Lock()
	uiPromptShown = false
	uiPromptPending = false
	uiMu.Unlock()
	if uiTTY {
		fmt.Print("\r\x1b[K")
	}
}
