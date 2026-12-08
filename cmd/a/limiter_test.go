package main

import (
	"sync"
	"testing"
	"time"
)

// 限速器必须真的把速度压在设定值下面：给 25000 块配额，
// 上限 10000 块/秒、桶容量 2500 -> 至少要 (25000-2500)/10000 = 2.25 秒。
func TestBlockLimiterPaces(t *testing.T) {
	l := newBlockLimiter(10000)
	start := time.Now()
	l.wait(25000)
	el := time.Since(start)
	if el < 2*time.Second {
		t.Fatalf("限速没生效：25000 块只用了 %v", el)
	}
	if el > 4*time.Second {
		t.Fatalf("限速过狠：25000 块用了 %v", el)
	}
	t.Logf("25000 块 @10000/s 用了 %v", el)
}

// 并发调用时总速率也不能超
func TestBlockLimiterConcurrent(t *testing.T) {
	l := newBlockLimiter(10000)
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.wait(5000)
		}()
	}
	wg.Wait()
	el := time.Since(start)
	total := 20000.0
	rate := total / el.Seconds()
	if rate > 13000 {
		t.Fatalf("并发下超速：%.0f 块/秒（上限 10000）", rate)
	}
	t.Logf("并发 20000 块用了 %v -> %.0f 块/秒", el, rate)
}

// 上限 0 = 不限速
func TestBlockLimiterUnlimited(t *testing.T) {
	l := newBlockLimiter(0)
	start := time.Now()
	l.wait(50000000)
	if el := time.Since(start); el > 50*time.Millisecond {
		t.Fatalf("不限速时不该等：%v", el)
	}
}
