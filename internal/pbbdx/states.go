package pbbdx

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// isBlockStates 判断字符串是不是方块状态串（以 [ 开头）
func isBlockStates(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), "[")
}

// formatBlockStates 把 Bedrock 方块状态串规范化成 `["k"=v,"k2"=v2]` 形式。
//
// 对应 PB 的 format_block_states：解析成 map 再按固定顺序重新序列化，
// 顺带把 Java 风格的 `"k": v` 修正为 Bedrock 的 `"k"=v`。
func formatBlockStates(s string) (string, error) {
	body := strings.TrimSpace(s)
	body = strings.TrimPrefix(body, "[")
	body = strings.TrimSuffix(body, "]")
	if body == "" {
		return "[]", nil
	}

	type kv struct{ k, v string }
	var pairs []kv
	for _, part := range splitTopLevel(body) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var k, v string
		if i := strings.Index(part, "="); i >= 0 {
			k, v = part[:i], part[i+1:]
		} else if i := strings.Index(part, ":"); i >= 0 {
			k, v = part[:i], part[i+1:]
		} else {
			continue
		}
		k = strings.Trim(strings.TrimSpace(k), `"`)
		v = strings.TrimSpace(v)
		// 布尔值统一成 0/1
		switch v {
		case "true":
			v = "1"
		case "false":
			v = "0"
		}
		pairs = append(pairs, kv{k, v})
	}
	if len(pairs) == 0 {
		return "[]", nil
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].k < pairs[j].k })

	var b strings.Builder
	b.WriteByte('[')
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`"` + p.k + `"=`)
		if n, err := strconv.ParseFloat(p.v, 64); err == nil {
			if n == float64(int64(n)) {
				b.WriteString(strconv.FormatInt(int64(n), 10))
			} else {
				b.WriteString(strconv.FormatFloat(n, 'f', -1, 64))
			}
		} else {
			b.WriteString(p.v)
		}
	}
	b.WriteByte(']')
	return b.String(), nil
}

// splitTopLevel 按逗号切分，忽略引号内的逗号
func splitTopLevel(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range s {
		switch r {
		case '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case ',':
			if inQuote {
				cur.WriteRune(r)
			} else {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// BedrockStates 把 `["k"=v]` 转成 gophertunnel 需要的形式（保留原样即可，此处只做校验）
func BedrockStates(s string) (string, error) {
	if !isBlockStates(s) {
		return "", fmt.Errorf("不是状态串: %q", s)
	}
	return formatBlockStates(s)
}
