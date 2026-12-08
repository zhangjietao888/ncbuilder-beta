package main

// 本地验证：从 sample5.mcworld 里找出所有 brewing_stand 方块实体，
// 检查它们的 Items 里有没有 Slot=4（燃料槽），以及解析路径是否走得通。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nc/internal/building"
	"nc/internal/nbtx"
)

func TestBrewSlot4Detect(t *testing.T) {
	p := filepath.Join(os.Getenv("LOCALAPPDATA"), "nc", "assets", "sample5@[0,-64,0]~[133,-58,54].mcworld")
	if _, err := os.Stat(p); err != nil {
		t.Skip("找不到测试存档")
	}
	v, err := building.Open(p)
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	brew, withSlot4, decodeFail, itemsFail := 0, 0, 0, 0
	for _, nb := range v.NBT {
		name := strings.ToLower(nb.Name)
		if !strings.Contains(name, "brewing_stand") {
			continue
		}
		brew++
		m, err := nbtx.DecodeLittleEndian(nb.Raw)
		if err != nil {
			decodeFail++
			if decodeFail <= 2 {
				t.Logf("解码失败 @(%d,%d,%d): %v", nb.X, nb.Y, nb.Z, err)
			}
			continue
		}
		mm, ok := m.(map[string]any)
		if !ok {
			t.Logf("不是 map @(%d,%d,%d): %T", nb.X, nb.Y, nb.Z, m)
			continue
		}
		items, ok := mm["Items"].([]any)
		if !ok {
			itemsFail++
			if itemsFail <= 2 {
				t.Logf("Items 类型 @(%d,%d,%d): %T", nb.X, nb.Y, nb.Z, mm["Items"])
			}
			continue
		}
		for _, it := range items {
			im, _ := it.(map[string]any)
			if im == nil {
				continue
			}
			if s, ok := toInt(im["Slot"]); ok && s == 4 {
				withSlot4++
				if withSlot4 <= 3 {
					nm, _ := im["Name"].(string)
					t.Logf("燃料槽 @(%d,%d,%d) = %s", nb.X, nb.Y, nb.Z, nm)
				}
				break
			}
		}
	}
	t.Logf("酿造台 %d 个，其中带 Slot4 %d 个；解码失败 %d；Items 类型问题 %d",
		brew, withSlot4, decodeFail, itemsFail)
	if brew == 0 {
		t.Fatalf("一个酿造台都没找到")
	}
	if withSlot4 == 0 {
		t.Fatalf("找到了酿造台但没有一个有 Slot4（解析路径有问题）")
	}
}

func TestNameMatch(t *testing.T) {
	name := `minecraft:brewing_stand["brewing_stand_slot_a_bit"=false]`
	lower := strings.ToLower(name)
	in := strings.Contains(lower, "brewing_stand")
	t.Logf("name=%q contains brewing_stand=%v", name, in)
	if !in {
		t.Fatalf("名称匹配失败")
	}
}
