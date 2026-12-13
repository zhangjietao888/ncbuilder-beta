package main

// 启动横幅。
//
// 参考 neomega 那套：一个大标题、一个外框、几行以 "> " 开头的元信息。
// 目的不是好看，是让用户一眼看清「跑的是哪个版本、编于何时、哪些开关是开的」。
//
// 设计约束：
//   - 外框内宽 66 格，加两侧边框和缩进总共 70 格，80 列终端正好放得下。
//   - 窄终端（< 76 列）或非 TTY 时退化成一行简版。
//   - 中文按 2 格算，用 displayWidth 处理。
//   - NC_BANNER=full / short 可强制指定，排查对齐问题时用。

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// bannerWidth 外框内宽（═ 的个数）
const bannerWidth = 66

// ncArt 大标题。用块字符，终端里占 1 格。
var ncArt = []string{
	`███╗   ██╗ ██████╗ `,
	`████╗  ██║██╔════╝ `,
	`██╔██╗ ██║██║      `,
	`██║╚██╗██║██║      `,
	`██║ ╚████║╚██████╗ `,
	`╚═╝  ╚═══╝ ╚═════╝ `,
}

// banner() 打完整横幅
func banner() {
	switch os.Getenv("NC_BANNER") {
	case "short":
		bannerShort()
		return
	case "full":
		// 往下走完整版，不检查 TTY
	default:
		if !isTTY() || uiTermWidth() < bannerWidth+10 {
			bannerShort()
			return
		}
	}

	// 顶部
	fmt.Println()
	fmt.Println("  \x1b[36m╔" + strings.Repeat("═", bannerWidth) + "╗\x1b[0m")

	// 大标题
	for _, a := range ncArt {
		pad := bannerWidth - 2 - displayWidth(a)
		if pad < 0 {
			pad = 0
		}
		fmt.Printf("  \x1b[36m║\x1b[0m \x1b[1m%s\x1b[0m%s \x1b[36m║\x1b[0m\n", a, strings.Repeat(" ", pad))
	}

	// 分隔线
	fmt.Println("  \x1b[36m╠" + strings.Repeat("═", bannerWidth) + "╣\x1b[0m")

	// 框内副标题
	frameLine := func(text string) {
		pad := bannerWidth - 2 - displayWidth(text)
		if pad < 0 {
			pad = 0
		}
		fmt.Printf("  \x1b[36m║\x1b[0m %s%s \x1b[36m║\x1b[0m\n", text, strings.Repeat(" ", pad))
	}
	frameLine("\x1b[1mnc\x1b[0m " + Version + " · 我的世界机器人客户端")
	frameLine("网易中国版 · 租赁服 · 建筑导入 / 导出")
	frameLine("BDX / SCHEM / SCHEMATIC / MCWORLD  ->  MCWORLD")

	// 底部
	fmt.Println("  \x1b[36m╚" + strings.Repeat("═", bannerWidth) + "╝\x1b[0m")

	// 框外元信息：都以 "> " 开头
	fmt.Println()
	meta("build  ", BuildTime)
	meta("target ", runtime.Version()+" · "+buildPlatform())
	meta("var    ", varSummary())
	fmt.Println()
}

// bannerShort 简版横幅（非 TTY 或窄终端）
func bannerShort() {
	fmt.Printf("nc %s · 我的世界机器人客户端\n", Version)
	fmt.Printf("  build %s · %s\n", BuildTime, buildPlatform())
}

// meta 打一行 "> 标签 值"
func meta(label, value string) {
	fmt.Printf("  \x1b[36m>\x1b[0m \x1b[90m%s\x1b[0m %s\n", label, value)
}

// varSummary 当前启用的开关。
//
// 和 neomega 的 var 行一个用意：排查问题时先看这一行，
// 比翻环境变量快，也能确认自己没设错。
func varSummary() string {
	on := func(name string, v bool) string {
		if v {
			return "\x1b[90m" + name + "\x1b[0m[\x1b[32myes\x1b[0m]"
		}
		return "\x1b[90m" + name + "\x1b[0m[\x1b[33mno\x1b[0m]"
	}
	fast := os.Getenv("NC_LOAD_FAST") != ""
	return strings.Join([]string{
		on("legacy", !fast),
		on("fast", fast),
		on("faillog", os.Getenv("NC_LOG_FAIL") != ""),
		on("netlog", os.Getenv("NC_LOG_NET") != ""),
		on("keep", os.Getenv("NC_LEGACY_KEEP") != ""),
	}, " ")
}

// isTTY stdout 是不是字符设备。管道喂输入时是 false，
// 这时打简版横幅，免得把日志刷满。
func isTTY() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
