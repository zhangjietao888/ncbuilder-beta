package naccount

// 网易手机验证码登录/注册（移植 server-user.mjs 的 /api/site/phone/*）。
//
// 三步：
//
//	(1) get_sms     发短信验证码
//	(2) verify_sms  校验验证码 -> 拿到 ticket
//	(3) finish      用 ticket 换 user（新手机号在这一步自动建号）
//
// 所以「注册」和「登录」是同一条链路：新号 = 注册，老号 = 登录。

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// mpayPhoneCommon 手机登录用的公共参数（与网页端一致）
var mpayPhoneCommon = map[string]string{
	"device_id":           "amawv7aac7uhgb6e-d",
	"urs_udid":            "be1b74a5fb5402cc2b462232b531c672cbf387e1",
	"game_id":             gameID,
	"gv":                  "840301327",
	"gvn":                 "3.10.5.301327",
	"cv":                  "a5.16.0",
	"sv":                  "37",
	"app_type":            "games",
	"app_mode":            "2",
	"jf_game_id":          jfGameID,
	"pkg_channel":         "netease",
	"app_channel":         "netease",
	"mcount_app_key":      "EEkEEXLymcNjM42yLY3Bn6AO15aGy4yq",
	"_cloud_extra_base64": "e30=",
	"sc":                  "1",
}

// mpayPhonePost 发一次 mpay 请求（query 可带 ?un=...）
func mpayPhonePost(path string, params map[string]string, query string) (int, string, error) {
	form := url.Values{}
	for k, v := range mpayPhoneCommon {
		form.Set(k, v)
	}
	for k, v := range params {
		form.Set(k, v)
	}
	now := fmt.Sprintf("%d", nowMillis())
	form.Set("transid", "4b682acaa5f93167_"+now+"_1")
	form.Set("mcount_transaction_id", form.Get("transid"))
	return mpayPostRaw(path+query, form)
}

// SMSResult 发验证码的结果
type SMSResult struct {
	// OK 真发出去了
	OK bool
	// NeedUpstream 需要「上行短信」：用户用自己的手机发指定内容到指定号码
	NeedUpstream bool
	// UpstreamNumber / UpstreamContent 上行短信的号码与内容
	UpstreamNumber  string
	UpstreamContent string
	// Tips 网易给的说明
	Tips string
	// Message 兜底说明
	Message string
}

// SendSMS 给手机号发验证码
//
// 网易在免费短信额度用完后会改为「上行短信」验证：让用户用自己的手机
// 发一条指定内容的短信到指定号码，再回来重试。这里把两种情况都返回出去。
func SendSMS(mobile string) (*SMSResult, error) {
	// up_content 是触发上行短信流程的关键参数
	st, txt, err := mpayPhonePost("/api/users/login/mobile/get_sms",
		map[string]string{"mobile": mobile, "up_content": "手机登录"}, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		Code     int    `json:"code"`
		Reason   string `json:"reason"`
		Message  string `json:"message"`
		ReplySMS *struct {
			Content  string `json:"content"`
			Tips     string `json:"tips"`
			Number   string `json:"number"`
			NeedCode bool   `json:"need_code"`
		} `json:"reply_sms"`
	}
	_ = json.Unmarshal([]byte(txt), &out)

	res := &SMSResult{}
	// 上行短信
	if out.ReplySMS != nil && out.ReplySMS.Number != "" {
		res.NeedUpstream = true
		res.UpstreamNumber = out.ReplySMS.Number
		res.UpstreamContent = out.ReplySMS.Content
		res.Tips = out.ReplySMS.Tips
		res.Message = out.Reason
		return res, nil
	}
	if st == 200 && (out.Code == 0 || out.Code == 200) {
		res.OK = true
		res.Message = "验证码已发送"
		return res, nil
	}
	msg := out.Reason
	if msg == "" {
		msg = out.Message
	}
	if msg == "" {
		msg = trunc(txt)
	}
	if st == 200 && msg == "" {
		// 空响应：网易没有真的处理，按未知处理
		msg = "网易没有返回明确结果（可能是风控）"
	}
	return nil, Classify(out.Code, msg)
}

// LoginWithSMS 用手机号 + 验证码登录（新号自动注册）
//
// 返回 Accounts（SDKUID + MpayToken）以及 isNewUser（网易标记的"新用户"）。
func LoginWithSMS(mobile, code string) (acc *Accounts, isNewUser bool, err error) {
	verify := map[string]string{
		"mobile":    mobile,
		"login_for": "1",
	}
	if code != "" {
		verify["smscode"] = code
	} else {
		verify["smscode"] = ""
		verify["up_content"] = "手机登录"
	}
	st, txt, err := mpayPhonePost("/api/users/login/mobile/verify_sms", verify, "")
	if err != nil {
		return nil, false, err
	}
	var vout struct {
		Code       int    `json:"code"`
		Reason     string `json:"reason"`
		Message    string `json:"message"`
		Ticket     string `json:"ticket"`
		NeedVerify bool   `json:"need_verify"`
	}
	if json.Unmarshal([]byte(txt), &vout) != nil {
		return nil, false, fmt.Errorf("验证码校验响应异常 HTTP %d: %s", st, trunc(txt))
	}
	if vout.Ticket == "" {
		msg := vout.Reason
		if msg == "" {
			msg = vout.Message
		}
		if msg == "" {
			msg = trunc(txt)
		}
		return nil, false, Classify(vout.Code, msg)
	}

	// finish：用 ticket 换 user
	un := base64.StdEncoding.EncodeToString([]byte(mobile))
	finish := map[string]string{
		"device_id":  mpayPhoneCommon["device_id"],
		"ticket":     vout.Ticket,
		"urs_udid":   mpayPhoneCommon["urs_udid"],
		"login_for":  "1",
		"opt_fields": "nickname,avatar,realname_status,mobile_bind_status,exit_popup_info,mask_related_mobile,related_login_status,detect_is_new_user",
	}
	st2, txt2, err := mpayPhonePost("/api/users/login/mobile/finish", finish, "?un="+url.QueryEscape(un))
	if err != nil {
		return nil, false, err
	}
	var fout struct {
		User   map[string]any `json:"user"`
		Reason string         `json:"reason"`
		Code   int            `json:"code"`
	}
	_ = st2
	if json.Unmarshal([]byte(txt2), &fout) != nil || fout.User == nil {
		msg := fout.Reason
		if msg == "" {
			msg = trunc(txt2)
		}
		return nil, false, Classify(fout.Code, msg)
	}
	token := str(fout.User["token"])
	id := str(fout.User["id"])
	if token == "" || id == "" {
		return nil, false, fmt.Errorf("换票没给 token/id: %s", trunc(txt2))
	}

	// detect_is_new_user 表示这次是不是新建的账号
	if v, ok := fout.User["detect_is_new_user"]; ok {
		switch t := v.(type) {
		case bool:
			isNewUser = t
		case float64:
			isNewUser = t != 0
		}
	}

	return &Accounts{
		SDKUID:    id,
		MpayToken: token,
		DeviceID:  mpayPhoneCommon["device_id"],
		UDID:      mpayPhoneCommon["urs_udid"],
		UniqueID:  mpayPhoneCommon["urs_udid"],
	}, isNewUser, nil
}

// mpayPostForm 用给定的表单发一次 mpay 请求（游客链路用）
func mpayPostForm(path string, form url.Values) (int, string, error) {
	now := fmt.Sprintf("%d", nowMillis())
	form.Set("transid", "4b682acaa5f93167_"+now+"_1")
	form.Set("mcount_transaction_id", form.Get("transid"))

	req, err := http.NewRequest(http.MethodPost, baseMpay+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("user-agent", guestUALabel)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), nil
}

// httpGet 发一次 GET（状态查询用）
func httpGet(u string) (int, string, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("user-agent", guestUALabel)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), nil
}
