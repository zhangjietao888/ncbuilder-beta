package main

import "runtime"

// Version 客户端版本号。
//
// 规则：所有测试/发布产物统一带这个版本号，
// 界面上显示为「nc <Version>」，`-v` / `-version` 也输出同一串。
//
// 版本号约定：beta 版本号 = 正式版版本号 + " betaN"。
// 平时改代码不更新版本号；只有同步到 GitHub 的 beta 线（ncbuilder-beta
// 仓库）时才更新版本号（1.0.2 beta1 → 1.0.2 beta2 …）。
//
// 1.0.2 beta7 —— 2026-12-28
// 汇总：类型化 Bedrock 布尔状态；门/铁砧/小麦/床转换与依赖分阶段放置；
// 容器 NBT 降级、命令方块 staging、未读回确认统计；离线 NBT 比较与审计。
// 本版明确保留未解决的容器复杂 NBT、旗帜图案、告示牌、改名及部分方块缺失问题。
//
// 1.0.2 beta6 —— 2026-12-27
// 修复 legacy_data / Sponge 流式调色板未规范化；保留 Bedrock 状态命名空间；
// Bedrock布尔状态按 true/false 输出，恢复楼梯/门/灯具等状态；批量中先 TP 到目标片，再建常加载区，再预清空/放置；
// 单栋掉线或异常记失败并跳过，下一栋前先确保重连，单栋 load 重试行为不变。
//
// 1.0.2 beta5 —— 2026-12-26
// 批量执行中服务器静默断开：保存在途队列与原因，重进服后自动恢复；仅止于该场景。
// 启动续导准确区分批量/单栋；用户界面统一标准导入，移除 load1 公开别名和旧算法字样。
//
// 1.0.2 beta4 —— 2026-12-26
// 批量断线重连续导当前建筑（不再误跳过）；每次批次统计清零；
// load 行内可选 --prefill=on|off / --no-prefill，选择随断点保存。
//
// 1.0.2 beta3 —— 2026-12-26
// 实验性 nc 内置批量导入对话框：逐行排队，同连接顺序导入，异常记录后继续。
//
// 1.0.2 beta2 —— 2026-12-25
// 删除 load/load1 自动导出检查；补齐官方 NBT/AuthInput 抓包分析工具与实验性铁砧请求路径。
//
// 1.0.2 beta1 —— 2026-12-18（基于 1.0.1 = 旧 beta6 的修复）
// 修复登录态失效 + 账号命中安全验证时的死循环，并把验证地址打印给用户：
//   - AsAPIError 改用 errors.As：包装过的风控错误不再被误判成网络错误
//   - 保存的密码重登复用首次登录的安全验证提示
//   - 重登失败立即停下，不再拿旧 token 去检索再触发一次重登
//   - 登录 403 响应里的 verify_url 解析出来并打印，用户浏览器完成验证后回车重试
const Version = "1.0.2 beta7"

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
