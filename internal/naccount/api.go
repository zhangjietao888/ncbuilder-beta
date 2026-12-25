package naccount

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"nc/internal/netx"
	"net/http"
	"os"
	"strings"
	"time"
)

// patchVersionNow 当前客户端补丁版本（从官方抓包确认，2026-11 用的是这个）
//
// 之前写 3.10.19.302253 已过期，网关会直接返回空 400。
const patchVersionNow = "3.10.37.303431" // 与 2026-12-19 16:54 官方 Android 客户端完整登录 HAR 的 authentication-v2 明文一致

// 各接口基址

// lastTraceID 网易网关返回的追踪 ID（排障用）
var lastTraceID string

const (
	baseGateway = "https://g79apigatewayobt.minecraft.cn"
	baseAuth    = "https://g79authobt.minecraft.cn"
	baseMpay    = "https://service.mkey.163.com/mpay"
	uniSauthURL = "https://mgbsdk.matrix.netease.com/x19/sdk/uni_sauth"
	userAgent   = "libhttpclient/1.0.0.0"
)

// httpClient 所有请求共用的客户端
var httpClient = netx.Client(30 * time.Second)

// post 走网关的加密请求：user-id / user-token 头 + 可选 hex 头
//
//	path    -- 接口路径
//	body    -- 请求体（明文 JSON）
//	uid     -- 数字 uid
//	first   -- md5(user-token)
//	hexHdr  -- 头是否再 hex 编码一次（authentication-v2 需要）
//	base    -- 基址
//	content -- 参与签名的内容（默认用 body）
func post(path, body, uid, first string, hexHdr bool, base, content string) (int, string, error) {
	if content == "" {
		content = body
	}
	hdr := tok17(first, path, content)
	if hexHdr {
		hdr = hex.EncodeToString([]byte(hdr))
	}
	req, err := http.NewRequest(http.MethodPost, base+path, bytes.NewReader([]byte(body)))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("user-id", uid)
	req.Header.Set("user-token", hdr)
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", userAgent)

	if os.Getenv("NC_LOG_AUTH2") != "" {
		fmt.Printf("   [auth2] %s %s\n", req.Method, req.URL.String())
		for k, v := range req.Header {
			fmt.Printf("   [auth2]   %s: %s\n", k, strings.Join(v, ","))
		}
		fmt.Printf("   [auth2]   body(%d): %s\n", len(body), trunc(body))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	lastTraceID = resp.Header.Get("Ntes-Trace-Id")
	if os.Getenv("NC_LOG_AUTH2") != "" {
		fmt.Printf("   [auth2] <= %d %s\n", resp.StatusCode, resp.Status)
		for k, v := range resp.Header {
			fmt.Printf("   [auth2]   %s: %s\n", k, strings.Join(v, ","))
		}
		if os.Getenv("NC_LOG_AUTH2_FULL") != "" {
			fmt.Printf("   [auth2]   resp(%d): %s\n", len(raw), string(raw))
		} else {
			fmt.Printf("   [auth2]   resp(%d): %s\n", len(raw), trunc(string(raw)))
		}
	}
	return resp.StatusCode, string(raw), nil
}

// AfterLogin 补齐官方 Android 客户端登录后实际调用的两个 HTTP 接口：
// pe-user-login-after（登录后初始化/账号资料）与 user-account-id（通行证 account_id 映射）。
// 官方 HAR（2026-12-19 16:54）在 authentication-v2 之后调用它们；nc 之前完全没有调用。
func AfterLogin(uid, token string) error {
	first := md5Hex(token)
	st, raw, err := post("/pe-user-login-after", `{"client_type": "cocos"}`, uid, first, false, baseGateway, "")
	if err != nil {
		return err
	}
	if st != 200 {
		return fmt.Errorf("pe-user-login-after HTTP %d: %s", st, trunc(raw))
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return fmt.Errorf("pe-user-login-after 响应解析失败: %w", err)
	}
	if r.Code != 0 {
		return fmt.Errorf("pe-user-login-after 被拒: code=%d %s", r.Code, r.Message)
	}
	st, raw, err = post("/user-account-id", "", uid, first, false, baseMCLob, "")
	if err != nil {
		return err
	}
	if st != 200 {
		return fmt.Errorf("user-account-id HTTP %d: %s", st, trunc(raw))
	}
	r.Code, r.Message = 0, ""
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return fmt.Errorf("user-account-id 响应解析失败: %w", err)
	}
	if r.Code != 0 {
		return fmt.Errorf("user-account-id 被拒: code=%d %s", r.Code, r.Message)
	}
	return nil
}

// ServerEntry 租赁服检索结果
type ServerEntry struct {
	EntityID string `json:"entity_id"`
	Name     string `json:"name"`
}

// SearchServer 用 8 位租赁服号检索 server_id
func SearchServer(number, uid, token string) (*ServerEntry, error) {
	first := md5Hex(token)
	body := fmt.Sprintf(`{"server_name":%q}`, number)
	st, resp, err := post("/rental-server/query/search-by-name", body, uid, first, false, baseGateway, "")
	if err != nil {
		return nil, err
	}
	if st != 200 {
		return nil, fmt.Errorf("检索失败 HTTP %d: %s", st, trunc(resp))
	}
	var out struct {
		Code     int           `json:"code"`
		Message  string        `json:"message"`
		Entities []ServerEntry `json:"entities"`
	}
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		return nil, fmt.Errorf("检索响应解析失败: %w", err)
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("检索被拒: %s", out.Message)
	}
	if len(out.Entities) == 0 {
		return nil, fmt.Errorf("没找到租赁服 %s", number)
	}
	for i := range out.Entities {
		if out.Entities[i].Name == number {
			return &out.Entities[i], nil
		}
	}
	return &out.Entities[0], nil
}

// RealDisplayName 取账号在该服的真实昵称（auth2 要求逐字节一致）
func RealDisplayName(uid, token string) string {
	first := md5Hex(token)
	st, resp, err := post("/pe-user-detail/get", "{}", uid, first, false, baseGateway, "")
	if err != nil || st != 200 {
		return ""
	}
	var out struct {
		Entity struct {
			Name string `json:"name"`
		} `json:"entity"`
	}
	if json.Unmarshal([]byte(resp), &out) != nil {
		return ""
	}
	return out.Entity.Name
}

// Chain 用 uid + user-token 换登录链

// StepEvent 登录过程中的一个步骤（名称 + 耗时）
type StepEvent struct {
	Name string
	Dur  time.Duration
	Note string
}

// StepHook 登录步骤回调（cmd/a 用来打印每一步耗时）
var StepHook func(StepEvent)

func step(name string, start time.Time, note string) {
	if StepHook != nil {
		StepHook(StepEvent{Name: name, Dur: time.Since(start), Note: note})
	}
}

func Chain(uid, token, clientKeyB64, displayName, serverID string) (string, error) {
	// authentication-v2 之前必须先绑一次 link 会话，否则会被拒（HTTP 400）
	ts := time.Now()
	if err := EnsureLinkSession(uid, token); err != nil {
		return "", fmt.Errorf("绑定 link 会话失败：%w", err)
	}
	step("绑定 link 会话", ts, "")
	first := md5Hex(token)
	type auth2Req struct {
		Bit           string `json:"bit"`
		ClientKey     string `json:"clientKey"`
		DisplayName   string `json:"displayName"`
		EngineVersion string `json:"engineVersion"`
		NeteaseSID    string `json:"netease_sid"`
		GameType      string `json:"game_type,omitempty"`
		OSName        string `json:"os_name"`
		PatchVersion  string `json:"patchVersion"`
		// UID 官方客户端发的是数字（抓包确认），发字符串会被网关拒
		UID int64 `json:"uid"`
	}
	var buf bytes.Buffer
	enc2 := json.NewEncoder(&buf)
	enc2.SetEscapeHTML(false)
	var uidNum int64
	fmt.Sscanf(uid, "%d", &uidNum)
	// 调试用：可临时改几个字段，定位 auth2 500 的原因
	// 注意：不能直接把这里改成 Windows/新版链值。实测改成
	// windows / 3.10.25.303109 / 3.10.27.303432 后 authentication-v2 返回 HTTP 401，
	// 因为本客户端走的是 Android 账号链接口，其余字段/设备指纹仍成套对应 Android。
	// 想换成 Windows 身份必须整套抓官方 Windows authentication-v2 请求与设备信息，不能只换版本号。
	bit, osName, patch, engine := "64", "android", patchVersionNow, "3.10.5.301327"
	neteaseSID, gameType := serverID+":RentalGame", ""
	if os.Getenv("NC_A2_WIN") != "" {
		// 实验分支：官方 Windows 登录链 extraData 中 netease_sid 只有服务器ID，
		// game_type 单独为 RentalGame；Android 老路径则是 serverID+":RentalGame" 合并字段。
		bit, osName, patch, engine = "64", "windows", "3.10.27.303432", "3.10.25.303109"
		neteaseSID, gameType = serverID, "RentalGame"
	}
	if v := os.Getenv("NC_A2_BIT"); v != "" {
		bit = v
	}
	if v := os.Getenv("NC_A2_OS"); v != "" {
		osName = v
	}
	if v := os.Getenv("NC_A2_PATCH"); v != "" {
		patch = v
	}
	if v := os.Getenv("NC_A2_ENGINE"); v != "" {
		engine = v
	}
	if err := enc2.Encode(auth2Req{
		Bit: bit, ClientKey: clientKeyB64, DisplayName: displayName,
		EngineVersion: engine, NeteaseSID: neteaseSID, GameType: gameType,
		OSName: osName, PatchVersion: patch, UID: uidNum,
	}); err != nil {
		return "", err
	}
	payload := strings.TrimRight(buf.String(), "\n")
	body, err := enc(payload)
	if err != nil {
		return "", err
	}
	// auth2 偶发 500（服务端内部错误，带 Ntes-Trace-Id），重试几次通常能过
	ts = time.Now()
	var st int
	var resp string
	for try := 1; try <= 4; try++ {
		st, resp, err = post("/authentication-v2", body, uid, first, true, baseAuth, payload+"\n")
		if err != nil {
			return "", err
		}
		if st == 200 {
			break
		}
		// 只有 5xx / 空响应才重试；4xx 是参数问题，重试没意义
		if st < 500 && strings.TrimSpace(resp) != "" {
			break
		}
		if try < 4 {
			fmt.Printf("   auth2 第 %d 次返回 %d，800ms 后重试...\n", try, st)
			time.Sleep(800 * time.Millisecond)
		}
	}
	step("请求 authentication-v2", ts, fmt.Sprintf("HTTP %d", st))
	if st != 200 {
		// 空响应体的 400 = 网易网关拦下（业务层根本没执行），只能等
		if st == 400 && strings.TrimSpace(resp) == "" {
			return "", &APIError{
				Kind:    ErrRateLimit,
				Code:    st,
				Message: "换链接口被网易网关拦下（auth2 400 空响应），通常要冷却 30~60 分钟",
				Wait:    20 * time.Minute,
			}
		}
		if strings.TrimSpace(resp) == "" {
			return "", fmt.Errorf("auth2 失败 HTTP %d（空响应，追踪号 %s）：账号侧拦下或服务端异常；"+
				"若该账号从没在官方客户端进过游戏，先用官方客户端登录一次再试", st, lastTraceID)
		}
		return "", fmt.Errorf("auth2 失败 HTTP %d: %s（追踪号 %s）", st, trunc(resp), lastTraceID)
	}
	chain, err := dec(resp)
	if err != nil {
		return "", err
	}
	if os.Getenv("NC_SKIP_LOGIN_AFTER") == "" {
		ts = time.Now()
		if err := AfterLogin(uid, token); err != nil {
			// 不直接阻断进服，但必须显式打印，避免再次出现“以为已补齐”。
			fmt.Printf("   [after-login] 失败：%v\n", err)
		} else {
			step("补发登录后账号绑定接口", ts, "")
		}
	}
	return chain, nil
}

// AddrResult 进服地址
type AddrResult struct {
	Host string
	Port int
	Raw  map[string]any
}

// EnterServer 获取服务器地址（pwd 为空表示无密码）
func EnterServer(serverID, uid, token, pwd string) (*AddrResult, error) {
	ts := time.Now()
	defer func() { step("请求进服地址", ts, "") }()
	first := md5Hex(token)
	// 官方抓包里是 {"server_id": "...", "pwd": ""}（冒号后带空格），照抄
	body := fmt.Sprintf(`{"server_id": %q, "pwd": %q}`, serverID, pwd)
	st, resp, err := post("/rental-server-world-enter/get", body, uid, first, false, baseGateway, "")
	if err != nil {
		return nil, err
	}
	if st != 200 {
		return nil, fmt.Errorf("进服失败 HTTP %d: %s", st, trunc(resp))
	}
	var out struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Entity  map[string]any `json:"entity"`
	}
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		return nil, fmt.Errorf("进服响应解析失败: %w", err)
	}
	if out.Code != 0 {
		return nil, fmt.Errorf("进服被拒: %s", out.Message)
	}
	if out.Entity == nil {
		return nil, fmt.Errorf("进服没有返回地址")
	}
	e := out.Entity
	res := &AddrResult{Raw: e}

	// 官方返回按运营商分组：
	//   mcserver_host/port            默认线路
	//   cmcc_*（移动）/ ctcc_*（电信）/ cucc_*（联通）
	pick := func(prefix string) (string, int) {
		h := str(e[prefix+"_host"])
		pt := intFromAny(e[prefix+"_port"])
		return h, pt
	}
	for _, prefix := range []string{"mcserver", "cmcc_mcserver", "ctcc_mcserver", "cucc_mcserver"} {
		if h, pt := pick(prefix); h != "" && pt != 0 {
			res.Host, res.Port = h, pt
			break
		}
	}
	// 兼容旧字段
	if res.Host == "" {
		res.Host = str(e["ip"])
		if res.Host == "" {
			res.Host = str(e["host"])
		}
		res.Port = intFromAny(e["port"])
	}
	if res.Host == "" || res.Port == 0 {
		return nil, fmt.Errorf("进服返回里没有可用地址: %v", e)
	}
	return res, nil
}

// str 任意值转字符串
func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return fmt.Sprintf("%.0f", t)
	case json.Number:
		return t.String()
	}
	return ""
}

// intFromAny 任意值转 int
func intFromAny(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case string:
		var n int
		fmt.Sscanf(t, "%d", &n)
		return n
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	}
	return 0
}

// trunc 截断长字符串（报错信息用）
func trunc(s string) string {
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}
