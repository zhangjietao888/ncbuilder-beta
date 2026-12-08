// Bunker（FunAuth）登录客户端。
//
// 为什么加它：Fatalder / PhoenixBuilder 这些能在网易租赁服上正常交互的工具，
// 都是通过 Bunker 服务登录的，并在 SyncUsingMod 里带上服务端返回的 bot 组件
// （outfit_info）。nc 原来直连登录，botComponent 是空表，服务端对这类会话的
// 方块交互（打开告示牌编辑器 / 开容器）不作响应。
//
// 协议（FunAuth 的 Phoenix 兼容接口）：
//
//	GET  /api/new                 -> 纯文本 uuid（会话 token）
//	POST /api/phoenix/login       -> Authorization: Bearer <token>
//	     {username, password, server_code, server_passcode, client_public_key, ...}
//	     <- {success, chainInfo, ip_address, outfit_info, ...}
package naccount

import (
	"nc/internal/netx"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// BunkerClient 一个 Bunker（FunAuth）服务
type BunkerClient struct {
	BaseURL string
	HTTP    *http.Client
}

// NewBunkerClient 创建客户端；baseURL 形如 http://127.0.0.1:2334
func NewBunkerClient(baseURL string) *BunkerClient {
	return &BunkerClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    netx.Client(60 * time.Second),
	}
}

// BunkerLoginRequest 登录参数
type BunkerLoginRequest struct {
	UserName        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	ServerCode      string `json:"server_code"`
	ServerPassword  string `json:"server_passcode"`
	ClientPublicKey string `json:"client_public_key"`
	LoginCCVoice    bool   `json:"login_cc_voice,omitempty"`
	NoLogin         bool   `json:"no_login,omitempty"`
	FBToken         string `json:"login_token,omitempty"`
}

// BunkerLoginResponse 登录结果
type BunkerLoginResponse struct {
	Success        bool            `json:"success"`
	Information    string          `json:"message,omitempty"`
	ChainInfo      string          `json:"chainInfo"`
	RentalServerIP string          `json:"ip_address"`
	BotComponent   map[string]*int `json:"outfit_info,omitempty"`
	BotLevel       int             `json:"growth_level"`
	MasterName     string          `json:"respond_to,omitempty"`
	Extra          map[string]any  `json:"-"`
}

// NewSession 取一个会话 token（GET /api/new）
func (b *BunkerClient) NewSession(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.BaseURL+"/api/new", nil)
	if err != nil {
		return "", err
	}
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 /api/new 失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("/api/new 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	token := strings.TrimSpace(string(body))
	if token == "" {
		return "", fmt.Errorf("/api/new 没返回 token")
	}
	return token, nil
}

// Login 调 /api/phoenix/login
func (b *BunkerClient) Login(ctx context.Context, token string, in BunkerLoginRequest) (*BunkerLoginResponse, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.BaseURL+"/api/phoenix/login", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := b.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 /api/phoenix/login 失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("/api/phoenix/login 返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out BunkerLoginResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("解析登录响应失败: %w（原始：%s）", err, truncate(string(body), 200))
	}
	if !out.Success {
		return nil, fmt.Errorf("Bunker 登录失败: %s", out.Information)
	}
	if out.ChainInfo == "" {
		return nil, fmt.Errorf("Bunker 登录成功但没给 chainInfo")
	}
	return &out, nil
}

// BotComponentInt64 把 outfit_info 转成 map[string]int64（SyncUsingMod 用）
func (r *BunkerLoginResponse) BotComponentInt64() map[string]int64 {
	out := make(map[string]int64, len(r.BotComponent))
	for k, v := range r.BotComponent {
		if v != nil {
			out[k] = int64(*v)
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
