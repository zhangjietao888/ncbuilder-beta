package naccount

// 网易接口的错误分类：把「账号存在安全风险」这类反馈翻成人能看懂的话，
// 并标出「能不能重试、等多久」。

import (
	"fmt"
	"strings"
	"time"
)

// ErrKind 错误类别
type ErrKind string

const (
	// ErrRiskControl 风控：需要人机验证/安全验证，等一段时间再试可能就好
	ErrRiskControl ErrKind = "risk_control"
	// ErrRateLimit 频率限制：请求太频繁
	ErrRateLimit ErrKind = "rate_limit"
	// ErrNeedVerify 需要人机校验（滑块/短信二次验证）
	ErrNeedVerify ErrKind = "need_verify"
	// ErrSMSCode 验证码不对/过期
	ErrSMSCode ErrKind = "sms_code"
	// ErrParam 参数不合规（用户名格式、手机号格式等）
	ErrParam ErrKind = "param"
	// ErrSessionKicked 会话被顶：账号在别处登录，重新登录即可
	ErrSessionKicked ErrKind = "session_kicked"
	// ErrCredential 账号密码/凭证问题
	ErrCredential ErrKind = "credential"
	// ErrNetwork 网络层问题
	ErrNetwork ErrKind = "network"
	// ErrUnknown 其它
	ErrUnknown ErrKind = "unknown"
)

// APIError 带分类的接口错误
type APIError struct {
	Kind    ErrKind
	Code    int
	Message string
	// Wait 建议等待时长（风控/限流时给）
	Wait time.Duration
}

// Error 实现 error
func (e *APIError) Error() string { return e.Message }

// Retryable 是否可以自动重试
func (e *APIError) Retryable() bool {
	switch e.Kind {
	case ErrRiskControl, ErrRateLimit, ErrNetwork, ErrNeedVerify, ErrSessionKicked:
		return true
	}
	return false
}

// Classify 按 code 与文案给错误分类
func Classify(code int, msg string) *APIError {
	txt := strings.TrimSpace(msg)
	low := strings.ToLower(txt)
	e := &APIError{Code: code, Message: txt}

	switch code {
	case 1373, 403:
		e.Kind = ErrRiskControl
		e.Wait = 3 * time.Minute
		if e.Message == "" {
			e.Message = "网易要求安全验证（风控）"
		}
		return e
	case 1003:
		e.Kind = ErrParam
		if e.Message == "" {
			e.Message = "网易判定请求参数不合规"
		}
		return e
	case 1300:
		e.Kind = ErrParam
		if e.Message == "" {
			e.Message = "用户名格式不合规"
		}
		return e
	case 429:
		e.Kind = ErrRateLimit
		e.Wait = time.Minute
		return e
	}

	switch {
	case strings.Contains(txt, "登录已失效"), strings.Contains(txt, "会话失效"),
		strings.Contains(txt, "被顶"), strings.Contains(txt, "另一处登录"):
		e.Kind = ErrSessionKicked
		e.Wait = 2 * time.Second
		if e.Message == "" {
			e.Message = "登录会话被顶，需要重新登录"
		}
	case strings.Contains(txt, "安全风险"), strings.Contains(txt, "安全验证"),
		strings.Contains(low, "risk"), strings.Contains(txt, "风控"):
		e.Kind = ErrRiskControl
		e.Wait = 3 * time.Minute
	case strings.Contains(txt, "频繁"), strings.Contains(txt, "太快"),
		strings.Contains(txt, "稍后再试"), strings.Contains(txt, "过于频繁"):
		e.Kind = ErrRateLimit
		e.Wait = 90 * time.Second
	case strings.Contains(txt, "验证码"), strings.Contains(txt, "smscode"):
		e.Kind = ErrSMSCode
	case strings.Contains(txt, "格式"), strings.Contains(txt, "不合规"),
		strings.Contains(txt, "参数错误"):
		e.Kind = ErrParam
	case strings.Contains(txt, "密码"), strings.Contains(txt, "用户名或密码"),
		strings.Contains(txt, "token"):
		e.Kind = ErrCredential
	case strings.Contains(low, "timeout"), strings.Contains(txt, "连接"),
		strings.Contains(low, "eof"), strings.Contains(txt, "网络"):
		e.Kind = ErrNetwork
		e.Wait = 15 * time.Second
	default:
		e.Kind = ErrUnknown
	}
	return e
}

// NewAPIError 直接构造一个带分类的错误
func NewAPIError(kind ErrKind, msg string, wait time.Duration) *APIError {
	return &APIError{Kind: kind, Message: msg, Wait: wait}
}

// AsAPIError 把普通 error 转成 APIError（不是的话按网络/未知处理）
func AsAPIError(err error) *APIError {
	if err == nil {
		return nil
	}
	if e, ok := err.(*APIError); ok {
		return e
	}
	e := Classify(0, err.Error())
	if e.Kind == ErrUnknown {
		e.Kind = ErrNetwork
		e.Wait = 15 * time.Second
	}
	return e
}

// 常见提示文案
func describeKind(k ErrKind) string {
	switch k {
	case ErrRiskControl:
		return "被网易风控拦下（需要安全验证）"
	case ErrRateLimit:
		return "请求过于频繁（被限流）"
	case ErrNeedVerify:
		return "需要完成人机校验"
	case ErrSMSCode:
		return "短信验证码不正确或已过期"
	case ErrParam:
		return "参数不合规"
	case ErrSessionKicked:
		return "登录会话被顶（账号在别处登录）"
	case ErrCredential:
		return "账号或凭证不对"
	case ErrNetwork:
		return "网络异常"
	}
	return "未知问题"
}

// FriendlyMessage 给终端用的完整说明
func (e *APIError) FriendlyMessage() string {
	if e == nil {
		return ""
	}
	s := fmt.Sprintf("%s：%s", describeKind(e.Kind), e.Message)
	if e.Retryable() && e.Wait > 0 {
		s += fmt.Sprintf("（建议 %s 后重试）", humanDuration(e.Wait))
	}
	return s
}

// humanDuration 把时长写成「3 分 20 秒」
func humanDuration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	m := int(d / time.Minute)
	s := int((d % time.Minute) / time.Second)
	if s == 0 {
		return fmt.Sprintf("%d 分钟", m)
	}
	return fmt.Sprintf("%d 分 %d 秒", m, s)
}
