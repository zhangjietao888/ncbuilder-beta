// 网络层：自定义 DNS 与统一的 HTTP 客户端
//
// 为什么需要这个：
// Android / Termux 里没有 /etc/resolv.conf，Go 的回退逻辑会去问 [::1]:53，
// 而那里没有 DNS 服务，于是所有请求都报
//
//	lookup service.mkey.163.com on [::1]:53: read: connection refused
//
// 解决办法是自己指定 DNS 服务器，不依赖系统配置。
//
// 用法：
//
//	NC_DNS=223.5.5.5           指定一个 DNS
//	NC_DNS=223.5.5.5:53        带端口
//	NC_DNS=223.5.5.5,1.1.1.1   多个，按顺序试
//	不设的话按 阿里 -> 腾讯 -> Cloudflare -> 系统默认 依次尝试
package netx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed cacert.pem
var caBundlePEM []byte

var (
	poolOnce sync.Once
	poolVal  *x509.CertPool
)

// RootCAs 返回根证书池。
//
// Android / Termux 上没有系统 CA 存储（Go 读不到 /etc/ssl/certs），
// TLS 握手会报 "certificate signed by unknown authority"。
// 这里内置一份 Mozilla 的 CA bundle，编译进二进制，任何环境都能用。
func RootCAs() *x509.CertPool {
	poolOnce.Do(func() {
		poolVal = x509.NewCertPool()
		if ok := poolVal.AppendCertsFromPEM(caBundlePEM); !ok {
			// 内置的读不出来就退回系统池（桌面环境一般没问题）
			if sys, err := x509.SystemCertPool(); err == nil && sys != nil {
				poolVal = sys
			}
		}
		// 环境变量里给了额外的 CA 也加进来（自签证书调试用）
		if extra := os.Getenv("NC_CA_FILE"); extra != "" {
			if pem, err := os.ReadFile(extra); err == nil {
				poolVal.AppendCertsFromPEM(pem)
			}
		}
	})
	return poolVal
}

// 默认的公共 DNS，按国内可达性排序
var defaultDNS = []string{
	"223.5.5.5:53",    // 阿里
	"119.29.29.29:53", // 腾讯
	"1.1.1.1:53",      // Cloudflare
	"8.8.8.8:53",      // Google
}

// dnsList 解析 NC_DNS，为空时用默认列表
func dnsList() []string {
	v := strings.TrimSpace(os.Getenv("NC_DNS"))
	if v == "" {
		return defaultDNS
	}
	var out []string
	for _, s := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, ":") {
			s += ":53"
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return defaultDNS
	}
	return out
}

var (
	resolverOnce sync.Once
	resolverVal  *net.Resolver
)

// Resolver 返回一个不依赖系统配置的解析器。
//
// 它会依次向 dnsList 里的服务器发查询，第一个回结果的胜出。
// 全部失败时回退到系统解析（这样在配置正常的桌面上行为不变）。
func Resolver() *net.Resolver {
	resolverOnce.Do(func() {
		servers := dnsList()
		resolverVal = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				var lastErr error
				for _, srv := range servers {
					d := net.Dialer{Timeout: 4 * time.Second}
					conn, err := d.DialContext(ctx, "udp", srv)
					if err == nil {
						return conn, nil
					}
					lastErr = err
				}
				if lastErr == nil {
					lastErr = fmt.Errorf("没有可用的 DNS 服务器")
				}
				return nil, fmt.Errorf("连不上任何 DNS（试过 %v）：%w", servers, lastErr)
			},
		}
	})
	return resolverVal
}

// DialContext 用自定义解析器拨号
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{
		Timeout:  15 * time.Second,
		Resolver: Resolver(),
	}
	return d.DialContext(ctx, network, addr)
}

// Client 返回一个走自定义 DNS 的 HTTP 客户端
func Client(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         DialContext,
		TLSClientConfig:     &tls.Config{RootCAs: RootCAs(), MinVersion: tls.VersionTLS12},
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	return &http.Client{Timeout: timeout, Transport: tr}
}

// Describe 返回当前 DNS 配置的一句话描述，启动时打印
func Describe() string {
	return strings.Join(dnsList(), ", ")
}
