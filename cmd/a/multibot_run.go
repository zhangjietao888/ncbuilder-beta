package main

// runMultiBot 多机器人测试入口（A 解析地址 / B 只按地址入服）。
//
// 参数：
//
//	-resolve-only     只跑 A：登录 -> 检索 -> 换链 -> 拿地址，打印后退出
//	-bots N           A 拿到地址后，起 N 个 B 直接入服
//	-bots-serial      串行启动 B（排查用）
//	-addr host:port   跳过 world-enter，直接用给定地址（可配合 -bots）

import (
	"fmt"
	"os"
	"time"

	"nc/internal/dial"
	"nc/internal/naccount"
)

func (a *App) runMultiBot(resolveOnly bool, n int, serial bool) error {
	cred := naccount.LoadCredential()
	if a.cred != nil {
		cred = a.cred
	}
	if cred == nil {
		return fmt.Errorf("没有登录凭据：先正常登录一次，或用 -u/-P")
	}

	logf := func(f string, args ...any) { fmt.Printf("  "+f+"\n", args...) }

	var addr *ServerAddress
	if a.addrOverride != "" {
		var err error
		addr, err = ParseServerAddress(a.addrOverride, cred.ServerID, cred.ChainJSON)
		if err != nil {
			return err
		}
	} else {
		var err error
		addr, err = ResolveAddressVerbose(cred, a.serverCode, a.serverPass, logf)
		if err != nil {
			if cached := CachedAddress(cred, a.serverCode); cached != nil {
				logf("%v", err)
				logf("  复用上次缓存的地址：%s", cached.HostPort())
				addr = cached
			} else {
				return err
			}
		}
	}

	if resolveOnly {
		fmt.Printf("  地址：%s\n  server_id：%s\n  链长度：%d 字节\n",
			addr.HostPort(), addr.ServerID, len(addr.Chain))
		if err := PersistResolved(cred, addr); err != nil {
			logf("（写凭据失败，继续：%v）", err)
		}
		return nil
	}

	if err := PersistResolved(cred, addr); err != nil {
		logf("（写凭据失败，继续：%v）", err)
	}

	opt := dial.Options{
		Timeout: 60 * time.Second, AutoHeartbeat: true,
		ForceSpawnInit: true, SkipMCPCheck: true,
		AutoSubChunk: !a.noSubChunk, PacketDelay: 150 * time.Millisecond,
		Logf: func(f string, args ...any) {
			if os.Getenv("NC_LOG_NET") != "" {
				fmt.Print("  [net] " + fmt.Sprintf(f, args...) + "\n")
			}
		},
	}
	specs, err := BotSpecs(addr, n, opt)
	if err != nil {
		return err
	}
	ctx := a.ctx()
	var conns []*dial.Conn
	if serial {
		conns, err = StartBotSetSerial(ctx, specs)
	} else {
		conns, err = StartBotSet(ctx, specs)
	}
	defer func() {
		for _, c := range conns {
			if c != nil {
				_ = c.Close()
			}
		}
	}()
	if err != nil {
		return err
	}
	fmt.Printf("  %d 个机器人已入服（同一条链，直接 dial 地址）\n", len(conns))
	for i, c := range conns {
		if c != nil {
			fmt.Printf("    #%d 已连接\n", i+1)
		}
	}
	// 保持连接，直到进程被结束
	select {}
}
