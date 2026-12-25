package dial

// 按 uuid 精确匹配的命令回执。
//
// 为什么需要：交互命令（REPL 的 /xxx）只看「时间窗口」会串台 --
// 服务端回执有延迟，上一条命令的文本可能在下一条命令的窗口里到达。
// 每条 AI 命令都带一个 uuid，服务端回执里会原样带回来，用它匹配才准。

import (
	"sync"
	"time"

	"nc/internal/netease"
)

// cmdEchoWaiter 一次等待
type cmdEchoWaiter struct {
	uuid string
	cmd  string
	ch   chan cmdEchoEvent
}

// cmdEchoEvent 一条回执事件
type cmdEchoEvent struct {
	UUID      string
	Cmd       string
	Msg       string
	OK        bool
	HasResult bool
	HasMsg    bool
}

var (
	echoWaitersMu sync.Mutex
	echoWaiters   = map[string]*cmdEchoWaiter{}
)

// registerEchoWaiter 注册一个 uuid 的等待者
func registerEchoWaiter(uuid, cmd string) *cmdEchoWaiter {
	w := &cmdEchoWaiter{uuid: uuid, cmd: cmd, ch: make(chan cmdEchoEvent, 32)}
	echoWaitersMu.Lock()
	echoWaiters[uuid] = w
	echoWaitersMu.Unlock()
	return w
}

// unregisterEchoWaiter 注销
func unregisterEchoWaiter(uuid string) {
	echoWaitersMu.Lock()
	delete(echoWaiters, uuid)
	echoWaitersMu.Unlock()
}

// dispatchEcho 把回执投递给对应的等待者（由 heartbeatLoop 调用）
//
// 匹配顺序：
//  1. 带 uuid -> 只认这个 uuid，认不到就丢弃（这条回执不是我们等的）
//  2. 不带 uuid（Output 事件通常只有命令名）-> 按命令原文匹配
//  3. 既没 uuid 也没命令名 -> 只有唯一等待者时才认领
func dispatchEcho(e cmdEchoEvent) {
	echoWaitersMu.Lock()
	var target *cmdEchoWaiter
	switch {
	case e.UUID != "":
		target = echoWaiters[e.UUID]
	case e.Cmd != "":
		for _, w := range echoWaiters {
			if w.cmd == e.Cmd {
				target = w
				break
			}
		}
	default:
		// 既没有 uuid 也没有命令名：只有一个等待者时才敢认领
		n := 0
		for _, w := range echoWaiters {
			target = w
			n++
		}
		if n != 1 {
			target = nil
		}
	}
	echoWaitersMu.Unlock()
	if target == nil {
		return
	}
	select {
	case target.ch <- e:
	default:
	}
}

// SendCommandResult 发一条命令并按 uuid 等回执
//
// 返回：文本（可能为空）、executeResult、是否收到结果、耗时
func (c *Conn) SendCommandResult(cmd string, timeout time.Duration) (msg string, ok, hasResult bool, elapsed time.Duration) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if c.legacyCommand {
		_ = c.SendCommandRequest(cmd)
		return "", false, false, 0
	}
	uuid := netease.NewUUID()
	payload, err := netease.EncodeAICommand(cmd, uuid)
	if err != nil {
		return "", false, false, 0
	}
	w := registerEchoWaiter(uuid, cmd)
	defer unregisterEchoWaiter(uuid)

	start := time.Now()
	if err := c.inner.WritePacket(&rawPacket{
		id:      uint32(netease.PyRpcPacketID),
		payload: payload,
	}); err != nil {
		c.MarkDead()
		return "", false, false, time.Since(start)
	}
	c.aiCmdSent++
	c.cmdByUUID.Store(uuid, cmd)

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	// 只收到 executeResult 时，多等一会儿看文本是否追上
	var grace *time.Timer
	var graceC <-chan time.Time
	for {
		select {
		case e := <-w.ch:
			if e.HasResult {
				ok, hasResult = e.OK, true
			}
			if e.HasMsg && e.Msg != "" {
				return e.Msg, ok, hasResult, time.Since(start)
			}
			if hasResult && grace == nil {
				grace = time.NewTimer(700 * time.Millisecond)
				graceC = grace.C
			}
		case <-graceC:
			return "", ok, hasResult, time.Since(start)
		case <-deadline.C:
			return "", ok, hasResult, time.Since(start)
		}
	}
}

// SendCommandCheck sends one command and returns as soon as the server's
// executeResult echo arrives. Unlike SendCommandResult it does not wait an
// extra grace period for text, which makes it suitable for high-throughput
// receipt-aware placement and for prefill-stone/clear barriers.
func (c *Conn) SendCommandCheck(cmd string, timeout time.Duration) (ok, hasResult bool, err error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if c.legacyCommand {
		if e := c.SendCommand(cmd); e != nil {
			return false, false, e
		}
		return true, false, nil
	}
	uuid := netease.NewUUID()
	payload, e := netease.EncodeAICommand(cmd, uuid)
	if e != nil {
		return false, false, e
	}
	w := registerEchoWaiter(uuid, cmd)
	defer unregisterEchoWaiter(uuid)
	if e := c.inner.WritePacket(&rawPacket{id: uint32(netease.PyRpcPacketID), payload: payload}); e != nil {
		c.MarkDead()
		return false, false, e
	}
	c.aiCmdSent++
	c.cmdByUUID.Store(uuid, cmd)
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case ev := <-w.ch:
			if ev.HasResult {
				return ev.OK, true, nil
			}
		case <-deadline.C:
			return false, false, nil
		}
	}
}
