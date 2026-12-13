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
			`minecraft:sandstone_slab["top_slot_bit"=0]`},
		{"double_stone_block_slab", `["stone_slab_type": "quartz"]`,
			`minecraft:quartz_double_slab`},
		// 石砖
		{"stonebrick", `["stone_brick_type": "mossy"]`, `minecraft:mossy_stone_bricks`},
		// 石英
		{"quartz_block", `["chisel_type": "lines"]`, `minecraft:quartz_pillar`},
		// light_block
		{"light_block", `["block_light_level": 15]`, `minecraft:light_block_15`},
		// 普通改名 + 状态保留
		{"grass", `["grass_type": "normal"]`, `minecraft:short_grass["grass_type"="normal"]`},
		{"log", `["old_log_type": "oak"]`, `minecraft:oak_log["old_log_type"="oak"]`},
		// 不改名的
		{"stone", `["stone_type": "stone"]`, `minecraft:stone["stone_type"="stone"]`},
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
