package building

// .mcworld（基岩世界存档，本质是 ZIP + LevelDB）读取。
//
// 复用 internal/mcworld 里的解析器（从 bedrock-client 移植），它负责：
// 解 zip -> 打开 LevelDB -> 遍历 SubChunkPrefix 记录 -> 解出方块列表。
//
// 文件名里自带区域，形如：
//
//	城市废墟6@[0,-64,0]~[464,99,615].mcworld.zip
//
// 方括号里的两个点是要保留的范围（含端点），导入时按这个范围裁剪。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// mcworldArea 从文件名里解析区域
var mcworldArea = regexp.MustCompile(`@\[\s*(-?\d+)\s*,\s*(-?\d+)\s*,\s*(-?\d+)\s*\]\s*~\s*\[\s*(-?\d+)\s*,\s*(-?\d+)\s*,\s*(-?\d+)\s*\]`)

// OpenMCWorld 读 .mcworld / .mcworld.zip（网易中国版格式）
func OpenMCWorld(path string) (*Volume, error) {
	blocks, ents, err := readNEMCWorld(path)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("mcworld 里没有方块")
	}

	// 文件名里的 [x,y,z]~[x,y,z] 就是**要导入的实际范围**，这是 mcworld 的规范。
	// 缺少它就报错，不去猜（以前会退化成「按实际方块范围」，导入结果就不可控了）。
	base := filepath.Base(path)
	area := mcworldArea.FindStringSubmatch(base)
	if area == nil {
		return nil, fmt.Errorf("文件名里缺少导入范围：%s\n"+
			"mcworld 必须按「名称@[x,y,z]~[x,y,z].mcworld[.zip]」命名，例如 城市废墟6@[0,-64,0]~[464,99,615].mcworld.zip", base)
	}
	box := make([]int, 6)
	for i := 0; i < 6; i++ {
		box[i], _ = strconv.Atoi(area[i+1])
	}
	minX, minY, minZ, maxX, maxY, maxZ := box[0], box[1], box[2], box[3], box[4], box[5]
	if maxX < minX {
		minX, maxX = maxX, minX
	}
	if maxY < minY {
		minY, maxY = maxY, minY
	}
	if maxZ < minZ {
		minZ, maxZ = maxZ, minZ
	}

	w := maxX - minX + 1
	h := maxY - minY + 1
	l := maxZ - minZ + 1
	if w <= 0 || h <= 0 || l <= 0 {
		return nil, fmt.Errorf("mcworld 区域非法：%dx%dx%d", w, h, l)
	}
	if int64(w)*int64(h)*int64(l) > 400_000_000 {
		return nil, fmt.Errorf("mcworld 区域太大：%dx%dx%d", w, h, l)
	}

	v := &Volume{
		Width: w, Height: h, Length: l,
		Format: fmt.Sprintf("MCWorld (网易存档) 区域 [%d,%d,%d]~[%d,%d,%d]",
			minX, minY, minZ, maxX, maxY, maxZ),
		Palette: []string{""},
		Index:   make([]int32, w*h*l),
	}
	idx := map[string]int32{"": 0}
	kept := 0
	for _, b := range blocks {
		if b.X < minX || b.X > maxX || b.Y < minY || b.Y > maxY || b.Z < minZ || b.Z > maxZ {
			continue
		}
		name := normalizeBlockName(b.Name)
		if name == "" || isAirName(name) {
			continue
		}
		i, ok := idx[name]
		if !ok {
			i = int32(len(v.Palette))
			idx[name] = i
			v.Palette = append(v.Palette, name)
		}
		x, y, z := b.X-minX, b.Y-minY, b.Z-minZ
		v.Index[(y*l+z)*w+x] = i
		kept++
	}
	if kept == 0 {
		return nil, fmt.Errorf("mcworld 区域 %dx%dx%d 里没有方块", w, h, l)
	}

	// 块实体（命令方块 / 容器 / 告示牌...）：按区域裁剪后挂到 Volume.NBT。
	//
	// 坐标换成体积内相对坐标（导入器按相对坐标算世界坐标），方块名优先取格子里的，
	// 取不到再用 id 兜底 -- 顺序很重要：方块名决定导入走哪条写路径。
	v.NBT = attachNEMCBlockEntities(v, ents, minX, minY, minZ, maxX, maxY, maxZ)
	if len(v.NBT) > 0 {
		kinds := map[string]int{}
		for _, nb := range v.NBT {
			kinds[nb.Kind]++
		}
		v.Format += fmt.Sprintf("，NBT %d 个（%s）", len(v.NBT), summarizeKinds(kinds))
	}
	return v, nil
}

// attachNEMCBlockEntities 把世界坐标的块实体记录转成体积内的 BlockNBT
//
// 区域外的丢弃（导出/导入都只认文件名里的范围）；同坐标重复的保留最后一条
// （LevelDB 里后写的覆盖先写的，和客户端行为一致）。
func attachNEMCBlockEntities(v *Volume, ents []nemcBlockEntity,
	minX, minY, minZ, maxX, maxY, maxZ int) []BlockNBT {
	if len(ents) == 0 {
		return nil
	}
	seen := make(map[[3]int]int, len(ents))
	out := make([]BlockNBT, 0, len(ents))
	for _, e := range ents {
		if e.X < minX || e.X > maxX || e.Y < minY || e.Y > maxY || e.Z < minZ || e.Z > maxZ {
			continue
		}
		x, y, z := e.X-minX, e.Y-minY, e.Z-minZ
		name := blockNameForEntity(e.ID, func() string { return v.NameAt(x, y, z) })
		nb := BlockNBT{
			X: x, Y: y, Z: z,
			Name: name,
			Raw:  e.Raw,
			Kind: classifyBlockEntity(e.ID, name, e.HasItems),
		}
		if i, ok := seen[[3]int{x, y, z}]; ok {
			out[i] = nb
			continue
		}
		seen[[3]int{x, y, z}] = len(out)
		out = append(out, nb)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		if out[i].Z != out[j].Z {
			return out[i].Z < out[j].Z
		}
		return out[i].X < out[j].X
	})
	return out
}

// summarizeKinds 已由 bdx.go 提供（命令方块 / 容器 / 告示牌 / 其它 的中文摘要）

func isAirName(name string) bool {
	n := strings.ToLower(strings.TrimPrefix(name, "minecraft:"))
	switch n {
	case "air", "cave_air", "void_air", "structure_void":
		return true
	}
	return false
}

// IsMCWorldPath 判断是不是 mcworld（按扩展名）
func IsMCWorldPath(path string) bool {
	p := strings.ToLower(path)
	return strings.HasSuffix(p, ".mcworld") || strings.HasSuffix(p, ".mcworld.zip")
}

// 让编译器满意：os 用于错误包装
var _ = os.ErrNotExist
