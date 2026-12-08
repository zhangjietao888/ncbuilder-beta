package dial

// 改写一条块实体 NBT 里的 x/y/z（位置校准后用）

import (
	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// rewriteEntityNBT 把 raw（小端 NBT compound）里的 x/y/z 改成给定值
func rewriteEntityNBT(raw []byte, x, y, z int) []byte {
	var m map[string]any
	if err := nbt.UnmarshalEncoding(raw, &m, nbt.LittleEndian); err != nil {
		return raw
	}
	m["x"] = int32(x)
	m["y"] = int32(y)
	m["z"] = int32(z)
	out, err := nbt.MarshalEncoding(nbtEncodableValue(m).(map[string]any), nbt.LittleEndian)
	if err != nil {
		return raw
	}
	return out
}
