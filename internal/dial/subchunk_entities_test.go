package dial

// 子区块尾巴 -> 容器物品 的解析回归（样本来自线上抓包，见 mcworld/testdata）。

import (
	"fmt"
	"testing"
)

func TestContainerItemsFromTail(t *testing.T) {
	// 线上抓到的 Chest __tag：1 个苹果，Count=3，Slot=0
	chest := "\x00\x01\x00\x00\x01\x00\x00\x00\x00\x00" +
		"\x19\x00\x0f" + "minecraft:apple" + "\x03\x00\x00\x00" + "\x00" + "\x0a\x00\x00\x00"
	items, ok := containerItemsFromTail(chest, false)
	if !ok || len(items) != 1 {
		t.Fatalf("ok=%v items=%d", ok, len(items))
	}
	m := items[0].(map[string]any)
	if m["Name"] != "minecraft:apple" || m["Count"] != uint8(3) || m["Slot"] != uint8(0) {
		t.Fatalf("解析结果不对: %v", m)
	}

	// 线上抓到的 Barrel __tag：1 颗钻石，Count=5，Slot=2
	barrel := "\x00\x01\x00\x00\x01\x00\x00\x00\x00\x00" +
		"\x1b\x02\x11" + "minecraft:diamond" + "\x05\x00\x00\x00" + "\x00" + "\x0a\x00\x00\x00"
	items, ok = containerItemsFromTail(barrel, false)
	if !ok || len(items) != 1 {
		t.Fatalf("ok=%v items=%d", ok, len(items))
	}
	m = items[0].(map[string]any)
	if m["Name"] != "minecraft:diamond" || m["Count"] != uint8(5) || m["Slot"] != uint8(2) {
		t.Fatalf("解析结果不对: %v", m)
	}

	// 空容器（没物品记录）：解出 0 件但结构合法
	empty := "\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00"
	if _, ok := containerItemsFromTail(empty, false); !ok {
		t.Fatal("空容器应该也认（0 件物品）")
	}

	// 垃圾数据不能崩
	for _, junk := range []string{"", "\x00", "abcdefghijklmnop", "\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff"} {
		if items, ok := containerItemsFromTail(junk, false); ok && len(items) > 0 {
			t.Fatalf("垃圾数据被当成了物品: %q -> %v", junk, items)
		}
	}
}

func TestTailEntityNBT(t *testing.T) {
	_ = fmt.Sprint()
}
