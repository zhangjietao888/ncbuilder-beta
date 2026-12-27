package building

import "testing"

func TestParseBDXStates(t *testing.T) {
	cases := []struct {
		in   string
		want map[string]any
	}{
		{"[]", map[string]any{}},
		{"", map[string]any{}},
		{`["color": "orange"]`, map[string]any{"color": "orange"}},
		{`["facing_direction": 2]`, map[string]any{"facing_direction": 2}},
		{`["top_slot_bit": true, "stone_slab_type": "sandstone"]`,
			map[string]any{"top_slot_bit": true, "stone_slab_type": "sandstone"}},
	}
	for _, c := range cases {
		got := parseBDXStates(c.in)
		if len(got) != len(c.want) {
			t.Errorf("parseBDXStates(%q) 长度 %d, 期望 %d (%v)", c.in, len(got), len(c.want), got)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("parseBDXStates(%q)[%s] = %v, 期望 %v", c.in, k, got[k], v)
			}
		}
	}
}

func TestModernizeBlock(t *testing.T) {
	cases := []struct {
		name, states, want string
	}{
		// 台阶：名字要按材质拆，材质字段要消失
		{"stone_block_slab", `["stone_slab_type": "sandstone", "top_slot_bit": 0]`,
			`minecraft:sandstone_slab["minecraft:vertical_half"="bottom"]`},
		{"double_stone_block_slab", `["stone_slab_type": "quartz"]`,
			`minecraft:quartz_double_slab["minecraft:vertical_half"="bottom"]`},
		// 石砖
		{"stonebrick", `["stone_brick_type": "mossy"]`, `minecraft:mossy_stone_bricks`},
		// 石英
		{"quartz_block", `["chisel_type": "lines"]`, `minecraft:quartz_pillar["pillar_axis"="y"]`},
		// light_block
		{"light_block", `["block_light_level": 15]`, `minecraft:light_block_15`},
		// 普通改名 + 状态保留
		{"grass", `["grass_type": "normal"]`, `minecraft:short_grass["grass_type"="normal"]`},

		// 1.20/1.21 扁平化：类型状态被拆成独立方块名，状态本身要消失。
		// 这几条以前期望「保留状态」，那个期望是错的 —— 服务端不认 old_log_type /
		// stone_type 这些键，带上去 setblock 直接失败。
		{"log", `["old_log_type": "oak"]`, `minecraft:oak_log["pillar_axis"="y"]`},
		{"stone", `["stone_type": "stone"]`, `minecraft:stone`},
		{"stone", `["stone_type": "granite"]`, `minecraft:granite`},
		{"dirt", `["dirt_type": "normal"]`, `minecraft:dirt`},
		{"dirt", `["dirt_type": "coarse"]`, `minecraft:coarse_dirt`},
		{"planks", `["wood_type": "spruce"]`, `minecraft:spruce_planks`},
		{"stained_hardened_clay", `["color": "lime"]`, `minecraft:lime_terracotta`},
		{"wool", `["color": "red"]`, `minecraft:red_wool`},
		{"light_block_placeholder", `[]`, `minecraft:light_block_placeholder`},
		// 已删除
		{"chemistry_table", `[]`, ``},
	}
	for _, c := range cases {
		got := modernizeBlock(c.name, c.states)
		if got != c.want {
			t.Errorf("modernizeBlock(%s, %s) = %s, 期望 %s", c.name, c.states, got, c.want)
		}
	}
}

func TestStandardStairCanonicalStateUsesBooleanLiterals(t *testing.T) {
	// NetEase accepts canonical stair states when boolean properties are written
	// as true/false. Numeric 1/0 was the reason the whole command was rejected.
	got := modernizeBlock("spruce_stairs", `["upside_down_bit":0,"weirdo_direction":1]`)
	want := `minecraft:spruce_stairs["upside_down_bit"=false,"weirdo_direction"=1]`
	if got != want {
		t.Fatalf("spruce stair state=%q want %q", got, want)
	}
}

func TestBedrockBooleanStatesAreTrueFalseNotNumeric(t *testing.T) {
	cases := []struct{ name, states, want string }{
		{"minecraft:lantern", `["hanging":true]`, `minecraft:lantern["hanging"=true]`},
		{"minecraft:hay_block", `["deprecated":false,"pillar_axis":"y"]`, `minecraft:hay_block["pillar_axis"="y"]`},
		{"minecraft:dirt_path", `[]`, `minecraft:grass_path`},
		{"minecraft:red_bed", `["facing":"west","part":"head"]`, `minecraft:bed["direction"=1,"head_piece_bit"=true,"occupied_bit"=false]`},
		{"minecraft:potted_cherry_sapling", `[]`, `minecraft:flower_pot`},
	}
	for _, c := range cases {
		if got := modernizeBlock(c.name, c.states); got != c.want {
			t.Errorf("modernizeBlock(%s,%s)=%q want %q", c.name, c.states, got, c.want)
		}
	}
}
