package naccount

// 自动重试：遇到风控/限流这类「等一会儿就能过」的问题，按退避策略重试，
// 并把等待过程回报给调用方（终端打进度）。

import (
	"context"
	"fmt"
	"time"
)

// RetryPolicy 重试策略
type RetryPolicy struct {
	// MaxAttempts 最多尝试几次（含第一次），<=0 时按 4 次
	MaxAttempts int
	// Wait 首次等待时长（0 时用错误自带的 Wait，再退化为 3 分钟）
	Wait time.Duration
	// Factor 每次失败后等待时长乘以它（0 时用 1.0，即固定间隔）
	Factor float64
	// MaxWait 单次等待上限（0 时用 15 分钟）
	MaxWait time.Duration
	// OnRetry 每次准备重试前回调（attempt 从 1 开始，wait 是本次等待）
	OnRetry func(attempt int, err *APIError, wait time.Duration)
	// OnTick 等待期间每秒回调一次（剩余时长），用来打点
	OnTick func(left time.Duration)
}

// DefaultRetryPolicy 默认策略：4 次，间隔按错误建议
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{MaxAttempts: 4, Factor: 1, MaxWait: 15 * time.Minute}
}

// Do 执行 fn，遇可重试错误按策略等待重试
func (p RetryPolicy) Do(ctx context.Context, fn func() error) error {
	max := p.MaxAttempts
	if max <= 0 {
		max = 4
	}
	factor := p.Factor
	if factor <= 0 {
		factor = 1
	}
	maxWait := p.MaxWait
	if maxWait <= 0 {
		maxWait = 15 * time.Minute
	}

	var lastErr error
	wait := p.Wait
	for attempt := 1; attempt <= max; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		ae := AsAPIError(err)
		lastErr = err
		if !ae.Retryable() || attempt == max {
			return err
		}
		// 计算本次等待
		w := wait
		if w <= 0 {
			w = ae.Wait
		}
		if w <= 0 {
			w = 3 * time.Minute
		}
		if w > maxWait {
			w = maxWait
		}
		if p.OnRetry != nil {
			p.OnRetry(attempt, ae, w)
		}
		if err := sleepWithTicks(ctx, w, p.OnTick); err != nil {
			return fmt.Errorf("%w（等待被中断）", lastErr)
		}
		wait = time.Duration(float64(w) * factor)
	}
	return lastErr
}

// sleepWithTicks 分秒等待，每秒回调一次
func sleepWithTicks(ctx context.Context, d time.Duration, onTick func(time.Duration)) error {
	deadline := time.Now().Add(d)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			if onTick != nil {
				onTick(0)
			}
			return nil
		}
		if onTick != nil {
			onTick(left)
		}
		step := time.Second
		if left < step {
			step = left
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(step):
		}
	}
}
