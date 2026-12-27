package nbtx

import "testing"

func TestCompareSubsetCommandBlock(t *testing.T) {
	want := map[string]any{
		"id": "CommandBlock", "Command": "say hello", "conditionalMode": uint8(0),
		"LastOutput": "old", "SuccessCount": uint8(9),
	}
	got := map[string]any{
		"id": "CommandBlock", "Command": "say hello", "conditionalMode": int8(0),
		"LastOutput": "runtime changed", "SuccessCount": int32(0),
	}
	diffs := CompareSubset(want, got, map[string]bool{"LastOutput": true, "SuccessCount": true})
	if len(diffs) != 0 {
		t.Fatalf("volatile fields or numeric widening reported: %v", diffs)
	}
}

func TestCompareSubsetReportsMissingMismatchedAndContainerItem(t *testing.T) {
	want := map[string]any{
		"Command": "say hello",
		"Items": []any{map[string]any{"Name": "minecraft:diamond_sword", "Count": uint8(1),
			"tag": map[string]any{"display": map[string]any{"Name": "Excalibur"}}}},
	}
	got := map[string]any{
		"Command": "say goodbye",
		"Items": []any{map[string]any{"Name": "minecraft:diamond_sword", "Count": int8(1),
			"tag": map[string]any{"display": map[string]any{"Name": "Sword"}}}},
	}
	diffs := CompareSubset(want, got, nil)
	if len(diffs) != 2 || diffs[0].Path != "Command" || diffs[1].Path != "Items[0].tag.display.Name" {
		t.Fatalf("unexpected diffs: %v", diffs)
	}
	missing := CompareSubset(map[string]any{"TickDelay": uint32(0)}, map[string]any{}, nil)
	if len(missing) != 1 || missing[0].Path != "TickDelay" {
		t.Fatalf("missing field not reported: %v", missing)
	}
}
