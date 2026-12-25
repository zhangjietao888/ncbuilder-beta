// Package worldgrab 把「网络上下发的子区块」还原成方块列表。
//
// 两条链路：
//
//	SubChunk 包（SubChunkRequest 的应答）
//	  +-- worldgrab.DecodeSubChunk(payload, palette)
//	        +-- []blk.Block（子区块内相对坐标 0..15，YZX 顺序）
//	                                      +-- 上层加偏移 -> mcworld.Write
//
// 调色板（运行时 ID -> 方块名）来自服务端下发的注册表包：
//   - StartGame 的 Blocks（顺序即运行时 ID，带 states）
//   - ItemRegistry 的 Items（RuntimeID -> 名字，不带 states）
//
// 两路都收，StartGame 的优先（它带状态），ItemRegistry 补空缺。
package worldgrab

import (
	"sort"
	"strings"
	"sync"
)

// Entry 是调色板里的一项：方块名（不带 minecraft: 前缀）+ 状态串
type Entry struct {
	Name   string // 例如 stone / oak_log
	States string // 例如 [pillar_axis=y]，可为空
}

// IsAir 判断这一项是不是空气
func (e Entry) IsAir() bool { return isAirName(e.Name) }

// Palette 运行时 ID -> 方块项
//
// 并发安全：抓取时读包线程可能还在往里塞新的注册表项。
type Palette struct {
	mu sync.RWMutex
	m  map[uint32]Entry
}

// NewPalette 建一个空调色板
func NewPalette() *Palette {
	return &Palette{m: make(map[uint32]Entry)}
}

// Set 写入一项（覆盖）
func (p *Palette) Set(rid uint32, name, states string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.m == nil {
		p.m = make(map[uint32]Entry)
	}
	p.m[rid] = Entry{Name: trimNS(name), States: states}
	p.mu.Unlock()
}

// SetIfAbsent 只在空缺时写入（让优先级更高的一路先占位）
func (p *Palette) SetIfAbsent(rid uint32, name, states string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.m == nil {
		p.m = make(map[uint32]Entry)
	}
	if _, ok := p.m[rid]; !ok {
		p.m[rid] = Entry{Name: trimNS(name), States: states}
	}
	p.mu.Unlock()
}

// Get 查一项
func (p *Palette) Get(rid uint32) (Entry, bool) {
	if p == nil {
		return Entry{}, false
	}
	p.mu.RLock()
	e, ok := p.m[rid]
	p.mu.RUnlock()
	return e, ok
}

// Name 只取名字（对外接口，见需求里的 Palette.Name）
func (p *Palette) Name(rid uint32) (string, bool) {
	e, ok := p.Get(rid)
	if !ok {
		return "", false
	}
	return e.Name, true
}

// FindByName 按方块/物品名找所有候选运行时 ID（升序）。名字可带或不带 minecraft: 前缀。
func (p *Palette) FindByName(name string) []uint32 {
	if p == nil {
		return nil
	}
	name = trimNS(name)
	p.mu.RLock()
	var out []uint32
	for rid, e := range p.m {
		if e.Name == name {
			out = append(out, rid)
		}
	}
	p.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Len 已有多少项
func (p *Palette) Len() int {
	if p == nil {
		return 0
	}
	p.mu.RLock()
	n := len(p.m)
	p.mu.RUnlock()
	return n
}

// Clone 复制一份（抓取开始时拍快照，避免中途被注册表包改掉）
func (p *Palette) Clone() *Palette {
	out := NewPalette()
	if p == nil {
		return out
	}
	p.mu.RLock()
	for k, v := range p.m {
		out.m[k] = v
	}
	p.mu.RUnlock()
	return out
}

func trimNS(name string) string {
	n := strings.TrimSpace(name)
	if i := strings.IndexByte(n, ':'); i >= 0 {
		return n[i+1:]
	}
	return n
}

// isAirName 空气类方块（含网易可能出现的空名字/空槽位）
func isAirName(name string) bool {
	n := strings.ToLower(trimNS(name))
	switch n {
	case "", "air", "cave_air", "void_air", "structure_void":
		return true
	}
	return false
}
