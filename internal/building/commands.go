package building

import (
	"fmt"
	"strings"
)

// 把一个小范围（一个导入任务：≤16x20x16）压成命令。
//
// 用贪心盒合并：沿 X 扩、再沿 Z 扩、再沿 Y 扩，能合成一个长方体就发一条 fill，
// 剩下的零散方块发 setblock。和之前那版思路一样，但这里只需要处理任务内的小范围，
// 不需要全建筑扫描。
//
// 名称解析走 LegacyName（.schematic 的数字 ID -> Bedrock 名）。
// 已经是名字的调色板（Sponge .schem）直接用。

// Command 一条待下发命令
type Command struct {
	// Text 完整命令文本（不带前导斜杠）
	Text string
	// Blocks 这条命令覆盖多少格（含空气，fill 会一起填）
	Blocks int
}

// BuildJobCommands 生成某个任务范围内的命令。
//
// 只处理 Y 范围内的非空气方块；空气不填（避免把已有建筑挖掉）。
// Phase 导入阶段：
//
//	PhaseAll       一次铺完（旧行为）
//	PhaseNormal    只铺普通方块
//	PhaseAttached  只铺依附型方块（拉杆/告示牌/藤蔓/梯子...）
//
// 依附型方块必须在支撑方块之后放，否则会立刻变成掉落物。
type Phase int

const (
	PhaseAll Phase = iota
	PhaseNormal
	PhaseAttached
)

// BuildJobCommands 一次铺完（等价于 PhaseAll）
func BuildJobCommands(v *Volume, j Job) []Command {
	return BuildJobCommandsPhase(v, j, PhaseAll)
}

// BuildJobCommandsPhase 按阶段生成命令
func BuildJobCommandsPhase(v *Volume, j Job, phase Phase) []Command {
	if phase == PhaseAll {
		return buildJobCommands(v, j, nil)
	}
	want := phase == PhaseAttached
	return buildJobCommands(v, j, func(name string) bool {
		return IsAttached(name) == want
	})
}

func buildJobCommands(v *Volume, j Job, keep func(string) bool) []Command {
	w := j.X1 - j.X0
	h := j.Y1 - j.Y0
	l := j.Z1 - j.Z0
	if w <= 0 || h <= 0 || l <= 0 {
		return nil
	}

	// 名字缓存：同一格调色板索引只解析一次
	names := make([]string, len(v.Palette))
	for i := range names {
		names[i] = paletteName(v, i)
	}

	// 覆盖标记
	covered := make([]bool, w*h*l)
	at := func(x, y, z int) (string, bool) {
		// 局部坐标 -> 体积坐标
		vx, vy, vz := j.X0+x, j.Y0+y, j.Z0+z
		p := int(v.IndexAt(vx, vy, vz))
		if p <= 0 || p >= len(names) {
			return "", false
		}
		// 阶段过滤：不属于本阶段的方块当作「不可放」，贪心合并会自动跳过
		if keep != nil && !keep(names[p]) {
			return "", false
		}
		return names[p], true
	}

	var cmds []Command
	same := func(x, y, z int, name string) bool {
		if x < 0 || y < 0 || z < 0 || x >= w || y >= h || z >= l {
			return false
		}
		if covered[(y*l+z)*w+x] {
			return false
		}
		n, ok := at(x, y, z)
		return ok && n == name
	}

	// 按 YZX 顺序扫，保证从下往上
	for y := 0; y < h; y++ {
		for z := 0; z < l; z++ {
			for x := 0; x < w; x++ {
				i := (y*l+z)*w + x
				if covered[i] {
					continue
				}
				name, ok := at(x, y, z)
				if !ok {
					covered[i] = true // 空气：跳过
					continue
				}

				// (1) 沿 +X 扩
				x1 := x
				for !neverMerge(name) && x1+1 < w && same(x1+1, y, z, name) {
					x1++
				}
				// (2) 沿 +Z 扩（整条 X 边都要同类型）
				z1 := z
				for !neverMerge(name) && z1+1 < l {
					ok := true
					for xx := x; xx <= x1; xx++ {
						if !same(xx, y, z1+1, name) {
							ok = false
							break
						}
					}
					if !ok {
						break
					}
					z1++
				}
				// (3) 沿 +Y 扩（整个 XZ 面都要同类型）
				y1 := y
				for !neverMerge(name) && y1+1 < h {
					ok := true
					for zz := z; zz <= z1 && ok; zz++ {
						for xx := x; xx <= x1; xx++ {
							if !same(xx, y1+1, zz, name) {
								ok = false
								break
							}
						}
					}
					if !ok {
						break
					}
					y1++
				}

				for yy := y; yy <= y1; yy++ {
					for zz := z; zz <= z1; zz++ {
						for xx := x; xx <= x1; xx++ {
							covered[(yy*l+zz)*w+xx] = true
						}
					}
				}

				// 世界坐标
				wx0, wy0, wz0 := j.WX0+x, j.WY0+y, j.WZ0+z
				wx1, wy1, wz1 := j.WX0+x1, j.WY0+y1, j.WZ0+z1
				cells := (x1 - x + 1) * (y1 - y + 1) * (z1 - z + 1)

				if cells == 1 {
					cmds = append(cmds, Command{
						Text:   fill("setblock", wx0, wy0, wz0, wx1, wy1, wz1, name),
						Blocks: 1,
					})
					continue
				}
				cmds = append(cmds, Command{
					Text:   fill("fill", wx0, wy0, wz0, wx1, wy1, wz1, name),
					Blocks: cells,
				})
			}
		}
	}
	return cmds
}

// cmdBlock 把「方块名+状态」转成命令参数。
//
// 基岩的 /setblock、/fill 语法是
//
//	setblock <x> <y> <z> <方块> [方块状态]
//
// **方块名和状态方括号之间必须有空格**：
//
//	setblock 1 2 3 minecraft:chest ["minecraft:cardinal_direction"="north"]
//
// 写成 minecraft:chest[...] 会被当成未知方块名，整条命令失败 -- 表现就是
// 「带状态的方块（告示牌/箱子/楼梯）导入后全是空气，只剩方块实体」。
func cmdBlock(name string) string {
	i := strings.IndexByte(name, '[')
	if i <= 0 {
		return strings.TrimSpace(name)
	}
	// 方块名末尾可能已经带空格（源文件里 furnace 的调色板项就是 "minecraft:furnace "），
	// 直接再补一个会变成「双空格」，服务端解析失败 -> 那个方块静默不落地。
	base := strings.TrimSpace(name[:i])
	return base + " " + name[i:]
}

func fill(kind string, x0, y0, z0, x1, y1, z1 int, name string) string {
	name = cmdBlock(name)
	if kind == "setblock" {
		return "setblock " + itoa(x0) + " " + itoa(y0) + " " + itoa(z0) + " " + name
	}
	return "fill " + itoa(x0) + " " + itoa(y0) + " " + itoa(z0) + " " +
		itoa(x1) + " " + itoa(y1) + " " + itoa(z1) + " " + name
}

func itoa(n int) string {
	// 避免每个数字都走 fmt（命令数量可能上万）
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// paletteName 把调色板某一项解析成方块名
func paletteName(v *Volume, idx int) string {
	if idx <= 0 || idx >= len(v.Palette) {
		return ""
	}
	n := v.Palette[idx]
	if n == "" {
		return ""
	}
	// light_block 在 1.21 里拆成了 light_block_0 ... light_block_15，
	// 旧名 + 状态会被服务端判为不存在（实测 fill 直接 false）
	if base, st := splitNameStates(n); base == "minecraft:light_block" || base == "light_block" {
		if lvl, ok := lightLevelFromStates(st); ok {
			return "light_block_" + lvl
		}
	}

	// Java 版的状态串换成 Bedrock 的（拉杆方向一直错就是缺了这一步）；
	// 命令里方块名和状态之间必须有空格，否则服务端把整串当方块名，状态被忽略。
	if base, st := splitNameStates(n); st != "" {
		if fixed, ok := javaStateToBedrock(base, st); ok {
			return stripMinecraftNS(base + " " + fixed)
		}
		if strings.HasPrefix(st, `["`) {
			// 已经是 Bedrock 状态串：只去掉方块名的命名空间。
			// 状态键里的命名空间必须保留（如 "minecraft:vertical_half"），
			// 不能对整个字符串 stripMinecraftNS，否则会生成服务端拒绝的裸键。
			return strings.TrimPrefix(base, "minecraft:") + " " + st
		}
	}

	// .schematic 的调色板是 legacy:id:data 占位符，换成真名
	if IsLegacyPlaceholder(n) {
		var id, data int
		if _, err := fmt.Sscanf(n, "legacy:%d:%d", &id, &data); err == nil {
			return stripMinecraftNS(LegacyName(id, data))
		}
	}
	// 上面 modernizeBlock 生成的现代 Bedrock 规格已经规范；仅剥掉方块名前缀，
	// 保留状态键自带的命名空间。
	return strings.TrimPrefix(n, "minecraft:")
}

// stripMinecraftNS 去掉命令里方块规格的 minecraft: 命名空间——方块名和
// 状态名都要去掉。
//
// 基岩版 /fill /setblock /give 三个命令里整个方块参数都不能带 minecraft:
// 前缀：方块名要写实际名字（anvil、stone…），状态名同样用裸名
// （["cardinal_direction"="west"]）。实测（2026-12-18，网易租赁服）：
// 带 minecraft: 的铁砧 `setblock ... minecraft:anvil` 放不上；只去掉方块名
// 前缀、状态键仍写 "minecraft:cardinal_direction" 也放不上。
// 地铁指令区.bdx 里 24 个铁砧因此每次都判失败、自检缺失。
func stripMinecraftNS(s string) string {
	return strings.ReplaceAll(s, "minecraft:", "")
}

// SummarizeCommands 统计命令数与覆盖格数
func SummarizeCommands(cmds []Command) (n int, cells int, fills int) {
	for _, c := range cmds {
		n++
		cells += c.Blocks
		if len(c.Text) > 4 && c.Text[:4] == "fill" {
			fills++
		}
	}
	return
}

// lightLevelFromStates 从状态串里取 block_light_level
func lightLevelFromStates(states string) (string, bool) {
	i := strings.Index(states, "block_light_level")
	if i < 0 {
		return "", false
	}
	rest := states[i:]
	j := strings.Index(rest, "=")
	if j < 0 {
		return "", false
	}
	rest = rest[j+1:]
	k := 0
	for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
		k++
	}
	if k == 0 {
		return "", false
	}
	return rest[:k], true
}

// neverMerge 这些方块不能合进 fill，必须一个一个 setblock
//
// 原因：租赁服对 fill 放置命令方块/容器/告示牌 普遍有限制（防刷），
// 而 setblock 单发是允许的。合进去会导致整条 fill 被拒，方块全丢。
func neverMerge(name string) bool {
	n := strings.ToLower(name)
	for _, k := range []string{
		"command_block", "structure_block", "jigsaw",
		"chest", "barrel", "hopper", "dispenser", "dropper", "furnace",
		"sign", "banner", "shulker_box", "beacon", "lectern",
	} {
		if strings.Contains(n, k) {
			return true
		}
	}
	return false
}
