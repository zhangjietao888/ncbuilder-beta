package blockmap

import "testing"

func TestGodCraftBlockTable(t *testing.T) {
	if got := len(godcraftBlockIDs); got != 1463 {
		t.Fatalf("GodCraft vanilla block count = %d, want 1463", got)
	}
	cases := map[string]string{
		"minecraft:coal_ore":         "coal_ore",
		"minecraft:COAL_ORE":         "coal_ore",
		"Coal Ore":                   "coal_ore",
		"minecraft:oak-hanging_sign": "oak_hanging_sign",
	}
	for in, want := range cases {
		got, ok := VanillaBlockNumericID(in)
		if !ok {
			if CanonicalCommandBlockID(in) == "" {
				t.Errorf("%q did not normalize to a known block", in)
			}
			continue
		}
		if CanonicalCommandBlockID(in) != want {
			t.Errorf("CanonicalCommandBlockID(%q) = %q, want %q", in, CanonicalCommandBlockID(in), want)
		}
		_ = got
	}
	if id, ok := VanillaBlockNumericID("minecraft:coal_ore"); !ok || id != 16 {
		t.Errorf("coal_ore numeric id = %d, %v; want 16,true", id, ok)
	}
	stairs := CompleteBedrockStates("minecraft:light_blue_wool_stairs", map[string]any{})
	if stairs["upside_down_bit"] == nil || stairs["weirdo_direction"] == nil {
		t.Errorf("new wool stairs missing default states: %#v", stairs)
	}
	slab := CompleteBedrockStates("minecraft:red_concrete_slab", map[string]any{})
	if slab["minecraft:vertical_half"] != "bottom" {
		t.Errorf("new concrete slab missing vertical_half: %#v", slab)
	}
	log := CompleteBedrockStates("minecraft:stripped_poplar_log", map[string]any{})
	if log["pillar_axis"] == nil {
		t.Errorf("stripped poplar log missing pillar_axis: %#v", log)
	}
}
