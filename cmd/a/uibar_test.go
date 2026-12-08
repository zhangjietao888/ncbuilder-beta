package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// TestUIThrottle 验证进度行节流：100ms 内的第二次刷新被丢弃，
// 超过间隔后恢复；同时验证同一时刻只有一条进度行（owner 互斥）。
func TestUIThrottle(t *testing.T) {
	oldTTY, oldOut, oldLast, oldOwner := uiTTY, os.Stdout, uiLast, uiOwner
	defer func() {
		uiTTY, os.Stdout, uiLast, uiOwner = oldTTY, oldOut, oldLast, oldOwner
	}()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	uiTTY = true
	uiLast = time.Time{}
	uiOwner = ""
	os.Stdout = w

	uiRender("t", "FIRST")
	uiRender("t", "SECOND") // 节流：应被丢弃
	os.Stdout = oldOut
	_ = w.Close()
	out1, _ := io.ReadAll(r)
	if !strings.Contains(string(out1), "FIRST") {
		t.Fatalf("首次刷新应写出，实际 %q", string(out1))
	}
	if strings.Contains(string(out1), "SECOND") {
		t.Fatalf("100ms 内的第二次刷新应被节流，实际 %q", string(out1))
	}

	time.Sleep(120 * time.Millisecond)
	r2, w2, _ := os.Pipe()
	os.Stdout = w2
	uiRender("t", "THIRD")
	os.Stdout = oldOut
	_ = w2.Close()
	out2, _ := io.ReadAll(r2)
	if !strings.Contains(string(out2), "THIRD") {
		t.Fatalf("超过间隔后应恢复刷新，实际 %q", string(out2))
	}

	// owner 互斥：export 刚刷新过（未超 2 秒）时 load 的刷新应被忽略
	uiLast = time.Now()
	uiOwner = "export"
	r3, w3, _ := os.Pipe()
	os.Stdout = w3
	uiRender("load", "LOADBAR")
	os.Stdout = oldOut
	_ = w3.Close()
	out3, _ := io.ReadAll(r3)
	if strings.Contains(string(out3), "LOADBAR") {
		t.Fatalf("其它 owner 占用时应让位，实际 %q", string(out3))
	}
	uiOwner = ""
}

// TestUIFit 验证进度行永远不会超过终端宽度（折行会让 \r 失效、堆出刷屏）。
func TestUIFit(t *testing.T) {
	old := uiTermWidth
	defer func() { uiTermWidth = old }()
	uiTermWidth = func() int { return 40 }

	long := "[导入] " + strings.Repeat("|", 40) + " 1234 块/秒  剩余 999s"
	fit := uiFit(long)
	if w := displayWidth(fit); w > 39 {
		t.Fatalf("uiFit 后宽度 %d 超过终端 40 列：%q", w, fit)
	}
	if !strings.Contains(fit, "…") {
		t.Fatalf("超宽行应被截断并补省略号：%q", fit)
	}

	short := "[导入] 0.9%"
	if got := uiFit(short); got != short {
		t.Fatalf("不超宽的行不应改动：%q", got)
	}

	// 带 ANSI 的行按显示宽度算，而不是字节数
	colored := "\x1b[32m" + strings.Repeat("|", 20) + "\x1b[0m"
	if w := displayWidth(colored); w != 20 {
		t.Fatalf("ANSI 行显示宽度应为 20，实际 %d", w)
	}
}
