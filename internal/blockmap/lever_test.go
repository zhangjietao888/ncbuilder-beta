package blockmap

import "testing"

func TestLeverDirectionNormalization(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{uint8(0), "down_east_west"}, {uint8(1), "east"}, {uint8(2), "west"}, {uint8(3), "south"},
		{uint8(4), "north"}, {uint8(5), "up_north_south"}, {uint8(6), "up_east_west"}, {uint8(7), "down_north_south"},
		{"up_east_west", "up_east_west"},
	}
	for _, c := range cases {
		got := CompleteBedrockStates("minecraft:lever", map[string]any{"facing_direction": c.in, "open_bit": true})
		if got["lever_direction"] != c.want {
			t.Errorf("lever %v => %v, want %s", c.in, got["lever_direction"], c.want)
		}
		if _, bad := got["facing_direction"]; bad {
			t.Errorf("legacy facing_direction was not removed: %#v", got)
		}
		if got["open_bit"] != true {
			t.Errorf("open_bit true => %#v, want typed bool true", got["open_bit"])
		}
	}
}
