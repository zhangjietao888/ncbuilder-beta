package building

// Java 版方块状态 -> Bedrock 版方块状态 的映射。
//
// 为什么需要：Sponge schematic / .schem 的调色板来自 Java 版，状态名和取值都是 Java 的，
// 比如
//
//	minecraft:lever[face=wall,facing=east,powered=true]      <- Java
//	minecraft:lever["lever_direction"=1,"open_bit"=true]     <- Bedrock
//
// 直接把这些状态发给 Bedrock 服务端，服务端看不懂就退回默认状态 --
// 表现就是「拉杆方向一直是错的」。
//
// 这里只映射已经确认过的方块，其它方块原样返回（不改动，避免猜错）。

import (
	"sort"
	"strconv"
	"strings"
)

// javaStateToBedrock 把 Java 状态串换成 Bedrock 状态串。
//
// 输入形如 `[face=wall,facing=east,powered=true]`，返回 `["lever_direction"=1,"open_bit"=true]`。
// 不认识则返回原串和 false。
func javaStateToBedrock(name, states string) (string, bool) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "minecraft:")
	kv := parseJavaStates(states)
	if len(kv) == 0 {
		return states, false
	}
	switch name {
	case "lever":
		// Bedrock 的 lever_direction：
		//   0 down_east_west   1 east   2 west   3 south
		//   4 north            5 up_north_south   6 up_east_west   7 down_north_south
		face := kv["face"]
		facing := kv["facing"]
		dir := ""
		switch face {
		case "wall":
			switch facing {
			case "east":
				dir = "east"
			case "west":
				dir = "west"
			case "south":
				dir = "south"
			case "north":
				dir = "north"
			}
		case "floor":
			switch facing {
			case "north", "south":
				dir = "up_north_south"
			case "east", "west":
				dir = "up_east_west"
			}
		case "ceiling":
			switch facing {
			case "north", "south":
				dir = "down_north_south"
			case "east", "west":
				dir = "down_east_west"
			}
		}
		if dir == "" {
			return states, false
		}
		out := []string{`"lever_direction"="` + dir + `"`}
		if p, ok := kv["powered"]; ok {
			out = append(out, `"open_bit"=`+p)
		}
		return "[" + strings.Join(out, ",") + "]", true

	case "torch", "redstone_torch", "soul_torch":
		// Java 用 facing=up/north/south/east/west，Bedrock 用 torch_facing_direction
		facing := kv["facing"]
		m := map[string]string{
			"up": "top", "north": "north", "south": "south", "east": "east", "west": "west",
		}
		if v, ok := m[facing]; ok {
			return `["torch_facing_direction"="` + v + `"]`, true
		}
		return states, false

	case "wall_torch", "redstone_wall_torch", "soul_wall_torch":
		if facing, ok := kv["facing"]; ok {
			return `["torch_facing_direction"="` + facing + `"]`, true
		}
		return states, false

	case "anvil":
		// Bedrock 1.20.30 起铁砧的旧状态 direction（0..3）改名为
		// minecraft:cardinal_direction（字符串）：
		//   0=south 1=west 2=north 3=east
		// 旧写法 ["direction"=1] 会被服务端判为非法状态，setblock 直接
		// executeResult=false，整批 24 个铁砧都放不下去（2026-12-18 实测）。
		m := map[string]string{"0": "south", "1": "west", "2": "north", "3": "east"}
		if d, ok := kv["direction"]; ok {
			if dir, ok := m[d]; ok {
				// 命令里状态名同样不能带 minecraft: 前缀（fill/setblock/give
				// 三个命令都不接受），用裸名 cardinal_direction。
				return `["cardinal_direction"="` + dir + `"]`, true
			}
		}
		return states, false
	}
	return states, false
}

// parseJavaStates 把 `[a=b,c=d]` 拆成 map；也兼容 Bedrock 的 `["a"="b"]`（返回空表示不认识）
func parseJavaStates(s string) map[string]string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	s = strings.TrimSpace(s[1 : len(s)-1])
	if s == "" {
		return nil
	}
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return nil // 不是 Java 的 a=b 形式（多半已经是 Bedrock 的）
		}
		k := strings.Trim(strings.TrimSpace(kv[0]), `"`)
		v := strings.Trim(strings.TrimSpace(kv[1]), `"`)
		out[k] = v
	}
	return out
}

// splitNameStates 把 `minecraft:lever[a=b]` 拆成 (名字, 状态串)
func splitNameStates(n string) (string, string) {
	if i := strings.Index(n, "["); i >= 0 {
		return n[:i], n[i:]
	}
	return n, ""
}

// SortedStateKeys 调试用：按字典序输出状态键
func SortedStateKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsAttached 判断方块是否为「依附型」--必须有支撑方块才能存在，
// 否则放下去立刻变成掉落物。
//
// 这类方块必须等支撑方块铺好之后再放，所以导入要分两趟：
// 第一趟铺普通方块，第二趟补这些方块。
func IsAttached(name string) bool {
	base := name
	if i := strings.Index(base, " "); i >= 0 {
		base = base[:i]
	}
	if i := strings.Index(base, "["); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(base)), "minecraft:")

	// 完全匹配
	switch base {
	case "lever", "tripwire_hook", "tripwire", "flower_pot", "sugar_cane", "rail",
		"golden_rail", "detector_rail", "activator_rail", "vine", "ladder",
		"torch", "unlit_redstone_torch", "redstone_torch", "soul_torch",
		"web", "snow_layer", "dead_bush", "nether_wart", "cocoa",
		"repeater", "comparator", "powered_repeater", "powered_comparator",
		"wooden_door", "iron_door", "birch_door", "acacia_door", "jungle_door",
		"spruce_door", "darkoak_door", "crimson_door", "warped_door",
		"carpet", "moss_carpet", "pale_moss_carpet", "bed",
		// Bedrock 地面植物/作物在支撑方块尚未存在时会立即弹出为掉落物。
		"dandelion", "poppy", "blue_orchid", "allium", "azure_bluet", "oxeye_daisy",
		"cornflower", "lily_of_the_valley", "wither_rose", "torchflower", "pitcher_plant",
		"closed_eyeblossom", "open_eyeblossom", "sunflower", "lilac", "rose_bush", "peony",
		"short_grass", "tall_grass", "fern", "large_fern", "pink_petals", "brown_mushroom",
		"red_mushroom", "wheat", "carrots", "potatoes", "beetroots", "melon_stem",
		"pumpkin_stem", "sweet_berry_bush", "bamboo_sapling", "mangrove_propagule",
		"crimson_roots", "warped_roots", "crimson_fungus", "warped_fungus":
		return true
	}
	// 重力方块：底下还没铺好支撑就会立刻掉下去（或被之后铺的支撑方块覆盖掉）。
	// 2026-12-18 实测：地铁指令区.bdx 的 24 个铁砧全部缺失——工人们并发生成
	// 各组命令，铁砧组（y=2）可能先于 y=1 的 light_blue_concrete 组执行，
	// 掉落后再被混凝土填掉。必须和依附型方块一样放到第二趟。
	switch base {
	case "anvil", "chipped_anvil", "damaged_anvil", "deprecated_anvil",
		"sand", "red_sand", "gravel", "dragon_egg", "suspicious_sand", "suspicious_gravel":
		return true
	}
	// 后缀匹配
	for _, suf := range []string{
		"_sign", "_button", "_torch", "_banner", "_door", "_carpet",
		"_pressure_plate", "_trapdoor", "_wall_sign", "_hanging_sign",
		"_concrete_powder", "_sapling", "_tulip", "_mushroom", "_fungus", "_roots",
		"_flower", "_petals", "_crop", "_stem", "_bed", "_vines"} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	if strings.Contains(base, "wall_banner") || strings.Contains(base, "standing_banner") {
		return true
	}
	return false
}

// NeedsAttachedSupport marks the second half of a multi-block placement.
// Those groups must run only after the supporting half (door lower, bed foot,
// tall plant lower) has been sent and processed.
func NeedsAttachedSupport(name string) bool {
	n := strings.ToLower(name)
	if strings.Contains(n, `"upper_block_bit"=true`) {
		return true
	}
	if (strings.Contains(n, "bed[") || strings.Contains(n, "bed [")) && strings.Contains(n, `"head_piece_bit"=true`) {
		return true
	}
	return false
}

// leverDirectionNumber 把 Bedrock 的 lever_direction 名字换成数字
// （命令里只认 0-7，NBT 里存的是名字）
func leverDirectionNumber(v string) (int, bool) {
	v = strings.Trim(strings.TrimSpace(v), `"`)
	switch v {
	case "down_east_west":
		return 0, true
	case "east":
		return 1, true
	case "west":
		return 2, true
	case "south":
		return 3, true
	case "north":
		return 4, true
	case "up_north_south":
		return 5, true
	case "up_east_west":
		return 6, true
	case "down_north_south":
		return 7, true
	}
	// 已经是数字就原样保留
	if n, err := strconv.Atoi(v); err == nil {
		return n, true
	}
	return 0, false
}
