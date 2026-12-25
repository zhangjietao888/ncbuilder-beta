package blockmap

import (
	"strconv"
	"strings"
)

// 这一份是从 proloader 的 proloader/block_names.py 移植过来的（WIRE_REVISION=v4）。
//
// 它解决的是「光换名字不够」的那类方块：老版本把一个方块的不同外观
// 压成一个名字 + 一个状态字段，新版把它们拆成了独立的方块名。
//
// 例如 stone_block_slab 带 stone_slab_type=sandstone，新版叫 sandstone_slab；
// double_stone_block_slab 带 stone_slab_type=quartz，新版叫 smooth_quartz_double_slab。
// 光把 stone_block_slab 换成 stone_slab 是错的 —— 材质信息会丢，服务端认不出。
//
// 原注释里提到：服务器仍然宣告旧别名，但 testforblock 会拒绝它们，
// 哪怕世界里存的是等价的现代方块。所以写入必须用现代名。

// slabMaterials 台阶材质表：老状态值 -> 现代材质前缀
var slabMaterials = map[string]map[string]string{
	"stone_slab_type": {
		"smooth_stone": "smooth_stone",
		"sandstone":    "sandstone",
		"cobblestone":  "cobblestone",
		"brick":        "brick",
		"stone_brick":  "stone_brick",
		"quartz":       "quartz",
		"nether_brick": "nether_brick",
	},
	"stone_slab_type_2": {
		"red_sandstone":     "red_sandstone",
		"purpur":            "purpur",
		"prismarine_rough":  "prismarine",
		"prismarine_dark":   "dark_prismarine",
		"prismarine_brick":  "prismarine_brick",
		"mossy_cobblestone": "mossy_cobblestone",
		"smooth_sandstone":  "smooth_sandstone",
		"red_nether_brick":  "red_nether_brick",
	},
	"stone_slab_type_3": {
		"end_stone_brick":      "end_stone_brick",
		"smooth_red_sandstone": "smooth_red_sandstone",
		"polished_andesite":    "polished_andesite",
		"andesite":             "andesite",
		"diorite":              "diorite",
		"polished_diorite":     "polished_diorite",
		"granite":              "granite",
		"polished_granite":     "polished_granite",
	},
	"stone_slab_type_4": {
		"mossy_stone_brick": "mossy_stone_brick",
		"smooth_quartz":     "smooth_quartz",
		"cut_sandstone":     "cut_sandstone",
		"cut_red_sandstone": "cut_red_sandstone",
		// 老值叫 stone，新版叫 normal_stone
		"stone": "normal_stone",
	},
}

// slabHostKeys 老台阶方块名 -> 对应的材质状态字段
var slabHostKeys = map[string]string{
	"stone_block_slab":  "stone_slab_type",
	"stone_block_slab2": "stone_slab_type_2",
	"stone_block_slab3": "stone_slab_type_3",
	"stone_block_slab4": "stone_slab_type_4",
	// 有些导出直接用这几个名字
	"stone_slab":  "stone_slab_type",
	"stone_slab2": "stone_slab_type_2",
	"stone_slab3": "stone_slab_type_3",
	"stone_slab4": "stone_slab_type_4",
}

// stoneBrickVariants 石砖变体
var stoneBrickVariants = map[string]string{
	"default":  "stone_bricks",
	"mossy":    "mossy_stone_bricks",
	"cracked":  "cracked_stone_bricks",
	"chiseled": "chiseled_stone_bricks",
}

// quartzVariants 石英变体
var quartzVariants = map[string]string{
	"default":  "quartz_block",
	"smooth":   "smooth_quartz",
	"lines":    "quartz_pillar",
	"chiseled": "chiseled_quartz_block",
}

// doorDirections 老 door 的 direction 数字 -> 现代 cardinal_direction
var doorDirections = []string{"south", "west", "north", "east"}

// ModernBlock 把老方块名 + 状态转成 1.21.130 认可的形式。
//
// 处理顺序：
//  1. 台阶：按 stone_slab_type* 拆出具体材质
//  2. 石砖 / 石英：按变体字段拆
//  3. light_block：按 level 拆成 light_block_N
//  4. 门的 direction -> minecraft:cardinal_direction
//  5. 剩下的走纯改名表
//
// 返回的 states 是新的 map（不改原 map），没人用状态时可以传 nil。
func ModernBlock(name string, states map[string]any) (string, map[string]any) {
	if name == "" {
		return "", states
	}
	// 复制一份，避免改到调用方的 map
	st := make(map[string]any, len(states))
	for k, v := range states {
		st[k] = v
	}

	base := strings.TrimPrefix(name, "minecraft:")
	if canonical := CanonicalCommandBlockID(base); canonical != "" {
		base = canonical
	}
	double := strings.HasPrefix(base, "double_")
	bare := strings.TrimPrefix(base, "double_")

	// Old Bedrock/JAVA slabs encode top/bottom as top_slot_bit=true/false.
	// Current 1.21.130 uses the namespaced vertical_half string. Without this
	// split commands still contain the obsolete key and are rejected.
	if !double {
		if raw, ok := st["top_slot_bit"]; ok {
			delete(st, "top_slot_bit")
			if toBool(raw) {
				st["minecraft:vertical_half"] = "top"
			} else {
				st["minecraft:vertical_half"] = "bottom"
			}
		}
	}

	// --- 1. 台阶 ---
	if key, ok := slabHostKeys[bare]; ok {
		if raw, has := st[key]; has {
			if table, has2 := slabMaterials[key]; has2 {
				if material, has3 := table[toString(raw)]; has3 {
					delete(st, key)
					suffix := "_slab"
					if double {
						suffix = "_double_slab"
					}
					return "minecraft:" + material + suffix, st
				}
			}
		}
	}

	// --- 2. 石砖 ---
	if bare == "stonebrick" {
		if raw, has := st["stone_brick_type"]; has {
			if v, ok := stoneBrickVariants[toString(raw)]; ok {
				delete(st, "stone_brick_type")
				return "minecraft:" + v, st
			}
		}
	}

	// --- 3. 石英 ---
	if bare == "quartz_block" {
		if raw, has := st["chisel_type"]; has {
			if v, ok := quartzVariants[toString(raw)]; ok {
				delete(st, "chisel_type")
				return "minecraft:" + v, st
			}
		}
	}

	// --- 4. light_block ---
	if bare == "light_block" {
		if raw, has := st["block_light_level"]; has {
			if n, ok := toInt(raw); ok && n >= 0 && n <= 15 {
				delete(st, "block_light_level")
				return "minecraft:light_block_" + strconv.Itoa(n), st
			}
		}
	}

	// --- 5. 门的方向 ---
	// 老的 direction 是 0..3 的数字，新版要这个名字的字符串
	if strings.HasSuffix(bare, "_door") {
		if raw, has := st["direction"]; has {
			if n, ok := toInt(raw); ok && n >= 0 && n < len(doorDirections) {
				delete(st, "direction")
				st["minecraft:cardinal_direction"] = doorDirections[n]
			}
		}
	}

	// --- 6. NEMC 老写法转 1.21.130 ---
	// BDX 文件自带字符串池，池里是导出当年的方块名和状态。
	// 1.20/1.21 把一批「基名 + 类型状态」的方块扁平成独立方块名，
	// 名字和状态都要换，否则 setblock 会被判成非法方块。
	curName := name
	if nn, ns, ok := modernNEMC(bare, st); ok {
		curName = nn
		st = ns
	}

	// --- 7. Java 状态名转 Bedrock ---
	// .schem 是 Java 版导出的，状态名和 Bedrock 完全不同（half/type/shape 一套），
	// 带上去 setblock 直接失败。这里做转换，认不出的一律丢掉。
	// BDX 来源的状态本来就是 Bedrock 的，会被原样保留。
	newName := ModernName(curName)
	st = normalizeJavaStates(newName, st)

	// --- 8. 兜底：纯改名 ---
	return newName, st
}

// toString 把状态值统一成字符串
func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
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
	return ""
}

// toInt 把状态值转成整数
func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int32:
		return int(t), true
	case int64:
		return int(t), true
	case uint8:
		return int(t), true
	case uint32:
		return int(t), true
	case uint64:
		return int(t), true
	case float64:
		return int(t), true
	case string:
		n, err := strconv.Atoi(t)
		if err == nil {
			return n, true
		}
	}
	return 0, false
}
