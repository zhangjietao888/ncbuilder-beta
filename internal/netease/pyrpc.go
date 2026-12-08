// Package netease 放「网易租赁服专有」的那部分协议。
//
// 标准 Bedrock 客户端连到租赁服之后，还有一段官方协议里没有的握手：
// 一串走 PyRpc 通道的包。少发包会被踢或卡在加载页；其中最关键的一个
// 是 ClientLoadAddonsFinishedFromGac -- 它触发服务端的 MCP（附加内容）校验。
//
// 本包只做两件事：
//
//  1. 用**数据**描述这段握手（顺序、包名、是否必发），便于测试与打印
//  2. 提供把这段序列「渲染」成实际报文载荷的钩子
//
// 之所以不直接依赖某个协议的 packet 池：不同服务端版本 PyRpc 的 packet id
// 不一样，硬编码会在换版本时静默失效。这里把 id 留成参数。
package netease

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// Step 是握手序列里的一步
type Step struct {
	// Name PyRpc 方法名（用于日志和断言）
	Name string
	// Kind 分类：mod / vip / mcp / event / ui
	Kind string
	// MCPRelated 是否属于 MCP 校验面
	MCPRelated bool
	// Optional 跳过 MCP 时是否省略
	Optional bool
	// Payload 该步要带的字段（仅用于打印与测试断言）
	Payload map[string]string
}

// Sequence 返回进服后的 PyRpc 握手序列。
//
// skipMCP=true 时省略 ClientLoadAddonsFinishedFromGac -- 这是跳过 MCP 校验的
// 技术手段：服务端把该包当可选能力，缺了按「无 mod 客户端」处理。
func Sequence(skipMCP bool) []Step {
	seq := []Step{
		{Name: "SyncUsingMod", Kind: "mod", Payload: map[string]string{"using_mod": "1"}},
		{Name: "SyncVipSkinUUID", Kind: "vip", Payload: map[string]string{"uuid": ""}},
	}
	if !skipMCP {
		seq = append(seq, Step{
			Name:       "ClientLoadAddonsFinishedFromGac",
			Kind:       "mcp",
			MCPRelated: true,
			Optional:   true,
			Payload:    map[string]string{"finished": "1"},
		})
	}
	seq = append(seq,
		Step{Name: "GetLoadedInstances", Kind: "event"},
		Step{Name: "ArenaGamePlayerFinishLoad", Kind: "event"},
		Step{Name: "PlayerUiInit", Kind: "ui"},
	)
	return seq
}

// Render 把一步渲染成字节载荷。
//
// 注意：这是**简化编码**（方法名 + 若干字段），用于本地演练与抓包对照。
// 真实 PyRpc 的负载结构由服务端协议决定，接线上时需要替换成完整实现。
// 保留这个函数是为了让「序列」这件事可以被测试和打印。
func Render(s Step) []byte {
	var b bytes.Buffer
	writeString(&b, s.Name)
	// 字段按键名排序，保证输出稳定（便于 golden 测试）
	keys := make([]string, 0, len(s.Payload))
	for k := range s.Payload {
		keys = append(keys, k)
	}
	sortStrings(keys)
	_ = binary.Write(&b, binary.LittleEndian, uint16(len(keys)))
	for _, k := range keys {
		writeString(&b, k)
		writeString(&b, s.Payload[k])
	}
	return b.Bytes()
}

func writeString(b *bytes.Buffer, s string) {
	_ = binary.Write(b, binary.LittleEndian, uint16(len(s)))
	b.WriteString(s)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// Plan 描述一次握手计划，便于打印给人看
type Plan struct {
	SkipMCP bool
	Steps   []Step
}

// NewPlan 生成握手计划
func NewPlan(skipMCP bool) Plan {
	return Plan{SkipMCP: skipMCP, Steps: Sequence(skipMCP)}
}

// String 渲染成可读的多行文本
func (p Plan) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "PyRpc 握手计划（skipMCP=%v，共 %d 包）\n", p.SkipMCP, len(p.Steps))
	for i, s := range p.Steps {
		mark := " "
		if s.MCPRelated {
			mark = ""
		}
		fmt.Fprintf(&b, "  %s %d. %-34s kind=%s", mark, i+1, s.Name, s.Kind)
		if s.Optional {
			b.WriteString(" (optional)")
		}
		if len(s.Payload) > 0 {
			b.WriteString("  payload={")
			first := true
			for k, v := range s.Payload {
				if !first {
					b.WriteString(", ")
				}
				fmt.Fprintf(&b, "%s=%s", k, v)
				first = false
			}
			b.WriteString("}")
		}
		b.WriteString("\n")
	}
	if p.SkipMCP {
		b.WriteString("  说明：省略 那一包即跳过 MCP 校验（默认行为）\n")
	} else {
		b.WriteString("  说明：那一包会让服务端真的比对附加内容\n")
	}
	return b.String()
}

// Names 只返回包名序列（测试用）
func (p Plan) Names() []string {
	out := make([]string, len(p.Steps))
	for i, s := range p.Steps {
		out[i] = s.Name
	}
	return out
}
