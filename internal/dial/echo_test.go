package dial

import (
	"testing"
)

// resetEchoWaiters 清空全局等待者表（每个用例开始前调用）
func resetEchoWaiters() {
	echoWaitersMu.Lock()
	echoWaiters = map[string]*cmdEchoWaiter{}
	echoWaitersMu.Unlock()
}

// drain 取走等待者当前收到的所有事件（不阻塞）
func drain(w *cmdEchoWaiter) []cmdEchoEvent {
	var out []cmdEchoEvent
	for {
		select {
		case e := <-w.ch:
			out = append(out, e)
		default:
			return out
		}
	}
}

// TestEchoMatchByUUID uuid 能精确命中
func TestEchoMatchByUUID(t *testing.T) {
	resetEchoWaiters()
	a := registerEchoWaiter("uuid-a", "list")
	b := registerEchoWaiter("uuid-b", "gamerule sendcommandfeedback")
	defer resetEchoWaiters()

	dispatchEcho(cmdEchoEvent{UUID: "uuid-b", Cmd: "gamerule sendcommandfeedback", Msg: "b", HasMsg: true})

	if got := drain(b); len(got) != 1 || got[0].Msg != "b" {
		t.Fatalf("b 应该收到 1 条，实际 %+v", got)
	}
	if got := drain(a); len(got) != 0 {
		t.Fatalf("a 不该收到任何事件，实际 %+v", got)
	}
}

// TestEchoMatchByCmd 没有 uuid 时按命令原文匹配
func TestEchoMatchByCmd(t *testing.T) {
	resetEchoWaiters()
	a := registerEchoWaiter("uuid-a", "list")
	b := registerEchoWaiter("uuid-b", "testforblock 1 2 3 stone")
	defer resetEchoWaiters()

	// 服务端只带回命令名，没有 uuid
	dispatchEcho(cmdEchoEvent{Cmd: "testforblock 1 2 3 stone", Msg: "找到了", HasMsg: true})

	if got := drain(b); len(got) != 1 || got[0].Msg != "找到了" {
		t.Fatalf("b 应该收到，实际 %+v", got)
	}
	if got := drain(a); len(got) != 0 {
		t.Fatalf("a 不该收到，实际 %+v", got)
	}
}

// TestEchoMatchSingleWaiter 既无 uuid 又无命令名时，只有一个等待者才认领
func TestEchoMatchSingleWaiter(t *testing.T) {
	resetEchoWaiters()
	a := registerEchoWaiter("uuid-a", "list")
	defer resetEchoWaiters()

	dispatchEcho(cmdEchoEvent{Msg: "only", HasMsg: true})
	if got := drain(a); len(got) != 1 || got[0].Msg != "only" {
		t.Fatalf("唯一等待者应该收到，实际 %+v", got)
	}

	// 两个等待者时不该乱认领
	resetEchoWaiters()
	a = registerEchoWaiter("uuid-a", "list")
	b := registerEchoWaiter("uuid-b", "status")
	defer resetEchoWaiters()
	dispatchEcho(cmdEchoEvent{Msg: "ambiguous", HasMsg: true})
	if got := drain(a); len(got) != 0 {
		t.Fatalf("有歧义时不该投给 a，实际 %+v", got)
	}
	if got := drain(b); len(got) != 0 {
		t.Fatalf("有歧义时不该投给 b，实际 %+v", got)
	}
}

// TestEchoMatchUnknownUUID 未知 uuid 不投递
func TestEchoMatchUnknownUUID(t *testing.T) {
	resetEchoWaiters()
	a := registerEchoWaiter("uuid-a", "list")
	defer resetEchoWaiters()

	dispatchEcho(cmdEchoEvent{UUID: "uuid-zzz", Cmd: "list", Msg: "别的会话", HasMsg: true})
	if got := drain(a); len(got) != 0 {
		t.Fatalf("未知 uuid 不该投给 a（应按 uuid 命中后失败），实际 %+v", got)
	}
}

// TestEchoNoWaiter 没有等待者时不 panic
func TestEchoNoWaiter(t *testing.T) {
	resetEchoWaiters()
	dispatchEcho(cmdEchoEvent{UUID: "x", Msg: "y", HasMsg: true})
	// 到这儿没 panic 就算过
}

// TestUnregisterEchoWaiter 注销后再派发不投递
func TestUnregisterEchoWaiter(t *testing.T) {
	resetEchoWaiters()
	a := registerEchoWaiter("uuid-a", "list")
	unregisterEchoWaiter("uuid-a")
	defer resetEchoWaiters()

	dispatchEcho(cmdEchoEvent{UUID: "uuid-a", Msg: "late", HasMsg: true})
	if got := drain(a); len(got) != 0 {
		t.Fatalf("注销后不该再收到，实际 %+v", got)
	}
}
