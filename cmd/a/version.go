package main

import "runtime"

// Version 客户端版本号（beta 线）。
//
// 规则：所有测试/发布产物统一带这个版本号，
// 界面上显示为「nc <Version>」，`-v` / `-version` 也输出同一串。
//
// 1.0.6 beta6 —— 2026-12-14
// 方块表从 1.19 补到 1.21.130（54.6% -> 99.3%），BDX 的状态名转换补齐，
// 以及导入过程的四个交互修复：进度条停在 99%、进服期间输入不提示、
// 提示符被进度条覆盖、清理掉落物的失败计入失败数。
const Version = "1.0.6 beta6"

// BuildTime 构建时间，由编译参数注入：
//
//	go build -ldflags "-X main.BuildTime=2026-12-13T22:50:12+08:00"
//
// 不注入时显示 dev —— 提醒这是本地随手编的，不是正式产物。
var BuildTime = "dev"

// BuildInfo 供 -v 输出的完整版本串：版本号 + 构建时间 + 平台
func BuildInfo() string {
	return Version + "\n构建时间：" + BuildTime + "\n目标平台：" + buildPlatform()
}

// buildPlatform 当前二进制编译时的目标平台
func buildPlatform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}
