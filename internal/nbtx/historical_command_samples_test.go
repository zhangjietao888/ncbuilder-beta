package nbtx

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func historicalNumber(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	switch v := m[key].(type) {
	case int8:
		return int64(v)
	case uint8:
		return int64(v)
	case int16:
		return int64(v)
	case int32:
		return int64(v)
	case int64:
		return v
	}
	t.Fatalf("%s has unexpected type %T", key, m[key])
	return 0
}

// These files are slices of the service's historical BlockActorData payloads.
// Unlike exported world NBT (LittleEndian), network payloads use
// NetworkLittleEndian with varint string lengths. They show that auto,
// LPRedstoneMode and conditional fields are independent and must not be
// synthesized from each other. They are protocol facts, not a claim that the
// experiment which generated them restored all settings correctly.
func TestHistoricalNetworkActorSamplesAreDecodable(t *testing.T) {
	cases := []struct {
		file, command               string
		auto, redstone, conditional int64
		firstTick, trackOutput      int64
	}{
		{"command_auto_with_text.nbt", "][(⁆(−×+→=[]=→×(÷>→<(–]→|−(=>¦>⁆<<<]", 1, 0, 0, 0, 0},
		{"repeating_first_tick.nbt", "/YoRHa", 0, 0, 0, 1, 0},
		{"repeating_auto_first_tick.nbt", "/YoRHa", 1, 0, 0, 1, 0},
		{"repeating_auto_track_empty.nbt", "", 1, 0, 0, 0, 1},
	}
	for _, c := range cases {
		data, err := os.ReadFile(filepath.Join("testdata", "historical_actors", c.file))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := nbt.UnmarshalEncoding(data, &m, nbt.NetworkLittleEndian); err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if m["id"] != "CommandBlock" || m["Command"] != c.command {
			t.Errorf("%s id/command mismatch: %q %q", c.file, m["id"], m["Command"])
		}
		for key, want := range map[string]int64{
			"auto": c.auto, "LPRedstoneMode": c.redstone, "LPCondionalMode": c.conditional,
			"ExecuteOnFirstTick": c.firstTick, "TrackOutput": c.trackOutput,
		} {
			if got := historicalNumber(t, m, key); got != want {
				t.Errorf("%s %s=%d want%d", c.file, key, got, want)
			}
		}
	}
}
