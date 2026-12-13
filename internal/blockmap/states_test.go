package blockmap

import "testing"

func TestModernBlock(t *testing.T) {
	cases := []struct {
		name   string
		states map[string]any
		want   string
	}{
		// 台阶：按材质拆
		{"minecraft:stone_block_slab", map[string]any{"stone_slab_type": "sandstone"}, "minecraft:sandstone_slab"},
		{"minecraft:stone_block_slab", map[string]any{"stone_slab_type": "smooth_stone"}, "minecraft:smooth_stone_slab"},
		{"minecraft:double_stone_block_slab", map[string]any{"stone_slab_type": "quartz"}, "minecraft:quartz_double_slab"},
		{"minecraft:stone_block_slab2", map[string]any{"stone_slab_type_2": "prismarine_rough"}, "minecraft:prismarine_slab"},
		{"minecraft:stone_block_slab4", map[string]any{"stone_slab_type_4": "stone"}, "minecraft:normal_stone_slab"},
		// 石砖
		{"minecraft:stonebrick", map[string]any{"stone_brick_type": "mossy"}, "minecraft:mossy_stone_bricks"},
		{"minecraft:stonebrick", map[string]any{"stone_brick_type": "default"}, "minecraft:stone_bricks"},
		{"minecraft:stonebrick", map[string]any{"stone_brick_type": "chiseled"}, "minecraft:chiseled_stone_bricks"},
		// 石英
		{"minecraft:quartz_block", map[string]any{"chisel_type": "smooth"}, "minecraft:smooth_quartz"},
		{"minecraft:quartz_block", map[string]any{"chisel_type": "lines"}, "minecraft:quartz_pillar"},
		{"minecraft:quartz_block", map[string]any{"chisel_type": "default"}, "minecraft:quartz_block"},
		// light_block
		{"minecraft:light_block", map[string]any{"block_light_level": 15}, "minecraft:light_block_15"},
		{"minecraft:light_block", map[string]any{"block_light_level": "0"}, "minecraft:light_block_0"},
		// 纯改名
		{"minecraft:grass", nil, "minecraft:short_grass"},
		{"minecraft:log", nil, "minecraft:oak_log"},
		{"minecraft:wool", nil, "minecraft:white_wool"},
		{"minecraft:web", nil, "minecraft:web"},             // 没改名
		{"minecraft:noteblock", nil, "minecraft:noteblock"}, // 没改名
		{"minecraft:stone", nil, "minecraft:stone"},         // 没改名
	}
	for _, c := range cases {
		got, _ := ModernBlock(c.name, c.states)
		if got != c.want {
			t.Errorf("ModernBlock(%s, %v) = %s, 期望 %s", c.name, c.states, got, c.want)
		}
	}
}

func TestModernBlockDoor(t *testing.T) {
	// 注意 wooden_door 这个名字在 Bedrock 1.26.30 的基准里还在（oak_door 反而不在），
	// 所以这里只验证方向字段的转换，名字应保持原样。
	got, st := ModernBlock("minecraft:wooden_door", map[string]any{"direction": 1, "open_bit": true})
	if got != "minecraft:wooden_door" {
		t.Errorf("门名 = %s, 期望保持 minecraft:wooden_door", got)
	}
	if st["minecraft:cardinal_direction"] != "west" {
		t.Errorf("方向 = %v, 期望 west", st["minecraft:cardinal_direction"])
	}
	if _, ok := st["direction"]; ok {
		t.Error("老的 direction 应该被删掉")
	}
	if st["open_bit"] != true {
		t.Error("open_bit 应该保留")
	}
}
