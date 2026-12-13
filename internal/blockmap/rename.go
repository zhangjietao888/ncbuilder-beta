package blockmap

// 方块改名映射：NEMC 1.19 时代的叫法 -> Bedrock 1.21+ 的叫法
//
// 怎么来的：拿内嵌表里的 719 个方块名，跟 Bedrock 1.26.30 的
// block_properties_table.json（1356 个名字）逐个比对，找出对不上的 71 个，
// 再给每个定一个新名字，并校验新名字确实在那份基准里。
//
// 为什么要做：内嵌的 runtimeId 表来自 PhoenixBuilder 的 NEMC 2.5.15 / MC 1.19。
// 服务器现在是 1.21.130 那一代，方块名换过一批 —— 不改名的话解析没问题，
// 但 setblock/fill 发过去服务端不认识，方块不落地。
//
// 注意 Bedrock 的改名不是一刀切：
//
//	grass      -> short_grass      改了
//	wool       -> white_wool       改了（颜色默认白）
//	web        -> 还是 web         没改
//	noteblock  -> 还是 noteblock   没改
//
// 所以这份表是逐个核对出来的，不能靠规则推。
//
// 空字符串表示该方块在新版里已经删除（教育版方块、模组方块之类），
// 查到时调用方应当跳过。
var renamedBlocks = map[string]string{
	// Bedrock 的活塞臂/活塞头名字
	"piston_head":      "piston_arm_collision",
	"piston_extension": "", // 动态方块，基准里没有对应，当空气跳过
	// 带釉陶瓦：Bedrock 里浅灰叫 silver
	"light_gray_glazed_terracotta": "silver_glazed_terracotta",
	// 圆石楼梯在 Bedrock 叫 stone_stairs
	"cobblestone_stairs": "stone_stairs",
	// Bedrock 拼写差异（不是版本改名，是名字本身就不一样）
	"tripwire":  "trip_wire",
	"beetroots": "beetroot",
	// 台阶系列：Bedrock 里 stone 台阶叫 smooth_stone
	"stone_slab":                  "smooth_stone_slab",
	"double_stone_slab":           "smooth_stone_double_slab",
	"stone_slab2":                 "red_sandstone_slab",
	"double_stone_slab2":          "red_sandstone_double_slab",
	"stone_slab3":                 "end_stone_brick_slab",
	"double_stone_slab3":          "end_stone_brick_double_slab",
	"stone_slab4":                 "mossy_stone_brick_slab",
	"double_stone_slab4":          "mossy_stone_brick_double_slab",
	"carpet":                      "white_carpet",
	"chemistry_table":             "", // 已移除
	"colored_torch_bp":            "", // 已移除
	"colored_torch_rg":            "", // 已移除
	"concrete":                    "white_concrete",
	"chain":                       "iron_chain",
	"concretePowder":              "white_concrete_powder",
	"coral":                       "tube_coral",
	"coral_block":                 "tube_coral_block",
	"coral_fan":                   "tube_coral_fan",
	"coral_fan_dead":              "dead_tube_coral_fan",
	"coral_fan_hang":              "tube_coral_wall_fan",
	"coral_fan_hang2":             "dead_tube_coral_wall_fan",
	"coral_fan_hang3":             "dead_tube_coral_wall_fan",
	"double_plant":                "sunflower",
	"double_wooden_slab":          "oak_double_slab",
	"fence":                       "oak_fence",
	"glazedTerracotta.black":      "black_glazed_terracotta",
	"glazedTerracotta.blue":       "blue_glazed_terracotta",
	"glazedTerracotta.brown":      "brown_glazed_terracotta",
	"glazedTerracotta.cyan":       "cyan_glazed_terracotta",
	"glazedTerracotta.gray":       "gray_glazed_terracotta",
	"glazedTerracotta.green":      "green_glazed_terracotta",
	"glazedTerracotta.light_blue": "light_blue_glazed_terracotta",
	"glazedTerracotta.lime":       "lime_glazed_terracotta",
	"glazedTerracotta.magenta":    "magenta_glazed_terracotta",
	"glazedTerracotta.orange":     "orange_glazed_terracotta",
	"glazedTerracotta.pink":       "pink_glazed_terracotta",
	"glazedTerracotta.purple":     "purple_glazed_terracotta",
	"glazedTerracotta.red":        "red_glazed_terracotta",
	"glazedTerracotta.silver":     "silver_glazed_terracotta",
	"glazedTerracotta.white":      "white_glazed_terracotta",
	"glazedTerracotta.yellow":     "yellow_glazed_terracotta",
	"grass":                       "short_grass",
	"hard_stained_glass":          "", // 已移除
	"hard_stained_glass_pane":     "", // 已移除
	"invisibleBedrock":            "", // 已移除
	"leaves":                      "oak_leaves",
	"leaves2":                     "acacia_leaves",
	"light_block":                 "light_block_0",
	"log":                         "oak_log",
	"log2":                        "acacia_log",
	"mangrove_propagule_hanging":  "mangrove_propagule",
	"micro_block":                 "", // 已移除
	"mod_ore":                     "", // 已移除
	"monster_egg":                 "infested_stone",
	"planks":                      "oak_planks",
	"red_flower":                  "poppy",
	"sapling":                     "oak_sapling",
	"seaLantern":                  "sea_lantern",
	"shulker_box":                 "white_shulker_box",
	"skull":                       "skeleton_skull",
	"stained_glass":               "white_stained_glass",
	"stained_glass_pane":          "white_stained_glass_pane",
	"stained_hardened_clay":       "white_terracotta",
	"stonebrick":                  "stone_bricks",
	"tallgrass":                   "short_grass",
	"wood":                        "oak_wood",
	"wooden_slab":                 "oak_slab",
	"wool":                        "white_wool",
	"yellow_flower":               "dandelion",
}

// removedBlock 判断某个名字是不是已从新版里删除
func removedBlock(name string) bool {
	if v, ok := renamedBlocks[name]; ok && v == "" {
		return true
	}
	return false
}

// ModernName 把老方块名换成 1.21+ 的叫法。
// 返回值已经带 minecraft: 前缀。查不到映射的原样返回（只保证有前缀）。
func ModernName(name string) string {
	if name == "" {
		return ""
	}
	raw := name
	prefix := ""
	if len(raw) > len("minecraft:") && raw[:len("minecraft:")] == "minecraft:" {
		prefix = raw[:len("minecraft:")]
		raw = raw[len("minecraft:"):]
	}
	state := ""
	for j := 0; j < len(raw); j++ {
		if raw[j] == '[' {
			state = raw[j:]
			raw = raw[:j]
			break
		}
	}
	if v, ok := renamedBlocks[raw]; ok {
		if v == "" {
			return "" // 已删除
		}
		raw = v
	}
	if prefix == "" {
		prefix = "minecraft:"
	}
	return prefix + raw + state
}

// legacyByName 是 renamedBlocks 的反查：新名字 -> 老名字。
// 多个老名映射到同一个新名时保留第一个。
var legacyByName = func() map[string]string {
	m := make(map[string]string, len(renamedBlocks))
	for old, cur := range renamedBlocks {
		if cur == "" {
			continue
		}
		if _, ok := m[cur]; !ok {
			m[cur] = old
		}
	}
	return m
}()

// legacyName 把新名字倒回表里存的老名字。查不到原样返回。
func legacyName(name string) string {
	if v, ok := legacyByName[name]; ok {
		return v
	}
	return name
}
