package dial

import "testing"

// 2026-12-18 复现的崩溃：
//
//	panic: nbt: value type int8 (Slot) cannot be translated to an NBT tag
//
// 触发点是 40 号指令拼的容器 Items：类型是 []map[string]any，
// Count / Slot 是 int8。toEncodable 原来只递归 []any / map[string]any，
// 这种切片整块透传给 NBT 编码器，遇到 int8 就 panic。
func TestToEncodableItemsSliceOfMap(t *testing.T) {
	m := map[string]any{
		"id": "Chest",
		"Items": []map[string]any{
			{"Name": "minecraft:diamond", "Count": int8(5), "Slot": int8(2), "Damage": int16(0)},
		},
	}
	out, ok := toEncodable(m).(map[string]any)
	if !ok {
		t.Fatal("toEncodable 应返回 map[string]any")
	}
	items, ok := out["Items"].([]any)
	if !ok {
		t.Fatalf("Items 应转成 []any，实际 %T", out["Items"])
	}
	it, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("Items[0] 应是 map，实际 %T", items[0])
	}
	if _, ok := it["Count"].(uint8); !ok {
		t.Fatalf("Count 应是 uint8，实际 %T", it["Count"])
	}
	if _, ok := it["Slot"].(uint8); !ok {
		t.Fatalf("Slot 应是 uint8，实际 %T", it["Slot"])
	}
	if it["Slot"] != uint8(2) {
		t.Fatalf("Slot 值不对: %v", it["Slot"])
	}
	if _, ok := it["Damage"].(int16); !ok {
		t.Fatalf("Damage 应保持 int16，实际 %T", it["Damage"])
	}
}
