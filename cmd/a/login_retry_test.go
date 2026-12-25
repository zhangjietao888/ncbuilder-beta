package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"nc/internal/naccount"
)

// 2026-12-18 日志问题回归测试：
// token 过期 → 保存的密码重登 → 命中「账号存在安全风险，请进行安全验证」。
// 修复后：
//   1. 包装过的风控错误仍能被认出来（不再降级成 ErrNetwork 15 秒重试）
//   2. loginWithSavedPassword 用尽提示重试后返回带 NoRetry 的错误
//   3. 外层 retryPolicy 不再自动循环重试
//   4. connect 把这种失败标成 reloginError，Run 据此回到登录菜单

func TestRetryPolicyStopsOnStoppedRiskControl(t *testing.T) {
	inner := &naccount.APIError{
		Kind:    naccount.ErrRiskControl,
		Message: "账号存在安全风险，请进行安全验证。",
		Wait:    3 * time.Minute,
	}
	err := &reloginError{err: fmt.Errorf("账号密码重登失败：%w", naccount.StopRetrying(inner))}

	// 分类不能丢
	ae := naccount.AsAPIError(err)
	if ae.Kind != naccount.ErrRiskControl {
		t.Fatalf("经 reloginError + fmt 两层包装后分类成了 %q", ae.Kind)
	}
	// 错误文案保留
	if !strings.Contains(err.Error(), "账号存在安全风险") {
		t.Fatalf("错误文案丢失：%v", err)
	}
	// 外层能认出是重登失败
	if !isReloginError(err) {
		t.Fatal("isReloginError 认不出 reloginError")
	}
	if isAuthError(err) {
		t.Fatal("重登失败不应再被当成「请先登录」走另一条自动重试分支")
	}

	attempts := 0
	p := naccount.RetryPolicy{MaxAttempts: 4, Wait: time.Second, Factor: 1, MaxWait: time.Minute}
	got := p.Do(context.Background(), func() error {
		attempts++
		return err
	})
	if attempts != 1 {
		t.Fatalf("风控错误不应再自动重试：尝试了 %d 次", attempts)
	}
	if got == nil {
		t.Fatal("应返回错误")
	}
}

func TestRetryPolicyStillRetriesWrappedRiskWithoutStop(t *testing.T) {
	inner := &naccount.APIError{Kind: naccount.ErrRiskControl, Message: "账号存在安全风险，请进行安全验证。", Wait: time.Millisecond}
	err := fmt.Errorf("检索租赁服失败：%w", inner)
	attempts := 0
	p := naccount.RetryPolicy{MaxAttempts: 3, Wait: time.Millisecond, Factor: 1, MaxWait: time.Second}
	_ = p.Do(context.Background(), func() error {
		attempts++
		return err
	})
	if attempts != 3 {
		t.Fatalf("普通风控错误应仍按 3 分钟等待重试（此处 3 次），实际 %d 次", attempts)
	}
}

func TestReloginErrorUnwrapsToAPIError(t *testing.T) {
	orig := &naccount.APIError{Kind: naccount.ErrCredential, Message: "用户名或密码错误"}
	err := &reloginError{err: fmt.Errorf("账号密码重登失败：%w", orig)}
	var ae *naccount.APIError
	if !errors.As(err, &ae) {
		t.Fatal("errors.As 应能穿过 reloginError 找到 *APIError")
	}
	if ae.Kind != naccount.ErrCredential {
		t.Fatalf("分类被改成了 %q", ae.Kind)
	}
}
