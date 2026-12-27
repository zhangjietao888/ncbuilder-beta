package dial

import "fmt"

// ContainerFidelity summarizes what the default replaceitem path can restore.
// replaceitem only carries item id, count and Damage. Every non-empty item tag
// is therefore data that the default path cannot reproduce.
type ContainerFidelity struct {
	Items       int
	Tagged      int
	CustomNamed int
	Enchanted   int
	WithLore    int
	NestedItems int
}

// Lossy reports whether replaying only id/count/Damage discards item metadata.
func (f ContainerFidelity) Lossy() bool { return f.Tagged > 0 }

// InspectContainerNBT reads the actor's top-level Items list, the same list
// used by both the replaceitem and experimental FillContainer paths.
func InspectContainerNBT(m map[string]any) ContainerFidelity {
	var f ContainerFidelity
	raw, _ := m["Items"].([]any)
	for _, value := range raw {
		entry, _ := value.(map[string]any)
		if entry == nil {
			continue
		}
		f.Items++
		tag, _ := entry["tag"].(map[string]any)
		if len(tag) == 0 {
			continue
		}
		f.Tagged++
		if d, ok := tag["display"].(map[string]any); ok {
			if name, _ := d["Name"].(string); name != "" {
				f.CustomNamed++
			}
			if _, ok := d["Lore"]; ok {
				f.WithLore++
			}
		}
		if e, ok := tag["ench"].([]any); ok && len(e) > 0 {
			f.Enchanted++
		}
		if nested, ok := tag["Items"].([]any); ok && len(nested) > 0 {
			f.NestedItems++
		}
	}
	return f
}

// DegradationNotice returns an empty string for plain items and a concise,
// non-silent description when default replay cannot preserve item tags.
func (f ContainerFidelity) DegradationNotice() string {
	if !f.Lossy() {
		return ""
	}
	return fmt.Sprintf("默认容器恢复仅能写物品ID/数量/Damage，将丢弃%d/%d件物品的复杂NBT（改名%d、附魔%d、Lore%d、嵌套物品%d）",
		f.Tagged, f.Items, f.CustomNamed, f.Enchanted, f.WithLore, f.NestedItems)
}
