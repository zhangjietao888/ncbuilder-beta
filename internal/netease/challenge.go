package netease

// 网易租赁服在进服后会发三类 PyRpc 挑战，客户端必须应答，否则过一会儿就被断开：
//
//	服务器 -> ["GetStartType",   [content], nil]
//	客户端 -> ["SetStartType",   [answer],  nil]
//
//	服务器 -> ["GetMCPCheckNum", [a, [b]], nil]
//	客户端 -> ["SetMCPCheckNum", [answer],  nil]      （答案由验证服务器算，见下）
//
//	服务器 -> ["SetOwnerId", ...]                       （通知，无需回包）
//
// GetStartType 的 content 是 AES-128-CBC 密文：前 16 字节 IV，末字节高半字节做密钥
// 下标，中间是密文。解出来的明文就是 SetStartType 要带的答案。
// 密钥表来自网易客户端，每把 key 都异或过 0x7c。

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// 命令名
const (
	CmdS2CHeartBeat   = "S2CHeartBeat"
	CmdC2SHeartBeat   = "C2SHeartBeat"
	CmdGetStartType   = "GetStartType"
	CmdSetStartType   = "SetStartType"
	CmdGetMCPCheckNum = "GetMCPCheckNum"
	CmdSetMCPCheckNum = "SetMCPCheckNum"
	CmdSetOwnerId     = "SetOwnerId"
)

// neKeysHex 网易的 AES-128 密钥表（16 把，使用前每字节异或 0x7c）
var neKeysHex = []string{
	"1C8D9CAD811F2F1E3F7B3B5D208DBE83",
	"96271EAE017F444B342EB8C53AE106BA",
	"6B5FF1292C60237E776923CF4C49ED9A",
	"F020969C883F9C7ADC2C5A130FD1A9CC",
	"607EB25E875E8C9B5C1C5D08648F2D8F",
	"E67D0B4397CCB39C97A78F03315FBE03",
	"3F8F5F7CC35950BF5C9E2B56B20A1F1B",
	"7B8D1D7D674D7D8D917F7D0F2A4D9B48",
	"78289B0C06234B2A2A7D9D7C3C1C1CD3",
	"180928C6AF6C703FBD1A1C8C7EB06C8F",
	"9D2B5D4D0C843E445C4E2A3E19CCCC3F",
	"ED33B9EF6DCC3D2D45428AF516F80A4A",
	"7B6CBC5C215E3E4B7E2F5F5A206823DD",
	"7932137D6A2E1B7E204D6D891ED55D95",
	"0E516BF59BEE9EB6712F5E5D63AC89D2",
	"ED8BBB2D808A0D8F353F3F7B0E486BE5",
}

// neKeys 解出后的密钥表
var neKeys = func() [][]byte {
	out := make([][]byte, len(neKeysHex))
	for i, h := range neKeysHex {
		b, err := hex.DecodeString(h)
		if err != nil {
			out[i] = make([]byte, 16)
			continue
		}
		for j := range b {
			b[j] ^= 0x7c
		}
		out[i] = b
	}
	return out
}()

// NeteaseDec 解网易的挑战内容（AES-128-CBC，无 padding）
func NeteaseDec(content string) (string, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(content))
	if err != nil {
		return "", fmt.Errorf("挑战内容不是 hex: %w", err)
	}
	if len(raw) < 33 {
		return "", fmt.Errorf("挑战内容太短（%d 字节）", len(raw))
	}
	iv := raw[:16]
	tail := raw[len(raw)-1]
	ct := raw[16 : len(raw)-1]
	if len(ct)%16 != 0 {
		return "", fmt.Errorf("密文长度 %d 不是 16 的倍数", len(ct))
	}
	key := neKeys[(tail>>4)&0x0F]
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	out := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, ct)
	// 去掉尾部 NUL 和换行
	s := strings.TrimRight(string(out), "\x00\n\r")
	return s, nil
}

// ChallengeReply 判断一条 S2C PyRpc 是否需要应答，并给出应答值。
//
// 返回 (reply, true) 表示要回包；reply 的结构与服务器发来的一致：
// [命令名, [载荷], nil]
func ChallengeReply(value any) (reply any, name string, need bool) {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return nil, "", false
	}
	cmd, _ := msgString(arr[0])
	switch cmd {
	case CmdS2CHeartBeat:
		return []any{CmdC2SHeartBeat, arr[1], nil}, cmd, true

	case CmdGetStartType:
		data, _ := arr[1].([]any)
		if len(data) < 1 {
			return nil, cmd, false
		}
		content, _ := msgString(data[0])
		answer, err := NeteaseDec(content)
		if err != nil {
			return nil, cmd, false
		}
		return []any{CmdSetStartType, []any{answer}, nil}, cmd, true

	case CmdGetMCPCheckNum:
		// 答案必须由验证服务器算（TransferCheckNum），本地算不出来；
		// 这里返回 need=false，由上层决定是否调后端。
		return nil, cmd, false

	case CmdSetOwnerId:
		return nil, cmd, false
	}
	return nil, cmd, false
}

// ParseMCPChallenge 从 GetMCPCheckNum 载荷里取出两个参数
func ParseMCPChallenge(value any) (first, second string, ok bool) {
	arr, _ := value.([]any)
	if len(arr) < 2 {
		return "", "", false
	}
	cmd, _ := msgString(arr[0])
	if cmd != CmdGetMCPCheckNum {
		return "", "", false
	}
	data, _ := arr[1].([]any)
	if len(data) < 2 {
		return "", "", false
	}
	first, _ = msgString(data[0])
	inner, _ := data[1].([]any)
	if len(inner) < 1 {
		return first, "", false
	}
	second, _ = msgString(inner[0])
	return first, second, true
}

// SetMCPCheckNumValue 构造应答：["SetMCPCheckNum", [answer], nil]
//
// answer 是验证服务器返回的 JSON 数组（解析后的 []any）。
func SetMCPCheckNumValue(answer any) any {
	return []any{CmdSetMCPCheckNum, []any{answer}, nil}
}

// msgString 把 msgpack 解出来的字符串（可能是 []byte 或 string）转成 string
func msgString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case []byte:
		return string(t), true
	}
	return "", false
}

var errNoTransfer = errors.New("没有可用的验证服务器来计算挑战答案")
