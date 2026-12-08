// Package mcworld 是独立的基岩世界存档（.mcworld）读写库。
//
// 抽离目标：不含任何外部客户端的类型与包级全局，只依赖 leveldb 与标准库，
// 因此可以被新客户端、命令行工具、后端服务同时复用。
//
// 文件结构：
//
//	xxx.mcworld = ZIP
//	  +-- level.dat     基岩 NBT（小端）
//	  +-- levelname.txt
//	  +-- db/           LevelDB
//
// 方块数据在 LevelDB 的 SubChunkPrefix 记录里：
//
//	键 = 0x2f | 维度(int32 LE) | 区块X(int32 LE) | 区块Z(int32 LE) | 子区块Y(int8)
//	值 = 调色板化子区块（16x16x16）
//
// 子区块值布局：
//
//	byte version | byte 层数 | 每层: byte bits [调色板] int32 词数 | words[]
package mcworld

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nc/internal/mcworld/blk"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/opt"
)

// KeySubChunkPrefix LevelDB 里子区块记录的键前缀
const KeySubChunkPrefix = 0x2f

// DefaultMaxBlocks 单次解析的方块上限，防止误食超大城市打爆内存
const DefaultMaxBlocks = 12 << 20

// Block 复用底层共用类型，保证与其它格式解析器输出同一类型
type Block = blk.Block

// -------- NBT 标签常量（小端） --------

const (
	tagEnd       = 0
	tagByte      = 1
	tagShort     = 2
	tagInt       = 3
	tagLong      = 4
	tagFloat     = 5
	tagDouble    = 6
	tagByteArray = 7
	tagString    = 8
	tagList      = 9
	tagCompound  = 10
	tagIntArray  = 11
	tagLongArray = 12
)

// ReadOptions 解析选项
type ReadOptions struct {
	// MaxBlocks 0 表示用 DefaultMaxBlocks
	MaxBlocks int
}

// Read 读取 .mcworld，返回世界坐标方块（origin 为偏移，通常全 0）
func Read(path string, origin Block, opts ReadOptions) ([]Block, int, error) {
	if opts.MaxBlocks <= 0 {
		opts.MaxBlocks = DefaultMaxBlocks
	}
	tmp, err := os.MkdirTemp("", "mcworld-r-*")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(tmp)

	dbDir, err := unpack(path, tmp)
	if err != nil {
		return nil, 0, err
	}
	db, err := leveldb.OpenFile(dbDir, &opt.Options{ReadOnly: true, ErrorIfMissing: true})
	if err != nil {
		return nil, 0, fmt.Errorf("打开 LevelDB 失败: %w", err)
	}
	defer db.Close()

	iter := db.NewIterator(nil, nil)
	defer iter.Release()

	var out []Block
	skipped, subChunks := 0, 0
	for iter.Next() {
		key := iter.Key()
		if len(key) < 9 || key[0] != KeySubChunkPrefix {
			continue
		}
		cx := int(int32(binary.LittleEndian.Uint32(key[5:9])))
		var cz, sy int
		if len(key) >= 13 {
			cz = int(int32(binary.LittleEndian.Uint32(key[9:13])))
		}
		if len(key) >= 14 {
			sy = int(int8(key[13]))
		}
		subChunks++
		blocks, dup, err := DecodeSubChunk(iter.Value(), cx*16, sy*16, cz*16)
		if err != nil {
			continue // 单个子区块坏了不影响整体
		}
		skipped += dup
		for _, b := range blocks {
			b.X += origin.X
			b.Y += origin.Y
			b.Z += origin.Z
			out = append(out, b)
			if len(out) >= opts.MaxBlocks {
				return out, skipped, fmt.Errorf("方块数超过上限 %d，请分区域导出", opts.MaxBlocks)
			}
		}
	}
	if err := iter.Error(); err != nil {
		return nil, 0, fmt.Errorf("遍历 LevelDB 失败: %w", err)
	}
	if subChunks == 0 {
		return nil, 0, errors.New("世界里没有子区块记录（是不是空世界？）")
	}
	if len(out) == 0 {
		return nil, skipped, fmt.Errorf("子区块 %d 个但没有可用方块", subChunks)
	}
	return out, skipped, nil
}

// Write 把方块写成 .mcworld（子区块统一用版本 8 连续位流）
func Write(path, levelName string, blocks []Block) (int, error) {
	if len(blocks) == 0 {
		return 0, errors.New("没有方块可写出")
	}
	tmp, err := os.MkdirTemp("", "mcworld-w-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return 0, err
	}

	type subKey struct{ cx, sy, cz int }
	groups := map[subKey][]Block{}
	for _, b := range blocks {
		k := subKey{floorDiv(b.X, 16), floorDiv(b.Y, 16), floorDiv(b.Z, 16)}
		groups[k] = append(groups[k], b)
	}

	db, err := leveldb.OpenFile(dbDir, &opt.Options{})
	if err != nil {
		return 0, err
	}
	written := 0
	keys := make([]subKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].cx != keys[j].cx {
			return keys[i].cx < keys[j].cx
		}
		if keys[i].cz != keys[j].cz {
			return keys[i].cz < keys[j].cz
		}
		return keys[i].sy < keys[j].sy
	})

	for _, k := range keys {
		val, n, err := EncodeSubChunk(groups[k], k.cx*16, k.sy*16, k.cz*16)
		if err != nil {
			db.Close()
			return 0, err
		}
		// 子区块 key 的布局（长度为 14）：
		//   [0]      前缀 0x2f
		//   [1:5]    维度（这里是 0）
		//   [5:9]    chunkX (int32 LE)
		//   [9:13]   chunkZ (int32 LE)
		//   [13]     chunkY (int8，可为负)
		// 注意：这里必须正好 12 字节，多一个字节会把 chunkY 挤到 [14]，
		// 读取端按 [13] 取值就会拿到 0 -- 表现为「所有方块的 Y 都从 0 起算」。
		key := []byte{KeySubChunkPrefix}
		buf := make([]byte, 12)
		binary.LittleEndian.PutUint32(buf[0:], 0)
		binary.LittleEndian.PutUint32(buf[4:], uint32(int32(k.cx)))
		binary.LittleEndian.PutUint32(buf[8:], uint32(int32(k.cz)))
		key = append(key, buf...)
		key = append(key, byte(int8(k.sy)))
		if err := db.Put(key, val, &opt.WriteOptions{}); err != nil {
			db.Close()
			return 0, err
		}
		written += n
	}
	db.Close()

	levelDat := BuildLevelDat(levelName)

	zf, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(zf)
	add := func(name string, data []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	closeAll := func() {
		zw.Close()
		zf.Close()
	}
	if err := add("level.dat", levelDat); err != nil {
		closeAll()
		return 0, err
	}
	_ = add("levelname.txt", []byte(levelName))

	entries, err := os.ReadDir(dbDir)
	if err != nil {
		closeAll()
		return 0, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dbDir, e.Name()))
		if err != nil {
			closeAll()
			return 0, err
		}
		if err := add("db/"+e.Name(), b); err != nil {
			closeAll()
			return 0, err
		}
	}
	if err := zw.Close(); err != nil {
		zf.Close()
		return 0, err
	}
	return written, zf.Close()
}

// BuildLevelDat 生成最小可用的 level.dat（小端 NBT）
func BuildLevelDat(levelName string) []byte {
	out := []byte{tagCompound, 0x00, 0x00}
	out = append(out, tagString)
	out = append(out, leNBTString("LevelName")...)
	out = append(out, leNBTString(levelName)...)
	out = append(out, tagInt)
	out = append(out, leNBTString("StorageVersion")...)
	sv := make([]byte, 4)
	binary.LittleEndian.PutUint32(sv, 10)
	out = append(out, sv...)
	return append(out, tagEnd)
}

func unpack(path, dst string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("不是合法的 .mcworld（ZIP 打不开）: %w", err)
	}
	defer zr.Close()
	dbDir := filepath.Join(dst, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return "", err
	}
	found := 0
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if !strings.HasPrefix(name, "db/") || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		out, err := os.Create(filepath.Join(dbDir, filepath.Base(name)))
		if err != nil {
			rc.Close()
			return "", err
		}
		_, cerr := io.Copy(out, rc)
		out.Close()
		rc.Close()
		if cerr != nil {
			return "", cerr
		}
		found++
	}
	if found == 0 {
		return "", errors.New(".mcworld 里没有 db/ 目录（不是基岩世界存档？）")
	}
	return dbDir, nil
}

// DecodeSubChunk 解码一个调色板化子区块（网络 SubChunk 包的 RawPayload 也是这个格式）
type paletteEntry struct {
	name, states string
	ok, air      bool
}

func readPaletteEntry(b []byte, p int) (paletteEntry, int, error) {
	name, np, err := readNBTString(b, p)
	if err != nil {
		return paletteEntry{}, p, err
	}
	states, sp, err := readTaggedLE(b, np)
	if err != nil {
		return paletteEntry{}, p, err
	}
	m, _ := states.(map[string]any)
	if blk.IsAir(name) {
		return paletteEntry{air: true}, sp, nil
	}
	n, s, ok := blk.StateString(name, m)
	if !ok {
		return paletteEntry{}, sp, nil
	}
	return paletteEntry{name: n, states: s, ok: true}, sp, nil
}

func readNBTString(b []byte, p int) (string, int, error) {
	if p+2 > len(b) {
		return "", p, errors.New("字符串长度越界")
	}
	n := int(binary.LittleEndian.Uint16(b[p:]))
	p += 2
	if p+n > len(b) {
		return "", p, fmt.Errorf("字符串内容越界 n=%d", n)
	}
	return string(b[p : p+n]), p + n, nil
}

func readTaggedLE(b []byte, p int) (any, int, error) {
	if p >= len(b) {
		return nil, p, io.ErrUnexpectedEOF
	}
	t := int(b[p])
	p++
	_, np, err := readNBTString(b, p)
	if err != nil {
		return nil, p, err
	}
	return readPayloadLE(b, np, t)
}

func readPayloadLE(b []byte, p, t int) (any, int, error) {
	switch t {
	case tagEnd:
		return nil, p, nil
	case tagByte:
		if p+1 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return int8(b[p]), p + 1, nil
	case tagShort:
		if p+2 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return int16(binary.LittleEndian.Uint16(b[p:])), p + 2, nil
	case tagInt:
		if p+4 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return int32(binary.LittleEndian.Uint32(b[p:])), p + 4, nil
	case tagLong:
		if p+8 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return int64(binary.LittleEndian.Uint64(b[p:])), p + 8, nil
	case tagFloat:
		if p+4 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return math.Float32frombits(binary.LittleEndian.Uint32(b[p:])), p + 4, nil
	case tagDouble:
		if p+8 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return math.Float64frombits(binary.LittleEndian.Uint64(b[p:])), p + 8, nil
	case tagByteArray:
		if p+4 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		n := int(int32(binary.LittleEndian.Uint32(b[p:])))
		p += 4
		if n < 0 || p+n > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		return append([]byte(nil), b[p:p+n]...), p + n, nil
	case tagString:
		return readNBTString(b, p)
	case tagList:
		if p+5 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		elem := int(b[p])
		n := int(int32(binary.LittleEndian.Uint32(b[p+1:])))
		p += 5
		if n < 0 {
			return nil, p, io.ErrUnexpectedEOF
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, np, err := readPayloadLE(b, p, elem)
			if err != nil {
				return nil, p, err
			}
			p = np
			out = append(out, v)
		}
		return out, p, nil
	case tagCompound:
		m := map[string]any{}
		for {
			if p >= len(b) {
				return nil, p, io.ErrUnexpectedEOF
			}
			ct := int(b[p])
			p++
			if ct == tagEnd {
				return m, p, nil
			}
			name, np, err := readNBTString(b, p)
			if err != nil {
				return nil, p, err
			}
			p = np
			v, np2, err := readPayloadLE(b, p, ct)
			if err != nil {
				return nil, p, err
			}
			p = np2
			m[name] = v
		}
	case tagIntArray:
		if p+4 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		n := int(int32(binary.LittleEndian.Uint32(b[p:])))
		p += 4
		if n < 0 || p+n*4 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		out := make([]int32, n)
		for i := 0; i < n; i++ {
			out[i] = int32(binary.LittleEndian.Uint32(b[p+i*4:]))
		}
		return out, p + n*4, nil
	case tagLongArray:
		if p+4 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		n := int(int32(binary.LittleEndian.Uint32(b[p:])))
		p += 4
		if n < 0 || p+n*8 > len(b) {
			return nil, p, io.ErrUnexpectedEOF
		}
		out := make([]int64, n)
		for i := 0; i < n; i++ {
			out[i] = int64(binary.LittleEndian.Uint64(b[p+i*8:]))
		}
		return out, p + n*8, nil
	}
	return nil, p, fmt.Errorf("未知 NBT 标签类型 %d", t)
}

func encodeStatesCompound(states string) []byte {
	m := blk.ParseStatesString(states)
	out := []byte{tagCompound, 0x00, 0x00}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch x := m[k].(type) {
		case bool:
			out = append(out, tagByte)
			out = append(out, leNBTString(k)...)
			if x {
				out = append(out, 1)
			} else {
				out = append(out, 0)
			}
		case int32:
			out = append(out, tagInt)
			out = append(out, leNBTString(k)...)
			b := make([]byte, 4)
			binary.LittleEndian.PutUint32(b, uint32(x))
			out = append(out, b...)
		case string:
			out = append(out, tagString)
			out = append(out, leNBTString(k)...)
			out = append(out, leNBTString(x)...)
		}
	}
	return append(out, tagEnd)
}

func leNBTString(v string) []byte {
	b := make([]byte, 2+len(v))
	binary.LittleEndian.PutUint16(b, uint16(len(v)))
	copy(b[2:], v)
	return b
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}
