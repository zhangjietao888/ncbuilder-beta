// Package nbtx 是 NBT / SNBT 的统一入口。
//
// 分工
// ----
//   - SNBT（文本形式，如 `{Name:"stone",Count:1b}`）-> 用 github.com/Tnze/go-mc/nbt
//   - Bedrock 网络 NBT（network little endian，整数是 zigzag varint）-> 用
//     gophertunnel 自带的 minecraft/nbt
//
// 为什么要两个库：Tnze/go-mc 是 Java 版生态的库，SNBT 支持完整（引号、转义、
// 类型后缀 b/s/L/f/d、数组 [I;1,2,3]），但只有 Java 的字节序；
// Bedrock 网络包用的是 little endian + varint，官方实现里只有 gophertunnel
// 那套。所以这里把两者接起来：SNBT 交给 Tnze，字节序交给 gophertunnel。
//
// 数据表示
// -------
// 树统一用 Go 原生类型，和 gophertunnel 的约定一致：
//
//	byte    -> TAG_Byte       int16 -> TAG_Short
//	int32   -> TAG_Int        int64 -> TAG_Long
//	float32 -> TAG_Float      float64 -> TAG_Double
//	string  -> TAG_String     []any -> TAG_List
//	map[string]any -> TAG_Compound
//	[]byte / []int32 / []int64 -> 三种数组
package nbtx

import (
	"fmt"
	"regexp"
	"strings"

	tnzebt "github.com/Tnze/go-mc/nbt"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// wrapKey 是桥接用的临时键名。
//
// 为什么要包一层：Tnze 的 SNBT 支持是「字段级」的 -- 类型 nbt.StringifiedMessage
// 的字段在 Marshal 时会把 SNBT 文本解析成子树，在 Unmarshal 时会把子树写成
// SNBT 文本。所以必须给它一个承载字段，这里统一叫 V。
const wrapKey = "V"

// ParseSNBT 把 SNBT 文本解析成树。
//
// 支持 Tnze/go-mc 的 SNBT 语法，例如：
//
//	{Name:"minecraft:stone",Count:1b,tag:{display:{Name:'"石头"'}}}
//	[1,2,3]
//	[I;1,2,3]
//	{list:[{a:1},{a:2}]}
//
// 已知坑（Tnze/go-mc v1.20.2）：TAG_LongArray 的元素**必须带 L 后缀**。
// 写 `[L;4,5]` 会报 "unexpected element type in TAG_Array"，必须写 `[L;4L,5L]`。
// I/B 数组反过来不带后缀（`[I;1,2,3]`、`[B;1b,2b]`）。这不是我们的问题，
// 是那个库解析器的推断逻辑如此；这里用测试把这个行为钉住，避免以后被误改。
func ParseSNBT(text string) (any, error) {
	var wrap map[string]any
	// 先用 Tnze 把 SNBT 文本编码成 Java 二进制，再用 gophertunnel 解成原生树
	bin, err := tnzebt.Marshal(map[string]tnzebt.StringifiedMessage{
		wrapKey: tnzebt.StringifiedMessage(text),
	})
	if err != nil {
		return nil, fmt.Errorf("SNBT 解析失败: %w", err)
	}
	if err := nbt.UnmarshalEncoding(bin, &wrap, nbt.BigEndian); err != nil {
		return nil, fmt.Errorf("SNBT 转树失败: %w", err)
	}
	v, ok := wrap[wrapKey]
	if !ok {
		return nil, fmt.Errorf("SNBT 解析结果里没有 %q 字段", wrapKey)
	}
	return v, nil
}

// ToSNBT 把树渲染成 SNBT 文本。
func ToSNBT(v any) (string, error) {
	bin, err := nbt.MarshalEncoding(map[string]any{wrapKey: v}, nbt.BigEndian)
	if err != nil {
		return "", fmt.Errorf("树编码失败: %w", err)
	}
	var wrap map[string]tnzebt.StringifiedMessage
	if err := tnzebt.Unmarshal(bin, &wrap); err != nil {
		return "", fmt.Errorf("树转 SNBT 失败: %w", err)
	}
	// Tnze 输出 int 数组时会把元素写成 `1I`，但它自己的解析器又不认 `I` 后缀，
	// 于是「渲染再解析」会失败。这里统一去掉，保证 ToSNBT 的输出可被 ParseSNBT 读回。
	return fixIntArraySuffix(string(wrap[wrapKey])), nil
}

// intArrayElem 匹配 int 数组里的元素（含可选的 I 后缀）
var intArrayElem = regexp.MustCompile(`^\s*(-?\d+)[iI]\s*$`)

// fixIntArraySuffix 把 `[I;1I,2I,3I]` 归一化成 `[I;1,2,3]`。
//
// 只处理 [I;...]，不碰 [L;...]：L 数组反而**必须**带 L 后缀才能被解析（见包注释）。
func fixIntArraySuffix(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "[I;") {
			j := strings.IndexByte(s[i+3:], ']')
			if j < 0 {
				out.WriteString(s[i:])
				break
			}
			body := s[i+3 : i+3+j]
			parts := strings.Split(body, ",")
			for k, p := range parts {
				if m := intArrayElem.FindStringSubmatch(p); m != nil {
					parts[k] = p[:strings.Index(p, m[1])] + m[1]
				}
			}
			out.WriteString("[I;")
			out.WriteString(strings.Join(parts, ","))
			out.WriteString("]")
			i += 3 + j + 1
			continue
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

// Dump 把树渲染成缩进文本（调试/CLI 用）。
//
// 和 SNBT 的区别：这里显式标出每个值的 Go 类型，方便判断
// 「Tnze 解析出来的到底是 byte 还是 int32」这类问题。
func Dump(v any) string {
	var b strings.Builder
	dumpInto(&b, v, 0)
	return b.String()
}

func dumpInto(b *strings.Builder, v any, depth int) {
	pad := strings.Repeat("  ", depth)
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			b.WriteString(pad + "{}（空）\n")
			return
		}
		for k, val := range x {
			switch val.(type) {
			case map[string]any, []any:
				b.WriteString(pad + k + ":\n")
				dumpInto(b, val, depth+1)
			default:
				b.WriteString(pad + k + " = " + fmt.Sprintf("%v", val) +
					"  (" + fmt.Sprintf("%T", val) + ")\n")
			}
		}
	case []any:
		if len(x) == 0 {
			b.WriteString(pad + "[]（空）\n")
			return
		}
		for i, e := range x {
			switch e.(type) {
			case map[string]any, []any:
				b.WriteString(fmt.Sprintf("%s[%d]:\n", pad, i))
				dumpInto(b, e, depth+1)
			default:
				b.WriteString(fmt.Sprintf("%s[%d] = %v  (%T)\n", pad, i, e, e))
			}
		}
	default:
		b.WriteString(pad + fmt.Sprintf("%v  (%T)", v, v) + "\n")
	}
}

// DecodeNetworkLE 解 Bedrock 网络 NBT（little endian + zigzag varint）
func DecodeNetworkLE(b []byte) (any, error) {
	var v map[string]any
	if err := nbt.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("网络 NBT 解析失败: %w", err)
	}
	return v, nil
}

// EncodeNetworkLE 编 Bedrock 网络 NBT
func EncodeNetworkLE(v any) ([]byte, error) {
	b, err := nbt.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("网络 NBT 编码失败: %w", err)
	}
	return b, nil
}

// DecodeLittleEndian 解 Bedrock 存档用的固定长度 little endian NBT
func DecodeLittleEndian(b []byte) (any, error) {
	var v map[string]any
	if err := nbt.UnmarshalEncoding(b, &v, nbt.LittleEndian); err != nil {
		return nil, fmt.Errorf("little-endian NBT 解析失败: %w", err)
	}
	return v, nil
}

// NetworkLEToSNBT 一步到位：网络 NBT -> SNBT（抓包对照时最常用）
func NetworkLEToSNBT(b []byte) (string, error) {
	v, err := DecodeNetworkLE(b)
	if err != nil {
		return "", err
	}
	return ToSNBT(v)
}

// SNBTToNetworkLE 一步到位：SNBT -> 网络 NBT
func SNBTToNetworkLE(text string) ([]byte, error) {
	v, err := ParseSNBT(text)
	if err != nil {
		return nil, err
	}
	return EncodeNetworkLE(v)
}
