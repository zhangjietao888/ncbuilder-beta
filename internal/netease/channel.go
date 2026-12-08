package netease

// 网易自定义通道（Bedrock packet id = 200 / 0xc8）
//
// 这条通道承载 PyRpc 那一层消息。载荷结构：
//
//	varint 头（实测 176 / 47，含义未知） + MessagePack 数组
//
// 抓到两种消息：
//
//	["ModEventS2C", ["Minecraft", "aiPartnerCommand", "PermissionStateInit",
//	                 {"permission": {...}}], nil]
//	["S2CHeartBeat", [{"is_64": nil, "t": <int>, "is_android": nil}], nil]
//
// 心跳决定会不会被踢：服务端周期性发 S2CHeartBeat，客户端必须回一条
// C2SHeartBeat。不回 -> 过一会儿收到
// Disconnect(reason=110, message="netease.report.kick.hint")。
//
// 回包的形状这里选择「照抄原结构、只改消息名」：网易的字段会随版本增减，
// 复读一份比硬编码字段更抗变化。

import (
	"fmt"
	"strings"
)

// CustomPacketID 网易自定义通道的 Bedrock packet id
const CustomPacketID = 200

// Frame 是一条自定义通道消息
type Frame struct {
	// Header varint 头（原样保留，回包时用同一个值）
	Header uint32
	// Body MessagePack 解出来的结构
	Body any
}

// 消息名（MessagePack 里是 bin 或 str，两种都接受）
const (
	MsgModEventS2C  = "ModEventS2C"
	MsgS2CHeartBeat = "S2CHeartBeat"
	MsgC2SHeartBeat = "C2SHeartBeat"
)

// SplitFrame 拆出 varint 头与 MessagePack 体
func SplitFrame(payload []byte) (header uint32, body []byte, err error) {
	var v uint32
	var shift uint
	i := 0
	for i < len(payload) {
		c := payload[i]
		i++
		v |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			return v, payload[i:], nil
		}
		shift += 7
		if shift > 28 {
			return 0, nil, fmt.Errorf("varint 头过长")
		}
	}
	return 0, nil, fmt.Errorf("载荷为空")
}

// DecodeFrame 解一条完整 PyRpc 载荷
func DecodeFrame(payload []byte) (*Frame, error) {
	mp, opType, err := DecodePyRpc(payload)
	if err != nil {
		return nil, err
	}
	v, err := Unmarshal(mp)
	if err != nil {
		return nil, fmt.Errorf("msgpack: %w", err)
	}
	return &Frame{Header: opType, Body: v}, nil
}

// EncodeFrame 编一条完整 PyRpc 载荷（Header 即 operationType）
func EncodeFrame(f *Frame) ([]byte, error) {
	return EncodePyRpcValue(f.Body, f.Header)
}

func appendVaruint(dst []byte, v uint32) []byte {
	for {
		b := byte(v & 0x7F)
		v >>= 7
		if v != 0 {
			dst = append(dst, b|0x80)
			continue
		}
		return append(dst, b)
	}
}

// msgName 取数组第 0 项的消息名（可能是 bin 或 str）
func msgName(v any) string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	switch n := arr[0].(type) {
	case string:
		return n
	case []byte:
		return string(n)
	}
	return ""
}

// HeartbeatReply 判断是否为心跳请求，并生成回包。
//
// 只改消息名：S2CHeartBeat -> C2SHeartBeat，其余字段原样带回。
// 编码走标准 PyRpc（msgpack + 尾部 operationType），operationType 用 Send 常量 --
// 之前粗暴地"原样回显"会漏掉那 4 字节，服务端不认。
func HeartbeatReply(payload []byte) (reply []byte, isHeartbeat bool, err error) {
	mp, _, err := DecodePyRpc(payload)
	if err != nil {
		return nil, false, err
	}
	v, err := Unmarshal(mp)
	if err != nil {
		return nil, false, fmt.Errorf("msgpack: %w", err)
	}
	if msgName(v) != MsgS2CHeartBeat {
		return nil, false, nil
	}
	arr, _ := v.([]any)
	arr[0] = []byte(MsgC2SHeartBeat)
	out, err := EncodePyRpcValue(arr, PyRpcOperationTypeSend)
	if err != nil {
		return nil, true, err
	}
	return out, true, nil
}

// HeartbeatT 从心跳载荷里取出时间戳 t（日志用）
func HeartbeatT(payload []byte) (int64, bool) {
	mp, _, err := DecodePyRpc(payload)
	if err != nil {
		return 0, false
	}
	v, err := Unmarshal(mp)
	if err != nil {
		return 0, false
	}
	arr, ok := v.([]any)
	if !ok || len(arr) < 2 {
		return 0, false
	}
	list, ok := arr[1].([]any)
	if !ok || len(list) == 0 {
		return 0, false
	}
	m, ok := list[0].(map[string]any)
	if !ok {
		return 0, false
	}
	switch v := m["t"].(type) {
	case uint64:
		return int64(v), true
	case int64:
		return v, true
	}
	return 0, false
}

// Brief 把消息体里的短字符串抽出来拼成一行，便于日志里看内容。
//
// ModEvent 的负载是嵌套数组，直接打印太吵；抓长度 ≤40 的字符串
// （例如 "PermissionStateInit"、"permission"）就能判断事件性质。
func Brief(v any) string {
	var parts []string
	var walk func(any, int)
	walk = func(x any, depth int) {
		if depth > 6 || len(parts) >= 12 {
			return
		}
		switch t := x.(type) {
		case []byte:
			if len(t) <= 40 {
				parts = append(parts, string(t))
			}
		case string:
			if len(t) <= 40 {
				parts = append(parts, t)
			}
		case []any:
			for _, e := range t {
				walk(e, depth+1)
			}
		case map[string]any:
			for k, val := range t {
				parts = append(parts, k)
				walk(val, depth+1)
			}
		}
	}
	walk(v, 0)
	if len(parts) == 0 {
		return ""
	}
	return "  [" + strings.Join(parts, " ") + "]"
}

// Describe 把一条自定义消息渲染成一行可读文本（日志用）
func Describe(f *Frame) string {
	name := msgName(f.Body)
	if name == "" {
		return fmt.Sprintf("自定义消息 header=%d body=%v", f.Header, f.Body)
	}
	return fmt.Sprintf("%s header=%d", name, f.Header)
}
