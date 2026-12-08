package main

// 命令速率限速的单元测试。
//
// 为什么单独测：这道闸是为了绕开服务端的 flooding 判定（so 里写着
// kickPlayerDueToFlooding / "kicked for flooding the chat (via command)"），
// 而账号被封期间没法实测，只能先用测试把"速率是否真的生效"钉住。

import (
	"os"
	"testing"
	"time"
)

func TestCmdPerSecFromEnv(t *testing.T) {
	cases := []struct {
		env   string
		want  float64
		label string
	}{
		{"", defaultCmdPerSec, "未设置 -> 默认 300"},
		{"600", 600, "正常值"},
		{"0", 0, "0 -> 关闭限速"},
		{"-5", 0, "负数 -> 关闭限速"},
		{"1", minCmdPerSec, "过小 -> 夹到下限"},
		{"999999", maxCmdPerSec, "过大 -> 夹到上限"},
		{"abc", defaultCmdPerSec, "非数字 -> 默认"},
	}
	for _, c := range cases {
		t.Setenv("NC_LOAD1_MAX_CPS", c.env)
		if got := cmdPerSecNow(); got != c.want {
			t.Fatalf("%s：期望 %v，得到 %v", c.label, c.want, got)
		}
	}
	_ = os.Unsetenv("NC_LOAD1_MAX_CPS")
}

func TestWaitCmdThrottles(t *testing.T) {
	// 100 条/秒 -> 每条间隔 10ms；发 20 条至少应耗时 ~190ms
	l := newBlockLimiter(0) // 关掉块限速，只测命令限速
	l.setCmdRate(100)

	const n = 20
	start := time.Now()
	for i := 0; i < n; i++ {
		l.waitCmd()
	}
	elapsed := time.Since(start)
	minWant := time.Duration(float64(n-1) * float64(time.Second) / 100.0)
	if elapsed < minWant {
		t.Fatalf("限速没生效：%d 条只用了 %v（至少该 %v）", n, elapsed, minWant)
	}
	if elapsed > minWant*3 {
		t.Fatalf("限速过慢：%v（预期约 %v）", elapsed, minWant)
	}
}

func TestWaitCmdDisabled(t *testing.T) {
	l := newBlockLimiter(0)
	l.setCmdRate(0) // 关闭

	start := time.Now()
	for i := 0; i < 1000; i++ {
		l.waitCmd()
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("关闭后不应有等待，实际 %v", d)
	}
}

func TestCmdRateIndependentFromBlockRate(t *testing.T) {
	// 块速率极高、命令速率很低时，应该由命令速率主导
	l := newBlockLimiter(1e9)
	l.setCmdRate(50) // 20ms/条

	start := time.Now()
	for i := 0; i < 10; i++ {
		l.wait(int64(1)) // 块配额几乎不等待
		l.waitCmd()
	}
	elapsed := time.Since(start)
	minWant := time.Duration(9 * 20 * time.Millisecond)
	if elapsed < minWant {
		t.Fatalf("命令限速被块限速掩盖：%v（至少该 %v）", elapsed, minWant)
	}
}
