package main

import "runtime"

// Version 客户端版本号（beta 线）。
//
// 规则：所有测试/发布产物统一带这个版本号，
// 界面上显示为「nc <Version>」，`-v` / `-version` 也输出同一串。
//
// 1.0.5 beta5 —— 2026-12-13
// 这一版把 beta4 之后的所有改动收进来：导入链路的方块落地修复（beta4 的主体）、
// 启动横幅改成 NcBuilder 字符画、以及用户视角测试发现的 12 个 UX 问题。
const Version = "1.0.5 beta5"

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
