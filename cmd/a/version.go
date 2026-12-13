package main

import "runtime"

// Version 客户端版本号（beta 线）。
//
// 规则：所有测试/发布产物统一带这个版本号，
// 界面上显示为「nc <Version>」，`-v` / `-version` 也输出同一串。
//
// 1.0.4 beta4 —— 2026-12-13
// 这一版主要修导入链路上的方块落地问题：
//
//	· 方块表 4048 个 (id,data) 组合全部对齐 1.21.130，0 个错误名
//	· tp 后等待从 120ms 提到 2s（低于 1s 会整条 fill 失败）
//	· 常加载区改成滚动单实例，且这个服不支持 add 时自动降级
//	· load 默认走旧算法（逐条等回执），盲发算法改成 NC_LOAD_FAST=1 显式开启
const Version = "1.0.4 beta4"

// BuildTime 构建时间，由编译参数注入：
//
//	go build -ldflags "-X main.BuildTime=2026-12-13T20:35:12+08:00"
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
