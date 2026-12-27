package building

import (
	"path/filepath"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// The repository's Standard_Attack_Sample5 world is a compact offline exam
// fixture: block storage alone is not enough because it carries command blocks,
// containers, signs and other block actors with raw Bedrock NBT.
func TestStandardAttackMcworldKeepsAllBlockEntities(t *testing.T) {
	path := filepath.Join("..", "..", "cmd", "a", "testdata",
		"Standard_Attack_Sample5@[0,-64,0]~[133,-58,54].mcworld")
	v, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if v.Width != 134 || v.Height != 7 || v.Length != 55 || v.Blocks() != 10903 {
		t.Fatalf("unexpected world geometry: %dx%dx%d blocks=%d", v.Width, v.Height, v.Length, v.Blocks())
	}
	want := map[string]int{"command_block": 82, "container": 523, "other": 191, "sign": 103}
	got := map[string]int{}
	for _, nb := range v.NBT {
		got[nb.Kind]++
		if nb.X < 0 || nb.X >= v.Width || nb.Y < 0 || nb.Y >= v.Height || nb.Z < 0 || nb.Z >= v.Length {
			t.Fatalf("block entity outside volume: (%d,%d,%d) %s", nb.X, nb.Y, nb.Z, nb.Name)
		}
		if len(nb.Raw) == 0 {
			t.Fatalf("block entity lost raw NBT: (%d,%d,%d) %s", nb.X, nb.Y, nb.Z, nb.Name)
		}
		var root map[string]any
		if err := nbt.UnmarshalEncoding(nb.Raw, &root, nbt.LittleEndian); err != nil {
			t.Fatalf("invalid block entity NBT at (%d,%d,%d) %s: %v", nb.X, nb.Y, nb.Z, nb.Name, err)
		}
		if id, _ := root["id"].(string); id == "" {
			t.Fatalf("block entity missing id at (%d,%d,%d) %s", nb.X, nb.Y, nb.Z, nb.Name)
		}
	}
	if len(v.NBT) != 899 {
		t.Fatalf("block entity count=%d want899 (%v)", len(v.NBT), got)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("kind %s count=%d want%d", k, got[k], n)
		}
	}
}

// The exam save is also a container-fidelity fixture. Count the metadata
// reachable below block-entity Items so future changes cannot silently regard a
// plain item id/count replay as a complete NBT restoration.
func TestStandardAttackContainerMetadataInventory(t *testing.T) {
	path := filepath.Join("..", "..", "cmd", "a", "testdata",
		"Standard_Attack_Sample5@[0,-64,0]~[133,-58,54].mcworld")
	v, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var items, tagged, display, ench, lore int
	ids := map[string]int{}
	for _, be := range v.NBT {
		var root map[string]any
		if err := nbt.UnmarshalEncoding(be.Raw, &root, nbt.LittleEndian); err != nil {
			t.Fatal(err)
		}
		if id, _ := root["id"].(string); id != "" {
			ids[id]++
		}
		arr, _ := root["Items"].([]any)
		for _, raw := range arr {
			entry, _ := raw.(map[string]any)
			if entry == nil {
				continue
			}
			items++
			tag, _ := entry["tag"].(map[string]any)
			if tag == nil {
				continue
			}
			tagged++
			if _, ok := tag["ench"]; ok {
				ench++
			}
			if d, ok := tag["display"].(map[string]any); ok {
				display++
				if _, ok := d["Lore"]; ok {
					lore++
				}
			}
		}
	}
	for id, want := range map[string]int{
		"Banner": 59, "Barrel": 106, "BlastFurnace": 4, "BrewingStand": 108,
		"Chest": 169, "CommandBlock": 82, "Comparator": 32, "Crafter": 26,
		"Dispenser": 4, "Dropper": 4, "Furnace": 4, "HangingSign": 53,
		"Hopper": 6, "Jukebox": 12, "Lectern": 70, "ShulkerBox": 90,
		"Sign": 50, "Smoker": 2, "StructureBlock": 18,
	} {
		if ids[id] != want {
			t.Errorf("actor %s=%d want%d", id, ids[id], want)
		}
	}
	for name, got := range map[string]struct{ got, want int }{
		"Items": {items, 8850}, "tagged": {tagged, 8434}, "display": {display, 5636},
		"ench": {ench, 657}, "Lore": {lore, 4660},
	} {
		if got.got != got.want {
			t.Errorf("container metadata %s=%d want%d", name, got.got, got.want)
		}
	}
}
