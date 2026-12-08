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
	fmt.Printf("\r\x1b[K%s", uiFit(fmt.Sprintf(format, args...)))
}

// uiTakeover 强制接管进度行（导出/自检这类阶段优先显示）。
func uiTakeover(owner, format string, args ...any) {
	if !uiTTY {
		return
	}
	uiMu.Lock()
	defer uiMu.Unlock()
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
	if uiTTY && uiOwner != "" {
		fmt.Print("\r\x1b[K")
	}
	uiOwner = ""
	fmt.Printf(format+"\n", args...)
	uiMu.Unlock()
}
