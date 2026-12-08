// Package blk 定义所有格式共用的方块表示与状态串转换。
//
// 单独抽出来的理由：六种格式（schematic/schem/mcstructure/litematic/nbt/bdx/mcworld）
// 解析出来的东西本质相同--坐标 + 方块名 + 状态串，放在底层避免每个格式各写一份。
package blk

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Block 世界坐标下的一个方块
type Block struct {
	X, Y, Z int
	Name    string // 不带 minecraft: 前缀
	States  string // 形如 [a=b,c=2]，可为空
}

// IsAir 判断空气类方块
func IsAir(name string) bool {
	n := strings.TrimPrefix(strings.ToLower(name), "minecraft:")
	switch n {
	case "air", "cave_air", "void_air", "structure_void":
		return true
	}
	return false
}

// StateString 把基岩方块名 + 状态表转成 (去前缀名, setblock 状态串)
func StateString(name string, states map[string]any) (string, string, bool) {
	n := strings.TrimPrefix(name, "minecraft:")
	if n == "" || IsAir(n) {
		return "", "", false
	}
	if len(states) == 0 {
		return n, "", true
	}
	keys := make([]string, 0, len(states))
	for k := range states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		var sv string
		switch x := states[k].(type) {
		case bool:
			if x {
				sv = "true"
			} else {
				sv = "false"
			}
		case uint8:
			if x == 1 {
				sv = "true"
			} else if x == 0 {
				sv = "false"
			} else {
				sv = fmt.Sprint(x)
			}
		case int8:
			if x == 1 {
				sv = "true"
			} else if x == 0 {
				sv = "false"
			} else {
				sv = fmt.Sprint(x)
			}
		case int16, int32, int64, int, uint16, uint32, uint64, float32, float64:
			sv = fmt.Sprint(x)
		case string:
			sv = fmt.Sprintf("%q", x)
		default:
			return "", "", false
		}
		parts = append(parts, fmt.Sprintf("%q=%s", k, sv))
	}
	return n, "[" + strings.Join(parts, ",") + "]", true
}

// ParseStatesString 解析 setblock 风格状态串 "[a=b,c=\"d\"]"（键可带引号）
func ParseStatesString(states string) map[string]any {
	out := map[string]any{}
	s := strings.TrimSpace(states)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if s == "" {
		return out
	}
	for _, kv := range strings.Split(s, ",") {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(kv[:i]), `"`)
		val := strings.TrimSpace(kv[i+1:])
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			out[key] = val[1 : len(val)-1]
			continue
		}
		if val == "true" {
			out[key] = true
			continue
		}
		if val == "false" {
			out[key] = false
			continue
		}
		if n, err := strconv.ParseInt(val, 10, 32); err == nil {
			out[key] = int32(n)
			continue
		}
		// 裸值（既不是布尔也不是数字）按字符串处理，例如 bdx 里的 [facing=east]
		out[key] = val
	}
	return out
}

// Shift 给方块加偏移（原地写入新切片，不修改入参）
func Shift(in []Block, dx, dy, dz int) []Block {
	out := make([]Block, len(in))
	for i, b := range in {
		b.X += dx
		b.Y += dy
		b.Z += dz
		out[i] = b
	}
	return out
}

// NBTInt 把 NBT 里各种整数类型统一成 int
func NBTInt(v any) (int, bool) {
	switch x := v.(type) {
	case int8:
		return int(x), true
	case int16:
		return int(x), true
	case int32:
		return int(x), true
	case int64:
		return int(x), true
	case int:
		return x, true
	case uint8:
		return int(x), true
	case uint16:
		return int(x), true
	case uint32:
		return int(x), true
	case uint64:
		return int(x), true
	}
	return 0, false
}

// NBTIntSlice 把 NBT 整数数组统一成 []int
func NBTIntSlice(v any) ([]int, bool) {
	switch s := v.(type) {
	case []any:
		out := make([]int, 0, len(s))
		for _, e := range s {
			n, ok := NBTInt(e)
			if !ok {
				return nil, false
			}
			out = append(out, n)
		}
		return out, true
	case []int32:
		out := make([]int, 0, len(s))
		for _, e := range s {
			out = append(out, int(e))
		}
		return out, true
	case []int64:
		out := make([]int, 0, len(s))
		for _, e := range s {
			out = append(out, int(e))
		}
		return out, true
	}
	return nil, false
}

// NBTCompound 取复合标签
func NBTCompound(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// NBTString 取字符串
func NBTString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}
