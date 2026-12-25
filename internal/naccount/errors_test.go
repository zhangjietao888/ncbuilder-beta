package naccount

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// 2026-12-18 用户日志：token 过期 + 账号风控。
//
// 原来的 AsAPIError 用 err.(*APIError) 类型断言，调用方用 fmt.Errorf("%w")
// 包一层之后断言就失败，风控被降级成 ErrUnknown → ErrNetwork（15 秒重试），
// 于是“账号存在安全风险”变成了“网络异常：…请先登录（建议 15 秒 后重试）”。

func TestAsAPIErrorUnwrapsWrappedRiskControl(t *testing.T) {
	inner := &APIError{Kind: ErrRiskControl, Message: "账号存在安全风险，请进行安全验证。", Wait: 3 * time.Minute}
	wrapped := fmt.Errorf("账号密码重登失败：%w", inner)

	ae := AsAPIError(wrapped)
	if ae.Kind != ErrRiskControl {
		t.Fatalf("wrapped 风控错误被分类成 %q，应为 %q", ae.Kind, ErrRiskControl)
	}
	if ae.Message != inner.Message {
		t.Fatalf("文案丢失：%q", ae.Message)
	}
	if !ae.Retryable() {
		t.Fatal("风控错误本身应保持可重试（等 3 分钟）")
	}
}

func TestAsAPIErrorUnwrapsTwoLevels(t *testing.T) {
	inner := &APIError{Kind: ErrRiskControl, Message: "账号存在安全风险，请进行安全验证。", Wait: 3 * time.Minute}
	err := fmt.Errorf("检索租赁服失败：%w", fmt.Errorf("账号密码重登失败：%w", inner))
	if ae := AsAPIError(err); ae.Kind != ErrRiskControl {
		t.Fatalf("两层包装后分类成 %q", ae.Kind)
	}
}

func TestStopRetryingKeepsKindAndMarksNoRetry(t *testing.T) {
	inner := &APIError{Kind: ErrRiskControl, Message: "账号存在安全风险，请进行安全验证。", Wait: 3 * time.Minute}
	stopped := StopRetrying(fmt.Errorf("账号密码重登失败：%w", inner))

	var ae *APIError
	if !errors.As(stopped, &ae) {
		t.Fatal("StopRetrying 之后仍应能 errors.As 出 *APIError")
	}
	if ae.Kind != ErrRiskControl {
		t.Fatalf("分类被改成了 %q", ae.Kind)
	}
	if ae.Retryable() {
		t.Fatal("StopRetrying 之后不应再自动重试")
	}
	if AsAPIError(stopped).Retryable() {
		t.Fatal("经 AsAPIError 再看也不应可重试")
	}
	if !inner.Retryable() {
		t.Fatal("StopRetrying 不应修改原错误对象")
	}
}

func TestAsAPIErrorUnknownBecomesNetwork(t *testing.T) {
	ae := AsAPIError(errors.New("something totally unexpected"))
	if ae.Kind != ErrNetwork {
		t.Fatalf("未知错误应归为 ErrNetwork，实际 %q", ae.Kind)
	}
	if ae.Wait != 15*time.Second {
		t.Fatalf("未知错误的等待时间应为 15s，实际 %v", ae.Wait)
	}
}

// 2026-12-18 官方客户端抓包（登录安全验证）：
// 密码登录命中风控时 mpay 返回 HTTP 403：
//
//	{"reason":"账号存在安全风险，请进行安全验证。","code":1351,
//	 "verify_url":"https://service.mkey.163.com/mpay/page/assets/risk-reverify/?...&ticket=..."}
//
// 要把 verify_url 带出来给用户去浏览器完成验证。

func TestLoginFailureErrorCarriesVerifyURL(t *testing.T) {
	url := "https://service.mkey.163.com/mpay/page/assets/risk-reverify/?scene=urs_risk_level&ticket=mvpa2v7kd1ljpcth"
	ae := loginFailureError(1351, "账号存在安全风险，请进行安全验证。", url)
	if ae.Kind != ErrRiskControl {
		t.Fatalf("code 1351 应归为 ErrRiskControl，实际 %q", ae.Kind)
	}
	if ae.VerifyURL != url {
		t.Fatalf("verify_url 丢失：%q", ae.VerifyURL)
	}
	if ae.Message != "账号存在安全风险，请进行安全验证。" {
		t.Fatalf("reason 文案不对：%q", ae.Message)
	}
}

func TestStopRetryingKeepsVerifyURL(t *testing.T) {
	url := "https://service.mkey.163.com/mpay/page/assets/risk-reverify/?ticket=abc"
	ae := loginFailureError(1351, "账号存在安全风险，请进行安全验证。", url)
	stopped := StopRetrying(ae)
	var out *APIError
	if !errors.As(stopped, &out) {
		t.Fatal("StopRetrying 应保留 *APIError")
	}
	if out.VerifyURL != url {
		t.Fatalf("StopRetrying 丢了 verify_url: %q", out.VerifyURL)
	}
	if out.Retryable() {
		t.Fatal("StopRetrying 后不应再自动重试")
	}
}

// 用 2026-12-18 官方客户端抓包里的真实 HTTP 403 响应（节选）验证解析。
func TestParseLoginPasswordResponseRiskWithVerifyURL(t *testing.T) {
	resp := `{"reason": "账号存在安全风险，请进行安全验证。", "code": 1351, "verify_url": "https://service.mkey.163.com/mpay/page/assets/risk-reverify/?gv=840301327&scene=urs_risk_level&app_channel=netease&app_mode=2&_cloud_extra_base64=e30%3D&ticket=mvpa2v7kd1ljpcth&opt_fields=nickname&cv=a5.16.0"}`
	acc, err := parseLoginPasswordResponse(resp, 403, Device{})
	if acc != nil {
		t.Fatal("403 响应不应解析出 Accounts")
	}
	if err == nil {
		t.Fatal("应返回错误")
	}
	ae := AsAPIError(err)
	if ae.Kind != ErrRiskControl {
		t.Fatalf("应为 ErrRiskControl，实际 %q", ae.Kind)
	}
	if ae.Message != "账号存在安全风险，请进行安全验证。" {
		t.Fatalf("reason 不对：%q", ae.Message)
	}
	if !strings.Contains(ae.VerifyURL, "https://service.mkey.163.com/mpay/page/assets/risk-reverify/?") {
		t.Fatalf("verify_url 没解析出来：%q", ae.VerifyURL)
	}
	if !strings.Contains(ae.VerifyURL, "ticket=mvpa2v7kd1ljpcth") {
		t.Fatalf("verify_url 里没保留 ticket：%q", ae.VerifyURL)
	}
}

// 普通成功响应仍能解析出账号。
func TestParseLoginPasswordResponseOK(t *testing.T) {
	resp := `{"user":{"id":"aibgwe2epgqg2ce4","token":"1-eyJzaSI6ICJ0ZXN0In0"}}`
	acc, err := parseLoginPasswordResponse(resp, 200, Device{DeviceID: "dev1", UDID: "u1", UniqueID: "q1"})
	if err != nil || acc == nil {
		t.Fatalf("成功响应解析失败：err=%v", err)
	}
	if acc.SDKUID != "aibgwe2epgqg2ce4" || acc.MpayToken != "1-eyJzaSI6ICJ0ZXN0In0" {
		t.Fatalf("字段不对：%+v", acc)
	}
}
