package dial

import (
	"nc/internal/building"
	"nc/internal/mcworld"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// TailItemCount 供排障工具用：返回该实体解出的物品件数与是否为容器
func TailItemCount(e mcworld.EntityRef) (int, bool) {
	if !containerTailIDs[e.ID] {
		return 0, false
	}
	items, ok := containerItemsFromTail(e.Fields["__tag"], e.ID == "BrewingStand")
	if !ok {
		return 0, true
	}
	return len(items), true
}

// TailItemsParseOK 排障：解析是否失败
func TailItemsParseOK(e mcworld.EntityRef) (int, bool) {
	if !containerTailIDs[e.ID] {
		return 0, false
	}
	items, ok := containerItemsFromTail(e.Fields["__tag"], e.ID == "BrewingStand")
	if !ok {
		return 0, true
	}
	return len(items), false
}

// ContainerItemsOf 从源存档的容器 NBT 里取物品（供 fixitems 之类的修复命令用）
func ContainerItemsOf(nb building.BlockNBT) []building.ChestItem {
	if len(nb.Items) > 0 {
		return nb.Items
	}
	if len(nb.Raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
		return nil
	}
	return itemsFromNBT(m)
}
