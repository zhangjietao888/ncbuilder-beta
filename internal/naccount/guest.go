package naccount

// 网易「游客」账号：创建 -> 实名 -> 绑手机
//
// 移植自 server-web.mjs 的 createGuestByReplay / mpayRealnameVerify /
// mpayBindSms / mpayBindUpdate。
//
// 游客是网易给「不注册账号也能玩」的路径：设备维度建一个匿名号，
// 之后必须完成实名、绑手机才能进别人（租赁）服。

import (
	"encoding/json"
	"fmt"
	"net/url"
)

// 游客链路专用的设备与加密参数（与网页端逐字节一致）
const (
	guestDevice  = "amawv7qac7uxyz2x-d"
	guestParams  = "e6cd9de86bffba3dd3c928d37e1002b7"
	guestOpts    = "nickname,avatar,realname_status,mobile_bind_status,exit_popup_info,mask_related_mobile,related_login_status,detect_is_new_user"
	guestUALabel = "com.netease.x19/840301327 NeteaseMobileGame/a5.16.0 (M511CD;37)"
)

// guestBaseForm 游客链路的公共表单
func guestBaseForm() url.Values {
	v := url.Values{}
	v.Set("game_id", gameID)
	v.Set("gv", "840301327")
	v.Set("gvn", "3.10.5.301327")
	v.Set("cv", "a5.16.0")
	v.Set("sv", "37")
	v.Set("app_type", "games")
	v.Set("app_mode", "2")
	v.Set("jf_game_id", jfGameID)
	v.Set("pkg_channel", "netease")
	v.Set("app_channel", "netease")
	v.Set("mcount_app_key", "EEkEEXLymcNjM42yLY3Bn6AO15aGy4yq")
	v.Set("_cloud_extra_base64", "e30=")
	v.Set("sc", "1")
	return v
}

// CreateGuest 创建一个网易游客账号
//
// 用网页端抓到的那份加密 params 重放，服务端会分配一个新的匿名账号。
func CreateGuest() (*Accounts, error) {
	form := guestBaseForm()
	form.Set("opt_fields", guestOpts)
	form.Set("params", guestParams)
	now := fmt.Sprintf("%d", nowMillis())
	form.Set("transid", "4b682acaa5f93167_"+now+"_1")
	form.Set("mcount_transaction_id", form.Get("transid"))

	path := "/games/" + gameID + "/devices/" + guestDevice + "/users/by_guest"
	st, txt, err := mpayPostForm(path, form)
	if err != nil {
		return nil, err
	}
	_ = st
	var out struct {
		User   map[string]any `json:"user"`
		Reason string         `json:"reason"`
		Code   int            `json:"code"`
	}
	if json.Unmarshal([]byte(txt), &out) != nil || out.User == nil {
		msg := out.Reason
		if msg == "" {
			msg = trunc(txt)
		}
		return nil, Classify(out.Code, msg)
	}
	id := str(out.User["id"])
	tok := str(out.User["token"])
	if id == "" || tok == "" {
		return nil, fmt.Errorf("游客创建没给账号: %s", trunc(txt))
	}
	return &Accounts{
		SDKUID:    id,
		MpayToken: tok,
		DeviceID:  guestDevice,
		UDID:      "4b682acaa5f93167",
		UniqueID:  "571435b4130f7392248251527e2b78ae",
		Status:    out.User,
	}, nil
}

// SetRealName 给账号做实名认证（三步：verify -> update_by_token -> confirm）
//
// realName / idNum 必须是账号主人本人的信息。
func SetRealName(acc *Accounts, realName, idNum string) error {
	if acc == nil {
		return fmt.Errorf("没有账号信息")
	}
	// 第一步：verify
	form := guestBaseForm()
	form.Set("device_id", acc.DeviceID)
	form.Set("user_id", acc.SDKUID)
	form.Set("token", acc.MpayToken)
	form.Set("realname", realName)
	form.Set("id_region", "86")
	form.Set("id_num", idNum)

	st, txt, err := mpayPostForm("/api/users/realname/verify", form)
	if err != nil {
		return err
	}
	var vout struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	json.Unmarshal([]byte(txt), &vout)
	if st != 200 || (vout.Code != 0 && vout.Code != 200) {
		msg := vout.Reason
		if msg == "" {
			msg = trunc(txt)
		}
		return Classify(vout.Code, msg)
	}

	// 第二步：update_by_token
	st2, txt2, err := mpayPostForm("/api/users/realname/update_by_token", form)
	if err != nil {
		return err
	}
	if st2 != 200 {
		return fmt.Errorf("实名提交失败（HTTP %d）：%s", st2, trunc(txt2))
	}

	// 第三步：confirm_realname（不带姓名/身份证）
	confirm := guestBaseForm()
	confirm.Set("device_id", acc.DeviceID)
	confirm.Set("user_id", acc.SDKUID)
	confirm.Set("token", acc.MpayToken)
	st3, txt3, err := mpayPostForm("/api/users/realname/confirm_realname", confirm)
	if err != nil {
		return err
	}
	if st3 != 200 {
		return fmt.Errorf("实名确认失败（HTTP %d）：%s", st3, trunc(txt3))
	}
	return nil
}

// SendBindSMS 给账号绑定手机：发验证码
func SendBindSMS(acc *Accounts, mobile string) (bool, string, error) {
	form := guestBaseForm()
	form.Set("user_id", acc.SDKUID)
	form.Set("device_id", acc.DeviceID)
	form.Set("token", acc.MpayToken)
	form.Set("new_region", "86")
	form.Set("new_mobile", mobile)
	form.Set("old_region", "86")
	form.Set("old_mobile", "")

	st, txt, err := mpayPostForm("/api/users/binding/send_sms", form)
	if err != nil {
		return false, "", err
	}
	var out struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	json.Unmarshal([]byte(txt), &out)
	if st == 200 && (out.Code == 0 || out.Code == 200) {
		return true, "验证码已发送", nil
	}
	msg := out.Reason
	if msg == "" {
		msg = trunc(txt)
	}
	ae := Classify(out.Code, msg)
	return false, ae.FriendlyMessage(), nil
}

// BindPhone 提交短信验证码，完成手机绑定
func BindPhone(acc *Accounts, mobile, code string) error {
	form := guestBaseForm()
	form.Set("user_id", acc.SDKUID)
	form.Set("device_id", acc.DeviceID)
	form.Set("token", acc.MpayToken)
	form.Set("new_mobile", mobile)
	form.Set("new_region", "86")
	form.Set("smscode", code)
	form.Set("old_smscode", "")
	form.Set("old_mobile", "")
	form.Set("old_region", "86")

	st, txt, err := mpayPostForm("/api/users/binding/update", form)
	if err != nil {
		return err
	}
	var out struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	json.Unmarshal([]byte(txt), &out)
	if st == 200 && (out.Code == 0 || out.Code == 200) {
		return nil
	}
	msg := out.Reason
	if msg == "" {
		msg = trunc(txt)
	}
	return Classify(out.Code, fmt.Sprintf("绑定手机失败：%s", msg))
}

// BindStatus 查询实名/手机绑定状态
func BindStatus(acc *Accounts) (mobileBound bool, realNameStatus any) {
	u := fmt.Sprintf("%s/games/%s/devices/%s/users/%s?opt_fields=mobile_bind_status,realname_status&token=%s",
		baseMpay, gameID, acc.DeviceID, acc.SDKUID, url.QueryEscape(acc.MpayToken))
	st, txt, err := httpGet(u)
	if err != nil || st != 200 {
		return false, nil
	}
	var out struct {
		User map[string]any `json:"user"`
	}
	if json.Unmarshal([]byte(txt), &out) != nil {
		return false, nil
	}
	if out.User == nil {
		return false, nil
	}
	if v, ok := out.User["mobile_bind_status"]; ok {
		switch t := v.(type) {
		case float64:
			mobileBound = t != 0
		case bool:
			mobileBound = t
		}
	}
	return mobileBound, out.User["realname_status"]
}
