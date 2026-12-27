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
		parts = append(parts, fmt.Sprintf(`"%s"=%s`, k, formatBedrockStateValue(k, m[k])))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// isBedrockBooleanState reports properties which Bedrock's command parser
// expects as true/false. Some legacy mapping paths represent these as integer
// 0/1; emitting the numeric form rejects the entire fill/setblock.
func isBedrockBooleanState(k string) bool {
	return blockmap.BooleanStateProperty(k)
}

func formatBedrockStateValue(k string, v any) string {
	if !isBedrockBooleanState(k) {
		return formatStateValue(v)
	}
	if b, ok := v.(bool); ok {
		return strconv.FormatBool(b)
	}
	if n, ok := asStateNumber(v); ok {
		return strconv.FormatBool(n != 0)
	}
	return formatStateValue(v)
}

func asStateNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// formatStateValue 把 Go 值写成 Bedrock 认的形式
func formatStateValue(v any) string {
	switch t := v.(type) {
	case string:
		return `"` + t + `"`
	case bool:
		return strconv.FormatBool(t)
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
	// 网易当前方块表与旧 NEMC 映射的兼容回退（直接 setblock 回执验证）：
	// dirt_path 在该服仍叫 grass_path；hay_block 不接受 deprecated 属性；
	// 扁平化后的彩色床名/potted_* 不被识别，分别退回可放置的 bed/flower_pot。
	// 回退保留位置与家具占位，但会丢颜色/花盆内植物和床朝向。
	bareNew := strings.TrimPrefix(strings.ToLower(newName), "minecraft:")
	if bareNew == "dirt_path" {
		newName = "minecraft:grass_path"
		newStates = map[string]any{}
	} else if bareNew == "hay_block" {
		delete(newStates, "deprecated")
	} else if strings.HasSuffix(bareNew, "_bed") {
		// 彩色床在网易仍是单一 bed 方块：方向0南/1西/2北/3东，
		// 两半由 head_piece_bit 区分。必须同时写方向与头/脚位，纯 bed
		// 只是无状态默认值，不能保留普通双人床的两个方块。
		direction := 0
		switch strings.ToLower(fmt.Sprint(states["facing"])) {
		case "west":
			direction = 1
		case "north":
			direction = 2
		case "east":
			direction = 3
		}
		newName = "minecraft:bed"
		newStates = map[string]any{
			"direction":      direction,
			"head_piece_bit": strings.EqualFold(fmt.Sprint(states["part"]), "head"),
			"occupied_bit":   false,
		}
	} else if bareNew == "wheat" {
		// Java age 0..7 对应 Bedrock growth 0..7；旧映射会把成熟作物压成 growth=0。
		growth, _ := strconv.Atoi(strings.TrimSpace(fmt.Sprint(states["age"])))
		newStates = map[string]any{"growth": growth}
	} else if strings.HasSuffix(bareNew, "_door") {
		// 网易该版本门使用 direction 0东/1南/2西/3北，带 namespaced
		// cardinal_direction 的格式会被整条拒绝；上下半独立保留。
		dir := 0
		switch strings.ToLower(fmt.Sprint(states["facing"])) {
		case "south":
			dir = 1
		case "west":
			dir = 2
		case "north":
			dir = 3
		}
		newStates = map[string]any{
			"direction":       dir,
			"door_hinge_bit":  strings.EqualFold(fmt.Sprint(states["hinge"]), "right"),
			"open_bit":        strings.EqualFold(fmt.Sprint(states["open"]), "true"),
			"upper_block_bit": strings.EqualFold(fmt.Sprint(states["half"]), "upper"),
		}
	} else if bareNew == "anvil" || bareNew == "chipped_anvil" || bareNew == "damaged_anvil" {
		// 该服务端接受无状态 anvil（方向会丢），namespaced cardinal 状态会被拒。
		newName = "minecraft:" + bareNew
		newStates = map[string]any{}
	} else if strings.HasPrefix(bareNew, "potted_") {
		newName = "minecraft:flower_pot"
		newStates = map[string]any{}
	}
	if pseudoTorch {
		newStates = map[string]any{"torch_facing_direction": bedrockTorchFacing(pseudoData)}
	}
	switch pseudoKind {
	case "stairs":
		// 游戏直接 setblock 验证：Bedrock 的布尔状态必须写 true/false，数值 1/0
		// 会整条被拒。补全 canonical 方向并用布尔字面量输出，不再剥掉楼梯朝向。
		newStates = map[string]any{
			"upside_down_bit":  (pseudoData & 4) != 0,
			"weirdo_direction": pseudoData & 3,
		}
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
