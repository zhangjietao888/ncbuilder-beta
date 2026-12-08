package mcworld

// 网易（NetEase）布局的 .mcworld 写入器。
//
// 为什么需要它：标准基岩存档的子区块键是
//
//	0x2f | 维度(int32) | 区块X(int32) | 区块Z(int32) | 子区块Y(int8)     共 14 字节
//
// 而网易客户端（以及本仓库的 internal/building 读取器）用的是
//
//	x(int32 LE) | z(int32 LE) | 0x2f | 子区块Y(int8)                     共 10 字节
//
// 值也不再是「运行时 ID 调色板」，而是 v9 子区块 + **小端 NBT 调色板**：
//
//	byte  version        9
//	byte  storageCount   层数（这里写 1）
//	byte  subY           这个子区块的 Y（int8）
//	byte  blockSize      bits = blockSize>>1（这里写 bits<<1，持久化调色板）
//	uint32[词数]          小端字数组（YZX 打包）
//	uint32 调色板项数
//	每项一个小端 NBT compound：{ name, states, version }

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/opt"
	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/mcworld/blk"
)

// neteasePaletteEntry 网易存档里的一个调色板项（读取端只用到 name）
type neteasePaletteEntry struct {
	Name    string         `nbt:"name"`
	States  map[string]any `nbt:"states"`
	Version int32          `nbt:"version"`
}

// BlockEntity 一条块实体（方块实体数据）记录，世界坐标 + 原始小端 NBT。
//
// Raw 必须是完整的一个小端 NBT compound（0x0a 标签头 + 0x0000 根名 + 字段 + 0x00），
// 并且里面自带 id / x / y / z -- 和网易存档里 0x31 键的写法完全一致。
type BlockEntity struct {
	X, Y, Z int
	Raw     []byte
}

// WriteNetease 写网易客户端 / 本仓库导入器能直接读的 .mcworld
//
// 与 Write 的区别只有布局（键 + 值编码）；level.dat / levelname.txt / db 打包方式一致。
func WriteNetease(path, levelName string, blocks []Block) (int, error) {
	n, _, err := WriteNeteaseFull(path, levelName, blocks, nil)
	return n, err
}

// WriteNeteaseFull 在 WriteNetease 基础上多写块实体（命令方块/容器/告示牌...）。
//
// 块实体写在**独立的 0x31 键**里（不是子区块的额外层）：
//
//	键 = 区块X(int32 LE) | 区块Z(int32 LE) | 0x31
//	值 = 该区块内所有块实体的原始小端 NBT compound 首尾相接
//
// 返回 (写出的方块数, 写出的块实体数, 错误)。
func WriteNeteaseFull(path, levelName string, blocks []Block, ents []BlockEntity) (int, int, error) {
	if len(blocks) == 0 {
		return 0, 0, errors.New("没有方块可写出")
	}
	tmp, err := os.MkdirTemp("", "mcworld-nw-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.RemoveAll(tmp)
	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return 0, 0, err
	}

	type subKey struct{ cx, sy, cz int }
	groups := map[subKey][]Block{}
	for _, b := range blocks {
		k := subKey{floorDiv(b.X, 16), floorDiv(b.Y, 16), floorDiv(b.Z, 16)}
		groups[k] = append(groups[k], b)
	}

	db, err := leveldb.OpenFile(dbDir, &opt.Options{})
	if err != nil {
		return 0, 0, err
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
		val, n, err := encodeNeteaseSubChunk(groups[k], k.cx*16, k.sy*16, k.cz*16)
		if err != nil {
			db.Close()
			return 0, 0, err
		}
		key := neteaseSubChunkKey(k.cx, k.sy, k.cz)
		if err := db.Put(key, val, &opt.WriteOptions{}); err != nil {
			db.Close()
			return 0, 0, err
		}
		written += n
	}

	// 块实体：按区块分组，一个区块一个 0x31 键
	entWritten := 0
	if err := writeNeteaseBlockEntities(db, ents); err != nil {
		db.Close()
		return 0, 0, err
	}
	for _, e := range ents {
		if len(e.Raw) > 0 {
			entWritten++
		}
	}
	db.Close()

	n, err := packWorld(path, levelName, dbDir, written)
	if err != nil {
		return 0, 0, err
	}
	return n, entWritten, nil
}

// writeNeteaseBlockEntities 把块实体写进 0x31 键
func writeNeteaseBlockEntities(db *leveldb.DB, ents []BlockEntity) error {
	type chunkKey struct{ cx, cz int }
	type rec struct {
		y, z, x int
		raw     []byte
	}
	groups := map[chunkKey][]rec{}
	for _, e := range ents {
		if len(e.Raw) == 0 {
			continue
		}
		k := chunkKey{floorDiv(e.X, 16), floorDiv(e.Z, 16)}
		groups[k] = append(groups[k], rec{e.Y, e.Z, e.X, e.Raw})
	}
	keys := make([]chunkKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].cx != keys[j].cx {
			return keys[i].cx < keys[j].cx
		}
		return keys[i].cz < keys[j].cz
	})
	for _, k := range keys {
		list := groups[k]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].y != list[j].y {
				return list[i].y < list[j].y
			}
			if list[i].z != list[j].z {
				return list[i].z < list[j].z
			}
			return list[i].x < list[j].x
		})
		var val []byte
		for _, r := range list {
			val = append(val, r.raw...)
		}
		if len(val) == 0 {
			continue
		}
		if err := db.Put(neteaseBlockEntityKey(k.cx, k.cz), val, &opt.WriteOptions{}); err != nil {
			return err
		}
	}
	return nil
}

// KeyBlockEntity 块实体记录的键标签
const KeyBlockEntity = 0x31

// neteaseBlockEntityKey 网易块实体键：区块X(int32 LE) | 区块Z(int32 LE) | 0x31
func neteaseBlockEntityKey(cx, cz int) []byte {
	key := make([]byte, 9)
	binary.LittleEndian.PutUint32(key[0:], uint32(int32(cx)))
	binary.LittleEndian.PutUint32(key[4:], uint32(int32(cz)))
	key[8] = KeyBlockEntity
	return key
}

// neteaseSubChunkKey 网易子区块键：x(int32 LE) | z(int32 LE) | 0x2f | subY(int8)
func neteaseSubChunkKey(cx, sy, cz int) []byte {
	key := make([]byte, 10)
	binary.LittleEndian.PutUint32(key[0:], uint32(int32(cx)))
	binary.LittleEndian.PutUint32(key[4:], uint32(int32(cz)))
	key[8] = KeySubChunkPrefix
	key[9] = byte(int8(sy))
	return key
}

// encodeNeteaseSubChunk 把一个子区块编成网易 v9 载荷
func encodeNeteaseSubChunk(blocks []Block, baseX, baseY, baseZ int) ([]byte, int, error) {
	type palKey struct{ name, states string }
	palette := []palKey{{name: "minecraft:air"}}
	index := map[palKey]int{palette[0]: 0}
	cells := make([]int, blocksPerSubChunk)

	for _, b := range blocks {
		x, y, z := b.X-baseX, b.Y-baseY, b.Z-baseZ
		if x < 0 || x >= subChunkAxis || y < 0 || y >= subChunkAxis || z < 0 || z >= subChunkAxis {
			continue
		}
		k := palKey{name: b.Name, states: b.States}
		pi, ok := index[k]
		if !ok {
			palette = append(palette, k)
			pi = len(palette) - 1
			index[k] = pi
		}
		// YZX 顺序
		cells[(x*subChunkAxis+z)*subChunkAxis+y] = pi
	}

	bits := bitsForPalette(len(palette))
	if bits == 0 {
		return nil, 0, fmt.Errorf("调色板过大（%d），单子区块无法编码", len(palette))
	}

	subY := int8(baseY / 16)
	out := []byte{9 /* version */, 1 /* 层数 */, byte(subY), byte(bits << 1)}

	// 索引区
	perWord := 32 / bits
	wordCount := blocksPerSubChunk / perWord
	if bits == 3 || bits == 5 || bits == 6 {
		wordCount++ // 补齐：这几种位数多一个 uint32
	}
	words := make([]uint32, wordCount)
	for i, v := range cells {
		wordIdx := i / perWord
		off := uint((i % perWord) * bits)
		if wordIdx >= len(words) {
			continue
		}
		words[wordIdx] |= uint32(v) << off
	}
	buf := make([]byte, 4)
	for _, w := range words {
		binary.LittleEndian.PutUint32(buf, w)
		out = append(out, buf...)
	}

	// 调色板项数（uint32 LE）
	binary.LittleEndian.PutUint32(buf, uint32(len(palette)))
	out = append(out, buf...)

	// 调色板项：小端 NBT compound
	for _, p := range palette {
		name := p.name
		if !hasNamespace(name) {
			name = "minecraft:" + name
		}
		entry := neteasePaletteEntry{
			Name:    name,
			States:  blk.ParseStatesString(p.states),
			Version: 1,
		}
		data, err := nbt.MarshalEncoding(entry, nbt.LittleEndian)
		if err != nil {
			return nil, 0, fmt.Errorf("编调色板项 NBT 失败: %w", err)
		}
		out = append(out, data...)
	}
	return out, len(blocks), nil
}

func hasNamespace(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] == ':' {
			return true
		}
	}
	return false
}

// packWorld 把 level.dat / levelname.txt / db 打成 zip
func packWorld(path, levelName, dbDir string, written int) (int, error) {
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
