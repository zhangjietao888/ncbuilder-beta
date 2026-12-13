package blockmap

import "strings"

// Java（Sponge .schem 用的）状态名 -> Bedrock 状态名。
//
// 为什么需要：.schem 是 Java 版世界导出的，状态字段是 Java 的那套
// （half / type / waterlogged / axis / facing…），而 Bedrock 的 setblock
// 完全不认这些名字，带上去会直接报错 -> 方块根本不出现。
//
// 比「报错」更好的选择是「丢掉不认的状态」：Bedrock 会用默认状态把方块放上，
// 朝向可能不对，但至少建筑轮廓在。
//
// 所以这里的策略是白名单 + 少量精确映射，其余一律丢弃。

// bedrockStates Bedrock 认的状态名。带上非白名单的状态会导致 setblock 失败。
var bedrockStates = map[string]struct{}{
	// 通用
	"top_slot_bit":                 {},
	"upside_down_bit":              {},
	"open_bit":                     {},
	"powered_bit":                  {},
	"redstone_signal":              {},
	"pillar_axis":                  {},
	"weirdo_direction":             {},
	"direction":                    {},
	"facing_direction":             {},
	"block_light_level":            {},
	"liquid_depth":                 {},
	"age":                          {},
	"growth":                       {},
	"bite_counter":                 {},
	"books_stored":                 {},
	"coral_direction":              {},
	"coral_hang_type_bit":          {},
	"dead_bit":                     {},
	"composter_fill_level":         {},
	"cauldron_liquid":              {},
	"fill_level":                   {},
	"hanging":                      {},
	"moisturized_amount":           {},
	"repeater_delay":               {},
	"rail_data_bit":                {},
	"rail_direction":               {},
	"rotation":                     {},
	"stripped_bit":                 {},
	"toggle_bit":                   {},
	"trial_spawner_state":          {},
	"vault_state":                  {},
	"vertical_direction":           {},
	"vine_direction_bits":          {},
	"wall_connection_type_east":    {},
	"wall_connection_type_north":   {},
	"wall_connection_type_south":   {},
	"wall_connection_type_west":    {},
	"wall_post_bit":                {},
	"multi_face_direction_bits":    {},
	"button_pressed_bit":           {},
	"covered_bit":                  {},
	"end_portal_eye_bit":           {},
	"deprecated":                   {},
	"update_bit":                   {},
	"explode_bit":                  {},
	"allow_underwater_bit":         {},
	"infiniburn_bit":               {},
	"item_frame_map_bit":           {},
	"item_frame_photo_bit":         {},
	"leverage":                     {},
	"cluster_count":                {},
	"cluster_radius":               {},
	"respawn_anchor_charge":        {},
	"drag_down":                    {},
	"extinguished":                 {},
	"open":                         {},
	"occupies_height":              {},
	"player_has_played_recording":  {},
	"record_item":                  {},
	"brushing_progress":            {},
	"book_stored":                  {},
	"the_hive_stored":              {},
	"cracked_state":                {},
	"creaking_heart_state":         {},
	"duct_block_type":              {},
	"moonlight_state":              {},
	"pale_moss_glow":               {},
	"minecraft:cardinal_direction": {},
	"persistent_bit":               {},
	"height":                       {},
	"stone_type":                   {},
	"old_log_type":                 {},
	"new_log_type":                 {},
	"grass_type":                   {},
	"sand_type":                    {},
	"dirt_type":                    {},
	"stone_slab_type":              {},
	"stone_slab_type_2":            {},
	"stone_slab_type_3":            {},
	"stone_slab_type_4":            {},
	"wood_type":                    {},
	"coral_color":                  {},
	"flower_type":                  {},
	"monster_egg_stone_type":       {},
	"prismarine_block_type":        {},
	"double_plant_type":            {},
	"huge_mushroom_bits":           {},
	"kelp_age":                     {},
	"ground_sign_direction":        {},
	"infested_block_type":          {},
	"bricks_type":                  {},
	"chisel_type":                  {},
	"stonebrick_type":              {},
	"wall_block_type":              {},
	"cauldron_type":                {},
}

// javaFacingToBedrock Java 的 facing -> Bedrock 的 facing_direction
//
// Bedrock 的 facing_direction: 0=下 1=上 2=北 3=南 4=西 5=东
// 楼梯/门等用的是 weirdo_direction（水平四个方向）: 0=东 1=西 2=南 3=北
var javaCardinal = map[string]string{
	"north": "north",
	"south": "south",
	"east":  "east",
	"west":  "west",
	"up":    "up",
	"down":  "down",
}

// javaStairFacing Java 楼梯 facing -> Bedrock weirdo_direction
var javaStairFacing = map[string]int{
	"east":  0,
	"west":  1,
	"south": 2,
	"north": 3,
}

// javaAxisToBedrock Java 的 axis -> Bedrock 的 pillar_axis
var javaAxis = map[string]string{
	"x": "x",
	"y": "y",
	"z": "z",
}

// normalizeJavaStates 把状态名转成 Bedrock 认的形式。
//
// 返回新的 map（不改入参）。认不出的状态直接丢掉。
//
// 这里对**所有**来源的状态都过一遍，不是只处理 Java 的：
//   - Sponge .schem 带的是 Java 状态（half/type/waterlogged），必须转换
//   - BDX 的方块状态编码在 runtimeId 里，palette 本身不带状态，过一遍没有副作用
//
// 白名单之外的 key 会让 setblock 直接失败，所以宁可丢掉。
func normalizeJavaStates(name string, st map[string]any) map[string]any {
	if len(st) == 0 {
		return st
	}
	out := make(map[string]any, len(st))
	base := strings.TrimPrefix(name, "minecraft:")
	bare := strings.TrimPrefix(base, "double_")

	isStairs := strings.HasSuffix(bare, "_stairs")
	isSlab := strings.HasSuffix(bare, "_slab")
	isLog := strings.HasSuffix(bare, "_log") || strings.HasSuffix(bare, "_wood") ||
		strings.HasSuffix(bare, "_stem") || strings.HasSuffix(bare, "_hyphae")
	isTrapdoor := strings.HasSuffix(bare, "_trapdoor")
	isFenceGate := strings.HasSuffix(bare, "_fence_gate")

	for k, v := range st {
		// Java 专有，Bedrock 没有
		if k == "waterlogged" {
			continue
		}
		// Java 的 fluid level -> Bedrock 的 liquid_depth（前面 ModernBlock 已处理）
		if k == "level" {
			continue
		}

		switch {
		// --- 楼梯 ---
		case isStairs && k == "facing":
			if n, ok := javaStairFacing[toString(v)]; ok {
				out["weirdo_direction"] = n
			}
			continue
		case isStairs && k == "half":
			out["upside_down_bit"] = toString(v) == "top"
			continue
		case isStairs && k == "shape":
			// Bedrock 的楼梯没有 shape，拐角靠相邻方块自动算
			continue

		// --- 台阶 ---
		case isSlab && k == "type":
			s := toString(v)
			if s == "top" {
				out["top_slot_bit"] = true
			} else if s == "bottom" {
				out["top_slot_bit"] = false
			}
			continue
		case isSlab && k == "half":
			out["top_slot_bit"] = toString(v) == "top"
			continue

		// --- 原木/木头 ---
		case isLog && k == "axis":
			if s, ok := javaAxis[toString(v)]; ok {
				out["pillar_axis"] = s
			}
			continue

		// --- 活板门 ---
		case isTrapdoor && k == "facing":
			if n, ok := javaStairFacing[toString(v)]; ok {
				out["direction"] = n
			}
			continue
		case isTrapdoor && k == "half":
			out["upside_down_bit"] = toString(v) == "top"
			continue
		case isTrapdoor && k == "open":
			out["open_bit"] = toBool(v)
			continue

		// --- 栅栏门 ---
		case isFenceGate && k == "facing":
			if n, ok := javaStairFacing[toString(v)]; ok {
				out["direction"] = n
			}
			continue
		case isFenceGate && k == "open":
			out["open_bit"] = toBool(v)
			continue

		// --- 通用 ---
		case k == "open":
			out["open_bit"] = toBool(v)
			continue
		case k == "powered":
			out["powered_bit"] = toBool(v)
			continue
		case k == "persistent":
			out["persistent_bit"] = toBool(v)
			continue
		case k == "distance":
			// Bedrock 的树叶没有 decay distance
			continue
		case k == "snowy":
			// Bedrock 的草地靠方块名区分（grass_block / snowy_grass 不存在，直接用默认）
			continue
		case k == "layers":
			// Java 的雪层是 layers=1..8，Bedrock 叫 height
			if n, ok := toInt(v); ok {
				out["height"] = n
			}
			continue
		case k == "lit":
			// Bedrock 里 lit 是靠方块名区分的（lit_furnace 之类），没有这个状态
			continue
		case k == "facing":
			// 大部分方块的 facing 在 Bedrock 叫 minecraft:cardinal_direction
			if s, ok := javaCardinal[toString(v)]; ok {
				out["minecraft:cardinal_direction"] = s
			}
			continue
		}

		// 白名单外的状态一律丢掉，否则 setblock 会直接失败
		if _, ok := bedrockStates[k]; ok {
			out[k] = v
		}
	}
	return out
}

// toBool 把状态值转成布尔
func toBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true"
	case int:
		return t != 0
	case int32:
		return t != 0
	case int64:
		return t != 0
	case uint8:
		return t != 0
	case uint32:
		return t != 0
	case uint64:
		return t != 0
	case float64:
		return t != 0
	}
	return false
}
