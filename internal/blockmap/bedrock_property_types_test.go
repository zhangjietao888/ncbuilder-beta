package blockmap

import "testing"

func TestEmbeddedMappingRestoresBooleanPropertyTypes(t *testing.T) {
	load()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	cases := []struct {
		block, prop string
		want        bool
	}{
		{"minecraft:waxed_weathered_cut_copper_stairs", "upside_down_bit", true},
		{"minecraft:waxed_weathered_cut_copper_stairs", "weirdo_direction", false},
		{"minecraft:cherry_door", "door_hinge_bit", true},
		{"minecraft:cherry_door", "open_bit", true},
		{"minecraft:barrel", "open_bit", true},
		{"minecraft:lantern", "hanging", true},
		{"minecraft:hay_block", "deprecated", true},
	}
	for _, c := range cases {
		found := false
		for _, b := range mapping.RIDToMCBlock {
			if b == nil || b.Name != c.block {
				continue
			}
			v, ok := b.Properties[c.prop]
			if !ok {
				continue
			}
			found = true
			_, isBool := v.(bool)
			if isBool != c.want {
				t.Errorf("%s.%s type=%T value=%v, wantBoolean=%v", c.block, c.prop, v, v, c.want)
			}
			break
		}
		if !found {
			t.Errorf("missing property %s.%s", c.block, c.prop)
		}
	}
}

func TestBooleanStatePropertyDoesNotTreatBitfieldsAsBool(t *testing.T) {
	for _, k := range []string{"upside_down_bit", "open_bit", "head_piece_bit", "hanging", "waterlogged"} {
		if !BooleanStateProperty(k) {
			t.Errorf("%s should be boolean", k)
		}
	}
	for _, k := range []string{"weirdo_direction", "direction", "vine_direction_bits", "growth", "pillar_axis"} {
		if BooleanStateProperty(k) {
			t.Errorf("%s should not be boolean", k)
		}
	}
}
