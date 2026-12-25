package building

import (
	"fmt"
	"os"
)

// 老版 MCEdit .schematic 用 (id, data) 两字节描述一个方块。
//
// legacy.go 里手写了 150 条最常用的，但实测 188 个文件里出现了 1012 种组合，
// 缺的那 860 多种会落到 "legacy:<id>:<data>" 占位符上，服务端不认直接报错。
//
// 这一份按 MC 老版本的 data 语义用规则生成，覆盖：
//   - 颜色类（羊毛/玻璃/粘土/混凝土/地毯…）：data 就是 0~15 的颜色序号
//   - 楼梯：data&3 是朝向，data&4 是上半
//   - 台阶：data&7 是材质，data&8 是上半
//   - 原木：data&3 是树种，data&12 是轴向
//   - 告示牌/活板门/门/栅栏门/按钮/火把：data 编码朝向和开关
//
// 更细的变体（石头的 granite/diorite 之类）在 legacy.go 的手写表里。

// legacyColors data 0~15 对应的颜色名
var legacyColors = []string{
	"white", "orange", "magenta", "light_blue",
	"yellow", "lime", "pink", "gray",
	"light_gray", "cyan", "purple", "blue",
	"brown", "green", "red", "black",
}

// colorBlockIds 颜色类方块：id -> 名字模板（%s 填颜色）
var colorBlockIds = map[int]string{
	35:  "%s_wool",
	95:  "%s_stained_glass",
	159: "%s_terracotta",
	160: "%s_stained_glass_pane",
	171: "%s_carpet",
	251: "%s_concrete",
	252: "%s_concrete_powder",
}

// legacyStairs 楼梯：id -> 材质前缀（名字 = <材质>_stairs）
var legacyStairs = map[int]string{
	53:  "oak",
	67:  "stone",
	108: "brick",
	109: "stone_brick",
	114: "nether_brick",
	128: "sandstone",
	134: "spruce",
	135: "birch",
	136: "jungle",
	156: "quartz",
	163: "oak",
	164: "dark_oak",
	180: "red_sandstone",
	203: "purpur",
}

// legacySlabOld id=44 的台阶：data&7 -> 材质
var legacySlabOld = []string{
	"smooth_stone", "sandstone", "oak", "cobblestone",
	"brick", "stone_brick", "nether_brick", "quartz",
}

// legacySlabWood id=126 的木台阶：data&7 -> 材质
var legacySlabWood = []string{
	"oak", "spruce", "birch", "jungle", "acacia", "dark_oak",
}

// legacySlabRed id=182 的红沙岩台阶
var legacySlabRed = []string{
	"red_sandstone", "purpur",
}

// legacyLogOld id=17 的原木：data&3 -> 树种
var legacyLogOld = []string{"oak", "spruce", "birch", "jungle"}

// legacyLogNew id=162 的原木：data&3 -> 树种
var legacyLogNew = []string{"acacia", "dark_oak"}

// legacySignRotation 站立告示牌 data&15 -> ground_sign_direction
// MC 的 0 是南，Bedrock 的 0 是南，可以直接用
func autoLegacyName(id, data int) string {
	// --- 颜色类 ---
	if tmpl, ok := colorBlockIds[id]; ok {
		if data >= 0 && data < len(legacyColors) {
			return "minecraft:" + fmt.Sprintf(tmpl, legacyColors[data])
		}
	}
	// 床：Bedrock 里只有一种 minecraft:bed，颜色靠状态，名字不分色
	if id == 219 || id == 220 {
		return "minecraft:bed"
	}
	// 旗帜：同理，只有 standing_banner / wall_banner
	if id == 176 {
		return "minecraft:standing_banner"
	}
	if id == 177 {
		return "minecraft:wall_banner"
	}
	// 潜影盒：data&15 是颜色
	if id == 218 {
		if data >= 0 && data < len(legacyColors) {
			return "minecraft:" + legacyColors[data] + "_shulker_box"
		}
	}

	// --- 楼梯 ---
	if mat, ok := legacyStairs[id]; ok {
		return "minecraft:" + mat + "_stairs"
	}

	// --- 台阶（双台阶也按同样的材质拆，Bedrock 叫 _double_slab）---
	switch id {
	case 43: // 双石台阶
		if m := data & 7; m < len(legacySlabOld) {
			return "minecraft:" + legacySlabOld[m] + "_double_slab"
		}
	case 125: // 双木台阶
		if m := data & 7; m < len(legacySlabWood) {
			return "minecraft:" + legacySlabWood[m] + "_double_slab"
		}
	case 181: // 双红沙岩台阶
		if m := data & 7; m < len(legacySlabRed) {
			return "minecraft:" + legacySlabRed[m] + "_double_slab"
		}
	case 44: // 石台阶（data&7 材质）
		if m := data & 7; m < len(legacySlabOld) {
			return "minecraft:" + legacySlabOld[m] + "_slab"
		}
	case 126: // 木台阶
		if m := data & 7; m < len(legacySlabWood) {
			return "minecraft:" + legacySlabWood[m] + "_slab"
		}
	case 182: // 红沙岩 / 紫珀
		if m := data & 7; m < len(legacySlabRed) {
			return "minecraft:" + legacySlabRed[m] + "_slab"
		}
	case 205: // 紫珀
		return "minecraft:purpur_slab"
	}

	// --- 原木 ---
	switch id {
	case 17:
		if t := data & 3; t < len(legacyLogOld) {
			return "minecraft:" + legacyLogOld[t] + "_log"
		}
	case 162:
		if t := data & 3; t < len(legacyLogNew) {
			return "minecraft:" + legacyLogNew[t] + "_log"
		}
	}

	// 兜底：按 id 拿基础名字（颜色类/变体类已经在上面处理过）
	if n := legacyIdName(id); n != "" {
		return "minecraft:" + n
	}
	return ""
}

// autoLegacyStates 由 (id, data) 生成 Bedrock 状态。
//
// 只处理 data 里确实编码了状态的那几类；名字已经区分的（颜色类、材质类）返回 nil。
func autoLegacyStates(id, data int) map[string]any {
	// --- 楼梯：data&3 朝向，data&4 上半 ---
	if _, ok := legacyStairs[id]; ok {
		return map[string]any{
			"weirdo_direction": data & 3,
			"upside_down_bit":  data&4 != 0,
		}
	}

	// --- 台阶：data&8 上半 ---
	switch id {
	case 44, 126, 182, 205:
		return map[string]any{"top_slot_bit": data&8 != 0}
	}

	// --- 原木：data&12 轴向 ---
	switch id {
	case 17, 162:
		axis := "y"
		switch data & 12 {
		case 4:
			axis = "x"
		case 8:
			axis = "z"
		}
		return map[string]any{"pillar_axis": axis}
	}

	// --- 站立告示牌：data&15 是朝向 ---
	if id == 63 {
		return map[string]any{"ground_sign_direction": data & 15}
	}
	// 墙上的告示牌：data 是朝向（2/3/4/5）
	if id == 68 {
		return map[string]any{"facing_direction": wallTorchDirection(data)}
	}

	// --- 活板门：data&3 方向，data&4 打开，data&8 上半 ---
	if id == 96 {
		return map[string]any{
			"direction":       data & 3,
			"open_bit":        data&4 != 0,
			"upside_down_bit": data&8 != 0,
		}
	}

	// --- 门：data&3 方向，data&4 打开 ---
	if id == 64 || id == 71 || id == 193 || id == 194 || id == 195 || id == 196 || id == 197 {
		return map[string]any{
			"direction": data & 3,
			"open_bit":  data&4 != 0,
		}
	}

	// --- 栅栏门：data&3 方向，data&4 打开 ---
	if id == 107 || id == 183 || id == 184 || id == 185 || id == 186 || id == 187 {
		return map[string]any{
			"direction": data & 3,
			"open_bit":  data&4 != 0,
		}
	}

	// --- 按钮：data&7 朝向，data&8 按下 ---
	if id == 77 || id == 143 {
		return map[string]any{
			"facing_direction":   data & 7,
			"button_pressed_bit": data&8 != 0,
		}
	}

	// --- 拉杆：data&7 朝向，data&8 通电 ---
	if id == 69 {
		directions := []string{
			"down_east_west", "east", "west", "south",
			"north", "up_north_south", "up_east_west", "down_north_south",
		}
		return map[string]any{
			"lever_direction": directions[data&7],
			"open_bit":        data&8 != 0,
		}
	}

	// --- 火把：data 1~5 是朝向（1 东 2 西 3 南 4 北 5 上）---
	if id == 50 {
		if data >= 5 {
			return nil // 立在地上，Bedrock 的 torch 默认就是
		}
		return map[string]any{"torch_facing_direction": torchFacing(data)}
	}

	// --- 红石火把 ---
	if id == 75 || id == 76 {
		if data >= 5 {
			return nil
		}
		return map[string]any{"torch_facing_direction": torchFacing(data)}
	}

	// --- 漏斗/箱子/熔炉/发射器/投掷器：data 是朝向 ---
	switch id {
	case 23, 54, 61, 62, 154, 158:
		return map[string]any{"facing_direction": data & 7}
	}

	// --- 南瓜/西瓜的朝向 ---
	if id == 86 || id == 91 {
		return map[string]any{"direction": data & 3}
	}

	return nil
}

// wallTorchDirection 墙上火把的 data（1~5）转 Bedrock 的 facing_direction
//
// MC 老版：1=东 2=西 3=南 4=北 5=上
// Bedrock facing_direction：0=下 1=上 2=北 3=南 4=西 5=东
func wallTorchDirection(data int) int {
	switch data {
	case 1:
		return 5 // 东
	case 2:
		return 4 // 西
	case 3:
		return 3 // 南
	case 4:
		return 2 // 北
	case 5:
		return 1 // 上
	}
	return data
}

// torchFacing 火把朝向外侧的字符串形式
func torchFacing(data int) string {
	switch data {
	case 1:
		return "east"
	case 2:
		return "west"
	case 3:
		return "south"
	case 4:
		return "north"
	}
	return "top"
}

// legacyBlockFull 把 (id, data) 换成「方块名 + Bedrock 状态」的完整串。
//
// 名字由 LegacyName 给（手写表 + 规则表），状态由 LegacyStates 给，
// 最后统一过一遍 ModernBlock 做 1.21 的改名和状态名转换。
func legacyBlockFull(id, data int) string {
	name := LegacyName(id, data)
	if name == "" {
		return name
	}
	if IsLegacyPlaceholder(name) {
		// 查不到映射的 id:data。主要是 PE/网易的扩展 id（1785、258 这类），
		// 公开资料里没有对应方块名。
		//
		// 默认当空气跳过：占位符发到服务端会直接报错，整条命令链断掉，
		// 结果是一块都放不上。丢几个不认识的方块，总比整栋建筑导不进去好。
		// 想保留占位符方便排查时设 NC_LEGACY_KEEP=1。
		if os.Getenv("NC_LEGACY_KEEP") != "" {
			return name
		}
		return ""
	}
	states := LegacyStates(id, data)
	return modernizeLegacy(name, states)
}

// LegacyBlockFullForTest 给校验工具用：导出 (id,data) 的完整方块串。
func LegacyBlockFullForTest(id, data int) string {
	return legacyBlockFull(id, data)
}
