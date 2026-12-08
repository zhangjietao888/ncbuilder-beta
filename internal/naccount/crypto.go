// Package naccount 负责网易账号登录与登录链获取。
//
// 移植自后台脚本（email_pe.py / guest_pe.py / real_auth_server.py / self_sign2.py），
// 全部用 Go 标准库实现，程序不再依赖 Python。
//
// 流程：
//
//	(1) mpay 登录（邮箱/手机/游客）-> mpay token + sdkuid
//	(2) uni_sauth -> oauth2 access_token
//	(3) pe-authentication（AES + 自研签名）-> 数字 uid + user-token
//	(4) 租赁服检索（8 位服号 -> server_id）
//	(5) authentication-v2 -> 登录链；world-enter -> 服务器地址
package naccount

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

// keysHex 是 AES 密钥的混淆形式，使用前每字节异或 0x7C
var keysHex = []string{
	"1C8D9CAD811F2F1E3F7B3B5D208DBE83", "96271EAE017F444B342EB8C53AE106BA",
	"6B5FF1292C60237E776923CF4C49ED9A", "F020969C883F9C7ADC2C5A130FD1A9CC",
	"607EB25E875E8C9B5C1C5D08648F2D8F", "E67D0B4397CCB39C97A78F03315FBE03",
	"3F8F5F7CC35950BF5C9E2B56B20A1F1B", "7B8D1D7D674D7D8D917F7D0F2A4D9B48",
	"78289B0C06234B2A2A7D9D7C3C1C1CD3", "180928C6AF6C703FBD1A1C8C7EB06C8F",
	"9D2B5D4D0C843E445C4E2A3E19CCCC3F", "ED33B9EF6DCC3D2D45428AF516F80A4A",
	"7B6CBC5C215E3E4B7E2F5F5A206823DD", "7932137D6A2E1B7E204D6D891ED55D95",
	"0E516BF59BEE9EB6712F5E5D63AC89D2", "ED8BBB2D808A0D8F353F3F7B0E486BE5",
}

// salt 用于生成请求头签名
const salt = "0eGsBkhl"

// keys 解混淆后的 AES 密钥表
var keys [][]byte

func init() {
	for _, h := range keysHex {
		raw, err := hex.DecodeString(h)
		if err != nil {
			continue
		}
		for i := range raw {
			raw[i] ^= 0x7C
		}
		keys = append(keys, raw)
	}
}

// md5Hex 返回字符串的 md5 十六进制
func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// enc 加密请求体：hex(iv + AES-CBC(body+iv) + [idx<<4|0x0C])
func enc(content string) (string, error) {
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	idx := 0
	{
		b := make([]byte, 1)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		idx = int(b[0]) % len(keys)
	}
	plain := []byte(content)
	plain = append(plain, iv...)
	if pad := len(plain) % 16; pad != 0 {
		plain = append(plain, make([]byte, 16-pad)...)
	}
	block, err := aes.NewCipher(keys[idx])
	if err != nil {
		return "", err
	}
	out := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, plain)

	buf := append([]byte{}, iv...)
	buf = append(buf, out...)
	buf = append(buf, byte(idx<<4|0x0C))
	return hex.EncodeToString(buf), nil
}

// dec 解密响应体
func dec(hexStr string) (string, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil {
		return "", fmt.Errorf("响应不是合法 hex: %w", err)
	}
	if len(raw) < 18 {
		return "", fmt.Errorf("响应太短: %d 字节", len(raw))
	}
	iv := raw[:16]
	ct := raw[16 : len(raw)-1]
	tail := raw[len(raw)-1]
	idx := int((tail >> 4) & 0xF)
	if idx >= len(keys) {
		return "", fmt.Errorf("密钥索引越界: %d", idx)
	}
	block, err := aes.NewCipher(keys[idx])
	if err != nil {
		return "", err
	}
	out := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, ct)
	// 找完整的 JSON 对象
	depth := 0
	for i, b := range out {
		switch b {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return string(out[:i+1]), nil
			}
		}
	}
	return strings.TrimRight(string(out), "\x00"), nil
}

// tok17 生成请求头的 user-token
func tok17(first, path, content string) string {
	sum := md5.Sum([]byte(first + content + salt + path))
	raw := []byte(hex.EncodeToString(sum[:]))
	for i := 0; i < 12 && i+1 < len(raw); i++ {
		raw[i] ^= ((raw[i] & 0x03) << 6) | ((raw[i+1] & 0xFC) >> 2)
	}
	out := base64.StdEncoding.EncodeToString(raw[:12]) + "1"
	out = strings.ReplaceAll(out, "+", "m")
	out = strings.ReplaceAll(out, "/", "o")
	return out
}

// aesECBHex 是 mpay 登录用的 AES-ECB（PKCS#7 填充）
func aesECBHex(keyHex string, plain []byte) (string, error) {
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return "", err
	}
	pad := 16 - len(plain)%16
	plain = append(plain, bytesOf(byte(pad), pad)...)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	out := make([]byte, len(plain))
	for i := 0; i < len(plain); i += 16 {
		block.Encrypt(out[i:i+16], plain[i:i+16])
	}
	return hex.EncodeToString(out), nil
}

// bytesOf 返回 n 个 b 组成的切片
func bytesOf(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

// be32 把 uint32 写成大端
func be32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

// md5Bytes 返回 16 字节 md5 摘要
func md5Bytes(b []byte) []byte {
	sum := md5.Sum(b)
	return sum[:]
}
