package worldgrab

// NetEase（网易版）网络子区块里的方块 ID 是「方块名 + 状态」的哈希：
//
//	hash = FNV-1a 32( NBT小端{ name: "minecraft:stone", states: {...} } )
//
// 算法与 TriM-Organization/dream-weaver-factory 的 ComputeBlockHash 一致
// （同一份实现见 https://gist.github.com/Alemiz112/504d0f79feac7ef57eda174b668dd345）。
//
// 因为哈希不可逆，这里内置一份 NEMC 方块状态全表（gzip 压缩的 BigEndian NBT，
// 来自 dream-weaver-factory 的 block/nemc/block_states.nbt），启动时算出
// hash -> (方块名, 状态) 的反查表。

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/mcworld/blk"
)

//go:embed nemc_block_states.nbt.gz
var nemcBlockStatesGz []byte

// NEMCBlockCount 内置表里有多少个方块状态（排障用）
var NEMCBlockCount int

var (
	nemcOnce  sync.Once
	nemcTable map[uint32]Entry
	// nemcNameOnly 「只按名字」的哈希 -> 该方块的默认项
	//
	// 服务端对「全是默认状态」的方块会把 states 整个省掉（实测 dirt 就是
	// hash(name, {})），所以除了精确哈希，还要留一层按名字的兜底。
	nemcNameOnly map[uint32]Entry
	nemcErr      error
)

type nemcBlockState struct {
	Name    string         `nbt:"name"`
	States  map[string]any `nbt:"states"`
	Version int32          `nbt:"version"`
	// NameHash 表里带的一列（用不到，但结构体里得有，否则解码器报未知字段）
	NameHash int64 `nbt:"name_hash"`
}

type nemcBlockFile struct {
	Blocks []nemcBlockState `nbt:"blocks"`
}

// loadNEMC 解析内置表，建 hash -> Entry 反查表
func loadNEMC() {
	nemcOnce.Do(func() {
		gz, err := gzip.NewReader(bytes.NewReader(nemcBlockStatesGz))
		if err != nil {
			nemcErr = fmt.Errorf("解压 NEMC 方块表失败: %w", err)
			return
		}
		raw, err := io.ReadAll(gz)
		_ = gz.Close()
		if err != nil {
			nemcErr = fmt.Errorf("读取 NEMC 方块表失败: %w", err)
			return
		}
		var file map[string]any
		if err := nbt.NewDecoderWithEncoding(bytes.NewReader(raw), nbt.BigEndian).Decode(&file); err != nil {
			nemcErr = fmt.Errorf("解析 NEMC 方块表失败: %w", err)
			return
		}
		blocksAny, _ := file["blocks"].([]any)
		if len(blocksAny) == 0 {
			nemcErr = fmt.Errorf("NEMC 方块表是空的")
			return
		}
		table := make(map[uint32]Entry, len(blocksAny))
		nameOnly := make(map[uint32]Entry, len(blocksAny))
		firstSeen := make(map[string]bool, len(blocksAny))
		for _, item := range blocksAny {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["name"].(string)
			if name == "" {
				continue
			}
			states, _ := m["states"].(map[string]any)
			hash := ComputeBlockHash(name, states)
			n, s, ok := blockEntryFrom(name, states)
			if !ok {
				continue
			}
			e := Entry{Name: n, States: s}
			table[hash] = e
			// 文件里同一方块的第一项就是默认状态
			if !firstSeen[name] {
				firstSeen[name] = true
				nameOnly[ComputeBlockHash(name, nil)] = e
			}
		}
		if len(table) == 0 {
			nemcErr = fmt.Errorf("NEMC 方块表解析后为空")
			return
		}
		nemcTable = table
		nemcNameOnly = nameOnly
		NEMCBlockCount = len(blocksAny)
	})
}

// LookupNEMC 用 32 位哈希查方块（NEMC 网络 ID）
//
// 先查精确哈希（名字 + 状态），再查「只按名字」的兜底（服务端会省略默认状态）。
func LookupNEMC(hash uint32) (Entry, bool) {
	loadNEMC()
	if e, ok := nemcTable[hash]; ok {
		return e, true
	}
	e, ok := nemcNameOnly[hash]
	return e, ok
}

// NEMCError 内置表加载错误（正常应为 nil）
func NEMCError() error {
	loadNEMC()
	return nemcErr
}

// ComputeBlockHash 计算 NEMC 网络方块 ID（与官方/服务端一致）
//
// 结构：FNV1a32( NBT小端{ name: <方块名>, states: {排序后的状态} } )
func ComputeBlockHash(blockName string, blockStates map[string]any) uint32 {
	buf := make([]byte, 0, 64)
	buf = append(buf, 10, 0, 0) // TAG_Compound，根名字为空
	buf = append(buf, marshalNBTEntry("name", blockName)...)
	buf = append(buf, 10, 6, 0) // TAG_Compound + 名字 "states"
	buf = append(buf, "states"...)

	keys := make([]string, 0, len(blockStates))
	for k := range blockStates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		buf = append(buf, marshalNBTEntry(k, blockStates[k])...)
	}
	buf = append(buf, 0) // TAG_End of states
	buf = append(buf, 0) // TAG_End of root
	return fnv1a32(buf)
}

// marshalNBTEntry 把 map{key: value} 编成 NBT 小端后去掉外层的 Compound 头尾
//
// 结果形如：[类型][键长u16][键][值]，值按 Go 类型选 NBT 类型
// （string->TAG_String、int32->TAG_Int、int8->TAG_Byte ...），这点很关键：
// 状态值用错类型算出来的哈希跟服务端对不上。
func marshalNBTEntry(key string, value any) []byte {
	var buf bytes.Buffer
	if err := nbt.NewEncoderWithEncoding(&buf, nbt.LittleEndian).Encode(map[string]any{key: value}); err != nil {
		return nil
	}
	b := buf.Bytes()
	if len(b) < 4 {
		return nil
	}
	return append([]byte(nil), b[3:len(b)-1]...)
}

func fnv1a32(b []byte) uint32 {
	h := uint32(0x811C9DC5)
	for _, c := range b {
		h ^= uint32(c)
		h *= 0x01000193
	}
	return h
}

// blockEntryFrom 方块名 + 状态表 -> Entry（名字去前缀、状态转 setblock 串）
func blockEntryFrom(name string, states map[string]any) (string, string, bool) {
	n, s, ok := blk.StateString(name, states)
	if !ok {
		raw := strings.TrimPrefix(strings.TrimSpace(name), "minecraft:")
		if raw == "" {
			return "", "", false
		}
		return raw, "", true
	}
	return n, s, true
}
