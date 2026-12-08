package naccount

// NetEase link 会话绑定（移植 auth/link_login.py）。
//
// 为什么必须做：authentication-v2 之前要先在 linkserver 上绑一次会话，
// 否则换链会被拒（实测 HTTP 400）。这就是之前 a.exe 换链一直失败的原因。
//
// 协议（与线上逐字节验证过）：
//
//	C->S  RSA_PKCS1(ClientKey[16]) 256B + MAGIC[16]
//	S->C  RSA_PKCS1(ServerKey[16]) 256B      （用 LINKSERVER_PRIV 解）
//	C->S  0x00
//	之后   VarInt(len) || ChaCha8(ClientKey||ServerKey) 加密的 PackMessage
//	S->C   VarInt(len) || ChaCha8(ServerKey||ClientKey) 加密的 JSON
//
//	PackMessage = VarInt(server_id) || 0x00 || len(method) || method || json

import (
	"crypto/aes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"nc/internal/netx"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// linkserver 的 RSA 公钥/私钥（与官方客户端一致）
const linkServerPub = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEArht9ioo6tc3Z7On/80iYjNI+HpxnEpSc0tXC" +
	"9JLykvwkxluZiLPrlvO6sgkkPsQMBXudGRu335dBCVdwfMefY7wswrQG51U+Nw3xfSSRgSptNV8PcmNj" +
	"h6EYAluRSy7AZLcWc6+qJ6fJFOeABGYxNwMVvbpDC0R+t7BtcmQCk+4uXP2dsRjJSs6ALlfT7iEs8IL7" +
	"iRfu1IvomTAc6eJarStgxEBTWdV/d2XfoIshbNYQ9ziBk0iWzHoI15UXFWLL+jZwhQYwzB0f+ilckgFT" +
	"0IFKU4msUUQ7io4CBY2iI1G0BnSQYwpm84WR0HrgKL7uoxtJQ98iPk2GbZgWFv1OTwIDAQAB"

const linkServerPriv = "MIIEpAIBAAKCAQEAx/Ipxphk+HO16oMY8HBOpauKgrdBnuQpH3LhJzsEkgYVK88ObW8w5ts3e0+UWCRJ" +
	"YoCwxPT2CPKeUvJr86gt3ajaOSXEej9iudOUcU6C5bARmkET5EXGvRLH7dnqJt0X2oGUG7H4Okit8+4U" +
	"ydcbjLs3VfXZba73+zqVUWhJPnpm5bnVzrsqu/mDo/EuClH9zp8oWz2RQfyCdVPtCwmY8wg/nrrUZNVV" +
	"/AbgchuTedUHgs0IQ7eqUEZTVWrUFkkv82OvWUlu2RFxfFw4e9cTzEJJVPGxLmowFpFNKzp206jP3uL2" +
	"3VdnHrI8m4CGOqIlyfXgfCfIu/NxbLnzRnbQpQIDAQABAoIBAEvGXciy1olGKOpAVsJAfb3RfgO9+bOC" +
	"2obdnbClcDz66ykYJmqY2hqTd7pW1Wx2DA21ochy4Y9Qi2n6D6le0ksQA+vmgUinHv43zikGzRrJGFKy" +
	"WRyIySG8rWJZ1KB35+NaekvorZ9BDhPE5cH8sKcsCHOeYZFs3vQqJo6cjC2NwBSC+8HzeO+Btcgz88FX" +
	"46tFvNokeGuJqZEEcfhss5dggEdHiUKTJsRXIdxwXqnYv08uPEzn/ogsnCBc5+ujwwds2qxiua599J8l" +
	"Y5KbB3/kBVqtea2MYUX/JUNEAIQRm7ygJ0DJJKRjPO0vYnkxXWC2waY5cRBpKQiTmJVwvf0CgYEA7xA8" +
	"816Y42zRk5eU1ngmVX1GEoVkK6wf0obIgSMHlrwKl5u4rb3Vu8qGIPZ/OPw6zIr+sfAmsR2hFy6mAjQr" +
	"LsGoGmegU1s6Ogr5fqMw55/OWv7tEhfI+myX2N9xw9IpodBsFfvd8yDDMmByiFtFx1oGu41VbbAJZdvs" +
	"dlBIyV8CgYEA1hx5DspkRth44zIzgV+7EmCRSghCJ0c85MJwohpXX2wKg09gWm9AuuH74DEo0akIZGIR" +
	"UZqxelMh3dc/mKmQmoMRbfMJojb7fytw3CtZEDNiXXDBtrZW2FFrwixK8XzFCKjYxwqOCt+kYbQcCz7M" +
	"ABWUb+heUxH+QMYtXTRr8HsCgYEAqup6GSktt5NKNvItmDQofABng8BYgJy716FDYogv2cWw8PmFTLon" +
	"P+6ofJKfHJfAVhKdy4u9re1YCaHxUCwKH5CW5eHmjxHvDCZif/aedUsclpQh3EijCN9wpL4DsRPlben8" +
	"DK+Y3EU1KSQpXnGa7s7fd2GxjQ1JesiEQ4Zcs5MCgYEAkdfpOgLw1TUk+xU58jkkMztmG/iOHzUuLGCp" +
	"2jF5LH1ql9Ecv90iSWofaLHzrQSnu8D1LRHjLICuA+9X2YQ/BJCc8bjn6f/rxc7wXHiGfTuTGDTzLqL7" +
	"evPTI/uJvP6RM/nXV5U/9fYqgYbux1YqHTCV4Lh2b71E5BhZ1DAeCjsCgYA5taKd1CCN1KyflOpiDJPs" +
	"kQSBdF9wO+P+dUdmFZDNccUFk2rNQ63idcH/n2L258Wf9SiI2dDjaaxUEetP3Ei75eHf4ixw22zlZ/kl" +
	"+/BPWBdmTb+22xzoVMnt/ya/kvEC27/GAbrV4v+c5WFTs+ExWWkYbrpYJ6LnxAHiNf7/Uw=="

// linkMagic 线上接受的 magic
var linkMagic = []byte{0x3f, 0x17, 0xd3, 0x6c, 0xec, 0x77, 0xe4, 0x7f, 0x1d, 0x30, 0x1c, 0x0c, 0xc4, 0x1c, 0xd7, 0x3f}

// linkNonce ChaCha8 的固定 nonce
var linkNonce = []byte("163 NetEase\n")

// linkHosts 备用节点（拉不到官方列表时用）
var linkHosts = [][2]any{
	{"106.2.57.136", 10201},
	{"106.2.57.138", 10201},
	{"106.2.57.144", 10201},
	{"223.252.200.200", 10201},
}

// linkListURL 官方节点列表
const linkListURL = "https://g79.update.netease.com/linkserver_obt.list"

// refreshLinkHosts 拉官方列表，把 status=1 且端口 10201 的节点排前面。
//
// 节点会下线（我们原来写死的 115.236.112.175 现在已不在列表里），
// 所以每次都要刷新。
var (
	linkHostsMu     sync.Mutex
	linkHostsAt     time.Time
	linkHostsCached [][2]any
	linkPrefetching bool
)

// PrefetchLinkHosts 提前拉一次节点列表（和 EnterServer 并发），省掉启动时的等待。
func PrefetchLinkHosts() {
	linkHostsMu.Lock()
	stale := time.Since(linkHostsAt) > 3*time.Minute
	if !stale || linkPrefetching {
		linkHostsMu.Unlock()
		return
	}
	linkPrefetching = true
	linkHostsMu.Unlock()
	go func() {
		out := fetchLinkHosts()
		if len(out) > 0 {
			linkHostsMu.Lock()
			linkHostsCached = out
			linkHostsAt = time.Now()
			linkHostsMu.Unlock()
		}
		linkHostsMu.Lock()
		linkPrefetching = false
		linkHostsMu.Unlock()
	}()
}

func refreshLinkHosts() [][2]any {
	linkHostsMu.Lock()
	if time.Since(linkHostsAt) < 3*time.Minute && len(linkHostsCached) > 0 {
		out := linkHostsCached
		linkHostsMu.Unlock()
		return out
	}
	linkHostsMu.Unlock()
	out := fetchLinkHosts()
	if len(out) > 0 {
		linkHostsMu.Lock()
		linkHostsCached = out
		linkHostsAt = time.Now()
		linkHostsMu.Unlock()
		return out
	}
	linkHostsMu.Lock()
	defer linkHostsMu.Unlock()
	if len(linkHostsCached) > 0 {
		return linkHostsCached
	}
	return linkHosts
}

func fetchLinkHosts() [][2]any {
	cl := netx.Client(10 * time.Second)
	req, err := http.NewRequest(http.MethodGet, linkListURL, nil)
	if err != nil {
		return linkHosts
	}
	req.Header.Set("user-agent", guestUALabel)
	resp, err := cl.Do(req)
	if err != nil {
		return linkHosts
	}
	defer resp.Body.Close()
	var items []struct {
		IP     string `json:"ip"`
		Port   int    `json:"port"`
		Status int    `json:"status"`
	}
	if json.NewDecoder(resp.Body).Decode(&items) != nil {
		return linkHosts
	}
	var out [][2]any
	for _, it := range items {
		if it.Status == 1 && (it.Port == 10201 || it.Port == 10200) {
			out = append(out, [2]any{it.IP, it.Port})
		}
	}
	if len(out) == 0 {
		return linkHosts
	}
	return out
}

// linkSession 缓存已成功绑定过的 (uid,token)，避免重复握手
var linkSession = map[string]time.Time{}

// EnsureLinkSession 在换链前绑定一次 link 会话（30 分钟内复用）
func EnsureLinkSession(uid, token string) error {
	key := uid + "|" + token
	if t, ok := linkSession[key]; ok && time.Since(t) < 30*time.Minute {
		return nil
	}
	if err := linkLogin(uid, token); err != nil {
		return err
	}
	linkSession[key] = time.Now()
	return nil
}

// linkLogin 握手 + LoginV2
func linkLogin(uid, token string) error {
	pub, err := parseRSAPublic(linkServerPub)
	if err != nil {
		return fmt.Errorf("linkserver 公钥解析失败: %w", err)
	}
	priv, err := parseRSAPrivate(linkServerPriv)
	if err != nil {
		return fmt.Errorf("linkserver 私钥解析失败: %w", err)
	}

	clientKey := make([]byte, 16)
	if _, err := rand.Read(clientKey); err != nil {
		return err
	}
	blob, err := rsa.EncryptPKCS1v15(rand.Reader, pub, clientKey)
	if err != nil {
		return fmt.Errorf("RSA 加密失败: %w", err)
	}

	var lastErr error
	hosts := refreshLinkHosts()
	if len(hosts) > 12 {
		hosts = hosts[:12] // 只试前 12 个，避免拖太久
	}
	for _, h := range hosts {
		host, _ := h[0].(string)
		port, _ := h[1].(int)
		if err := linkOnce(fmt.Sprintf("%s:%d", host, port), uid, token, clientKey, blob, priv); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用节点")
	}
	// linkserver 全部无响应：多半是被限流，按「等一会儿再试」处理
	return &APIError{
		Kind:    ErrRateLimit,
		Message: "linkserver 无响应（" + lastErr.Error() + "），通常要冷却几分钟",
		Wait:    5 * time.Minute,
	}
}

// linkOnce 对一个节点做一次完整握手
func linkOnce(addr, uid, token string, clientKey, blob []byte, priv *rsa.PrivateKey) error {
	conn, err := net.DialTimeout("tcp", addr, 8*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	// (1) 客户端公钥 + magic
	if _, err := conn.Write(append(append([]byte{}, blob...), linkMagic...)); err != nil {
		return err
	}

	// (2) 服务端公钥
	srv := make([]byte, 0, 512)
	buf := make([]byte, 512)
	for len(srv) < 256 {
		n, err := conn.Read(buf)
		if err != nil {
			if len(srv) >= 256 {
				break
			}
			return fmt.Errorf("%s 握手无回包: %w", addr, err)
		}
		srv = append(srv, buf[:n]...)
	}
	serverKey, err := rsa.DecryptPKCS1v15(rand.Reader, priv, srv[:256])
	if err != nil {
		return fmt.Errorf("%s 回包解不开: %w", addr, err)
	}

	// (3) 双向 ChaCha8
	send := newChaCha8(append(append([]byte{}, clientKey...), serverKey...))
	recv := newChaCha8(append(append([]byte{}, serverKey...), clientKey...))

	// (4) LoginV2 载荷
	block, err := aes.NewCipher(md5Sum(token))
	if err != nil {
		return err
	}
	s2 := make([]byte, 16)
	block.Encrypt(s2, clientKey)

	var uidNum int64
	fmt.Sscanf(uid, "%d", &uidNum)
	type loginV2 struct {
		S1    string `json:"s1"`
		S2    string `json:"s2"`
		UID   int64  `json:"uid"`
		IsZip bool   `json:"is_zip"`
	}
	payload, err := json.Marshal(loginV2{
		S1:    hex.EncodeToString(clientKey),
		S2:    hex.EncodeToString(s2),
		UID:   uidNum,
		IsZip: false,
	})
	if err != nil {
		return err
	}

	packed := packLinkMessage(0, "LoginV2", string(payload))
	ct := send.crypt(packed)
	// 与参考实现一致：先单独写 1 字节，再写 varint(len)+密文
	if _, err := conn.Write([]byte{0x00}); err != nil {
		return err
	}
	if debugLink() {
		head := packed
		if len(head) > 16 {
			head = head[:16]
		}
		fmt.Printf("  [link] srvKeyLen=%d packedLen=%d ctLen=%d plainHead=%x\n",
			len(serverKey), len(packed), len(ct), head)
	}
	if _, err := conn.Write(append(varint(len(ct)), ct...)); err != nil {
		return err
	}

	// (5) 读回包
	n, err := readVarintConn(conn)
	if err != nil {
		return fmt.Errorf("%s 读长度失败: %w", addr, err)
	}
	body := make([]byte, n)
	if _, err := readFull(conn, body); err != nil {
		return fmt.Errorf("%s 读正文失败: %w", addr, err)
	}
	text := string(recv.crypt(body))
	if i := strings.Index(text, "{"); i >= 0 {
		var out struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(text[i:]), &out) == nil && out.Code != 0 {
			return fmt.Errorf("link 绑定被拒: %s", out.Message)
		}
		if out.Code == 0 {
			return nil
		}
	}
	return fmt.Errorf("link 回包异常: %s", trunc(text))
}

// ---- ChaCha8（8 轮，RFC-7539 变体）----

type chacha8 struct {
	key []byte
	ctr uint32
	buf []byte
}

// newChaCha8 建一个 ChaCha8 流
func newChaCha8(key []byte) *chacha8 { return &chacha8{key: key} }

// crypt 原地加解密
func (c *chacha8) crypt(data []byte) []byte {
	out := make([]byte, len(data))
	for i := range data {
		if len(c.buf) == 0 {
			c.buf = c.block()
			c.ctr++
		}
		out[i] = data[i] ^ c.buf[0]
		c.buf = c.buf[1:]
	}
	return out
}

// block 生成一个 64 字节密钥流块
func (c *chacha8) block() []byte {
	var s [16]uint32
	s[0], s[1], s[2], s[3] = 0x61707865, 0x3320646e, 0x79622d32, 0x6b206574
	for i := 0; i < 8; i++ {
		s[4+i] = binary.LittleEndian.Uint32(c.key[i*4:])
	}
	s[12] = c.ctr
	for i := 0; i < 3; i++ {
		s[13+i] = binary.LittleEndian.Uint32(linkNonce[i*4:])
	}
	x := s
	for r := 0; r < 4; r++ { // 8 轮 = 4 次双轮
		qr(&x[0], &x[4], &x[8], &x[12])
		qr(&x[1], &x[5], &x[9], &x[13])
		qr(&x[2], &x[6], &x[10], &x[14])
		qr(&x[3], &x[7], &x[11], &x[15])
		qr(&x[0], &x[5], &x[10], &x[15])
		qr(&x[1], &x[6], &x[11], &x[12])
		qr(&x[2], &x[7], &x[8], &x[13])
		qr(&x[3], &x[4], &x[9], &x[14])
	}
	out := make([]byte, 64)
	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:], x[i]+s[i])
	}
	return out
}

// qr 四分之一轮
func qr(a, b, c, d *uint32) {
	*a += *b
	*d ^= *a
	*d = *d<<16 | *d>>16
	*c += *d
	*b ^= *c
	*b = *b<<12 | *b>>20
	*a += *b
	*d ^= *a
	*d = *d<<8 | *d>>24
	*c += *d
	*b ^= *c
	*b = *b<<7 | *b>>25
}

// ---- 小工具 ----

// packLinkMessage 组包
func packLinkMessage(serverID int, method, payload string) []byte {
	out := varint(serverID)
	out = append(out, 0x00, byte(len(method)))
	out = append(out, []byte(method)...)
	out = append(out, []byte(payload)...)
	return out
}

// varint 编码
func varint(n int) []byte {
	var out []byte
	for n >= 128 {
		out = append(out, byte(n&0xFF)|0x80)
		n >>= 7
	}
	return append(out, byte(n))
}

// readVarintConn 从连接读一个 varint
func readVarintConn(conn net.Conn) (int, error) {
	var n, shift int
	one := make([]byte, 1)
	for {
		if _, err := conn.Read(one); err != nil {
			return 0, err
		}
		n |= int(one[0]&0x7F) << shift
		if one[0] < 128 {
			return n, nil
		}
		shift += 7
	}
}

// readFull 读满 len(buf)
func readFull(conn net.Conn, buf []byte) (int, error) {
	got := 0
	for got < len(buf) {
		n, err := conn.Read(buf[got:])
		got += n
		if err != nil {
			return got, err
		}
	}
	return got, nil
}

// parseRSAPublic 解析 base64 DER 公钥
func parseRSAPublic(b64 string) (*rsa.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("不是 RSA 公钥")
	}
	return pub, nil
}

// parseRSAPrivate 解析 base64 DER 私钥
func parseRSAPrivate(b64 string) (*rsa.PrivateKey, error) {
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if k, err := x509.ParsePKCS1PrivateKey(der); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	priv, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("不是 RSA 私钥")
	}
	return priv, nil
}

// md5Sum 返回 16 字节 md5
func md5Sum(s string) []byte {
	sum := md5Bytes([]byte(s))
	return sum
}

// debugLink 是否打印握手调试信息
func debugLink() bool { return os.Getenv("NC_LINK_DEBUG") != "" }
