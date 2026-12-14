package blockmap

import "strings"

// ---------- NEMC（凤凰/网易）方块名与状态 -> 1.21.130 ----------
//
// BDX 文件里自带一张字符串池，池里存的是当年导出的方块名和状态，
// 例如 minecraft:dirt + dirt_type=normal、minecraft:stone + stone_type=granite。
// 这些名字和状态在 1.20/1.21 里被扁平成独立方块（dirt、granite），
// 直接发给服务端会被判成非法方块。
//
// 这个文件负责把老写法转成新写法。规则按方块名分组，不认识的键保留原样。

// colorHosts 颜色类方块：color=x + 基名 -> x_基名
var colorHosts = map[string]string{
	"wool":                    "wool",
	"carpet":                  "carpet",
	"concrete":                "concrete",
	"concrete_powder":         "concrete_powder",
	"stained_glass":           "stained_glass",
	"stained_glass_pane":      "stained_glass_pane",
	"hard_stained_glass":      "stained_glass",
	"hard_stained_glass_pane": "stained_glass_pane",
	"shulker_box":             "shulker_box",
	"stained_hardened_clay":   "terracotta",
}

// woodHosts 木材类：wood_type=x -> x_后缀
var woodHosts = map[string]string{
	"planks":             "_planks",
	"wooden_slab":        "_slab",
	"double_wooden_slab": "_double_slab",
	"fence":              "_fence",
	"fence_gate":         "_fence_gate",
}

var stoneTypeMap = map[string]string{
	"stone":           "stone",
	"granite":         "granite",
	"granite_smooth":  "polished_granite",
	"diorite":         "diorite",
	"diorite_smooth":  "polished_diorite",
	"andesite":        "andesite",
	"andesite_smooth": "polished_andesite",
}

var sandStoneTypeMap = map[string]string{
	"default":     "sandstone",
	"dark":        "cut_sandstone",
	"heiroglyphs": "chiseled_sandstone",
	"smooth":      "smooth_sandstone",
}

var leafTypeMap = map[string]string{
	"oak":      "oak_leaves",
	"spruce":   "spruce_leaves",
	"birch":    "birch_leaves",
	"jungle":   "jungle_leaves",
	"acacia":   "acacia_leaves",
	"dark_oak": "dark_oak_leaves",
}

var coralColorMap = map[string]string{
	"blue":   "tube",
	"pink":   "brain",
	"purple": "bubble",
	"red":    "fire",
	"yellow": "horn",
}

var doublePlantMap = map[string]string{
	"sunflower": "sunflower",
	"syringa":   "lilac",
	"grass":     "tall_grass",
	"fern":      "large_fern",
	"rose":      "rose_bush",
	"paeonia":   "peony",
}

var flowerMap = map[string]string{
	"poppy":              "poppy",
	"orchid":             "blue_orchid",
	"allium":             "allium",
	"houstonia":          "azure_bluet",
	"tulip_red":          "red_tulip",
	"tulip_orange":       "orange_tulip",
	"tulip_white":        "white_tulip",
	"tulip_pink":         "pink_tulip",
	"oxeye":              "oxeye_daisy",
	"cornflower":         "cornflower",
	"lily_of_the_valley": "lily_of_the_valley",
}

var tallGrassMap = map[string]string{
	"default": "short_grass",
	"tall":    "tall_grass",
	"fern":    "fern",
	"snow":    "fern",
}

var monsterEggMap = map[string]string{
	"stone":                "infested_stone",
	"cobblestone":          "infested_cobblestone",
	"stone_brick":          "infested_stone_bricks",
	"mossy_stone_brick":    "infested_mossy_stone_bricks",
	"cracked_stone_brick":  "infested_cracked_stone_bricks",
	"chiseled_stone_brick": "infested_chiseled_stone_bricks",
}

var anvilDamageMap = map[string]string{
	"undamaged":        "anvil",
	"slightly_damaged": "chipped_anvil",
	"very_damaged":     "damaged_anvil",
}

var prismarineMap = map[string]string{
	"default": "prismarine",
	"dark":    "dark_prismarine",
	"bricks":  "prismarine_bricks",
}

// directionHosts 需要把 direction 改成 minecraft:cardinal_direction 的方块。
//
// 1.21.110 只改了一部分：门、栅栏门、箱子、熔炉这类方向明确的改了，
// 化合物创建器（chemistry_table 系列）没改。用白名单区分，不搞一刀切。
var directionHosts = map[string]bool{
	"fence_gate": true, "nether_brick_fence_gate": true,
	"powered_comparator": true, "unpowered_comparator": true,
	"powered_repeater": true, "unpowered_repeater": true,
	"campfire": true, "soul_campfire": true,
	"lectern": true, "end_portal_frame": true,
	"pumpkin": true, "carved_pumpkin": true, "jack_o_lantern": true,
	"big_dripleaf": true, "small_dripleaf_block": true,
	"smoker": true, "lit_smoker": true, "unlit_smoker": true,
	"blast_furnace": true, "lit_blast_furnace": true, "unlit_blast_furnace": true,
	"furnace": true, "lit_furnace": true, "unlit_furnace": true,
	"chest": true, "trapped_chest": true, "ender_chest": true,
	"lit_deepslate_redstone_ore": false,
}

// facingToCardinal 把 facing_direction 改成 minecraft:cardinal_direction 的方块
// （只取水平四向，0/1 是上下，这类方块本身不会有）
var facingToCardinal = map[string]bool{
	"smoker": true, "lit_smoker": true, "unlit_smoker": true,
	"blast_furnace": true, "lit_blast_furnace": true, "unlit_blast_furnace": true,
	"furnace": true, "lit_furnace": true, "unlit_furnace": true,
	"carved_pumpkin": true, "pumpkin": true, "jack_o_lantern": true,
	"chest": true, "trapped_chest": true, "ender_chest": true,
}

// facingToBlockFace 把 facing_direction 改成 minecraft:block_face 的方块（六向）
var facingToBlockFace = map[string]bool{
	"amethyst_cluster":    true,
	"small_amethyst_bud":  true,
	"medium_amethyst_bud": true,
	"large_amethyst_bud":  true,
}

// facingToMCFacing 把 facing_direction 改成 minecraft:facing_direction（六向）
var facingToMCFacing = map[string]bool{
	"observer": true,
}

var cardinalNames = []string{"south", "west", "north", "east"}
var blockFaceNames = []string{"down", "up", "north", "south", "west", "east"}

// modernNEMC 是转换入口。返回新名字、新状态、是否命中。
// 未命中时调用方保留原值。
func modernNEMC(bare string, st map[string]any) (string, map[string]any, bool) {
	if len(st) == 0 {
		return "", nil, false
	}
	out := make(map[string]any, len(st))
	for k, v := range st {
		out[k] = v
	}
	done := func(name string) (string, map[string]any, bool) {
		return "minecraft:" + name, out, true
	}

	// --- 颜色类 ---
	if suf, ok := colorHosts[bare]; ok {
		if c, has := out["color"]; has {
			delete(out, "color")
			return done(toString(c) + "_" + suf)
		}
	}

	// --- 木材类 ---
	if suf, ok := woodHosts[bare]; ok {
		if w, has := out["wood_type"]; has {
			delete(out, "wood_type")
			return done(toString(w) + suf)
		}
	}
	if bare == "wood" {
		if w, has := out["wood_type"]; has {
			prefix := ""
			if n, ok := toInt(out["stripped_bit"]); ok && n != 0 {
				prefix = "stripped_"
			}
			delete(out, "wood_type")
			delete(out, "stripped_bit")
			return done(prefix + toString(w) + "_wood")
		}
	}

	// --- 原木 ---
	if bare == "log" || bare == "log2" {
		key := "old_log_type"
		if bare == "log2" {
			key = "new_log_type"
		}
		if t, has := out[key]; has {
			delete(out, key)
			return done(toString(t) + "_log")
		}
	}

	// --- 树叶 ---
	if bare == "leaves" || bare == "leaves2" {
		for _, key := range []string{"old_leaf_type", "new_leaf_type"} {
			if t, has := out[key]; has {
				if nn, ok := leafTypeMap[toString(t)]; ok {
					delete(out, key)
					return done(nn)
				}
			}
		}
	}

	// --- 石头 ---
	if bare == "stone" {
		if t, has := out["stone_type"]; has {
			if nn, ok := stoneTypeMap[toString(t)]; ok {
				delete(out, "stone_type")
				return done(nn)
			}
		}
	}

	// --- 砂岩 ---
	if bare == "sandstone" {
		if t, has := out["sand_stone_type"]; has {
			if nn, ok := sandStoneTypeMap[toString(t)]; ok {
				delete(out, "sand_stone_type")
				return done(nn)
			}
		}
	}

	// --- 土 ---
	if bare == "dirt" {
		if _, has := out["dirt_type"]; has {
			t := toString(out["dirt_type"])
			delete(out, "dirt_type")
			if t == "coarse" {
				return done("coarse_dirt")
			}
			return done("dirt")
		}
	}

	// --- 珊瑚 ---
	if bare == "coral" || bare == "coral_fan" || bare == "coral_fan_dead" || bare == "coral_block" {
		if c, has := out["coral_color"]; has {
			if col, ok := coralColorMap[toString(c)]; ok {
				dead := bare == "coral_fan_dead"
				if !dead {
					if n, ok2 := toInt(out["dead_bit"]); ok2 && n != 0 {
						dead = true
					}
				}
				delete(out, "coral_color")
				delete(out, "dead_bit")
				prefix := ""
				if dead {
					prefix = "dead_"
				}
				suffix := "_coral"
				switch bare {
				case "coral_fan", "coral_fan_dead":
					suffix = "_coral_fan"
				case "coral_block":
					suffix = "_coral_block"
				}
				return done(prefix + col + suffix)
			}
		}
	}
	if bare == "coral_fan_hang" || bare == "coral_fan_hang2" || bare == "coral_fan_hang3" {
		bit := 0
		if n, ok := toInt(out["coral_hang_type_bit"]); ok {
			bit = n
		}
		col := ""
		switch bare {
		case "coral_fan_hang":
			if bit == 0 {
				col = "tube"
			} else {
				col = "brain"
			}
		case "coral_fan_hang2":
			if bit == 0 {
				col = "bubble"
			} else {
				col = "fire"
			}
		case "coral_fan_hang3":
			col = "horn"
		}
		if col != "" {
			dead := false
			if n, ok := toInt(out["dead_bit"]); ok && n != 0 {
				dead = true
			}
			dir := out["coral_direction"]
			delete(out, "coral_hang_type_bit")
			delete(out, "dead_bit")
			out = map[string]any{}
			if dir != nil {
				out["coral_direction"] = dir
			}
			prefix := ""
			if dead {
				prefix = "dead_"
			}
			return done(prefix + col + "_coral_wall_fan")
		}
	}

	// --- 大型植物 ---
	if bare == "double_plant" {
		if t, has := out["double_plant_type"]; has {
			if nn, ok := doublePlantMap[toString(t)]; ok {
				delete(out, "double_plant_type")
				return done(nn)
			}
		}
	}
	if bare == "red_flower" {
		if t, has := out["flower_type"]; has {
			if nn, ok := flowerMap[toString(t)]; ok {
				delete(out, "flower_type")
				return done(nn)
			}
		}
	}
	if bare == "yellow_flower" {
		return done("dandelion")
	}
	if bare == "tallgrass" {
		if t, has := out["tall_grass_type"]; has {
			if nn, ok := tallGrassMap[toString(t)]; ok {
				delete(out, "tall_grass_type")
				return done(nn)
			}
		}
	}

	// --- 怪物蛋 ---
	if bare == "monster_egg" {
		if t, has := out["monster_egg_stone_type"]; has {
			if nn, ok := monsterEggMap[toString(t)]; ok {
				delete(out, "monster_egg_stone_type")
				return done(nn)
			}
		}
	}

	// --- 铁砧 ---
	if bare == "anvil" {
		if t, has := out["damage"]; has {
			if nn, ok := anvilDamageMap[toString(t)]; ok {
				delete(out, "damage")
				return done(nn)
			}
		}
	}

	// --- 海晶石 ---
	if bare == "prismarine" {
		if t, has := out["prismarine_block_type"]; has {
			if nn, ok := prismarineMap[toString(t)]; ok {
				delete(out, "prismarine_block_type")
				return done(nn)
			}
		}
	}

	// --- 炼药锅：液态拆成独立方块，但 1.21.130 的 cauldron 仍然带 cauldron_liquid ---
	if bare == "lava_cauldron" || bare == "water_cauldron" || bare == "powder_snow_cauldron" {
		return done("cauldron")
	}

	// --- TNT ---
	if bare == "tnt" {
		if n, ok := toInt(out["allow_underwater_bit"]); ok {
			delete(out, "allow_underwater_bit")
			if n != 0 {
				return done("underwater_tnt")
			}
			return done("tnt")
		}
	}

	// --- 彩色火把 ---
	if bare == "colored_torch_rg" || bare == "colored_torch_bp" {
		bit := 0
		if n, ok := toInt(out["color_bit"]); ok {
			bit = n
		}
		col := ""
		if bare == "colored_torch_rg" {
			if bit == 0 {
				col = "red"
			} else {
				col = "green"
			}
		} else {
			if bit == 0 {
				col = "blue"
			} else {
				col = "purple"
			}
		}
		f, _ := out["torch_facing_direction"].(string)
		delete(out, "color_bit")
		if f == "" || f == "unknown" {
			out = map[string]any{}
		}
		return done("colored_torch_" + col)
	}

	// --- 化学台 ---
	if bare == "chemistry_table" {
		if t, has := out["chemistry_table_type"]; has {
			name := toString(t)
			delete(out, "chemistry_table_type")
			return done(name)
		}
	}

	// --- 树苗 ---
	if bare == "sapling" {
		if t, has := out["sapling_type"]; has {
			name := toString(t)
			delete(out, "sapling_type")
			return done(name + "_sapling")
		}
	}

	// --- 骷髅头 ---
	if bare == "skull" {
		if _, has := out["facing_direction"]; has {
			return done("skeleton_skull")
		}
	}

	// --- 台阶材质（ModernBlock 里已有一份，这里补 slab4 的 default） ---
	if key, ok := slabHostKeys[bare]; ok {
		if raw, has := out[key]; has {
			if table, has2 := slabMaterials[key]; has2 {
				if material, has3 := table[toString(raw)]; has3 {
					delete(out, key)
					suffix := "_slab"
					if strings.HasPrefix(bare, "double_") {
						suffix = "_double_slab"
					}
					// 台阶的 top_slot_bit 要转 vertical_half
					if n, ok2 := toInt(out["top_slot_bit"]); ok2 {
						delete(out, "top_slot_bit")
						if n != 0 {
							out["minecraft:vertical_half"] = "top"
						} else {
							out["minecraft:vertical_half"] = "bottom"
						}
					}
					return done(material + suffix)
				}
			}
		}
	}

	// --- 通用状态改名（放在最后，只对白名单里的方块生效） ---
	changed := false

	// top_slot_bit -> minecraft:vertical_half（楼梯以外的方块）
	if n, ok := toInt(out["top_slot_bit"]); ok {
		delete(out, "top_slot_bit")
		if n != 0 {
			out["minecraft:vertical_half"] = "top"
		} else {
			out["minecraft:vertical_half"] = "bottom"
		}
		changed = true
	}

	// direction -> minecraft:cardinal_direction
	if directionHosts[bare] {
		if raw, has := out["direction"]; has {
			if n, ok := toInt(raw); ok && n >= 0 && n < len(cardinalNames) {
				delete(out, "direction")
				out["minecraft:cardinal_direction"] = cardinalNames[n]
				changed = true
			}
		}
	}

	// facing_direction 分流
	if raw, has := out["facing_direction"]; has {
		if n, ok := toInt(raw); ok {
			switch {
			case facingToCardinal[bare]:
				if n >= 0 && n < len(cardinalNames) {
					delete(out, "facing_direction")
					out["minecraft:cardinal_direction"] = cardinalNames[n]
					changed = true
				}
			case facingToBlockFace[bare]:
				if n >= 0 && n < len(blockFaceNames) {
					delete(out, "facing_direction")
					out["minecraft:block_face"] = blockFaceNames[n]
					changed = true
				}
			case facingToMCFacing[bare]:
				if n >= 0 && n < len(blockFaceNames) {
					delete(out, "facing_direction")
					out["minecraft:facing_direction"] = blockFaceNames[n]
					changed = true
				}
			}
		}
	}

	if changed {
		return "minecraft:" + bare, out, true
	}
	return "", nil, false
}
