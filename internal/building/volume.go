package building

// 建筑文件读取。
//
// 坐标系约定（和 Minecraft 一致）：
//
//	X、Z 是水平面（XZ 平面），Y 是高度轴
//
// 所以「切块」只在 XZ 上做，Y 方向永远是整根柱子 -- 这是本包所有几何计算的前提。
//
// 支持的两种格式（都用 gzip 包着 Java 大端 NBT）：
//
//	MCEdit .schematic   数字方块 ID + Data 半字节 + 可选 AddBlocks（高 4 位）
//	Sponge  .schem      Palette（名字 -> 索引）+ BlockData（varint 索引流）

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// Volume 是一份建筑体积。
type Volume struct {
	// Width / Height / Length 依次对应 X / Y / Z 的格数
	Width, Height, Length int
	// Offset 文件自带偏移（导入时要减掉才能让结构角落在目标点）
	Offset [3]int
	// Format 来源格式（打印用）
	Format string
	// Palette 索引 -> 方块名；空串表示空气
	Palette []string
	// Index 每格的调色板索引，布局 (y*Length + z)*Width + x
	Index []int32
	// StatBlocks / StatTotal 仅统计模式用（不建索引）
	StatBlocks int
	StatTotal  int
	// NBT 带方块实体数据的方块（命令方块、告示牌、箱子...）
	NBT []BlockNBT
	// SupportCells lists bottom-layer crop columns (x,z) which need a synthetic
	// farmland support sent one block below the imported volume.
	SupportCells [][2]int
}

// BlockNBT 一个带方块实体数据的方块
type BlockNBT struct {
	// X/Y/Z 体积内坐标（已减去最小角）
	X, Y, Z int
	// Name 方块名（带 minecraft: 前缀）
	Name string
	// Raw 原始小端 NBT 字节
	Raw []byte
	// Kind 粗分类：command_block / container / sign / other
	Kind string
	// CB 来自 26/27 号指令的命令方块数据（Raw 为空时用它）
	CB *CommandBlockNBT
	// Items 来自 40 号指令的容器物品
	Items []ChestItem
}

// Air 判断某格是否为空气
func (v *Volume) Air(x, y, z int) bool {
	return v.IndexAt(x, y, z) <= 0
}

// IndexAt 取某格的调色板索引；越界返回 0（当作空气）
func (v *Volume) IndexAt(x, y, z int) int32 {
	if x < 0 || y < 0 || z < 0 || x >= v.Width || y >= v.Height || z >= v.Length {
		return 0
	}
	i := (y*v.Length+z)*v.Width + x
	if i < 0 || i >= len(v.Index) {
		return 0
	}
	return v.Index[i]
}

// NameAt 取某格的方块名（空气返回空串）
func (v *Volume) NameAt(x, y, z int) string {
	p := int(v.IndexAt(x, y, z))
	if p <= 0 || p >= len(v.Palette) {
		return ""
	}
	return v.Palette[p]
}

// Blocks 统计整个体积的非空气方块数
func (v *Volume) Blocks() int64 {
	// 统计模式（OpenStat）不建 Index，只有 StatBlocks 有值。
	// 这里优先用它，否则调用方永远拿到 0。
	if len(v.Index) == 0 {
		return int64(v.StatBlocks)
	}
	var n int64
	for _, p := range v.Index {
		if p > 0 {
			n++
		}
	}
	return n
}

// Open 读一个建筑文件（按扩展名选解析器）
func Open(path string) (*Volume, error) {
	// mcworld 必须按路径打开（内部要解 zip、开 LevelDB），不能先读成字节
	if IsMCWorldPath(path) {
		return OpenMCWorld(path)
	}
	raw, err := readFileWithProgress(path)
	if err != nil {
		return nil, fmt.Errorf("读文件失败: %w", err)
	}
	// BDX（BDump）自带压缩头，先分流
	if len(raw) >= 3 {
		switch string(raw[:3]) {
		case "BD@", "BDZ":
			return OpenBDX(raw)
		}
	}
	// 裸 gzip 的 BDX：解压后看是不是 BDX\0
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		if zr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
			if head := make([]byte, 4); true {
				if _, rerr := io.ReadFull(zr, head); rerr == nil && string(head) == "BDX\x00" {
					zr.Close()
					return OpenBDX(raw)
				}
			}
			zr.Close()
		}
	}

	// .schematic / .schem：走流式解析
	//
	// 大文件（解压后上 GB）用通用 NBT 解成 map 会爆内存，
	// 而且解码器会一直往深处递归，报 maximum nesting depth。
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".schematic" || ext == ".schem" {
		if v, err := openSchematicStream(path); err == nil {
			return v, nil
		} else if ext == ".schem" || bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
			// 流式也失败时给原始错误
			return nil, err
		}
	}

	// 两种 NBT 格式通常都 gzip
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("gzip 解压失败: %w", err)
		}
		defer zr.Close()
		if raw, err = io.ReadAll(zr); err != nil {
			return nil, fmt.Errorf("读取解压内容失败: %w", err)
		}
	}

	// 先按大端（Java NBT）解；两种格式都是这个字节序
	var m map[string]any
	if err := nbt.UnmarshalEncoding(raw, &m, nbt.BigEndian); err != nil {
		return nil, fmt.Errorf("NBT 解析失败（不是 .schematic / .schem？）: %w", err)
	}

	if _, ok := m["Palette"]; ok {
		return openSponge(m)
	}
	return openMCEdit(m)
}

// asBytes 把「字节数组」的几种可能形态统一成 []byte。
//
// 为什么需要：gophertunnel 的 NBT 解码器在目标类型是 any 时，会给**定长数组**
// 而不是切片 -- 实测 14.6M 方块的 .schematic 解出来是 [14643216]uint8。
// 所以不能直接 m["Blocks"].([]byte)，必须按反射兼容 slice/array 两种。
func asBytes(v any) []byte {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		out := make([]byte, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			e := rv.Index(i)
			switch e.Kind() {
			case reflect.Uint8:
				out[i] = byte(e.Uint())
			case reflect.Int8:
				out[i] = byte(e.Int())
			default:
				return nil
			}
		}
		return out
	}
	return nil
}

func asInt(v any) int {
	switch x := v.(type) {
	case int16:
		return int(x)
	case int32:
		return int(x)
	case int64:
		return int(x)
	case int8:
		return int(x)
	case uint8:
		return int(x)
	case int:
		return x
	}
	return 0
}

// openMCEdit 解 .schematic
func openMCEdit(m map[string]any) (*Volume, error) {
	w, h, l := asInt(m["Width"]), asInt(m["Height"]), asInt(m["Length"])
	if w <= 0 || h <= 0 || l <= 0 {
		return nil, fmt.Errorf("缺少 Width/Height/Length（可能不是 .schematic）")
	}
	blocks := asBytes(m["Blocks"])
	if len(blocks) < w*h*l {
		return nil, fmt.Errorf("Blocks 长度不足：%d < %d", len(blocks), w*h*l)
	}
	data := asBytes(m["Data"])
	add := asBytes(m["AddBlocks"])

	v := &Volume{
		Width: w, Height: h, Length: l,
		Offset: [3]int{asInt(m["WEOffsetX"]), asInt(m["WEOffsetY"]), asInt(m["WEOffsetZ"])},
		Format: "MCEdit .schematic",
		Index:  make([]int32, w*h*l),
	}
	// 索引 0 固定是空气
	v.Palette = append(v.Palette, "")

	// 调色板：按方块名去重，顺手把 (id,data) 也记进去
	type key struct {
		id   int
		data byte
	}
	pal := map[key]int32{}
	addName := func(name string) int32 {
		v.Palette = append(v.Palette, name)
		return int32(len(v.Palette) - 1)
	}

	for i := 0; i < w*h*l; i++ {
		// 先把 byte 提升到 int 再移位：直接 (add[i/2]&0x0F)<<8 在 byte 上会溢出成 0
		id := int(blocks[i])
		if i < len(add) {
			if i%2 == 0 {
				id |= int(add[i/2]&0x0F) << 8
			} else {
				id |= int(add[i/2]&0xF0) << 4
			}
		}
		if id == 0 {
			continue
		}
		var d byte
		if i < len(data) {
			d = data[i]
		}
		k := key{id, d}
		p, ok := pal[k]
		if !ok {
			// 这里不做完整映射表（1000+ 项），只给一个可读占位名，
			// 切片和方块计数都不依赖具体名字。
			p = addName(fmt.Sprintf("legacy:%d:%d", id, d))
			pal[k] = p
		}
		v.Index[i] = p
	}
	return v, nil
}

// openSponge 解 .schem
func openSponge(m map[string]any) (*Volume, error) {
	w, h, l := asInt(m["Width"]), asInt(m["Height"]), asInt(m["Length"])
	blockData := asBytes(m["BlockData"])
	palRaw, _ := m["Palette"].(map[string]any)
	if w <= 0 || h <= 0 || l <= 0 || len(blockData) == 0 || len(palRaw) == 0 {
		return nil, fmt.Errorf("不是合法的 Sponge .schem")
	}

	maxIdx := 0
	for _, v := range palRaw {
		if n := asInt(v); n > maxIdx {
			maxIdx = n
		}
	}
	names := make([]string, maxIdx+1)
	for name, idx := range palRaw {
		i := asInt(idx)
		if i >= 0 && i < len(names) {
			names[i] = name
		}
	}

	v := &Volume{Width: w, Height: h, Length: l, Format: "Sponge .schem"}
	if off, ok := m["Offset"].([]int32); ok && len(off) >= 3 {
		v.Offset = [3]int{int(off[0]), int(off[1]), int(off[2])}
	}
	v.Palette = append(v.Palette, "")
	for _, n := range names {
		if n == "" || n == "minecraft:air" || n == "minecraft:cave_air" {
			v.Palette = append(v.Palette, "")
			continue
		}
		// Sponge 的调色板 key 是 Java 版写法（minecraft:grass[snowy=false]），
		// 名字和状态都要转到 Bedrock 1.21 认可的形式。
		// 转换后为空表示这个方块在目标版本里已经没了，当空气处理。
		v.Palette = append(v.Palette, modernizeBlock(n, ""))
	}

	total := w * h * l
	v.Index = make([]int32, total)
	pos, cur, shift := 0, 0, uint(0)
	for _, b := range blockData {
		cur |= int(b&0x7F) << shift
		if b&0x80 != 0 {
			shift += 7
			continue
		}
		if pos < total && cur > 0 && cur < len(names) && names[cur] != "" &&
			names[cur] != "minecraft:air" {
			v.Index[pos] = int32(cur + 1)
		}
		pos++
		cur, shift = 0, 0
		if pos >= total {
			break
		}
	}
	return v, nil
}

// Describe 一行人类可读摘要
func (v *Volume) Describe() string {
	return fmt.Sprintf("%s  %dx%dx%d (XxYxZ)  偏移 %v  方块 %d",
		v.Format, v.Width, v.Height, v.Length, v.Offset, v.Blocks())
}

// Ext 返回小写扩展名（含点）
func Ext(path string) string {
	i := strings.LastIndexByte(path, '.')
	if i < 0 {
		return ""
	}
	return strings.ToLower(path[i:])
}

// HasCommandBlockCommands 判断这份建筑里有没有「带命令的命令方块」
//
// 用来决定导入前是否需要关掉 commandblockoutput / commandblocksenabled：
// 建筑里全是空命令方块时不用动，只有真的要跑命令才关。
func (v *Volume) HasCommandBlockCommands() bool {
	n := 0
	for _, nb := range v.NBT {
		if nb.Kind != "command_block" {
			continue
		}
		// 26/27 号指令内联给出的数据
		if nb.CB != nil && strings.TrimSpace(nb.CB.Command) != "" {
			return true
		}
		// 原始 NBT 里找 Command 字段
		if rawHasCommand(nb.Raw) {
			return true
		}
		n++
	}
	return false
}

// rawHasCommand 在原始 NBT 字节里判断 Command 字段是否非空
//
// 布局：TAG_String(0x08) + 名称长度(u16) + "Command" + 字符串长度(u16) + 内容
func rawHasCommand(raw []byte) bool {
	key := []byte("Command")
	for i := 0; i+len(key)+2 <= len(raw); i++ {
		if raw[i] != key[0] || string(raw[i:i+len(key)]) != "Command" {
			continue
		}
		// 名称前面是 u16 长度（7），后面紧跟字符串长度
		p := i + len(key)
		n := int(raw[p]) | int(raw[p+1])<<8
		if n > 0 {
			return true
		}
	}
	return false
}

// NBTCount 带方块实体数据的方块数
func (v *Volume) NBTCount() int { return len(v.NBT) }

// readFileWithProgress 读整个文件，同时按字节数回报解析进度。
func readFileWithProgress(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, serr := f.Stat()
	total := int64(0)
	if serr == nil {
		total = st.Size()
	}
	beginParseProgress(total)
	var buf bytes.Buffer
	if total > 0 && total < 1<<31 {
		buf.Grow(int(total))
	}
	if _, err := io.Copy(&buf, wrapProgress(f)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// OpenWithHint 同 Open，但读文件失败时把当前工作目录带进错误里。
//
// 用户写相对路径（load 地铁.bdx）找不到文件时，原错误只有
// 「open 地铁.bdx: The system cannot find the file specified.」——
// 不知道自己是在哪个目录下找的。补一句 cwd 就能立刻定位。
func OpenWithHint(path string) (*Volume, error) {
	v, err := Open(path)
	if err == nil {
		return v, nil
	}
	if !strings.Contains(err.Error(), "open ") && !strings.Contains(err.Error(), "cannot find") {
		return nil, err
	}
	wd, wderr := os.Getwd()
	if wderr != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w\n        当前工作目录：%s\n        可以用绝对路径，或先 cd 到文件所在目录", err, wd)
}

// OpenTileSourceWithHint 同 OpenTileSource，失败时带上工作目录。
func OpenTileSourceWithHint(path string) (TileSource, error) {
	src, err := OpenTileSource(path)
	if err == nil {
		return src, nil
	}
	if !strings.Contains(err.Error(), "open ") && !strings.Contains(err.Error(), "cannot find") {
		return nil, err
	}
	wd, wderr := os.Getwd()
	if wderr != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w\n        当前工作目录：%s\n        可以用绝对路径，或先 cd 到文件所在目录", err, wd)
}
