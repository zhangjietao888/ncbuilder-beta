package dial

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"nc/internal/building"
)

func TestContainerFidelityPlainAndComplexItems(t *testing.T) {
	plain := map[string]any{"Items": []any{
		map[string]any{"Name": "minecraft:stone", "Count": uint8(3), "Slot": int32(0)},
	}}
	if got := InspectContainerNBT(plain); got.Lossy() || got.DegradationNotice() != "" {
		t.Fatalf("plain item reported as lossy: %+v", got)
	}
	complex := map[string]any{"Items": []any{
		map[string]any{"Name": "minecraft:shulker_box", "Count": uint8(1), "tag": map[string]any{
			"display": map[string]any{"Name": "§a补给箱", "Lore": []any{"备注"}},
			"ench":    []any{map[string]any{"id": int16(26), "lvl": int16(1)}},
			"Items":   []any{map[string]any{"Name": "minecraft:apple", "Count": uint8(2)}},
		}},
	}}
	got := InspectContainerNBT(complex)
	if got.Items != 1 || got.Tagged != 1 || got.CustomNamed != 1 || got.Enchanted != 1 || got.WithLore != 1 || got.NestedItems != 1 {
		t.Fatalf("unexpected fidelity counters: %+v", got)
	}
	notice := got.DegradationNotice()
	for _, want := range []string{"1/1", "改名1", "附魔1", "Lore1", "嵌套物品1"} {
		if !strings.Contains(notice, want) {
			t.Errorf("notice %q missing %q", notice, want)
		}
	}
}

func TestStandardAttackContainerFidelityInventory(t *testing.T) {
	path := filepath.Join("..", "..", "cmd", "a", "testdata",
		"Standard_Attack_Sample5@[0,-64,0]~[133,-58,54].mcworld")
	v, err := building.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var total ContainerFidelity
	for _, be := range v.NBT {
		var root map[string]any
		if err := nbt.UnmarshalEncoding(be.Raw, &root, nbt.LittleEndian); err != nil {
			t.Fatal(err)
		}
		got := InspectContainerNBT(root)
		total.Items += got.Items
		total.Tagged += got.Tagged
		total.CustomNamed += got.CustomNamed
		total.Enchanted += got.Enchanted
		total.WithLore += got.WithLore
		total.NestedItems += got.NestedItems
	}
	if total.Items != 8850 || total.Tagged != 8434 || total.Enchanted != 657 || total.WithLore != 4660 {
		t.Fatalf("exam metadata inventory changed: %+v", total)
	}
	if total.CustomNamed == 0 || total.NestedItems == 0 || !total.Lossy() {
		t.Fatalf("complex metadata not recognized: %+v", total)
	}
}
