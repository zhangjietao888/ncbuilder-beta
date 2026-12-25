package naccount

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

//go:embed data/login_template.json
var templateJSON []byte

// Device 设备信息（与官方客户端一致，登录时上报）
type Device struct {
	DeviceID  string
	UDID      string
	DeviceKey string // 16 字节 AES-128 的 hex
	UniqueID  string // mpay 的 unique_id
}

// 默认设备：与官方客户端登录时上报的一致。
//
// device_key 是 mpay 解密 params 的密钥，随便编一个会被服务端判为
// 「用户请求参数错误」(code 1003)。
// 账号和它的设备是绑定的：用错设备号登录会直接被判「用户登录已失效」。
// 所以按登录方式给三套设备，谁也不能混用。

// deviceEmail 邮箱/账号密码登录用的设备
var deviceEmail = Device{
	DeviceID:  "amawv7aac7uhhiz5-d",
	UDID:      "68D05D041E933D539226E4D6096247F5",
	DeviceKey: "36313339366a76636565636c747a3037",
	UniqueID:  "571435b4130f7392248251527e2b78ae",
}

// devicePhone 手机号验证码登录用的设备
var devicePhone = Device{
	DeviceID:  "amawv7aac7uhgb6e-d",
	UDID:      "be1b74a5fb5402cc2b462232b531c672cbf387e1",
	DeviceKey: "36313339366a76636565636c747a3037",
	UniqueID:  "be1b74a5fb5402cc2b462232b531c672cbf387e1",
}

// deviceGuest 游客创建用的设备
var deviceGuest = Device{
	DeviceID:  "amawv7qac7uxyz2x-d",
	UDID:      "b3e4c2da9ad55926",
	DeviceKey: "36313339366a76636565636c747a3037",
	UniqueID:  "571435b4130f7392248251527e2b78ae",
}

// defaultDevice 默认（邮箱链路）
var defaultDevice = deviceEmail

// DeviceFor 按登录方式返回对应设备
//
// 调试：NC_LOGIN_DEVICE=<device_id>/<udid> 可临时换一套设备。
func DeviceFor(method Method) Device {
	if v := os.Getenv("NC_LOGIN_DEVICE"); v != "" {
		parts := strings.SplitN(v, "/", 2)
		d := deviceEmail
		d.DeviceID = parts[0]
		if len(parts) == 2 && parts[1] != "" {
			d.UDID = parts[1]
			d.UniqueID = parts[1]
		}
		return d
	}
	switch method {
	case MethodPhone:
		return devicePhone
	case MethodGuest:
		return deviceGuest
	}
	return deviceEmail
}

const (
	gameID   = "aecfrxodyqaaaajp-g-x19"
	jfGameID = "x19"
	sdkVer   = "5.16.0"
)

// loginTemplate pe-authentication 的模板
type loginTemplate struct {
	Host          string         `json:"host"`
	Path          string         `json:"path"`
	ConstPrefix   string         `json:"const_prefix"`
	EngineVersion string         `json:"engine_version"`
	PatchVersion  string         `json:"patch_version"`
	PayChannel    string         `json:"pay_channel"`
	ExtraParam    string         `json:"extra_param"`
	SAData        string         `json:"sa_data"`
	SauthJSON     map[string]any `json:"sauth_json"`
	// Headers 官方客户端这一条请求带的头（HAR 原文）。
	// content-length / accept-encoding 不抄：见 applyHeaders。
	Headers map[string]string `json:"headers"`
}

func loadTemplate() (*loginTemplate, error) {
	var t loginTemplate
	if err := json.Unmarshal(templateJSON, &t); err != nil {
		return nil, fmt.Errorf("内置登录模板损坏: %w", err)
	}
	return &t, nil
}

// applyHeaders 按模板里抓到的官方请求头设置（user-agent / content-type）。
//
// 为什么 content-length 和 accept-encoding 不在这里设：
//
//	content-length   官方值 = **hex 密文长度**（HAR 里 4706 / 834）。我们的 body 就是
//	                 enc() 产出的 hex 串，net/http 会按实际长度自动写这个头，
//	                 手写反而容易和后面对不上。
//	accept-encoding  官方发了 gzip。net/http 对没显式设这个头的请求会**自动**加
//	                 Accept-Encoding: gzip 并透明解压；一旦自己设，就不再透明解压，
//	                 dec() 拿到的是 gzip 字节，直接失败。
func (t *loginTemplate) applyHeaders(req *http.Request) {
	ua := t.Headers["user-agent"]
	if ua == "" {
		ua = userAgent
	}
	ct := t.Headers["content-type"]
	if ct == "" {
		ct = "application/json"
	}
	req.Header.Set("user-agent", ua)
	req.Header.Set("content-type", ct)
}

// renderSAData 把模板里的 sa_data 按「这次实际登录用的设备」重写。
//
// 官方客户端上报的 sa_data 是它自己那台机器的指纹：里面的 udid / first_udid 与
// mpay 的 udid、sauth_json 的 udid 必须**是同一个值**。模板是从 HAR 抄下来的，
// 写死的是抓包那台机器的 udid；不替换就会出现「mpay 报 A、pe-auth 的 sa_data 报 B」
// 的指纹撕裂 -- 这正是风控最容易抓的信号。
//
// 只动 udid / first_udid，其余（机型、内存、核心数、网络类型...）保持抓包原值：
// 这些属于「抄官方」，改了反而更假。
func renderSAData(tpl *loginTemplate, dev Device) string {
	sa := tpl.SAData
	if sa == "" || dev.UDID == "" {
		return sa
	}
	dec := json.NewDecoder(strings.NewReader(sa))
	// UseNumber：ram/rom 是 1.6e10 这种大整数，走 float64 会被写成 1.61875968e+10
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return sa
	}
	m["udid"] = dev.UDID
	m["first_udid"] = dev.UDID

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// 官方 sa_data 里没有 < > &，但 json 默认会把它们转成 \u003c 之类，关掉更稳
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return sa
	}
	out := buf.String() // Encode 自带结尾换行，与官方 sa_data 的结尾换行一致
	if !strings.HasSuffix(sa, "\n") {
		out = strings.TrimSuffix(out, "\n")
	}
	return out
}

// Method 登录方式
type Method string

const (
	MethodGuest Method = "guest" // 游客
	MethodPhone Method = "phone" // 手机号
	MethodEmail Method = "email" // 邮箱
)

// Accounts mpay 那一层的结果
type Accounts struct {
	SDKUID    string
	MpayToken string
	DeviceID  string
	UDID      string
	UniqueID  string
	Status    map[string]any // 网易返回的原始 user 字段（实名/绑手机状态）
}

// mpayForm 拼 mpay 的公共参数
func mpayForm() url.Values {
	v := url.Values{}
	v.Set("app_channel", "netease")
	v.Set("app_mode", "2")
	v.Set("game_id", gameID)
	v.Set("jf_game_id", jfGameID)
	v.Set("gv", "840301327")
	v.Set("gvn", "3.10.5.301327")
	v.Set("cv", "a5.16.0")
	v.Set("sv", "37")
	v.Set("app_type", "games")
	v.Set("pkg_channel", "netease")
	v.Set("app_channel", "netease")
	v.Set("mcount_app_key", "EEkEEXLymcNjM42yLY3Bn6AO15aGy4yq")
	v.Set("_cloud_extra_base64", "e30=")
	v.Set("sc", "1")
	return v
}

// mpayPost 发 mpay 表单
func mpayPost(path string, form url.Values) (int, string, error) {
	now := fmt.Sprintf("%d", nowMillis())
	form.Set("transid", "4b682acaa5f93167_"+now+"_1")
	form.Set("mcount_transaction_id", form.Get("transid"))

	req, err := http.NewRequest(http.MethodPost, baseMpay+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("user-agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), nil
}

// LoginPassword 邮箱/手机号 + 密码登录
// loginFailureError 把 mpay 登录失败响应里的 code / reason / verify_url
// 组装成带分类的错误。
//
// code 1351 是「账号存在安全风险，请进行安全验证」，响应里带 verify_url
// （登录安全验证页面，ticket 已嵌在地址里）——调用方要把它打印出来给用户。
func loginFailureError(code int, reason, verifyURL string) *APIError {
	ae := Classify(code, reason)
	ae.VerifyURL = verifyURL
	return ae
}

func LoginPassword(account, password string, dev Device) (*Accounts, error) {
	if dev.DeviceID == "" {
		dev = defaultDevice
	}
	// params 是 {password(md5), unique_id, username} 的 AES-ECB 密文
	plain := fmt.Sprintf(`{"password":%q,"unique_id":%q,"username":%q}`,
		md5Hex(password), dev.UniqueID, account)
	params, err := aesECBHex(dev.DeviceKey, []byte(plain))
	if err != nil {
		return nil, fmt.Errorf("加密登录参数失败: %w", err)
	}
	form := mpayForm()
	form.Set("un", base64.StdEncoding.EncodeToString([]byte(account)))
	form.Set("params", params)
	form.Set("opt_fields", "nickname,avatar,realname_status,mobile_bind_status,mask_related_mobile,related_login_status")
	form.Set("device_id", dev.DeviceID)
	form.Set("udid", dev.UDID)
	form.Set("device_udid", dev.UDID)

	st, txt, err := mpayPost("/games/"+gameID+"/devices/"+dev.DeviceID+"/users", form)
	if err != nil {
		return nil, err
	}
	return parseLoginPasswordResponse(txt, st, dev)
}

// parseLoginPasswordResponse 解析 mpay 密码登录响应。
//
// 成功时返回 Accounts；失败时返回带分类的 *APIError。
// 命中风控时（HTTP 403 / code 1351）响应里带 verify_url ——
// 官方客户端抓包（2026-12-18）里「登录安全验证」页面的地址就是它：
//
//	{"reason":"账号存在安全风险，请进行安全验证。","code":1351,
//	 "verify_url":"https://service.mkey.163.com/mpay/page/assets/risk-reverify/?...&ticket=..."}
//
// 必须把它带给调用方打印出来，用户自己去浏览器完成验证。
// 独立成函数是为了能用真实响应做回归测试。
func parseLoginPasswordResponse(txt string, st int, dev Device) (*Accounts, error) {
	var out struct {
		User      map[string]any `json:"user"`
		Reason    string         `json:"reason"`
		Code      int            `json:"code"`
		VerifyURL string         `json:"verify_url"`
	}
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		return nil, fmt.Errorf("登录响应解析失败 HTTP %d: %s", st, trunc(txt))
	}
	if out.User == nil || str(out.User["token"]) == "" {
		msg := out.Reason
		if msg == "" {
			msg = fmt.Sprintf("mpay 登录失败 HTTP %d", st)
		}
		return nil, loginFailureError(out.Code, msg, out.VerifyURL)
	}
	return &Accounts{
		SDKUID:    str(out.User["id"]),
		MpayToken: str(out.User["token"]),
		DeviceID:  dev.DeviceID,
		UDID:      dev.UDID,
		UniqueID:  dev.UniqueID,
	}, nil
}

// LoginGuest 游客注册（无账号：设备首次登录即注册）
func LoginGuest(dev Device) (*Accounts, error) {
	if dev.DeviceID == "" {
		dev = defaultDevice
	}
	// 游客用随机 udid + is_unisdk_guest=1 走同一套 mpay 接口
	udid := dev.UDID
	// 游客同样要带加密的 params（空账号 + 空密码 + 设备号）
	plain := fmt.Sprintf(`{"password":%q,"unique_id":%q,"username":""}`, md5Hex(""), dev.UniqueID)
	params, perr := aesECBHex(dev.DeviceKey, []byte(plain))
	if perr != nil {
		return nil, fmt.Errorf("加密游客参数失败: %w", perr)
	}
	form := mpayForm()
	form.Set("params", params)
	form.Set("device_id", dev.DeviceID)
	form.Set("udid", udid)
	form.Set("device_udid", udid)
	form.Set("is_unisdk_guest", "1")
	form.Set("opt_fields", "nickname,avatar,realname_status,mobile_bind_status,mask_related_mobile,related_login_status")

	st, txt, err := mpayPost("/games/"+gameID+"/devices/"+dev.DeviceID+"/users", form)
	if err != nil {
		return nil, err
	}
	var out struct {
		User   map[string]any `json:"user"`
		Reason string         `json:"reason"`
	}
	if json.Unmarshal([]byte(txt), &out) == nil && out.User != nil && str(out.User["token"]) != "" {
		return &Accounts{
			SDKUID:    str(out.User["id"]),
			MpayToken: str(out.User["token"]),
			DeviceID:  dev.DeviceID,
			UDID:      udid,
		}, nil
	}
	return nil, fmt.Errorf("游客注册失败 HTTP %d: %s", st, trunc(txt))
}

// Exchange 走 uni_sauth 取 oauth2，再走 pe-authentication 换 uid + user-token
func Exchange(acc *Accounts) (uid string, userToken string, err error) {
	if acc == nil {
		return "", "", fmt.Errorf("没有 mpay 账号信息")
	}
	access, err := uniSauth(acc)
	if err != nil {
		return "", "", err
	}
	return peAuth(acc, access)
}

// uniSauth 取 oauth2 access_token
func uniSauth(acc *Accounts) (string, error) {
	body := map[string]any{
		"gameid": "x19", "login_channel": "netease", "app_channel": "netease", "platform": "ad",
		"sdkuid": acc.SDKUID, "udid": acc.UDID, "sessionid": acc.MpayToken, "sdk_version": sdkVer,
		"is_unisdk_guest": 0, "ip": "223.73.115.116",
		"aim_info":           `{"aim":"223.73.115.116","country":"CN","tz":"+0800","tzid":"Asia\/Shanghai","celluar_ip":"","operator":"46011","is_vpn_enabled":false}`,
		"source_app_channel": "netease", "source_platform": "ad", "get_access_token": "1",
		"deviceid": acc.DeviceID, "client_login_sn": randomHex(16), "step": "0", "step2": "0", "hostid": 0,
		"sdklog": fmt.Sprintf(`{"device_model":"M511CD","os_name":"android","os_ver":"17","udid":%q,"app_ver":"840301327","imei":"","area_code":"CN","is_emulator":0,"is_root":0,"oaid":"a62d49099667c956","msa_oaid":"a62d49099667c956"}`, acc.UDID),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, uniSauthURL, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)

	var out struct {
		LoginJSON string `json:"unisdk_login_json"`
	}
	if err := json.Unmarshal(buf, &out); err != nil {
		return "", fmt.Errorf("uni_sauth 响应解析失败: %s", trunc(string(buf)))
	}
	if out.LoginJSON == "" {
		return "", fmt.Errorf("uni_sauth 没返回 unisdk_login_json: %s", trunc(string(buf)))
	}
	decoded, err := base64.StdEncoding.DecodeString(out.LoginJSON)
	if err != nil {
		return "", fmt.Errorf("unisdk_login_json 解码失败: %w", err)
	}
	var u struct {
		Oauth2 struct {
			AccessToken string `json:"access_token"`
		} `json:"oauth2"`
	}
	if err := json.Unmarshal(decoded, &u); err != nil {
		return "", fmt.Errorf("unisdk_login_json 解析失败: %w", err)
	}
	return u.Oauth2.AccessToken, nil
}

// peAuth 换数字 uid + user-token
func peAuth(acc *Accounts, accessToken string) (string, string, error) {
	tpl, err := loadTemplate()
	if err != nil {
		return "", "", err
	}
	sauth := map[string]any{}
	for k, v := range tpl.SauthJSON {
		sauth[k] = v
	}
	sauth["sdkuid"] = acc.SDKUID
	sauth["sessionid"] = acc.MpayToken
	sauth["access_token"] = accessToken
	sauth["client_login_sn"] = randomHex(16)
	// 设备指纹全链路统一：mpay 用什么，pe-auth 就用什么（官方客户端如此）
	sauth["deviceid"] = acc.DeviceID
	sauth["udid"] = acc.UDID
	sauth["get_access_token"] = "1"
	sauth["is_unisdk_guest"] = 0
	// 官方客户端这里是空字符串；之前我们塞了设备串，反而和 mpay 不一致
	sauth["sdklog"] = ""

	// NC_DUMP_SAUTH=<文件>：把这次登录拼好的 sauth_json 存下来。
	// Bunker（FunAuth）登录要求把这份 cookie 当 login_token 传进去。
	if dumpPath := os.Getenv("NC_DUMP_SAUTH"); dumpPath != "" {
		if b, err := json.Marshal(sauth); err == nil {
			_ = os.WriteFile(dumpPath, b, 0600)
		}
	}

	seed := randomUUID()
	message := tpl.ConstPrefix + seed
	body := map[string]any{
		"engine_version": tpl.EngineVersion,
		"extra_param":    orDefault(tpl.ExtraParam, "extra"),
		"message":        message,
		"patch_version":  tpl.PatchVersion,
		"pay_channel":    tpl.PayChannel,
		"sa_data":        renderSAData(tpl, Device{UDID: acc.UDID}),
		"sauth_json":     sauth,
		"seed":           seed,
		"sign":           peSign(message),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", "", err
	}
	payload, err := enc(string(raw))
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequest(http.MethodPost, "https://"+tpl.Host+tpl.Path, strings.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	tpl.applyHeaders(req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("pe-authentication 失败 HTTP %d: %s", resp.StatusCode, trunc(string(buf)))
	}
	plain, err := dec(string(buf))
	if err != nil {
		return "", "", fmt.Errorf("pe-authentication 响应解密失败: %w", err)
	}
	var out struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		UID     any            `json:"uid"`
		Token   string         `json:"token"`
		Entity  map[string]any `json:"entity"`
	}
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return "", "", fmt.Errorf("pe-authentication 响应解析失败: %s", trunc(plain))
	}
	uid := str(out.UID)
	tok := out.Token
	if out.Entity != nil {
		if uid == "" {
			uid = str(out.Entity["entity_id"])
		}
		if uid == "" {
			uid = str(out.Entity["uid"])
		}
		if tok == "" {
			tok = str(out.Entity["token"])
		}
	}
	if uid == "" || tok == "" {
		if os.Getenv("NC_LOG_LOGIN") != "" {
			fmt.Printf("  [login] pe-auth 原文: %s\n", trunc2(plain, 800))
		}
		msg := out.Message
		if msg == "" {
			msg = trunc(plain)
		}
		return "", "", fmt.Errorf("pe-authentication 没给 uid/token: %s", msg)
	}
	return uid, tok, nil
}

// randomHex 生成 n 字节随机数的 hex
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString(make([]byte, n))
	}
	return hex.EncodeToString(b)
}

// randomUUID 生成 uuid v4 字符串（仅用于 seed）
func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0F) | 0x40
	b[8] = (b[8] & 0x3F) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// orDefault 空值取默认
func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// nowMillis 当前毫秒时间戳
func nowMillis() int64 {
	return time.Now().UnixMilli()
}

// RegisterGuest 游客注册：走 uni_sauth 的 is_unisdk_guest=1，不需要账号密码。
//
// 之前用 mpay 的 /users 接口会被拒（code 1003 用户请求参数错误），
// 因为游客没有用户名/密码，必须走 uni_sauth 的游客分支。
func RegisterGuest(dev Device) (uid string, userToken string, err error) {
	if dev.DeviceID == "" {
		dev = defaultDevice
	}
	access, err := uniSauthGuest(dev)
	if err != nil {
		return "", "", fmt.Errorf("游客授权失败：%w", err)
	}
	return peAuthGuest(dev, access)
}

// uniSauthGuest 游客版的 uni_sauth
func uniSauthGuest(dev Device) (string, error) {
	body := map[string]any{
		"gameid": "x19", "login_channel": "netease", "app_channel": "netease", "platform": "ad",
		"sdkuid": "", "udid": dev.UDID, "sessionid": "", "sdk_version": sdkVer,
		"is_unisdk_guest": 1, "ip": "223.73.115.116",
		"aim_info":           `{"aim":"223.73.115.116","country":"CN","tz":"+0800","tzid":"Asia\/Shanghai","celluar_ip":"","operator":"46011","is_vpn_enabled":false}`,
		"source_app_channel": "netease", "source_platform": "ad", "get_access_token": "1",
		"deviceid": dev.DeviceID, "client_login_sn": randomHex(16), "step": "0", "step2": "0", "hostid": 0,
		"sdklog": fmt.Sprintf(`{"device_model":"M511CD","os_name":"android","os_ver":"17","udid":%q,"app_ver":"840301327","imei":"","area_code":"CN","is_emulator":0,"is_root":0,"oaid":"a62d49099667c956","msa_oaid":"a62d49099667c956"}`, dev.UDID),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, uniSauthURL, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)

	var out struct {
		LoginJSON string `json:"unisdk_login_json"`
	}
	if err := json.Unmarshal(buf, &out); err != nil || out.LoginJSON == "" {
		return "", fmt.Errorf("uni_sauth 游客响应异常: %s", trunc(string(buf)))
	}
	decoded, err := base64.StdEncoding.DecodeString(out.LoginJSON)
	if err != nil {
		return "", fmt.Errorf("unisdk_login_json 解码失败: %w", err)
	}
	var u struct {
		Oauth2 struct {
			AccessToken string `json:"access_token"`
		} `json:"oauth2"`
	}
	if err := json.Unmarshal(decoded, &u); err != nil {
		return "", fmt.Errorf("unisdk_login_json 解析失败: %w", err)
	}
	if u.Oauth2.AccessToken == "" {
		return "", fmt.Errorf("游客没有拿到 access_token: %s", trunc(string(decoded)))
	}
	return u.Oauth2.AccessToken, nil
}

// peAuthGuest 游客版的 pe-authentication（is_unisdk_guest=1）
func peAuthGuest(dev Device, accessToken string) (string, string, error) {
	tpl, err := loadTemplate()
	if err != nil {
		return "", "", err
	}
	sauth := map[string]any{}
	for k, v := range tpl.SauthJSON {
		sauth[k] = v
	}
	sauth["sdkuid"] = ""
	sauth["sessionid"] = ""
	sauth["access_token"] = accessToken
	sauth["client_login_sn"] = randomHex(16)
	sauth["deviceid"] = dev.DeviceID
	sauth["udid"] = dev.UDID
	sauth["get_access_token"] = "1"
	sauth["is_unisdk_guest"] = 1

	seed := randomUUID()
	message := tpl.ConstPrefix + seed
	body := map[string]any{
		"engine_version": tpl.EngineVersion,
		"extra_param":    orDefault(tpl.ExtraParam, "extra"),
		"message":        message,
		"patch_version":  tpl.PatchVersion,
		"pay_channel":    tpl.PayChannel,
		"sa_data":        renderSAData(tpl, dev),
		"sauth_json":     sauth,
		"seed":           seed,
		"sign":           peSign(message),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", "", err
	}
	payload, err := enc(string(raw))
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequest(http.MethodPost, "https://"+tpl.Host+tpl.Path, strings.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	tpl.applyHeaders(req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	buf, _ := io.ReadAll(resp.Body)
	plain, derr := dec(string(buf))
	if derr != nil {
		return "", "", fmt.Errorf("游客注册响应异常 HTTP %d: %s", resp.StatusCode, trunc(string(buf)))
	}
	var out struct {
		Code   int            `json:"code"`
		Msg    string         `json:"message"`
		Entity map[string]any `json:"entity"`
	}
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		return "", "", fmt.Errorf("游客注册响应解析失败: %s", trunc(plain))
	}
	ent := out.Entity
	uid := str(ent["entity_id"])
	tok := str(ent["token"])
	if uid == "" || tok == "" {
		msg := out.Msg
		if msg == "" {
			msg = trunc(plain)
		}
		return "", "", fmt.Errorf("游客注册没给 uid/token: %s", msg)
	}
	return uid, tok, nil
}

// RegisterAccount 用「ncbotXXX + 密码 + 用户自己的实名」注册账号。
//
// NetEase 的设备游客接口不接受匿名注册（返回 code 1003），
// 但同一个 mpay 接口在首次用某个用户名登录时会自动注册，
// 所以这里直接带上用户名/密码/实名去创建账号。
//
// realName / realID 为用户本人信息，仅用于本次注册上报。
func RegisterAccount(username, password string, realName, realID string, dev Device) (*Accounts, error) {
	if dev.DeviceID == "" {
		dev = defaultDevice
	}
	// 加密参数：账号 + 密码(md5) + 设备号 + 实名
	plain := fmt.Sprintf(`{"password":%q,"unique_id":%q,"username":%q,"realname":%q,"idcard":%q}`,
		md5Hex(password), dev.UniqueID, username, realName, realID)
	params, err := aesECBHex(dev.DeviceKey, []byte(plain))
	if err != nil {
		return nil, fmt.Errorf("加密注册参数失败: %w", err)
	}
	form := mpayForm()
	form.Set("un", base64.StdEncoding.EncodeToString([]byte(username)))
	form.Set("params", params)
	form.Set("opt_fields", "nickname,avatar,realname_status,mobile_bind_status,mask_related_mobile,related_login_status")
	form.Set("device_id", dev.DeviceID)
	form.Set("udid", dev.UDID)
	form.Set("device_udid", dev.UDID)
	form.Set("is_unisdk_guest", "0")

	st, txt, err := mpayPost("/games/"+gameID+"/devices/"+dev.DeviceID+"/users", form)
	if err != nil {
		return nil, err
	}
	var out struct {
		User   map[string]any `json:"user"`
		Reason string         `json:"reason"`
	}
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		return nil, fmt.Errorf("注册响应解析失败 HTTP %d: %s", st, trunc(txt))
	}
	if out.User == nil || str(out.User["token"]) == "" {
		msg := out.Reason
		if msg == "" {
			msg = fmt.Sprintf("注册失败 HTTP %d", st)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return &Accounts{
		SDKUID:    str(out.User["id"]),
		MpayToken: str(out.User["token"]),
		DeviceID:  dev.DeviceID,
		UDID:      dev.UDID,
		UniqueID:  dev.UniqueID,
	}, nil
}

// DefaultDevice 返回内置设备参数（官方客户端同款）
func DefaultDevice() Device { return defaultDevice }

// trunc2 截断字符串（调试用）
func trunc2(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// LoginGuestNamed 游客注册，可指定用户名（排查用户名格式用）
func LoginGuestNamed(username string, dev Device) (*Accounts, error) {
	if dev.DeviceID == "" {
		dev = defaultDevice
	}
	plain := fmt.Sprintf(`{"password":%q,"unique_id":%q,"username":%q}`,
		md5Hex(""), dev.UniqueID, username)
	params, err := aesECBHex(dev.DeviceKey, []byte(plain))
	if err != nil {
		return nil, fmt.Errorf("加密游客参数失败: %w", err)
	}
	form := mpayForm()
	form.Set("params", params)
	if username != "" {
		form.Set("un", base64.StdEncoding.EncodeToString([]byte(username)))
	}
	form.Set("device_id", dev.DeviceID)
	form.Set("udid", dev.UDID)
	form.Set("device_udid", dev.UDID)
	form.Set("is_unisdk_guest", "1")
	form.Set("opt_fields", "nickname,avatar,realname_status,mobile_bind_status,mask_related_mobile,related_login_status")

	st, txt, err := mpayPost("/games/"+gameID+"/devices/"+dev.DeviceID+"/users", form)
	if err != nil {
		return nil, err
	}
	var out struct {
		User   map[string]any `json:"user"`
		Reason string         `json:"reason"`
		Code   int            `json:"code"`
	}
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		return nil, fmt.Errorf("游客注册响应解析失败 HTTP %d: %s", st, trunc(txt))
	}
	if out.User == nil || str(out.User["token"]) == "" {
		msg := out.Reason
		if msg == "" {
			msg = fmt.Sprintf("游客注册失败 HTTP %d: %s", st, trunc(txt))
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return &Accounts{
		SDKUID:    str(out.User["id"]),
		MpayToken: str(out.User["token"]),
		DeviceID:  dev.DeviceID,
		UDID:      dev.UDID,
		UniqueID:  dev.UniqueID,
	}, nil
}

// mpayPostRaw 直接发一份已拼好的表单（手机验证码那条链路用）
func mpayPostRaw(path string, form url.Values) (int, string, error) {
	req, err := http.NewRequest(http.MethodPost, baseMpay+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("user-agent", "com.netease.x19/840301327 NeteaseMobileGame/a5.16.0 (M511CD;37)")
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), nil
}
