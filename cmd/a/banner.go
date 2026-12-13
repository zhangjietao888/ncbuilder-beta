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

// artColors 字符画每行的颜色，从上到下做垂直渐变。
//
// 256 色序列从青（51）到品红（201），中间经过蓝紫。
// 取 6 个采样点，正好对应 6 行。
var artColors = []string{
	"\x1b[38;5;51m",  // 青
	"\x1b[38;5;45m",  // 亮青
	"\x1b[38;5;39m",  // 天蓝
	"\x1b[38;5;105m", // 蓝紫
	"\x1b[38;5;141m", // 紫
	"\x1b[38;5;201m", // 品红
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
//
// 默认始终画完整的 NCBUILDER 字符画，不管终端多宽。
// 窄终端（手机竖屏 40~60 列）会折行，但至少一眼能认出是 NcBuilder。
//
// 只有显式设置 NC_BANNER 才换样式：
//
//	NC_BANNER=short   纯文本两行（脚本/日志场景）
//	NC_BANNER=nc      只画 NC 两字母
func banner() {
	switch os.Getenv("NC_BANNER") {
	case "short":
		bannerText()
		return
	case "nc", "mid":
		drawBanner(artNC)
		return
	}
	drawBanner(artNCBUILDER)
}

// drawBanner 画带外框的横幅。
//
// 框宽跟随 art 宽度；副标题更长时以最长那行准，
// 所以先算出所有内容行的最大宽度再画。
func drawBanner(art []string) {
	// 副标题（可能比 art 宽）
	sub := []string{
		"\x1b[38;5;51m\x1b[1mnc\x1b[0m " + Version + " · 我的世界机器人客户端",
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

	// art：每行一个渐变色
	for i, a := range art {
		pad := inner - displayWidth(a)
		if pad < 0 {
			pad = 0
		}
		color := "\x1b[1m"
		if i < len(artColors) {
			color = artColors[i]
		}
		fmt.Printf("  \x1b[36m║\x1b[0m %s%s\x1b[0m%s \x1b[36m║\x1b[0m\n", color, a, strings.Repeat(" ", pad))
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

	// 元信息。只留两项：构建时间（判断是不是最新版）和目标平台。
	// 不再列内部开关 —— 用户不该为了正常使用去记 NC_LOAD_FAST / NC_LOG_FAIL 这些，
	// 程序自己按安全的默认值走。
	fmt.Println()
	meta("build ", BuildTime)
	meta("target", runtime.Version()+" · "+buildPlatform())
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

// isTTY stdout 是不是字符设备。管道喂输入时是 false，
// 这时打纯文本横幅，免得把日志刷满。
func isTTY() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
