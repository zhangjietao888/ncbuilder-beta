package naccount

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Credential 本地保存的登录凭据（下次启动免登录）
type Credential struct {
	// 登录方式：guest / phone / email
	Method string `json:"method"`
	// Account 账号（游客为空）
	Account string `json:"account"`
	// Password 密码（勾选"记住密码"才存，默认不存）
	Password string `json:"password,omitempty"`
	// SDKUID / MpayToken mpay 那一层
	SDKUID    string `json:"sdkuid,omitempty"`
	MpayToken string `json:"mpay_token,omitempty"`
	// ServerPassword 上次用过的租赁服密码（按服号记）
	ServerPassword string `json:"server_password,omitempty"`
	// ServerPasswordFor 该密码对应的服号
	ServerPasswordFor string `json:"server_password_for,omitempty"`

	// UID / Token 网易数字 uid 与 user-token（换链用）
	UID   string `json:"uid,omitempty"`
	Token string `json:"token,omitempty"`
	// DisplayName 机器人显示名（进服时用）
	DisplayName string `json:"display_name,omitempty"`
	// DeviceID / UDID 设备标识
	DeviceID string `json:"device_id,omitempty"`
	UDID     string `json:"udid,omitempty"`

	// RealName 用户自己的实名信息（注册时录入，仅本机保存）
	RealNameName string `json:"realname_name,omitempty"`
	RealNameID   string `json:"realname_id,omitempty"`
	// ServerCode 上次用的服号
	ServerCode string `json:"server_code,omitempty"`
	// ServerID 服号对应的 server_id
	ServerID string `json:"server_id,omitempty"`
	// Address 上次的服务器地址 host:port
	Address string `json:"address,omitempty"`
	// ChainJSON 上次的登录链（换链前可复用）
	ChainJSON string `json:"chain_json,omitempty"`
	// UpdatedAt 最后更新时间
	UpdatedAt time.Time `json:"updated_at"`
}

// ConfigDir 返回配置目录（%APPDATA%\nc）。
//
// 老版本这里写死成 "a"（Go 包名 cmd/a），于是用户的凭据、断点、
// 进度文件全落在 %APPDATA%\a 下 —— 看目录名完全不知道是谁的。
// 现在改成 nc，和 %LOCALAPPDATA%\nc\assets 保持一致。
//
// 迁移：首次调用时如果新目录不存在、旧目录存在，就把整个旧目录搬过来。
// 只搬一次，之后不再看旧目录。
func ConfigDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	newDir := filepath.Join(base, "nc")
	oldDir := filepath.Join(base, "a")
	migrateOnce.Do(func() { migrateOldDir(oldDir, newDir) })
	return newDir
}

// CredentialPath 凭据文件路径
func CredentialPath() string {
	return filepath.Join(ConfigDir(), "cred.json")
}

// KeyPath 客户端私钥路径
func KeyPath() string {
	return filepath.Join(ConfigDir(), "client_key.pem")
}

// credMagic 加密凭据文件的头部标记
const credMagic = "AENC1:"

// SaveCredential 写本地凭据（加密存储）
//
// Windows 用 DPAPI（绑定当前用户），其它平台用 AES-256-GCM。
// 文件里不会再出现明文账号/密码/token。
func SaveCredential(c *Credential) error {
	if c == nil {
		return fmt.Errorf("凭据为空")
	}
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		return err
	}
	c.UpdatedAt = time.Now()
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	enc, err := protectLocal(raw)
	if err != nil {
		return err
	}
	data := credMagic + base64.StdEncoding.EncodeToString(enc)
	return os.WriteFile(CredentialPath(), []byte(data), 0o600)
}

// LoadCredential 读本地凭据；不存在或解不开返回 nil
func LoadCredential() *Credential {
	raw, err := os.ReadFile(CredentialPath())
	if err != nil {
		return nil
	}
	txt := string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))

	var plain []byte
	if strings.HasPrefix(txt, credMagic) {
		blob, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(txt[len(credMagic):]))
		if derr != nil {
			return nil
		}
		plain, derr = unprotectLocal(blob)
		if derr != nil {
			return nil
		}
	} else {
		// 旧版是明文 JSON：解析成功后顺手迁移成加密格式
		plain = []byte(txt)
	}

	var c Credential
	if json.Unmarshal(plain, &c) != nil {
		return nil
	}
	if !strings.HasPrefix(txt, credMagic) {
		_ = SaveCredential(&c)
	}
	return &c
}

// MaskAccount 打码显示账号：chi***@163.com / 191****2282
func MaskAccount(account string) string {
	account = strings.TrimSpace(account)
	if account == "" {
		return "(空)"
	}
	if i := strings.Index(account, "@"); i > 0 {
		name, domain := account[:i], account[i:]
		if len(name) <= 3 {
			return name[:1] + "***" + domain
		}
		return name[:3] + "***" + domain
	}
	if len(account) == 11 {
		return account[:3] + "****" + account[7:]
	}
	if len(account) > 6 {
		return account[:3] + "***" + account[len(account)-2:]
	}
	return "***"
}

// MethodLabel 返回登录方式的中文名
func MethodLabel(method string) string {
	switch method {
	case "phone":
		return "手机号"
	case "email":
		return "邮箱"
	case "guest":
		return "游客"
	}
	return method
}

// Device 返回凭据里的设备信息（没有则用默认）
func (c *Credential) Device() Device {
	d := defaultDevice
	if c != nil {
		if c.DeviceID != "" {
			d.DeviceID = c.DeviceID
		}
		if c.UDID != "" {
			d.UDID = c.UDID
		}
	}
	return d
}

// SaveServerPassword 记住某个服号的租赁服密码。
//
// 服务器设了密码后，每次进服都要过 world-enter/get 的 pwd 校验；
// 记下来就不用每回都问（也不至于因为直接回车把密码清空）。
func SaveServerPassword(serverCode, pwd string) {
	if serverCode == "" || pwd == "" {
		return
	}
	c := LoadCredential()
	if c == nil {
		c = &Credential{}
	}
	if c.ServerPassword == pwd && c.ServerPasswordFor == serverCode {
		return
	}
	c.ServerPassword = pwd
	c.ServerPasswordFor = serverCode
	_ = SaveCredential(c)
}

// CachedServerPassword 取某个服号记下的密码（服号不匹配就返回空）
func CachedServerPassword(serverCode string) string {
	c := LoadCredential()
	if c == nil || c.ServerPasswordFor != serverCode {
		return ""
	}
	return c.ServerPassword
}

// migrateOnce 保证迁移只做一次（ConfigDir 会被频繁调用）
var migrateOnce sync.Once

// migrateOldDir 把旧目录 %APPDATA%\a 下的文件逐个复制到 %APPDATA%\nc。
//
// 为什么是逐文件而不是整个目录 rename：nc 目录可能已经存在
// （actorcache 之类先建过），rename 会失败，迁移就悄悄跳过了。
// 这里只补新目录里还没有的文件，已有的不覆盖 —— 用户在旧目录里
// 改过的内容会被新目录里的同名文件挡住，是有意为之。
func migrateOldDir(oldDir, newDir string) {
	entries, err := os.ReadDir(oldDir)
	if err != nil {
		return // 旧目录不存在，没什么可迁的
	}
	if err := os.MkdirAll(newDir, 0o700); err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		dst := filepath.Join(newDir, name)
		if _, err := os.Stat(dst); err == nil {
			continue // 新目录已有，不覆盖
		}
		src := filepath.Join(oldDir, name)
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		_ = os.WriteFile(dst, data, 0o600)
	}
}
