package building

import "strings"

// PrepareSupportBlocks adapts a parsed tile before command grouping.
//
// Some exporters lose the farmland layer below mature crops. Sending wheat on
// grass/dirt makes the server pop it as an item immediately. When the cell below
// a crop is a natural ground block and not already farmland, replace only that
// support cell with moist farmland (growth 7). Explicit farmland/custom supports
// are left untouched.
func PrepareSupportBlocks(v *Volume) {
	if v == nil || len(v.Index) == 0 || v.Height < 2 {
		return
	}
	farmIdx := int32(-1)
	for y := 0; y < v.Height; y++ {
		for z := 0; z < v.Length; z++ {
			for x := 0; x < v.Width; x++ {
				p := int(v.IndexAt(x, y, z))
				if p <= 0 || p >= len(v.Palette) {
					continue
				}
				name := strings.ToLower(paletteName(v, p))
				name = strings.TrimPrefix(name, "minecraft:")
				if !strings.HasPrefix(name, "wheat[") && name != "wheat" {
					continue
				}
				if y == 0 {
					v.SupportCells = append(v.SupportCells, [2]int{x, z})
					continue
				}
				below := strings.ToLower(paletteName(v, int(v.IndexAt(x, y-1, z))))
				below = strings.TrimPrefix(below, "minecraft:")
				if !(strings.HasPrefix(below, "dirt") || strings.HasPrefix(below, "grass_block") || below == "grass_path" || below == "dirt_path") {
					continue
				}
				if farmIdx < 0 {
					farmIdx = int32(len(v.Palette))
					v.Palette = append(v.Palette, `minecraft:farmland["moisturized_amount"=7]`)
				}
				v.Index[(y-1)*v.Length*v.Width+z*v.Width+x] = farmIdx
			}
		}
	}
}

// SupportGroups returns synthetic structural groups (currently farmland below
// bottom-layer crops). They are ordinary priority-0 groups so they are sent
// before the attached crop groups.
func SupportGroups(v *Volume, j Job) []TypeGroup {
	if v == nil || len(v.SupportCells) == 0 {
		return nil
	}
	const name = `farmland ["moisturized_amount"=7]`
	g := TypeGroup{Name: name, MinY: j.WY0 - 1}
	for _, c := range v.SupportCells {
		wx, wz := j.WX0+c[0], j.WZ0+c[1]
		g.Commands = append(g.Commands, Command{Text: fill("setblock", wx, j.WY0-1, wz, wx, j.WY0-1, wz, name), Blocks: 1})
		g.Cells++
	}
	if len(g.Commands) == 0 {
		return nil
	}
	return []TypeGroup{g}
}
