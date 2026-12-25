package netease

// 最小 MessagePack 实现（只覆盖网易自定义通道用到的类型）
//
// 为什么需要：网易在 Bedrock 的 ID 200 (0xc8) 上跑了一条自己的通道，
// 载荷是 varint 头 + MessagePack。抓包实测：
//
//	["ModEventS2C", ["Minecraft", "aiPartnerCommand", "PermissionStateInit",
//	                 {"permission": {"teleport": true, "mine": true, ...}}], nil]
//	["S2CHeartBeat", [{"is_64": nil, "t": 1795843355, "is_android": nil}], nil]
//
// 覆盖类型：nil / bool / 定长与各宽度整数 / float32,64 / fixstr,str8,str16 /
// bin8,bin16 / fixarray,array16 / fixmap,map16。够用即可，不做流式。

import (
	"encoding/binary"
	"fmt"
	"math"
)

// Unmarshal 解析一段 MessagePack
func Unmarshal(b []byte) (any, error) {
	v, _, err := unmarshalAt(b, 0)
	return v, err
}

func unmarshalAt(b []byte, i int) (any, int, error) {
	if i >= len(b) {
		return nil, i, fmt.Errorf("msgpack 数据提前结束")
	}
	c := b[i]
	i++

	switch {
	case c <= 0x7F: // 正定整数
		return uint64(c), i, nil
	case c >= 0xE0: // 负定整数
		return int64(int8(c)), i, nil
	case c >= 0x80 && c <= 0x8F: // fixmap
		return unmarshalMap(b, i, int(c&0x0F))
	case c >= 0x90 && c <= 0x9F: // fixarray
		return unmarshalArray(b, i, int(c&0x0F))
	case c >= 0xA0 && c <= 0xBF: // fixstr
		return unmarshalStr(b, i, int(c&0x1F))
	}

	switch c {
	case 0xC0:
		return nil, i, nil
	case 0xC2:
		return false, i, nil
	case 0xC3:
		return true, i, nil
	case 0xC4, 0xC5, 0xC6: // bin8/16/32
		n, i, err := readLen(b, i, int(c-0xC4))
		if err != nil {
			return nil, i, err
		}
		return slice(b, i, n)
	case 0xCA: // float32
		if i+4 > len(b) {
			return nil, i, fmt.Errorf("float32 越界")
		}
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b[i:]))), i + 4, nil
	case 0xCB: // float64
		if i+8 > len(b) {
			return nil, i, fmt.Errorf("float64 越界")
		}
		return math.Float64frombits(binary.BigEndian.Uint64(b[i:])), i + 8, nil
	case 0xCC:
		return uint64(b[i]), i + 1, nil
	case 0xCD:
		return uint64(binary.BigEndian.Uint16(b[i:])), i + 2, nil
	case 0xCE:
		return uint64(binary.BigEndian.Uint32(b[i:])), i + 4, nil
	case 0xCF:
		return binary.BigEndian.Uint64(b[i:]), i + 8, nil
	case 0xD0:
		return int64(int8(b[i])), i + 1, nil
	case 0xD1:
		return int64(int16(binary.BigEndian.Uint16(b[i:]))), i + 2, nil
	case 0xD2:
		return int64(int32(binary.BigEndian.Uint32(b[i:]))), i + 4, nil
	case 0xD3:
		return int64(binary.BigEndian.Uint64(b[i:])), i + 8, nil
	case 0xD9, 0xDA, 0xDB: // str8/16/32
		n, i, err := readLen(b, i, int(c-0xD9))
		if err != nil {
			return nil, i, err
		}
		return unmarshalStr(b, i, n)
	case 0xDC, 0xDD: // array16/32
		n, i, err := readLen(b, i, int(c-0xDC))
		if err != nil {
			return nil, i, err
		}
		return unmarshalArray(b, i, n)
	case 0xDE, 0xDF: // map16/32
		n, i, err := readLen(b, i, int(c-0xDE))
		if err != nil {
			return nil, i, err
		}
		return unmarshalMap(b, i, n)
	}
	return nil, i, fmt.Errorf("未处理的 msgpack 类型 0x%02x", c)
}

// readLen 读 0/1/2/4 字节长度（width: 0=8位,1=16位,2=32位）
func readLen(b []byte, i, width int) (int, int, error) {
	var n int
	switch width {
	case 0:
		if i+1 > len(b) {
			return 0, i, fmt.Errorf("长度越界")
		}
		n, i = int(b[i]), i+1
	case 1:
		if i+2 > len(b) {
			return 0, i, fmt.Errorf("长度越界")
		}
		n, i = int(binary.BigEndian.Uint16(b[i:])), i+2
	default:
		if i+4 > len(b) {
			return 0, i, fmt.Errorf("长度越界")
		}
		n, i = int(binary.BigEndian.Uint32(b[i:])), i+4
	}
	return n, i, nil
}

func slice(b []byte, i, n int) ([]byte, int, error) {
	if i+n > len(b) {
		return nil, i, fmt.Errorf("bin 越界: 需要 %d，只剩 %d", n, len(b)-i)
	}
	out := make([]byte, n)
	copy(out, b[i:i+n])
	return out, i + n, nil
}

func unmarshalStr(b []byte, i, n int) (any, int, error) {
	raw, i, err := slice(b, i, n)
	if err != nil {
		return nil, i, err
	}
	return string(raw), i, nil
}

func unmarshalArray(b []byte, i, n int) (any, int, error) {
	out := make([]any, 0, n)
	for k := 0; k < n; k++ {
		v, ni, err := unmarshalAt(b, i)
		if err != nil {
			return nil, ni, err
		}
		out = append(out, v)
		i = ni
	}
	return out, i, nil
}

func unmarshalMap(b []byte, i, n int) (any, int, error) {
	out := make(map[string]any, n)
	for k := 0; k < n; k++ {
		kv, ni, err := unmarshalAt(b, i)
		if err != nil {
			return nil, ni, err
		}
		i = ni
		v, ni, err := unmarshalAt(b, i)
		if err != nil {
			return nil, ni, err
		}
		i = ni
		key := fmt.Sprint(kv)
		if bs, ok := kv.([]byte); ok {
			key = string(bs)
		}
		out[key] = v
	}
	return out, i, nil
}

// Marshal 编码一段 MessagePack
func Marshal(v any) ([]byte, error) {
	var out []byte
	b, err := marshalInto(nil, v)
	if err != nil {
		return nil, err
	}
	out = append(out, b...)
	return out, nil
}

func marshalInto(dst []byte, v any) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(dst, 0xC0), nil
	case bool:
		if x {
			return append(dst, 0xC3), nil
		}
		return append(dst, 0xC2), nil
	case string:
		return appendStr(dst, []byte(x)), nil
	case []byte:
		// 网易用 bin 类型传字符串，保持原样
		return appendBin(dst, x), nil
	case int:
		return appendInt(dst, int64(x)), nil
	case int64:
		return appendInt(dst, x), nil
	case uint64:
		return appendUint(dst, x), nil
	case float64:
		dst = append(dst, 0xCB)
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], math.Float64bits(x))
		return append(dst, buf[:]...), nil
	case []any:
		dst = appendArrayHeader(dst, len(x))
		for _, e := range x {
			var err error
			dst, err = marshalInto(dst, e)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil
	case map[string]any:
		dst = appendMapHeader(dst, len(x))
		for k, val := range x {
			dst = appendStr(dst, []byte(k))
			var err error
			dst, err = marshalInto(dst, val)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil
	case map[any]any:
		dst = appendMapHeader(dst, len(x))
		for key, val := range x {
			var err error
			dst, err = marshalInto(dst, key)
			if err != nil {
				return nil, err
			}
			dst, err = marshalInto(dst, val)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil
	}
	return nil, fmt.Errorf("msgpack: 不支持的类型 %T", v)
}

func appendInt(dst []byte, v int64) []byte {
	if v >= 0 {
		return appendUint(dst, uint64(v))
	}
	switch {
	case v >= -32:
		return append(dst, byte(int8(v)))
	case v >= math.MinInt8:
		return append(dst, 0xD0, byte(int8(v)))
	case v >= math.MinInt16:
		dst = append(dst, 0xD1)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(int16(v)))
		return append(dst, b[:]...)
	case v >= math.MinInt32:
		dst = append(dst, 0xD2)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(int32(v)))
		return append(dst, b[:]...)
	}
	dst = append(dst, 0xD3)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(v))
	return append(dst, b[:]...)
}

func appendUint(dst []byte, v uint64) []byte {
	switch {
	case v <= 0x7F:
		return append(dst, byte(v))
	case v <= 0xFF:
		return append(dst, 0xCC, byte(v))
	case v <= 0xFFFF:
		dst = append(dst, 0xCD)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(v))
		return append(dst, b[:]...)
	case v <= 0xFFFFFFFF:
		dst = append(dst, 0xCE)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(v))
		return append(dst, b[:]...)
	}
	dst = append(dst, 0xCF)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return append(dst, b[:]...)
}

func appendStr(dst []byte, s []byte) []byte {
	n := len(s)
	switch {
	case n <= 31:
		dst = append(dst, 0xA0|byte(n))
	case n <= 0xFF:
		dst = append(dst, 0xD9, byte(n))
	case n <= 0xFFFF:
		dst = append(dst, 0xDA)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		dst = append(dst, b[:]...)
	default:
		dst = append(dst, 0xDB)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		dst = append(dst, b[:]...)
	}
	return append(dst, s...)
}

func appendBin(dst []byte, s []byte) []byte {
	n := len(s)
	switch {
	case n <= 0xFF:
		dst = append(dst, 0xC4, byte(n))
	case n <= 0xFFFF:
		dst = append(dst, 0xC5)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		dst = append(dst, b[:]...)
	default:
		dst = append(dst, 0xC6)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		dst = append(dst, b[:]...)
	}
	return append(dst, s...)
}

func appendArrayHeader(dst []byte, n int) []byte {
	if n <= 15 {
		return append(dst, 0x90|byte(n))
	}
	dst = append(dst, 0xDC)
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], uint16(n))
	return append(dst, b[:]...)
}

func appendMapHeader(dst []byte, n int) []byte {
	if n <= 15 {
		return append(dst, 0x80|byte(n))
	}
	dst = append(dst, 0xDE)
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], uint16(n))
	return append(dst, b[:]...)
}
