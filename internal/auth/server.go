package auth

// 验证服务器客户端。
//
// 客户端启动时向验证服务器要两样东西：登录链 + 租赁服地址。协议很简单，
// 只有一个真正重要的接口：
//
//	POST /api/phoenix/login
//	-> {"success":true, "chainInfo":"{\"chain\":[...]}", "ip_address":"1.2.3.4:13083", ...}
//
// 要点：
//   . chainInfo 是**字符串**（里面再套 JSON），不是对象
//   . ip_address 就是 RakNet 要连的地址
//   . 其余三个接口只是兼容性需要

import (
	"nc/internal/netx"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// LoginRequest 发给验证服务器的请求
type LoginRequest struct {
	ServerCode      string `json:"server_code"`
	ClientPublicKey string `json:"client_public_key,omitempty"`
}

// LoginResponse 验证服务器的响应
type LoginResponse struct {
	Success     bool   `json:"success"`
	Message     string `json:"message"`
	Username    string `json:"username"`
	UID         string `json:"uid"`
	ChainInfo   string `json:"chainInfo"`
	Token       string `json:"token"`
	IPAddress   string `json:"ip_address"`
	RespondTo   string `json:"respond_to"`
	Prove       string `json:"prove"`
}

// Server 验证服务器客户端
type Server struct {
	BaseURL string
	HTTP    *http.Client
}

// NewServer 构造客户端（默认 10 秒超时）
func NewServer(base string) *Server {
	return &Server{
		BaseURL: strings.TrimRight(base, "/"),
		HTTP:    netx.Client(10 * time.Second),
	}
}

// New 取一个 bearer secret（部分实现要求先拿它）
//
// 两种实现都要兼容：
//   . JSON  {"success":true,"token":"..."}
//   . 纯文本 直接回一个 uuid（PhoenixAuth 原版就是这样）
func (s *Server) New() (string, error) {
	resp, err := s.HTTP.Get(s.BaseURL + "/api/new")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	txt := strings.TrimSpace(string(body))

	var out struct {
		Success bool   `json:"success"`
		Token   string `json:"token"`
	}
	if json.Unmarshal(body, &out) == nil && out.Token != "" {
		return out.Token, nil
	}
	// 不是 JSON：当纯文本 token 用（去掉可能的引号）
	if txt != "" && !strings.HasPrefix(txt, "{") {
		return strings.Trim(txt, `"`), nil
	}
	return "", fmt.Errorf("无法解析 /api/new 的响应：%s", truncate(txt, 120))
}

// Login 向验证服务器要登录链和服地址
func (s *Server) Login(req LoginRequest) (*LoginResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpResp, err := s.HTTP.Post(s.BaseURL+"/api/phoenix/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("连不上验证服务器 %s：%w", s.BaseURL, err)
	}
	defer httpResp.Body.Close()
	raw, _ := io.ReadAll(httpResp.Body)

	if httpResp.StatusCode != 200 {
		return nil, fmt.Errorf("验证服务器 HTTP %d：%s", httpResp.StatusCode, truncate(string(raw), 200))
	}
	var out LoginResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析登录响应失败：%w（原文 %s）", err, truncate(string(raw), 200))
	}
	if !out.Success {
		return nil, fmt.Errorf("验证服务器拒绝：%s", or(out.Message, "（没有 message）"))
	}
	if out.ChainInfo == "" {
		return nil, fmt.Errorf("验证服务器没给 chainInfo")
	}
	if out.IPAddress == "" {
		return nil, fmt.Errorf("验证服务器没给 ip_address（客户端不知道连哪）")
	}
	return &out, nil
}

// TransferStartType 交接模式：原样回显
func (s *Server) TransferStartType(content string) (string, error) {
	u := s.BaseURL + "/api/phoenix/transfer_start_type?content=" + content
	resp, err := s.HTTP.Post(u, "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Success bool   `json:"success"`
		Data    string `json:"data"`
	}
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	return out.Data, nil
}

// CheckNum 转服校验数字
func (s *Server) CheckNum() (string, error) {
	resp, err := s.HTTP.Post(s.BaseURL+"/api/phoenix/transfer_check_num",
		"application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Success bool   `json:"success"`
		Value   string `json:"value"`
	}
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	return out.Value, nil
}

// Health 探活
func (s *Server) Health() error {
	_, err := s.New()
	return err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
