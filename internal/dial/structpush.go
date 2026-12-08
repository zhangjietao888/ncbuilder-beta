// 用「结构模板」通道把带 NBT 的方块推给服务端（不依赖任何点击交互）。
//
// 原理（来自 Fatalder 的实现）：
//  1. .mcstructure 本质是一份 NBT：structure.palette.default.block_palette 存方块调色板，
//     structure.palette.default.block_position_data[索引].block_entity_data 存方块实体 NBT；
//  2. 客户端用 StructureTemplateDataRequest(RequestType=ImportFromSave) 声明要导入一个结构，
//     然后把 StructureTemplateDataResponse（含上面那份 NBT）发给服务端；
//  3. 服务端存下来之后，/structure load 就能把它连同方块实体数据一起摆进世界。
//
// 这条路绕开了「点击 -> OpenSign -> BlockActorData」和「ItemStackRequest 容器写入」，
// 是唯一能把告示牌文字、改名、附魔这些 NBT 原样搬进去的方式。
package dial

import (
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// StructBlock 结构里的一个方块
type StructBlock struct {
	Name   string         // 带 minecraft: 前缀
	States map[string]any // 方块状态
	NBT    map[string]any // 方块实体 NBT（可为 nil）
}

// StructTemplate 一份待推送的结构
type StructTemplate struct {
	Size   [3]int32
	Blocks map[[3]int32]StructBlock // 相对坐标 -> 方块
}

// BuildStructureNBT 把 StructTemplate 编成 .mcstructure 的 NBT 表示
func BuildStructureNBT(t StructTemplate) map[string]any {
	// 调色板：把 (name+states) 去重成索引
	type key struct{ name, states string }
	index := map[key]int32{}
	var palette []any
	var posData = map[string]any{}

	// 方块索引矩阵：block_indices[0] 是方块层
	total := int(t.Size[0]) * int(t.Size[1]) * int(t.Size[2])
	layer := make([]any, total)
	for i := range layer {
		layer[i] = int32(-1) // -1 = 空气
	}

	for pos, b := range t.Blocks {
		// .mcstructure 的索引顺序：x + z*sizeX + y*sizeX*sizeZ
		idx := int(pos[0]) + int(pos[2])*int(t.Size[0]) + int(pos[1])*int(t.Size[0])*int(t.Size[2])
		if idx < 0 || idx >= total {
			continue
		}
		states := map[string]any{}
		for k, v := range b.States {
			states[k] = v
		}
		k := key{b.Name, fmt.Sprint(states)}
		pi, ok := index[k]
		if !ok {
			pi = int32(len(palette))
			index[k] = pi
			entry := map[string]any{"name": b.Name}
			if len(states) > 0 {
				entry["states"] = states
			}
			entry["version"] = int32(18150400)
			palette = append(palette, entry)
		}
		layer[idx] = pi
		if b.NBT != nil {
			posData[fmt.Sprint(idx)] = map[string]any{"block_entity_data": b.NBT}
		}
	}

	def := map[string]any{
		"block_palette":       palette,
		"block_position_data": posData,
	}
	// 第二层必须是同样长度、全 -1 的列表（空气层）。
	// 之前写成空列表，服务端会认为结构非法，/structure load 直接报「结构不存在」。
	layer2 := make([]any, total)
	for i := range layer2 {
		layer2[i] = int32(-1)
	}

	return map[string]any{
		"format_version": int32(1),
		"structure": map[string]any{
			"block_indices":          []any{layer, layer2},
			"entities":               []any{},
			"palette":                map[string]any{"default": def},
			"size":                   []any{t.Size[0], t.Size[1], t.Size[2]},
			"structure_world_origin": []any{int32(0), int32(0), int32(0)},
		},
	}
}

// PushStructure 把结构推给服务端（ImportFromSave）
func (c *Conn) PushStructure(name string, pos protocol.BlockPos, t StructTemplate) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	tmpl := BuildStructureNBT(t)
	settings := protocol.StructureSettings{
		PaletteName:               "default",
		IgnoreEntities:            true,
		IgnoreBlocks:              false,
		Size:                      protocol.BlockPos{t.Size[0], t.Size[1], t.Size[2]},
		Offset:                    protocol.BlockPos{0, 0, 0},
		LastEditingPlayerUniqueID: int64(c.runtimeID()),
		Rotation:                  0,
		Mirror:                    0,
		Integrity:                 100,
		Seed:                      0,
	}
	// (1) 声明导入
	if err := c.writeOut(&packet.StructureTemplateDataRequest{
		StructureName: name,
		Position:      pos,
		Settings:      settings,
		RequestType:   4, // ImportFromSave（网易支持；官方文档里只有 1~3）
	}); err != nil {
		return fmt.Errorf("发 StructureTemplateDataRequest 失败: %w", err)
	}
	time.Sleep(150 * time.Millisecond)
	// (2) 把模板本体发过去
	if err := c.writeOut(&packet.StructureTemplateDataResponse{
		StructureName:     name,
		Success:           true,
		ResponseType:      1,
		StructureTemplate: tmpl,
	}); err != nil {
		return fmt.Errorf("发 StructureTemplateDataResponse 失败: %w", err)
	}
	c.netLog("-> 已推送结构 %s（%d 个方块）", name, len(t.Blocks))

	// 排障：推送后 2 秒内服务端回了哪些包（判断它到底收没收到 / 要不要反向请求）
	if os.Getenv("NC_LOG_PUSH") != "" {
		type seen struct {
			id uint32
			n  int
		}
		var mu sync.Mutex
		counts := map[uint32]int{}
		SetPacketTap(func(id uint32, size int) {
			mu.Lock()
			counts[id]++
			mu.Unlock()
		})
		time.Sleep(2 * time.Second)
		SetPacketTap(nil)
		mu.Lock()
		ids := make([]uint32, 0, len(counts))
		for id := range counts {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return counts[ids[i]] > counts[ids[j]] })
		for _, id := range ids {
			c.netLog("[push] <- id=%d x%d", id, counts[id])
		}
		mu.Unlock()
	}
	return nil
}
