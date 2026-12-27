// Package blockmap 提供「方块名 -> NEMC 运行时 ID」的查询。
//
// 为什么需要：网易的交互包里要带被点击方块的 NEMC 运行时 ID（BlockRuntimeID），
// 填 0 服务端会认为方块不匹配，交互直接丢弃 -- 这就是铁砧/箱子一直打不开的原因。
//
// 映射表来自 PhoenixBuilder 的 blockmapping_nemc_2_5_15_mc_1_19.gob.brotli：
// brotli 压缩的 gob，结构体 MappingIn 见下。
package blockmap

import (
	"bytes"
	"embed"
	"encoding/gob"
	"fmt"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

//go:embed data/mapping.gob.brotli
var mappingFS embed.FS

// GeneralBlock 对应 PB 的 GeneralBlock
type GeneralBlock struct {
	Name       string
	Properties map[string]any
	Version    int32
}

// MappingIn 对应 PB 的 MappingIn
type MappingIn struct {
	RIDToMCBlock       []*GeneralBlock
	NEMCRidToMCRid     []uint32
	MCRidToNEMCRid     []uint32
	NEMCRidToVal       []uint8
	NEMCToName         []string
	JavaToRid          map[string]uint32
	AirRID, NEMCAirRID uint32
}

// invalidNEMC MCRidToNEMCRid 里「没有对应 NEMC id」的哨兵值。
//
// 不能用 0：新表的 NEMC id 0 是 blue_candle，是合法方块。
const invalidNEMC uint32 = 0xFFFFFFFF

var (
	once    sync.Once
	mapping *MappingIn
	loadErr error
	nameIdx map[string]uint32 // 方块名（去命名空间）-> MC runtime id
)

// load 解出映射表
func load() {
	once.Do(func() {
		raw, err := mappingFS.ReadFile("data/mapping.gob.brotli")
		if err != nil {
			loadErr = err
			return
		}
		r := brotli.NewReader(bytes.NewReader(raw))
		var m MappingIn
		if err := gob.NewDecoder(r).Decode(&m); err != nil {
			loadErr = fmt.Errorf("gob 解码失败: %w", err)
			return
		}
		restoreBooleanTypes(&m)
		mapping = &m
		// 修补 MCRidToNEMCRid：生成表时未映射的位置留的是 0，
		// 但 0 是蓝蜡烛（blue_candle）的合法 NEMC id，会混淆。
		// 这里按 NEMCRidToMCRid 反向扫一遍，把没被任何 NEMC id 引用的
		// 位置改成 invalidNEMC 哨兵。
		used := make([]bool, len(m.MCRidToNEMCRid))
		for i := range m.NEMCRidToMCRid {
			if i < len(m.NEMCRidToVal) && m.NEMCRidToVal[i] == 1 {
				mc := m.NEMCRidToMCRid[i]
				if int(mc) < len(used) {
					used[mc] = true
				}
			}
		}
		for i := range m.MCRidToNEMCRid {
			if !used[i] {
				m.MCRidToNEMCRid[i] = invalidNEMC
			}
		}

		nameIdx = make(map[string]uint32, len(m.RIDToMCBlock))
		for i, b := range m.RIDToMCBlock {
			if b == nil {
				continue
			}
			n := strings.TrimPrefix(b.Name, "minecraft:")
			if _, ok := nameIdx[n]; !ok {
				nameIdx[n] = uint32(i)
			}
		}
	})
}

// NEMCRuntimeID 查方块名的 NEMC 运行时 ID（交互包里的 BlockRuntimeID 用它）
func NEMCRuntimeID(name string) (uint32, bool) {
	load()
	if loadErr != nil || mapping == nil {
		return 0, false
	}
	n := strings.TrimPrefix(strings.TrimSpace(name), "minecraft:")
	// 去掉状态串
	if i := strings.Index(n, " "); i >= 0 {
		n = n[:i]
	}
	if i := strings.Index(n, "["); i >= 0 {
		n = n[:i]
	}
	// 表里存的是 1.21.130 的名字，先用原名查；查不到再试倒回旧名
	// （旧调用方可能还传 1.19 的叫法，比如 planks / wool）
	mc, ok := nameIdx[n]
	if !ok {
		if legacy := legacyName(n); legacy != "" && legacy != n {
			mc, ok = nameIdx[legacy]
		}
	}
	if !ok {
		return 0, false
	}
	if int(mc) >= len(mapping.MCRidToNEMCRid) {
		return 0, false
	}
	nemc := mapping.MCRidToNEMCRid[mc]
	// 0 不能当成有效值：新表的 NEMC id 0 是 blue_candle，
	// 而 MCRidToNEMCRid 里没映射的位置也填 0 —— 两者会混。
	// 用 invalidNEMC 哨兵区分。
	if nemc == invalidNEMC {
		return 0, false
	}
	return nemc, true
}

// NameByNEMCRuntimeID 由 NEMC 运行时 ID 反查方块名。
//
// BDX 的运行时池指令（UseRuntimeIDPool + PlaceRuntimeBlock）里存的就是
// 这种 ID，要把它翻回方块名才能发 setblock。
func NameByNEMCRuntimeID(id uint32) (string, bool) {
	load()
	if loadErr != nil || mapping == nil {
		return "", false
	}
	if int(id) >= len(mapping.NEMCToName) {
		return "", false
	}
	n := mapping.NEMCToName[id]
	if n == "" {
		return "", false
	}
	if !strings.HasPrefix(n, "minecraft:") {
		n = "minecraft:" + n
	}
	// 表里记的是 1.19 的叫法，服务器是 1.21.130，出表前换成新名字
	return ModernName(n), true
}

// LegacyNameByNEMCRuntimeID 和 NameByNEMCRuntimeID 一样，但不做改名转换。
// 用于对比「表里原本是什么」和「现在该叫什么」。
func LegacyNameByNEMCRuntimeID(id uint32) (string, bool) {
	load()
	if loadErr != nil || mapping == nil {
		return "", false
	}
	if int(id) >= len(mapping.NEMCToName) {
		return "", false
	}
	n := mapping.NEMCToName[id]
	if n == "" {
		return "", false
	}
	if !strings.HasPrefix(n, "minecraft:") {
		n = "minecraft:" + n
	}
	return n, true
}

// BlockByNEMCRuntimeID 由 NEMC 运行时 ID 拿到「方块名 + 完整状态」。
//
// 为什么需要：BDX 的 PlaceRuntimeBlock / placeBlockWithRuntimeId 只给一个
// runtimeId，状态全编码在这个 ID 里。以前只反查出方块名，状态就丢了 ——
// 结果是楼梯朝向、台阶上下、原木方向全是默认值。
//
// 链条是：NEMC runtimeId -> MC runtimeId -> RIDToMCBlock 里的 GeneralBlock，
// 而 GeneralBlock 自带 Properties（完整的状态 map）。
//
// 返回的 map 是副本，调用方随便改。
func BlockByNEMCRuntimeID(id uint32) (string, map[string]any, bool) {
	load()
	if loadErr != nil || mapping == nil {
		return "", nil, false
	}
	if int(id) >= len(mapping.NEMCRidToMCRid) {
		return "", nil, false
	}
	mc := mapping.NEMCRidToMCRid[id]
	if int(mc) >= len(mapping.RIDToMCBlock) {
		return "", nil, false
	}
	b := mapping.RIDToMCBlock[mc]
	if b == nil || b.Name == "" {
		return "", nil, false
	}
	props := make(map[string]any, len(b.Properties))
	for k, v := range b.Properties {
		props[k] = v
	}
	if !strings.HasPrefix(b.Name, "minecraft:") {
		b.Name = "minecraft:" + b.Name
	}
	return b.Name, props, true
}

// Count 表里有多少个方块（调试用）
func Count() int {
	load()
	if mapping == nil {
		return 0
	}
	return len(mapping.RIDToMCBlock)
}

// Err 返回加载错误（调试用）
func Err() error {
	load()
	return loadErr
}

// NEMCRuntimeIDWithStates 按方块名 + 状态查 NEMC 运行时 ID。
//
// 运行时 ID 是**按状态**区分的（wall_sign 的 facing_direction=4 和 =2 是不同 ID），
// 只按名字查会拿到默认状态的那一个，服务端校验不上。
func NEMCRuntimeIDWithStates(name string, states map[string]any) (uint32, bool) {
	load()
	if loadErr != nil || mapping == nil {
		return 0, false
	}
	n := strings.TrimPrefix(strings.TrimSpace(name), "minecraft:")
	if i := strings.Index(n, " "); i >= 0 {
		n = n[:i]
	}
	if i := strings.Index(n, "["); i >= 0 {
		n = n[:i]
	}
	for i, b := range mapping.RIDToMCBlock {
		if b == nil {
			continue
		}
		if strings.TrimPrefix(b.Name, "minecraft:") != n {
			continue
		}
		if !stateMatch(b.Properties, states) {
			continue
		}
		if i >= len(mapping.MCRidToNEMCRid) {
			continue
		}
		return mapping.MCRidToNEMCRid[i], true
	}
	return 0, false
}

// stateMatch 判断方块属性是否包含所有期望状态（值统一按字符串比较）
func stateMatch(props map[string]any, want map[string]any) bool {
	if len(want) == 0 {
		return true
	}
	for k, v := range want {
		got, ok := props[k]
		if !ok {
			return false
		}
		if fmt.Sprintf("%v", normalize(got)) != fmt.Sprintf("%v", normalize(v)) {
			return false
		}
	}
	return true
}

// normalize 把布尔/数字统一成可比较的形式
func normalize(v any) any {
	switch t := v.(type) {
	case bool:
		if t {
			return "1"
		}
		return "0"
	case uint8:
		return fmt.Sprintf("%d", t)
	case int8:
		return fmt.Sprintf("%d", t)
	case int32:
		return fmt.Sprintf("%d", t)
	}
	return v
}
