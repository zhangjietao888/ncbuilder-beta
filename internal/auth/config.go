// Package auth 负责「我是谁」：登录链、版本配置、与验证服务器交互。
//
// 这一层完全独立于网络层 -- 它只产出两样东西：
//
//  1. 一段登录链（两截 ES384 JWT，JSON 形如 {"chain":["t1","t2"]}）
//  2. 一个租赁服地址（IP:端口）
//
// 拿到这两样，连服务器才有意义。这也是为什么先写它、并且可以单独测试。
package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Version 是一组「会随时间变」的版本常量。
//
// 它们影响的是 pe-authentication 与登录链，和协议版本无关：
//
//	Engine / Patch   发给网易账号接口的版本号（错了会回 code=2000 客户端登录版本异常）
//	ConstPrefix      sign 的前缀（message = prefix + seed）
type Version struct {
	Engine      string
	Patch       string
	ConstPrefix string
	Source      string // prefix 来源：config / auto
}

// Config 是整个客户端的配置（从 JSON 读）
type Config struct {
	// Version 版本常量
	Version Version

	// ServerCode 8 位租赁服号
	ServerCode string

	// AuthServer 验证服务器地址（返回登录链与服地址）
	AuthServer string

	// ServerID 内部 server_id（做 netease_sid 用）。
	// 注意它**不是** 8 位服号：服号是给人看的，sid 是服务端内部 ID。
	ServerID string

	// DisplayName 游戏内昵称
	DisplayName string

	// UID 数字 uid（登录链里要用数字，不能是字符串）
	UID string

	// RakNetProtocol RakNet 握手协议版本（网易租赁服 8、官方 11）
	RakNetProtocol byte

	// PyRPCPacketID 网易 PyRpc 通道的 packet id；0 = 未知
	// 这是一个**必须实测确认**的值，不能猜（猜错会被直接踢）
	PyRPCPacketID uint32
}

// rawConfig 对应 config/netease.json 的结构
type rawConfig struct {
	Netease struct {
		Version struct {
			Engine string `json:"engine"`
			Patch  string `json:"patch"`
		} `json:"version"`
		ConstPrefix      string `json:"pe_const_prefix"`
		ConstPrefixParts struct {
			EngineHash string `json:"engine_hash"`
			PatchHash  string `json:"patch_hash"`
		} `json:"pe_const_prefix_parts"`
		PyRPCPacketID  uint32 `json:"pyrpc_packet_id"`
		RakNetProtocol int    `json:"raknet_protocol"`
		TargetClient struct {
			Minecraft string `json:"minecraft"`
		} `json:"target_client"`
	} `json:"netease"`

	// 客户端自用（可选）
	ServerCode  string `json:"server_code"`
	ServerID    string `json:"server_id"`
	AuthServer  string `json:"auth_server"`
	DisplayName string `json:"display_name"`
	UID         string `json:"uid"`
}

// LoadConfig 读配置并解析版本常量。
//
// 规则（和 config/netease.json 里的说明一致）：
//
//	. 有完整 pe_const_prefix -> 直接用
//	. 只有占位符/为空，但两段 hash 齐 -> 按 engine+hash+patch+hash 自动重拼
//	. 都不行 -> 报错，并说清该怎么补
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读配置失败: %w", err)
	}
	var rc rawConfig
	if err := json.Unmarshal(b, &rc); err != nil {
		return nil, fmt.Errorf("解析配置失败: %w", err)
	}

	c := &Config{
		ServerCode:  rc.ServerCode,
		ServerID:    rc.ServerID,
		AuthServer:  rc.AuthServer,
		DisplayName: rc.DisplayName,
		UID:         rc.UID,
	}
	if c.AuthServer == "" {
		c.AuthServer = "http://127.0.0.1:2334"
	}

	n := rc.Netease
	c.PyRPCPacketID = n.PyRPCPacketID
	if n.RakNetProtocol > 0 && n.RakNetProtocol < 256 {
		c.RakNetProtocol = byte(n.RakNetProtocol)
	}
	c.Version.Engine = strings.TrimSpace(n.Version.Engine)
	c.Version.Patch = strings.TrimSpace(n.Version.Patch)

	prefix := strings.TrimSpace(n.ConstPrefix)
	if !isPlaceholder(prefix) && prefix != "" {
		c.Version.ConstPrefix = prefix
		c.Version.Source = "config"
	} else if n.ConstPrefixParts.EngineHash != "" && n.ConstPrefixParts.PatchHash != "" {
		c.Version.ConstPrefix = n.Version.Engine +
			n.ConstPrefixParts.EngineHash +
			n.Version.Patch +
			n.ConstPrefixParts.PatchHash
		c.Version.Source = "auto"
	}

	if c.Version.Engine == "" || c.Version.Patch == "" || c.Version.ConstPrefix == "" {
		return nil, fmt.Errorf(
			"版本配置不完整：engine=%q patch=%q prefix=%q\n"+
				"  请在配置里补 netease.version.engine / patch（以及 pe_const_prefix 或其两段 hash）",
			c.Version.Engine, c.Version.Patch, short(c.Version.ConstPrefix))
	}
	// 结构自检：prefix 应 = engine + 32hex + patch + 64hex
	if !strings.HasPrefix(c.Version.ConstPrefix, c.Version.Engine) {
		return nil, fmt.Errorf(
			"const_prefix 不以 engine(%s) 开头 -- 版本号和前缀不配套\n"+
				"  （改过 engine/patch 却没改前缀，就是这种症状）", c.Version.Engine)
	}
	return c, nil
}

func isPlaceholder(s string) bool {
	up := strings.ToUpper(s)
	for _, h := range []string{"PUT-", "YOUR-", "<"} {
		if strings.Contains(up, h) {
			return true
		}
	}
	return false
}

func short(s string) string {
	if len(s) <= 24 {
		return s
	}
	return s[:24] + "..."
}

// Describe 人类可读的配置摘要（doctor 子命令用）
func (c *Config) Describe() string {
	var b strings.Builder
	fmt.Fprintf(&b, "版本配置\n")
	fmt.Fprintf(&b, "  engine        %s\n", c.Version.Engine)
	fmt.Fprintf(&b, "  patch         %s\n", c.Version.Patch)
	fmt.Fprintf(&b, "  const_prefix  %s（来源 %s，长度 %d）\n",
		short(c.Version.ConstPrefix), c.Version.Source, len(c.Version.ConstPrefix))
	fmt.Fprintf(&b, "连接配置\n")
	fmt.Fprintf(&b, "  服号          %s\n", or(c.ServerCode, "（未设置）"))
	fmt.Fprintf(&b, "  server_id     %s\n", or(c.ServerID, "（未设置，将用服号代替）"))
	fmt.Fprintf(&b, "  验证服务器    %s\n", c.AuthServer)
	fmt.Fprintf(&b, "  uid           %s\n", or(c.UID, "（未设置）"))
	fmt.Fprintf(&b, "  昵称          %s\n", or(c.DisplayName, "（未设置）"))
	fmt.Fprintf(&b, "  RakNet 协议    %d（网易租赁服 8 / 官方 11）\n", c.RakNetProtocol)
	if c.PyRPCPacketID == 0 {
		fmt.Fprintf(&b, "  PyRpc id      未配置（握手包不会发出，只报告跳过）\n")
	} else {
		fmt.Fprintf(&b, "  PyRpc id      0x%02X\n", c.PyRPCPacketID)
	}
	return b.String()
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
