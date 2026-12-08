package dial

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestDeadFlag 断线标记与静默时长
func TestDeadFlag(t *testing.T) {
	flag := new(atomic.Bool)
	c := &Conn{dead: flag}

	if c.Dead() {
		t.Fatal("刚建好不该是断开状态")
	}
	c.MarkDead()
	if !c.Dead() {
		t.Fatal("MarkDead 之后应该是断开状态")
	}

	// IdleFor：没收到过包时返回 0
	c2 := &Conn{}
	if d := c2.IdleFor(); d != 0 {
		t.Fatalf("没收到过包应返回 0，实际 %v", d)
	}
	// 手动写一个过去的时间，应该能算出静默时长
	c2.lastRecv.Store(time.Now().Add(-45 * time.Second).UnixNano())
	if d := c2.IdleFor(); d < 44*time.Second || d > 46*time.Second {
		t.Fatalf("静默时长应约 45s，实际 %v", d)
	}
}

// TestSendCommandOnDeadConn 连接断开后发命令必须报错（导入要靠这个停下来）
func TestSendCommandOnDeadConn(t *testing.T) {
	flag := new(atomic.Bool)
	flag.Store(true)
	c := &Conn{dead: flag}
	if err := c.SendCommand("say hi"); err == nil {
		t.Fatal("断开的连接发命令应该返回错误")
	}
}
