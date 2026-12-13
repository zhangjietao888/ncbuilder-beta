package building

// 老版数字方块 ID -> Bedrock 方块名。
//
// .schematic 存的是 (id, data) 两字节，命令里要的是名字（"minecraft:stone"）。
// 完整映射表有 1000+ 项，这里只内置最常用的一批，够跑通流程和小规模测试。
// 需要完整表时用 LoadMapping 从 JSON 覆盖：
//
//	{"1:0": "minecraft:stone", "17:0": "minecraft:oak_log"}
//
// 没命中的会返回 "legacy:<id>:<data>" -- 这个名字服务端不认，会直接报错，
// 所以看到 legacy: 前缀就说明映射表缺项，而不是别的 bug。

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
)

// legacyTable 内置映射，键是 "id:data"
var legacyTable = map[string]string{
	"1:0":    "minecraft:stone",
	"1:1":    "minecraft:granite",
	"1:2":    "minecraft:polished_granite",
	"1:3":    "minecraft:diorite",
	"1:4":    "minecraft:polished_diorite",
	"1:5":    "minecraft:andesite",
	"1:6":    "minecraft:polished_andesite",
	"2:0":    "minecraft:grass_block",
	"3:0":    "minecraft:dirt",
	"3:1":    "minecraft:coarse_dirt",
	"3:2":    "minecraft:podzol",
	"4:0":    "minecraft:cobblestone",
	"5:0":    "minecraft:oak_planks",
	"5:1":    "minecraft:spruce_planks",
	"5:2":    "minecraft:birch_planks",
	"6:0":    "minecraft:oak_sapling",
	"7:0":    "minecraft:bedrock",
	"8:0":    "minecraft:water",
	"9:0":    "minecraft:water",
	"12:0":   "minecraft:sand",
	"12:1":   "minecraft:red_sand",
	"13:0":   "minecraft:gravel",
	"14:0":   "minecraft:gold_ore",
	"15:0":   "minecraft:iron_ore",
	"16:0":   "minecraft:coal_ore",
	"17:0":   "minecraft:oak_log",
	"17:1":   "minecraft:spruce_log",
	"17:2":   "minecraft:birch_log",
	"17:3":   "minecraft:jungle_log",
	"18:0":   "minecraft:oak_leaves",
	"20:0":   "minecraft:glass",
	"24:0":   "minecraft:sandstone",
	"35:0":   "minecraft:white_wool",
	"35:1":   "minecraft:orange_wool",
	"35:2":   "minecraft:magenta_wool",
	"35:3":   "minecraft:light_blue_wool",
	"35:4":   "minecraft:yellow_wool",
	"35:5":   "minecraft:lime_wool",
	"35:6":   "minecraft:pink_wool",
	"35:7":   "minecraft:gray_wool",
	"35:8":   "minecraft:light_gray_wool",
	"35:9":   "minecraft:cyan_wool",
	"35:10":  "minecraft:purple_wool",
	"35:11":  "minecraft:blue_wool",
	"35:12":  "minecraft:brown_wool",
	"35:13":  "minecraft:green_wool",
	"35:14":  "minecraft:red_wool",
	"35:15":  "minecraft:black_wool",
	"41:0":   "minecraft:gold_block",
	"42:0":   "minecraft:iron_block",
	"43:0":   "minecraft:smooth_stone",
	"44:0":   "minecraft:smooth_stone_slab",
	"45:0":   "minecraft:brick_block",
	"46:0":   "minecraft:tnt",
	"47:0":   "minecraft:bookshelf",
	"48:0":   "minecraft:mossy_cobblestone",
	"49:0":   "minecraft:obsidian",
	"50:0":   "minecraft:torch",
	"53:0":   "minecraft:oak_stairs",
	"54:0":   "minecraft:chest",
	"57:0":   "minecraft:diamond_block",
	"58:0":   "minecraft:crafting_table",
	"61:0":   "minecraft:furnace",
	"65:0":   "minecraft:ladder",
	"67:0":   "minecraft:stone_stairs",
	"73:0":   "minecraft:redstone_ore",
	"79:0":   "minecraft:ice",
	"80:0":   "minecraft:snow",
	"82:0":   "minecraft:clay",
	"87:0":   "minecraft:netherrack",
	"88:0":   "minecraft:soul_sand",
	"89:0":   "minecraft:glowstone",
	"95:0":   "minecraft:white_stained_glass",
	"98:0":   "minecraft:stone_bricks",
	"98:1":   "minecraft:mossy_stone_bricks",
	"98:2":   "minecraft:cracked_stone_bricks",
	"98:3":   "minecraft:chiseled_stone_bricks",
	"121:0":  "minecraft:end_stone",
	"133:0":  "minecraft:emerald_block",
	"152:0":  "minecraft:redstone_block",
	"155:0":  "minecraft:quartz_block",
	"159:0":  "minecraft:white_terracotta",
	"168:0":  "minecraft:prismarine",
	"169:0":  "minecraft:sea_lantern",
	"172:0":  "minecraft:hardened_clay",
	"179:0":  "minecraft:red_sandstone",
	"251:0":  "minecraft:white_concrete",
	"251:14": "minecraft:red_concrete",
	"251:15": "minecraft:black_concrete",
	// ---- 补：常见但之前缺项的（导入 幻想！东方乌托邦 时实测报 legacy 的三个）----
	"166:0": "minecraft:barrier",
	"31:1":  "minecraft:short_grass",
	"31:2":  "minecraft:fern",
	"175:0": "minecraft:sunflower",
	"175:1": "minecraft:lilac",
	"175:2": "minecraft:tall_grass",
	"175:3": "minecraft:large_fern",
	"175:4": "minecraft:rose_bush",
	"175:5": "minecraft:peony",
	// ---- 顺带补齐的常用项 ----
	"6:1":    "minecraft:spruce_sapling",
	"6:2":    "minecraft:birch_sapling",
	"6:3":    "minecraft:jungle_sapling",
	"6:4":    "minecraft:acacia_sapling",
	"6:5":    "minecraft:dark_oak_sapling",
	"30:0":   "minecraft:web",
	"37:0":   "minecraft:dandelion",
	"38:0":   "minecraft:poppy",
	"38:1":   "minecraft:blue_orchid",
	"38:2":   "minecraft:allium",
	"38:3":   "minecraft:azure_bluet",
	"38:4":   "minecraft:red_tulip",
	"38:5":   "minecraft:orange_tulip",
	"38:6":   "minecraft:white_tulip",
	"38:7":   "minecraft:pink_tulip",
	"38:8":   "minecraft:oxeye_daisy",
	"39:0":   "minecraft:brown_mushroom",
	"40:0":   "minecraft:red_mushroom",
	"81:0":   "minecraft:cactus",
	"83:0":   "minecraft:reeds",
	"86:0":   "minecraft:carved_pumpkin",
	"91:0":   "minecraft:lit_pumpkin",
	"103:0":  "minecraft:melon_block",
	"104:0":  "minecraft:pumpkin_stem",
	"105:0":  "minecraft:melon_stem",
	"110:0":  "minecraft:mycelium",
	"111:0":  "minecraft:lily_of_the_valley",
	"115:0":  "minecraft:nether_wart",
	"141:0":  "minecraft:carrots",
	"142:0":  "minecraft:potatoes",
	"144:0":  "minecraft:skeleton_skull",
	"145:0":  "minecraft:anvil",
	"165:0":  "minecraft:slime",
	"167:0":  "minecraft:iron_trapdoor",
	"170:0":  "minecraft:hay_block",
	"171:0":  "minecraft:white_carpet",
	"173:0":  "minecraft:coal_block",
	"174:0":  "minecraft:packed_ice",
	"175:6":  "minecraft:tall_grass",
	"175:7":  "minecraft:tall_grass",
	"175:8":  "minecraft:tall_grass",
	"175:9":  "minecraft:tall_grass",
	"175:10": "minecraft:tall_grass",
	"175:11": "minecraft:tall_grass",
	"188:0":  "minecraft:spruce_fence",
	"189:0":  "minecraft:birch_fence",
	"190:0":  "minecraft:jungle_fence",
	"191:0":  "minecraft:dark_oak_fence",
	"192:0":  "minecraft:acacia_fence",
	"198:0":  "minecraft:end_rod",
	"199:0":  "minecraft:chorus_plant",
	"200:0":  "minecraft:chorus_flower",
}

var (
	mapMu   sync.RWMutex
	mapPath string
)

// LoadMapping 从 JSON 覆盖/补充映射表（键 "id:data"）
func LoadMapping(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var extra map[string]string
	if err := json.Unmarshal(b, &extra); err != nil {
		return fmt.Errorf("映射表不是合法 JSON: %w", err)
	}
	mapMu.Lock()
	defer mapMu.Unlock()
	for k, v := range extra {
		legacyTable[k] = v
	}
	mapPath = path
	return nil
}

// MappingPath 返回已加载的映射表路径（没加载过为空）
func MappingPath() string {
	mapMu.RLock()
	defer mapMu.RUnlock()
	return mapPath
}

// LegacyName 把 (id, data) 换成方块名；没命中返回 legacy:id:data 以便发现缺项
func LegacyName(id, data int) string {
	mapMu.RLock()
	defer mapMu.RUnlock()
	key := fmt.Sprintf("%d:%d", id, data)
	if n, ok := legacyTable[key]; ok {
		return n
	}
	// 手写表没命中，走规则表（颜色/楼梯/台阶/原木/告示牌那一批）
	if n := autoLegacyName(id, data); n != "" {
		return n
	}
	// data 不重要时退回 data=0（例如 stone 的各种 data 都算 stone 的情况很少，
	// 但总比直接报错强）
	if n, ok := legacyTable[fmt.Sprintf("%d:0", id)]; ok {
		return n
	}
	return fmt.Sprintf("legacy:%d:%d", id, data)
}

// IsLegacyPlaceholder 判断名字是不是未映射的占位符
func IsLegacyPlaceholder(name string) bool {
	return len(name) > 7 && name[:7] == "legacy:"
}

// LegacyStates 由 (id, data) 生成 Bedrock 状态。
//
// 名字只解决「是什么方块」，朝向/开关这些还得靠状态。
// 名字已经把信息区分掉的（羊毛的颜色、石头的变体）返回 nil。
func LegacyStates(id, data int) map[string]any {
	return autoLegacyStates(id, data)
}
