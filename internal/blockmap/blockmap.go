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
		mapping = &m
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
	mc, ok := nameIdx[n]
	if !ok {
		return 0, false
	}
	if int(mc) >= len(mapping.MCRidToNEMCRid) {
		return 0, false
	}
	nemc := mapping.MCRidToNEMCRid[mc]
	if nemc == 0 && mapping.NEMCAirRID != 0 {
		// 0 也算合法值，但大多数情况下 0 表示"没映射"
		return nemc, true
	}
	return nemc, true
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
