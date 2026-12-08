package dial

import (
	"os"
	"testing"
)

func TestHopperReal(t *testing.T) {
	blob, err := os.ReadFile("testdata/hopper_6_items.tag")
	if err != nil {
		t.Skip("没有样本")
	}
	items, ok := containerItemsFromTail(string(blob), false)
	if !ok {
		t.Fatal("漏斗的 __tag 应该能解")
	}
	t.Logf("解出 %d 件", len(items))
	slots := map[uint8]bool{}
	for i, it := range items {
		m := it.(map[string]any)
		name, _ := m["Name"].(string)
		slot, _ := m["Slot"].(uint8)
		if name == "" {
			t.Fatalf("第 %d 件没有名字", i)
		}
		if slots[slot] {
			t.Fatalf("槽位 %d 重复", slot)
		}
		slots[slot] = true
	}
	if len(items) < 5 {
		t.Fatalf("漏斗至少 5 件，解出 %d", len(items))
	}
}
