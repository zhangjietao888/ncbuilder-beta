package dial

// 真实的多件容器样本回归：线上抓到的 27 件物品箱子（__tag 3996 字节）。
// 这条样本里单件记录长度是 varint（8f 1f = 3983 字节），按 u8 读会整块解崩。

import (
	"os"
	"testing"
)

func TestContainerItemsManyReal(t *testing.T) {
	blob, err := os.ReadFile("testdata/chest_27_items.tag")
	if err != nil {
		t.Fatalf("读样本失败: %v", err)
	}
	items, ok := containerItemsFromTail(string(blob), false)
	if !ok {
		t.Fatal("27 件物品的容器应该能解")
	}
	if len(items) < 20 {
		t.Fatalf("解出 %d 件，样本应该 >= 20 件", len(items))
	}
	// 每件都要有名字 / 数量 / 槽位
	slots := map[uint8]bool{}
	for i, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			t.Fatalf("第 %d 件不是 map", i)
		}
		name, _ := m["Name"].(string)
		if name == "" {
			t.Fatalf("第 %d 件没有名字", i)
		}
		if _, ok := m["Count"].(uint8); !ok {
			t.Fatalf("第 %d 件数量类型不对: %T", i, m["Count"])
		}
		slot, _ := m["Slot"].(uint8)
		if slots[slot] {
			t.Fatalf("槽位 %d 重复", slot)
		}
		slots[slot] = true
	}
	t.Logf("解出 %d 件，槽位 %d 个", len(items), len(slots))
}
