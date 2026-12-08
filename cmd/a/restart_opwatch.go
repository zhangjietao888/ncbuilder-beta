// restart 命令
package main

import (
	"fmt"
	"time"
)

// cmdRestart 用上次的服务器和账号重新进服。
//
// 用法：在 REPL 里输入 restart 一个词就够了。
//
// 它做的事：
//  1. 断掉当前连接
//  2. 用缓存的 serverCode + cred 重新走一遍「换链 → 拿地址 → 连接」
//  3. 进服后等命令通道就绪
//
// 不改账号、不改服务器 —— 这两样都是启动时定下来的，存在 a.cred 和 a.serverCode 里。
func (a *App) cmdRestart() error {
	if a.serverCode == "" {
		return fmt.Errorf("还不知道要进哪个服：先正常进一次服，restart 才能记住它")
	}
	if a.cred == nil {
		return fmt.Errorf("没有可用的登录凭据：先用账号登录一次")
	}
	if a.busy.Load() {
		return fmt.Errorf("正在导入，先输入 stop 再 restart")
	}
	// 任务可能处在退避等待 / 重连阶段：busy 已置回 false，但任务还活着。
	// 这时 restart 会把任务正要用的会话掐掉，必须一起拦。
	if importRunning() {
		return fmt.Errorf("还有导入任务没结束（可能在重试），先输入 stop 再 restart")
	}

	// 与看门狗的重连串行：否则两边同时 connect，会多建一条会话（泄漏）
	a.reconnectMu.Lock()
	defer a.reconnectMu.Unlock()
	fmt.Printf("  重新进服：租赁服 %s，账号 %s\n", a.serverCode, a.credAccount())
	start := time.Now()

	a.close()
	time.Sleep(time.Second)

	conn, err := a.connect()
	if err != nil {
		return fmt.Errorf("连接失败: %w", err)
	}
	a.conn = conn

	fmt.Printf("  已重新进服（用时 %v）\n", time.Since(start).Round(time.Millisecond))
	a.afterReconnect()
	return nil
}

// credAccount 返回给人看的账号（手机号脱敏只留后 4 位）
func (a *App) credAccount() string {
	if a.cred == nil {
		return "(未知)"
	}
	if a.cred.Account == "" {
		return "(一键登录)"
	}
	s := a.cred.Account
	if len(s) > 8 && s[0] >= '0' && s[0] <= '9' {
		// 手机号
		return "****" + s[len(s)-4:]
	}
	// 邮箱：只留 @ 前第一位和后两位
	if i := indexByte(s, '@'); i > 2 {
		return string(s[0]) + "***" + s[i-1:i] + s[i:]
	}
	return s
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}
