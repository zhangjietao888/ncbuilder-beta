package building

// 网易 .mcworld 的整体读取：解 zip -> 打开 LevelDB -> 遍历子区块记录。

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nc/internal/mcworld/blk"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/opt"
)

// readNEMCWorld 读网易存档，返回世界坐标下的所有非空气方块 + 所有块实体记录
func readNEMCWorld(path string) ([]blk.Block, []nemcBlockEntity, error) {
	tmp, err := os.MkdirTemp("", "nemcworld-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)

	dbDir := filepath.Join(tmp, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return nil, nil, err
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, fmt.Errorf("不是合法的 .mcworld（ZIP 打不开）: %w", err)
	}
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasPrefix(name, "db/") && !f.FileInfo().IsDir() {
			total += int64(f.UncompressedSize64)
		}
	}
	beginParseProgress(total)
	files := 0
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if !strings.HasPrefix(name, "db/") || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			zr.Close()
			return nil, nil, err
		}
		out, err := os.Create(filepath.Join(dbDir, filepath.Base(name)))
		if err != nil {
			rc.Close()
			zr.Close()
			return nil, nil, err
		}
		_, cerr := io.Copy(out, wrapProgress(rc))
		out.Close()
		rc.Close()
		if cerr != nil {
			zr.Close()
			return nil, nil, cerr
		}
		files++
	}
	zr.Close()
	if files == 0 {
		return nil, nil, fmt.Errorf("ZIP 里没有 db/ 目录（不是 mcworld？）")
	}

	db, err := leveldb.OpenFile(dbDir, &opt.Options{ReadOnly: true, ErrorIfMissing: true})
	if err != nil {
		return nil, nil, fmt.Errorf("打开 LevelDB 失败: %w", err)
	}
	defer db.Close()

	iter := db.NewIterator(nil, nil)
	defer iter.Release()

	var out []blk.Block
	var ents []nemcBlockEntity
	subChunks, empty, bad, entsBad := 0, 0, 0, 0
	var firstErr, firstEntErr error
	for iter.Next() {
		k := iter.Key()
		v := iter.Value()
		// 块实体记录：区块X(int32 LE) | 区块Z(int32 LE) | 0x31，值是若干条小端 NBT
		if isNEMCBlockEntityKey(k) {
			es, err := decodeNEMCBlockEntities(v)
			if err != nil {
				entsBad++
				if firstEntErr == nil {
					firstEntErr = fmt.Errorf("块实体键 % x: %w", k, err)
				}
			}
			ents = append(ents, es...)
			continue
		}
		// 网易子区块键：x(int32 LE) | z(int32 LE) | 0x2f | 子区块Y(int8)
		if len(k) != 10 || k[8] != 0x2f {
			continue
		}
		subChunks++
		if len(v) <= 3 {
			empty++
			continue
		}
		x := int(int32(binary.LittleEndian.Uint32(k[0:4])))
		z := int(int32(binary.LittleEndian.Uint32(k[4:8])))
		subY := int(int8(k[9]))
		blocks, err := decodeNESubChunk(v, x*16, subY*16, z*16)
		if err != nil {
			bad++
			if firstErr == nil {
				firstErr = fmt.Errorf("子区块 (%d,%d,%d): %w", x, subY, z, err)
			}
			continue
		}
		out = append(out, blocks...)
	}
	if err := iter.Error(); err != nil {
		return nil, nil, fmt.Errorf("遍历 LevelDB 失败: %w", err)
	}
	if subChunks == 0 {
		return nil, nil, fmt.Errorf("没有找到子区块记录（键格式不符）")
	}
	if len(out) == 0 {
		if firstErr != nil {
			return nil, nil, fmt.Errorf("子区块 %d 个（空 %d，失败 %d）但没有解出方块；首个错误: %w",
				subChunks, empty, bad, firstErr)
		}
		return nil, nil, fmt.Errorf("子区块 %d 个但没有可用方块", subChunks)
	}
	if bad > 0 {
		fmt.Fprintf(os.Stderr, "[mcworld] 子区块 %d 个，空 %d，解码失败 %d（首个: %v）\n",
			subChunks, empty, bad, firstErr)
	}
	if entsBad > 0 {
		fmt.Fprintf(os.Stderr, "[mcworld] 块实体键解码失败 %d 个（首个: %v）\n", entsBad, firstEntErr)
	}
	return out, ents, nil
}
