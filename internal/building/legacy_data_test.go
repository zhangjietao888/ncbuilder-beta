package building

import (
	"strings"
	"testing"
)

func TestStreamingSpongePaletteNormalizesLegacyData(t *testing.T) {
	sd := &schemData{palette: map[string]int32{
		"minecraft:air":                               0,
		"minecraft:stone[legacy_data=0]":              1,
		"minecraft:torch[legacy_data=5]":              2,
		"minecraft:stone_brick_stairs[legacy_data=4]": 3,
	}}
	pal, _ := spongePalette(sd)
	for _, s := range pal {
		if strings.Contains(s, "[legacy_data") || strings.Contains(s, "unknown") {
			t.Fatalf("流式导入调色板仍含非法状态: %q", s)
		}
	}
	if len(pal) != 4 || pal[1] != "minecraft:stone" {
		t.Fatalf("unexpected palette: %q", pal)
	}
}

func TestLegacyDataPseudoStates(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"minecraft:torch[legacy_data=5]", `minecraft:torch["torch_facing_direction"="top"]`},
		{"minecraft:torch[legacy_data=1]", `minecraft:torch["torch_facing_direction"="west"]`},
		{"minecraft:torch[legacy_data=2]", `minecraft:torch["torch_facing_direction"="east"]`},
		{"minecraft:stone[legacy_data=0]", "minecraft:stone"},
		{"minecraft:stone_brick_stairs[legacy_data=4]", `minecraft:stone_brick_stairs["upside_down_bit"=true,"weirdo_direction"=0]`},
		{"minecraft:smooth_stone_slab[legacy_data=12]", `minecraft:smooth_stone_slab["minecraft:vertical_half"="bottom"]`},
		{"minecraft:smooth_stone_slab[legacy_data=4]", `minecraft:smooth_stone_slab["minecraft:vertical_half"="bottom"]`},
		{"minecraft:smooth_stone_slab[legacy_data=8]", `minecraft:smooth_stone_slab["minecraft:vertical_half"="bottom"]`},
	}
	for _, c := range cases {
		got := modernizeBlock(c.raw, "")
		if got != c.want {
			t.Errorf("modernizeBlock(%q)=%q want %q", c.raw, got, c.want)
		}
		if strings.Contains(got, "legacy_data") || strings.Contains(got, "unknown") {
			t.Errorf("unsafe pseudo-state leaked: %q", got)
		}
	}
}
