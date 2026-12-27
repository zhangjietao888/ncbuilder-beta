package dial

import "testing"

func TestCommandBlockPolicyDefaultStagingAndExplicitExactAreDistinct(t *testing.T) {
	cases := []struct {
		name                   string
		m                      map[string]any
		exact, redstone, first bool
	}{
		{"default forces safe staging", map[string]any{"auto": int8(1), "ExecuteOnFirstTick": int8(1)}, false, true, false},
		{"exact auto off needs redstone", map[string]any{"auto": int8(0), "ExecuteOnFirstTick": int8(1)}, true, true, true},
		{"exact auto on does not need redstone", map[string]any{"auto": int8(1), "ExecuteOnFirstTick": int8(0)}, true, false, false},
		{"conditional is not auto", map[string]any{"LPCondionalMode": int8(1), "ExecuteOnFirstTick": int8(1)}, true, true, true},
		{"legacy Auto casing", map[string]any{"Auto": uint8(1)}, true, false, false},
	}
	for _, c := range cases {
		r, f := commandBlockPolicy(c.m, c.exact)
		if r != c.redstone || f != c.first {
			t.Errorf("%s: got needsRedstone=%v firstTick=%v want %v/%v", c.name, r, f, c.redstone, c.first)
		}
	}
}
