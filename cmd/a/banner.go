package main

// 启动横幅。
//
// 三档自适应，按终端宽度自动选：
//
//	≥ 85 列   NCBUILDER 全名（字符画，79 格宽）
//	≥ 26 列   NC 两字母（字符画，20 格宽）
//	更窄／非 TTY  纯文本一行
//
// 为什么做三档：手机竖屏通常只有 40~60 列，打全名会折行成两截，
// 比简版还难看。窄屏画 NC 反而清楚。
//
// 视觉参考 neomega 的启动界面（大标题 + 外框 + 以 "> " 开头的元信息），
// 但内容和排版是 nc 自己的。

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// artNCBUILDER 全名，79 格宽
var artNCBUILDER = []string{
	`███╗   ██╗ ██████╗  ██████╗  ██╗   ██╗ ██╗ ██╗      ██████╗  ███████╗ ██████╗  `,
	`████╗  ██║ ██╔════╝  ██╔══██╗ ██║   ██║ ██║ ██║      ██╔══██╗ ██╔════╝ ██╔══██╗`,
	`██╔██╗ ██║ ██║       ██████╔╝ ██║   ██║ ██║ ██║      ██║  ██║ █████╗   ██████╔╝`,
	`██║╚██╗██║ ██║       ██╔══██╗ ██║   ██║ ██║ ██║      ██║  ██║ ██╔══╝   ██╔══██╗`,
	`██║ ╚████║ ╚██████╗  ██████╔╝ ╚██████╔╝ ██║ ███████╗ ██████╔╝ ███████╗ ██║  ██║`,
	`╚═╝  ╚═══╝  ╚═════╝  ╚═════╝   ╚═════╝  ╚═╝ ╚══════╝ ╚═════╝  ╚══════╝ ╚═╝  ╚═╝`,
}

// artNC 两字母，20 格宽
var artNC = []string{
	`███╗   ██╗ ██████╗  `,
	`████╗  ██║ ██╔════╝ `,
	`██╔██╗ ██║ ██║      `,
	`██║╚██╗██║ ██║      `,
	`██║ ╚████║ ╚██████╗ `,
	`╚═╝  ╚═══╝  ╚═════╝ `,
}

// artWidth 一组 art 的显示宽度
func artWidth(art []string) int {
	w := 0
	for _, l := range art {
		if x := displayWidth(l); x > w {
			w = x
		}
	}
	return w
}

// banner() 打横幅
func banner() {
	switch os.Getenv("NC_BANNER") {
	case "short":
		bannerText()
		return
	case "full":
		// 强制全名，不管终端多窄
		drawBanner(artNCBUILDER)
		return
	case "nc", "mid":
		// 强制两字母版
		drawBanner(artNC)
		return
	}

	if !isTTY() {
		bannerText()
		return
	}

	w := uiTermWidth()
	switch {
	case w >= artWidth(artNCBUILDER)+6:
		drawBanner(artNCBUILDER)
	case w >= artWidth(artNC)+6:
		drawBanner(artNC)
	default:
		bannerText()
	}
}

// drawBanner 画带外框的横幅。
//
// 框宽跟随 art 宽度；副标题更长时以最长那行准，
// 所以先算出所有内容行的最大宽度再画。
func drawBanner(art []string) {
	// 副标题（可能比 art 宽）
	sub := []string{
		"\x1b[1mnc\x1b[0m " + Version + " · 我的世界机器人客户端",
		"网易中国版 · 租赁服 · 建筑导入 / 导出",
	}

	// 内宽 = max(art 宽, 副标题宽) + 两侧各 1 空格
	inner := artWidth(art)
	for _, s := range sub {
		if w := displayWidth(s); w > inner {
			inner = w
		}
	}

	bar := strings.Repeat("═", inner+2)
	fmt.Println()
	fmt.Println("  \x1b[36m╔" + bar + "╗\x1b[0m")

	// art
	for _, a := range art {
		pad := inner - displayWidth(a)
		if pad < 0 {
			pad = 0
		}
		fmt.Printf("  \x1b[36m║\x1b[0m \x1b[1m%s\x1b[0m%s \x1b[36m║\x1b[0m\n", a, strings.Repeat(" ", pad))
	}

	// 分隔线 + 副标题
	fmt.Println("  \x1b[36m╠" + bar + "╣\x1b[0m")
	for _, s := range sub {
		pad := inner - displayWidth(s)
		if pad < 0 {
			pad = 0
		}
		fmt.Printf("  \x1b[36m║\x1b[0m %s%s \x1b[36m║\x1b[0m\n", s, strings.Repeat(" ", pad))
	}

	fmt.Println("  \x1b[36m╚" + bar + "╝\x1b[0m")

	// 元信息
	fmt.Println()
	meta("build ", BuildTime)
	meta("target", runtime.Version()+" · "+buildPlatform())
	meta("var   ", varSummary())
	fmt.Println()
}

// bannerText 纯文本横幅（非 TTY 或极窄终端）
func bannerText() {
	fmt.Printf("nc %s · 我的世界机器人客户端\n", Version)
	fmt.Printf("  build %s · %s\n", BuildTime, buildPlatform())
}

// meta 打一行 "> 标签 值"
func meta(label, value string) {
	fmt.Printf("  \x1b[36m>\x1b[0m \x1b[90m%s\x1b[0m %s\n", label, value)
}

// varSummary 当前启用的开关。
//
// 和 neomega 的 var 行一个用意：出问题时先看这一行，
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
// 这时打纯文本横幅，免得把日志刷满。
func isTTY() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
