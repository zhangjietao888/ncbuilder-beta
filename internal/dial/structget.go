// 结构导出通道：/structure save 之后用 StructureTemplateDataRequest(ExportFromSave)
// 把服务端那边保存的完整结构 NBT 取回来。
//
// 为什么要它：普通导出走「子区块 + 方块实体尾巴」，而酿造台的第 5 槽（燃料位）
// 在尾巴里根本不出现（尾巴只带 0..3），导致 24 件燃料永远读不回来。
// 结构模板是另一条取数通道，值得一试。
package dial

import (
	"fmt"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var (
	structRespMu   sync.Mutex
	lastStructure  map[string]any
	lastStructName string
)

// noteStructureResponse 由包分发处调用，缓存最近一条结构响应
func noteStructureResponse(name string, tmpl map[string]any) {
	structRespMu.Lock()
	lastStructure, lastStructName = tmpl, name
	structRespMu.Unlock()
}

// takeStructureResponse 取走缓存的响应
func takeStructureResponse() (map[string]any, string) {
	structRespMu.Lock()
	defer structRespMu.Unlock()
	m, n := lastStructure, lastStructName
	lastStructure, lastStructName = nil, ""
	return m, n
}

// RequestStructure 请求服务端已保存结构的模板数据。
//
//	pos   结构方块位置（用范围的最小角即可）
//	size  结构尺寸
func (c *Conn) RequestStructure(name string, pos protocol.BlockPos, size protocol.BlockPos, timeout time.Duration) (map[string]any, error) {
	return c.RequestStructureType(name, pos, size, packet.StructureTemplateRequestExportFromSave, timeout)
}

// RequestStructureType 指定 RequestType 的版本（1=ExportFromSave，3=QuerySavedStructure）
func (c *Conn) RequestStructureType(name string, pos protocol.BlockPos, size protocol.BlockPos, reqType byte, timeout time.Duration) (map[string]any, error) {
	if c.Dead() {
		return nil, fmt.Errorf("连接已断开")
	}
	takeStructureResponse() // 清掉旧响应
	settings := protocol.StructureSettings{
		PaletteName:               "default",
		IgnoreEntities:            true,
		IgnoreBlocks:              false,
		Size:                      size,
		Offset:                    protocol.BlockPos{0, 0, 0},
		LastEditingPlayerUniqueID: int64(c.runtimeID()),
		Rotation:                  0,
		Mirror:                    0,
		Integrity:                 100,
		Seed:                      0,
	}
	if err := c.writeOut(&packet.StructureTemplateDataRequest{
		StructureName: name,
		Position:      pos,
		Settings:      settings,
		RequestType:   reqType,
	}); err != nil {
		return nil, fmt.Errorf("发 StructureTemplateDataRequest 失败: %w", err)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if m, _ := takeStructureResponse(); m != nil {
			return m, nil
		}
		if c.Dead() {
			return nil, fmt.Errorf("连接已断开")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("%s 内没收到结构响应", timeout)
}
