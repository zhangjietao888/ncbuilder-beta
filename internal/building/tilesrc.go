package building

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// TileSource 能按区域切片取内容的蓝图源（load1 的切块导入用）。
type TileSource interface {
	Size() (w, h, l int)
	Stat() (nonAir, total int)
	Region(reg Region) (*Volume, error)
}

// OpenTileSource 打开任意 nc 支持的蓝图格式，返回可按片切的源。
//
//	.schematic / .schem  -> 流式 SchemSource（内存友好，超大文件也不炸）
//	BDX / mcworld(.zip)  -> 整份读进内存，再用 volumeSource 切片
//
// 早先 load1 直接调 OpenSchemSource，于是 .bdx 和 .mcworld.zip 会报
// "不是 NBT 复合根（tag=66/80）"--那是把它们当 NBT 蓝图解了。
func OpenTileSource(path string) (TileSource, error) {
	// .schematic/.schem：大文件优先走「解压到临时文件 + 按片读」，
	// 内存占用和文件大小无关；Sponge 布局退回全量解析。
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".schematic" || ext == ".schem" {
		if src, err := OpenStreamSchem(path); err == nil {
			return src, nil
		} else if !errors.Is(err, ErrNotStreamable) {
			// 其它错误（文件坏了等）交给下面的通用路径去报
		}
	}
	if src, err := OpenSchemSource(path); err == nil {
		return src, nil
	}
	v, err := Open(path)
	if err != nil {
		return nil, err
	}
	return &volumeSource{v: v}, nil
}

// volumeSource 把整份 Volume 包成 TileSource
type volumeSource struct{ v *Volume }

func (s *volumeSource) Size() (int, int, int) { return s.v.Width, s.v.Height, s.v.Length }

func (s *volumeSource) Stat() (int, int) {
	total := s.v.Width * s.v.Height * s.v.Length
	nonAir := 0
	for y := 0; y < s.v.Height; y++ {
		for z := 0; z < s.v.Length; z++ {
			for x := 0; x < s.v.Width; x++ {
				if !s.v.Air(x, y, z) {
					nonAir++
				}
			}
		}
	}
	return nonAir, total
}

func (s *volumeSource) Region(reg Region) (*Volume, error) { return SliceVolume(s.v, reg) }

// SliceVolume 从整份体积里切一块出来（共用调色板，索引直接拷）。
func SliceVolume(full *Volume, reg Region) (*Volume, error) {
	fw, fh, fl := full.Width, full.Height, full.Length
	x0, y0, z0 := reg.X0, reg.Y0, reg.Z0
	w, h, l := reg.W, reg.H, reg.L
	if reg.Empty() {
		x0, y0, z0, w, h, l = 0, 0, 0, fw, fh, fl
	}
	if x0 < 0 {
		w += x0
		x0 = 0
	}
	if y0 < 0 {
		h += y0
		y0 = 0
	}
	if z0 < 0 {
		l += z0
		z0 = 0
	}
	if x0+w > fw {
		w = fw - x0
	}
	if y0+h > fh {
		h = fh - y0
	}
	if z0+l > fl {
		l = fl - z0
	}
	if w <= 0 || h <= 0 || l <= 0 {
		return nil, fmt.Errorf("切片超出范围：%d,%d,%d %dx%dx%d", x0, y0, z0, w, h, l)
	}
	v := &Volume{
		Width:   w,
		Height:  h,
		Length:  l,
		Format:  full.Format,
		Palette: full.Palette,
		Index:   make([]int32, w*h*l),
	}
	v.Offset = full.Offset
	for y := 0; y < h; y++ {
		for z := 0; z < l; z++ {
			srcRow := ((y0+y)*fl+z0+z)*fw + x0
			dstRow := (y*l+z)*w
			copy(v.Index[dstRow:dstRow+w], full.Index[srcRow:srcRow+w])
		}
	}
	return v, nil
}
