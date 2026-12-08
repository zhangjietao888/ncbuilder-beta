package auth

// 登录链：两截 ES384 JWT，把「客户端公钥 <-> uid <-> 服号」绑在一起。
//
// 为什么自己签而不是向微软/网易要
// ------------------------------
// 租赁服校验登录链只做三件事：
//
//	(1) 验 t1 签名
//	(2) 验 t2 签名
//	(3) 比对 t2.identityPublicKey 与 Login 包里客户端声明的公钥
//
// 它不会联网回源确认「这条链是不是官方签的」。所以只要能签出结构正确、
// 签名自洽的链，就能通过。
//
// 这条链的设计要点
// ----------------
//	t1  iss=NetEase  identityPublicKey=<签发方公钥>           自证
//	t2  iss=NetEase  identityPublicKey=<客户端公钥>
//	                 extraData={uid, displayName, netease_sid, XUID, identity, ...}
//
// 两个必须记住的实现细节：
//
//	. ES384 的 JWT 签名是 r||s 各 48 字节直接拼接，不是 DER
//	. extraData.uid 必须是**数字**，发成字符串会被拒

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
)

// Identity 是一次登录的身份参数
type Identity struct {
	UID         string // 数字 uid（字符串形式传入，写进链时转数字）
	DisplayName string // 游戏内昵称，必须与服务端存的逐字节一致
	ServerID    string // 内部 server_id；为空时用 uid + ":NetworkGame"
}

// Chain 登录链
type Chain struct {
	Tokens    []string // [t1, t2]
	PublicKey string   // 签发方公钥 DER base64
	ClientKey *ecdsa.PrivateKey
}

// GenerateKey 生成 P-384 私钥。
//
// 必须持久化复用：每次换密钥会让之前签的链全部作废，
// 而且服务端会看到「同一 uid 不断换公钥」，在风控眼里很可疑。
func GenerateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
}

// PublicKeyB64 公钥的 DER base64（PKIX）
func PublicKeyB64(k *ecdsa.PrivateKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// b64url 无填充 url-safe base64（JWT 用）
func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// SignJWT 生成 ES384 JWT。
//
// 签名格式：r||s 各 48 字节直接拼接 -- 不是 DER SEQUENCE。
func SignJWT(payload map[string]any, key *ecdsa.PrivateKey, x5u string) (string, error) {
	header := map[string]any{"alg": "ES384", "typ": "JWT", "x5u": x5u}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	pb, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	signing := b64url(hb) + "." + b64url(pb)
	digest := sha512.Sum384([]byte(signing))

	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 96)
	r.FillBytes(sig[:48])
	s.FillBytes(sig[48:])
	return signing + "." + b64url(sig), nil
}

// VerifyJWT 用公钥验签并返回 payload。
//
// 这是**验证方**的视角：只有公钥就能判断这段 JWT 是不是对应私钥签的。
func VerifyJWT(token string, pub *ecdsa.PublicKey) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("JWT 段数不对：%d", len(parts))
	}
	signing := parts[0] + "." + parts[1]
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("签名 base64 解不开：%w", err)
	}
	if len(sig) != 96 {
		return nil, fmt.Errorf("签名长度 %d，ES384 应为 96", len(sig))
	}
	r := new(big.Int).SetBytes(sig[:48])
	s := new(big.Int).SetBytes(sig[48:])
	digest := sha512.Sum384([]byte(signing))
	if !ecdsa.Verify(pub, digest[:], r, s) {
		return nil, fmt.Errorf("签名验证失败")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(pb, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// BuildChain 签一条登录链。
//
// serverID 非空 -> netease_sid = "<serverID>:RentalGame"（租赁服）
// serverID 为空 -> netease_sid = "<uid>:NetworkGame"（网络服）
func BuildChain(key *ecdsa.PrivateKey, id Identity) (*Chain, error) {
	pub, err := PublicKeyB64(key)
	if err != nil {
		return nil, err
	}

	uidNum, ok := new(big.Int).SetString(id.UID, 10)
	if !ok {
		return nil, fmt.Errorf("uid 必须是数字，收到 %q", id.UID)
	}

	now := time.Now().Unix()
	nbf, exp := now-3600, now+86400 // 容忍 1 小时偏差，24 小时有效

	nsid := id.UID + ":NetworkGame"
	if id.ServerID != "" {
		nsid = id.ServerID + ":RentalGame"
	}

	t1Payload := map[string]any{
		"iss":               "NetEase",
		"nbf":               nbf,
		"exp":               exp,
		"identityPublicKey": pub,
	}
	extra := map[string]any{
		"XUID":        new(big.Int).Add(big.NewInt(10000000), uidNum).String(),
		"identity":    fmt.Sprintf("00000000-0000-0000-0000-%012x", uidNum.Int64()),
		"displayName": id.DisplayName,
		"titleId":     "896928775",
		"netease_sid": nsid,
		"uid":         uidNum.Int64(), // 数字，不是字符串
		"version":     2,
	}
	// env / platform 可调（见 extradata.go）：服务端会拿它们做客户端指纹校验。
	if e, p, omit := extraMeta(); omit {
		delete(extra, "env")
		delete(extra, "platform")
	} else {
		extra["env"] = e
		extra["platform"] = p
	}
	t2Payload := map[string]any{
		"iss":               "NetEase",
		"nbf":               nbf,
		"exp":               exp,
		"identityPublicKey": pub, // 离线自签：客户端公钥就是签发方公钥
		"extraData":         extra,
	}

	t1, err := SignJWT(t1Payload, key, pub)
	if err != nil {
		return nil, err
	}
	t2, err := SignJWT(t2Payload, key, pub)
	if err != nil {
		return nil, err
	}
	return &Chain{Tokens: []string{t1, t2}, PublicKey: pub, ClientKey: key}, nil
}

// JSON 返回 {"chain":["t1","t2"]} -- 客户端要原样塞进 Login 包的格式
func (c *Chain) JSON() (string, error) {
	b, err := json.Marshal(map[string]any{"chain": c.Tokens})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// IdentityData 从链里取出身份信息（等价于服务端解析链的结果）
type IdentityData struct {
	UID         int64
	XUID        string
	DisplayName string
	NetEaseSID  string
	Identity    string
	TitleID     string
}

// ParseIdentity 解析 t2 的 extraData
func ParseIdentity(t2 string) (*IdentityData, error) {
	parts := strings.Split(t2, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("JWT 段数不对")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var p struct {
		ExtraData struct {
			UID         int64  `json:"uid"`
			XUID        string `json:"XUID"`
			DisplayName string `json:"displayName"`
			NetEaseSID  string `json:"netease_sid"`
			Identity    string `json:"identity"`
			TitleID     string `json:"titleId"`
		} `json:"extraData"`
	}
	if err := json.Unmarshal(pb, &p); err != nil {
		return nil, err
	}
	e := p.ExtraData
	return &IdentityData{
		UID: e.UID, XUID: e.XUID, DisplayName: e.DisplayName,
		NetEaseSID: e.NetEaseSID, Identity: e.Identity, TitleID: e.TitleID,
	}, nil
}

// SaveKey 把私钥写成 PEM 文件（供「先出公钥、再拿链、最后拨号」的流程用）
func SaveKey(path string, k *ecdsa.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return err
	}
	pemData := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return os.WriteFile(path, pemData, 0o600)
}

// LoadKey 读 PEM 私钥
func LoadKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("不是 PEM 文件")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("不是 ECDSA 私钥")
	}
	return ek, nil
}
