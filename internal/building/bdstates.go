package building

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"nc/internal/blockmap"
)

// BDX 里的方块状态是 JSON 风味：["stone_slab_type": "sandstone", "top_slot_bit": 0]
// Bedrock 的 setblock 要的是：["stone_slab_type"="sandstone","top_slot_bit"=0]
//
// 以前是把冒号直接换等号，能对付简单情况，但换不掉名字 ——
// 而新版 Bedrock 把 stone_block_slab + stone_slab_type=sandstone 拆成了
// 独立的 sandstone_slab，光换符号是错的。
//
// 所以现在走一遍 blockmap.ModernBlock：先解析成 map，让它按材质/变体拆名字，
// 再把剩下的状态重新拼回去。

// parseBDXStates 把 ["key": value] 解析成 map。
// 解析失败就返回空 map（宁可丢掉状态，也不让整份文件解析失败）。
func parseBDXStates(s string) map[string]any {
	out := map[string]any{}
	s = strings.TrimSpace(s)
	if s == "" || s == "[]" {
		return out
	}
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if s == "" {
		return out
	}
	for _, part := range splitTopLevelComma(s) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			kv = strings.SplitN(part, ":", 2)
			if len(kv) != 2 {
				continue
			}
		}
		k := strings.Trim(strings.TrimSpace(kv[0]), `"`)
		if k == "" {
			continue
		}
		out[k] = parseStateValue(strings.TrimSpace(kv[1]))
	}
	return out
}

// parseStateValue 把状态值转成 Go 值：字符串去掉引号，数字转 int，布尔转 bool
func parseStateValue(v string) any {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	switch v {
	case "true":
		return true
	case "false":
		return false
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return v
}

// splitTopLevelComma 按逗号切，但跳过引号里的逗号
func splitTopLevelComma(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			inQuote = !inQuote
			cur.WriteByte(c)
		case c == ',' && !inQuote:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// statesToBedrockMap 把状态 map 拼成 Bedrock 的 ["key"=value,...]
// 按 key 排序，保证同一份数据每次输出一致（便于比对）。
func statesToBedrockMap(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf(`"%s"=%s`, k, formatStateValue(m[k])))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// formatStateValue 把 Go 值写成 Bedrock 认的形式
func formatStateValue(v any) string {
	switch t := v.(type) {
	case string:
		return `"` + t + `"`
	case bool:
		if t {
			return "1"
		}
		return "0"
	case int:
		return strconv.Itoa(t)
	case int32:
		return strconv.FormatInt(int64(t), 10)
	case int64:
		return strconv.FormatInt(t, 10)
	case uint8:
		return strconv.FormatUint(uint64(t), 10)
	case uint32:
		return strconv.FormatUint(uint64(t), 10)
	case uint64:
		return strconv.FormatUint(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	}
	return fmt.Sprintf("%v", v)
}

// modernizeBlock 把「BDX 的方块名 + 状态串」转成 1.21.130 认可的形式。
//
// 返回空串表示这个方块在目标版本里已经删除，调用方应当跳过。
func modernizeBlock(name, statesJSON string) string {
	if name == "" {
		return ""
	}
	// Sponge 的调色板把状态直接拼在名字后面：minecraft:grass[snowy=false]
	// BDX 则是名字和状态分开放在池里。两种都收。
	if i := strings.Index(name, "["); i >= 0 {
		if strings.TrimSpace(statesJSON) == "" {
			statesJSON = name[i:]
		}
		name = name[:i]
	}
	base := normalizeBlockName(name)
	states := parseBDXStates(statesJSON)
	// 某些自动生成的 Sponge .schem 不写 Java 属性，而把旧版元数据写成
	// minecraft:torch[legacy_data=5] 这种伪状态。legacy_data 不是 Bedrock
	// 属性，直接交给通用现代转换可能得到 torch_facing_direction="unknown"。
	// 在这里按旧版 data 位语义显式转换，转换后仍由 ModernBlock 校验/补全。
	pseudoTorch := false
	pseudoData := 0
	pseudoKind := ""
	if raw, ok := states["legacy_data"]; ok {
		delete(states, "legacy_data")
		if data, ok := stateInt(raw); ok {
			bare := strings.ToLower(strings.TrimPrefix(base, "minecraft:"))
			if bare == "torch" || bare == "redstone_torch" || bare == "soul_torch" {
				// neomega-blocks LegacyPalette（Bedrock aux）：
				// 1 西、2 东、3 北、4 南、5 上。0=unknown 不可用于放置，回退立式 top。
				pseudoTorch = true
				pseudoData = data
				states = map[string]any{"torch_facing_direction": bedrockTorchFacing(data)}
			} else if strings.HasSuffix(bare, "_stairs") || strings.HasSuffix(bare, "_slab") {
				pseudoData = data
				if strings.HasSuffix(bare, "_stairs") {
					pseudoKind = "stairs"
				} else {
					pseudoKind = "slab"
				}
				states = map[string]any{}
			}
		}
	}
	newName, newStates := blockmap.ModernBlock(base, states)
	if newName == "" {
		return ""
	}
	newStates = blockmap.CompleteBedrockStates(newName, newStates)
	// 网易实机回执：不仅 legacy_data 楼梯，标准规范化的
	// spruce_stairs ["upside_down_bit"=0,"weirdo_direction"=...] 也被拒绝。
	// 朝向状态当前没有经验证的网易写法，所有楼梯统一退回基础方块名，
	// 保证方块能落地；不能继续发送服务端必然拒绝的 canonical 朝向。
	if strings.HasSuffix(strings.TrimPrefix(strings.ToLower(newName), "minecraft:"), "_stairs") {
		newStates = map[string]any{}
	}
	if pseudoTorch {
		newStates = map[string]any{"torch_facing_direction": bedrockTorchFacing(pseudoData)}
	}
	switch pseudoKind {
	case "stairs":
		// 20条/秒的全新坐标实机回执：带 upside_down_bit/weirdo_direction 的楼梯仍被
		// 网易服务端拒绝，而同轮 slab/torch 已被接受。楼梯先退回无状态的基础方块名，
		// 至少保证方块落地；朝向修复需继续用回执验证其他状态键。
		newStates = map[string]any{}
	case "slab":
		// 文件里的 legacy_data 并非标准 Bedrock aux（出现 8/12 等组合）。
		// 无法可靠还原上下半时使用 canonical 默认 bottom，并保留带命名空间的键。
		newStates = map[string]any{"minecraft:vertical_half": "bottom"}
	}
	return newName + statesToBedrockMap(newStates)
}

func bedrockTorchFacing(data int) string {
	switch data {
	case 1:
		return "west"
	case 2:
		return "east"
	case 3:
		return "north"
	case 4:
		return "south"
	default:
		return "top"
	}
}

func stateInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}

// modernizeRuntimeBlock 处理「运行时 ID 反查出来的方块 + 状态」。
//
// 和 modernizeBlock 的区别只在于状态已经是 map（不是 JSON 串），
// 因为 BlockByNEMCRuntimeID 直接返回了解码好的 Properties。
func modernizeRuntimeBlock(name string, props map[string]any) string {
	if name == "" {
		return ""
	}
	base := normalizeBlockName(name)
	newName, newStates := blockmap.ModernBlock(base, props)
	if newName == "" {
		return ""
	}
	newStates = blockmap.CompleteBedrockStates(newName, newStates)
	return newName + statesToBedrockMap(newStates)
}

// modernizeLegacy 处理「老版 id:data 反查出来的方块 + 状态」。
func modernizeLegacy(name string, props map[string]any) string {
	if name == "" {
		return ""
	}
	base := normalizeBlockName(name)
	newName, newStates := blockmap.ModernBlock(base, props)
	if newName == "" {
		return ""
	}
	newStates = blockmap.CompleteBedrockStates(newName, newStates)
	return newName + statesToBedrockMap(newStates)
}
