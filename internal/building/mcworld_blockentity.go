package building

// 网易 .mcworld 的块实体（BlockEntity，带方块实体数据的方块）读取。
//
// 键布局（和本仓库其它地方一致：坐标在前、标签在后）：
//
//	区块X(int32 LE) | 区块Z(int32 LE) | 0x31            共 9 字节
//
// 值布局：**若干个小端 NBT compound 首尾相接**，没有计数前缀、没有长度前缀。
// 每条记录自带宽高：id / x / y / z（x、z 是世界坐标，不是区块内坐标）：
//
//	0x0a 0x00 0x00 ...id="Chest"... x=9 y=-62 z=17 ... 0x00
//	0x0a 0x00 0x00 ...id="Chest"... x=3 y=-62 z=26 ... 0x00
//	...
//
// 这条结论是拿源存档实测出来的（19 个 0x31 键 -> 899 条记录，逐条解完正好吃满整个值，
// 没有剩余字节、没有解码错误）。同一份存档里另外三类 9 字节键（0x2b / 0x2c / 0x36）
// 都不含 NBT，这里不处理。
//
// 注意：子区块（0x2f 键）里**没有**额外层，方块实体不在子区块载荷里，所以旧读取器
// 只解子区块时 NBT 一定是 0 个。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strings"

	nbt "nc/internal/pbnbt"
)

// nemcBlockEntityTag 块实体记录的标签字节
const nemcBlockEntityTag = 0x31

// nemcBlockEntity 一条块实体记录
type nemcBlockEntity struct {
	// X/Y/Z 世界坐标（NBT 里自带的 x/y/z 字段）
	X, Y, Z int
	// ID 方块实体 id（Bedrock 的 id 字段，如 CommandBlock / Chest / Sign）
	ID string
	// Raw 原始小端 NBT compound 字节（含 0x0a 标签头与 0x0000 根名），用于原样写回
	Raw []byte
	// HasItems 记录里带非空 Items 列表
	HasItems bool
}

// nbtSpanReader 按顺序吐出字节，同时记录已经消耗了多少（用来切出每条记录的原始区间）
type nbtSpanReader struct {
	b []byte
	p int
}

func (r *nbtSpanReader) Read(p []byte) (int, error) {
	if r.p >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.p:])
	r.p += n
	return n, nil
}

// decodeNEMCBlockEntities 解一个 0x31 键的值
//
// 返回值里每条记录都带精确的原始字节区间；只要不是「正好吃满整个值」就说明布局假设
// 不成立，直接把错误抛出来（不静默吞掉，否则又会变成「方块能读、NBT 全丢」）。
func decodeNEMCBlockEntities(val []byte) ([]nemcBlockEntity, error) {
	var out []nemcBlockEntity
	sr := &nbtSpanReader{b: val}
	dec := nbt.NewDecoderWithEncoding(sr, nbt.LittleEndian)
	for sr.p < len(val) {
		start := sr.p
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return out, fmt.Errorf("块实体记录偏移 %d/%d: %w", start, len(val), err)
		}
		e := nemcBlockEntity{
			X: asInt(m["x"]),
			Y: asInt(m["y"]),
			Z: asInt(m["z"]),
			ID: nbtString(m["id"]),
		}
		e.Raw = append([]byte(nil), val[start:sr.p]...)
		if items, ok := m["Items"].([]any); ok && len(items) > 0 {
			e.HasItems = true
		}
		out = append(out, e)
	}
	if sr.p != len(val) {
		return out, fmt.Errorf("块实体值没有正好吃完：%d/%d", sr.p, len(val))
	}
	return out, nil
}

// nemcBlockEntityKey 拼一个 0x31 键：区块X(int32 LE) | 区块Z(int32 LE) | 0x31
func nemcBlockEntityKey(cx, cz int) []byte {
	k := make([]byte, 9)
	binary.LittleEndian.PutUint32(k[0:], uint32(int32(cx)))
	binary.LittleEndian.PutUint32(k[4:], uint32(int32(cz)))
	k[8] = nemcBlockEntityTag
	return k
}

// isNEMCBlockEntityKey 判断是不是块实体键（9 字节，末字节 0x31）
func isNEMCBlockEntityKey(k []byte) bool {
	return len(k) == 9 && k[8] == nemcBlockEntityTag
}

// nbtString 取 NBT 里的字符串字段（类型不符就返回空串）
func nbtString(v any) string {
	s, _ := v.(string)
	return s
}

// 方块实体 id -> 方块名（存档里取不到方块名时的兜底）
var nemcEntityBlockName = map[string]string{
	"CommandBlock":   "minecraft:command_block",
	"Chest":          "minecraft:chest",
	"Barrel":         "minecraft:barrel",
	"ShulkerBox":     "minecraft:undyed_shulker_box",
	"Hopper":         "minecraft:hopper",
	"Furnace":        "minecraft:furnace",
	"BlastFurnace":   "minecraft:blast_furnace",
	"Smoker":         "minecraft:smoker",
	"Dropper":        "minecraft:dropper",
	"Dispenser":      "minecraft:dispenser",
	"BrewingStand":   "minecraft:brewing_stand",
	"Crafter":        "minecraft:crafter",
	"Sign":           "minecraft:oak_sign",
	"HangingSign":    "minecraft:oak_hanging_sign",
	"Banner":         "minecraft:white_banner",
	"Comparator":     "minecraft:comparator",
	"Jukebox":        "minecraft:jukebox",
	"Lectern":        "minecraft:lectern",
	"StructureBlock": "minecraft:structure_block",
	"Campfire":       "minecraft:campfire",
	"EndGateway":     "minecraft:end_gateway",
	"MobSpawner":     "minecraft:mob_spawner",
	"Beehive":        "minecraft:beehive",
	"Beacon":         "minecraft:beacon",
	"Skull":          "minecraft:skeleton_skull",
	"FlowerPot":      "minecraft:flower_pot",
	"GlowingObsidian": "minecraft:glowingobsidian",
}

// classifyBlockEntity 粗分类：command_block / container / sign / other
//
// 分类直接决定导入走哪条写路径（见 internal/dial/blocknbt.go）：
//
//	command_block -> CommandBlockUpdate 包（命令、模式、条件、延迟都能带）
//	container     -> replaceitem 逐格写物品（服务端才认）
//	sign          -> 先 setblock air 再重新放，然后 BlockActorData
//	other         -> BlockActorData 直接注入 NBT
//
// 判断顺序：id 优先（存档里 id 最可靠），方块名兜底。
func classifyBlockEntity(id, name string, hasItems bool) string {
	base := name
	if i := strings.Index(base, "["); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimPrefix(base, "minecraft:")

	switch id {
	case "CommandBlock":
		return "command_block"
	case "Sign", "HangingSign":
		return "sign"
	}
	switch base {
	case "command_block", "repeating_command_block", "chain_command_block":
		return "command_block"
	}
	if strings.Contains(base, "sign") {
		return "sign"
	}
	switch id {
	case "Chest", "Barrel", "ShulkerBox", "Hopper", "Furnace", "BlastFurnace",
		"Smoker", "Dropper", "Dispenser", "BrewingStand", "Crafter", "Campfire":
		return "container"
	}
	if hasItems {
		return "container"
	}
	return "other"
}

// blockNameForEntity 取这个块实体所在格的方块名，取不到就用 id 兜底
func blockNameForEntity(id string, nameAt func() string) string {
	if n := nameAt(); n != "" {
		return n
	}
	if n, ok := nemcEntityBlockName[id]; ok {
		return n
	}
	return "minecraft:" + strings.ToLower(id)
}

// 让编译器满意：bytes 在别处也用于 NBT 拼接
var _ = bytes.Equal
