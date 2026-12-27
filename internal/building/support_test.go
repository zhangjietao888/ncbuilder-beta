package building

import (
	"strings"
	"testing"
)

func TestPlacementPriorityRecognizesFragileBlocksAndUpperHalves(t *testing.T) {
	for _, name := range []string{"minecraft:dandelion", "minecraft:wheat[\"growth\"=7]", `minecraft:bed["direction"=1,"head_piece_bit"=false,"occupied_bit"=false]`, `minecraft:dark_oak_door["upper_block_bit"=false]`} {
		if !IsAttached(name) {
			t.Errorf("missing support priority for %s", name)
		}
	}
	if NeedsAttachedSupport("minecraft:dandelion") {
		t.Error("ground flower incorrectly requires another attached half")
	}
	for _, name := range []string{`minecraft:dark_oak_door["upper_block_bit"=true]`, `minecraft:bed["direction"=1,"head_piece_bit"=true,"occupied_bit"=false]`} {
		if !NeedsAttachedSupport(name) {
			t.Errorf("upper half not deferred: %s", name)
		}
	}
}

func TestCropAgeAndDoorHalfAreNotCollapsed(t *testing.T) {
	if got := modernizeBlock("minecraft:wheat", `["age":7]`); got != `minecraft:wheat["growth"=7]` {
		t.Errorf("wheat=%q", got)
	}
	lower := modernizeBlock("minecraft:dark_oak_door", `["half":"lower"]`)
	upper := modernizeBlock("minecraft:dark_oak_door", `["half":"upper"]`)
	if !strings.Contains(lower, `"upper_block_bit"=false`) || !strings.Contains(upper, `"upper_block_bit"=true`) {
		t.Errorf("door halves collapsed: lower=%q upper=%q", lower, upper)
	}
}

func TestPrepareSupportBlocksPlacesFarmlandBelowWheat(t *testing.T) {
	v := &Volume{Width: 1, Height: 2, Length: 1, Palette: []string{"", "minecraft:grass_block", "minecraft:wheat[age=7]"}, Index: []int32{1, 2}}
	PrepareSupportBlocks(v)
	if got := paletteName(v, int(v.IndexAt(0, 0, 0))); got != `farmland ["moisturized_amount"=7]` {
		t.Fatalf("support=%q", got)
	}
	if got := paletteName(v, int(v.IndexAt(0, 1, 0))); !strings.HasPrefix(got, "wheat[") {
		t.Fatalf("crop changed: %q", got)
	}
}
