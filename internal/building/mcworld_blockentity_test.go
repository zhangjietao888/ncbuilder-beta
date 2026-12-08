package building

// 网易 .mcworld 的「块实体」往返测试：
// 写 -> 读 -> NBT 数量 / 种类 / 命令文本必须一模一样。
//
// 这条链路是「导入 -> 导出」的离线版：只要写出来的 0x31 键能被读回，
// 导出文件就一定带了 NBT（导出时服务端给的数据也走同一套编码）。

import (
	"path/filepath"
	"testing"

	"nc/internal/mcworld"
	"nc/internal/mcworld/blk"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func marshalLE(t *testing.T, m map[string]any) []byte {
	t.Helper()
	// 解码器给的是 int8，编码器只认 uint8；测试数据里统一用编码器认的类型
	data, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("编 NBT 失败: %v", err)
	}
	return data
}

func TestNeteaseBlockEntityRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rt@[0,0,0]~[15,15,15].mcworld")

	blocks := []blk.Block{
		{X: 0, Y: 0, Z: 0, Name: "minecraft:stone"},
		{X: 1, Y: 0, Z: 1, Name: "minecraft:command_block"},
		{X: 2, Y: 0, Z: 2, Name: "minecraft:chest"},
		{X: 3, Y: 0, Z: 3, Name: "minecraft:oak_sign"},
		{X: 4, Y: 0, Z: 4, Name: "minecraft:lever"},
	}
	ents := []mcworld.BlockEntity{
		{X: 1, Y: 0, Z: 1, Raw: marshalLE(t, map[string]any{
			"id": "CommandBlock", "x": int32(1), "y": int32(0), "z": int32(1),
			"Command": "say 123", "LPCommandMode": uint8(0), "TickDelay": int32(0),
		})},
		{X: 2, Y: 0, Z: 2, Raw: marshalLE(t, map[string]any{
			"id": "Chest", "x": int32(2), "y": int32(0), "z": int32(2),
			"Items": []any{map[string]any{
				"Name": "minecraft:apple", "Count": uint8(3), "Damage": int16(0), "Slot": uint8(0),
			}},
		})},
		{X: 3, Y: 0, Z: 3, Raw: marshalLE(t, map[string]any{
			"id": "Sign", "x": int32(3), "y": int32(0), "z": int32(3),
			"IsWaxed": uint8(0),
			"FrontText": map[string]any{
				"Text": "第一行", "SignTextColor": int32(-16777216),
				"HideGlow": uint8(0), "PersistFormatting": uint8(1), "TextOwner": "",
			},
		})},
	}

	n, en, err := mcworld.WriteNeteaseFull(path, "rt", blocks, ents)
	if err != nil {
		t.Fatalf("WriteNeteaseFull: %v", err)
	}
	if n != len(blocks) {
		t.Fatalf("写出方块数 %d，期望 %d", n, len(blocks))
	}
	if en != len(ents) {
		t.Fatalf("写出块实体数 %d，期望 %d", en, len(ents))
	}

	v, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := v.Blocks(); got != int64(len(blocks)) {
		t.Fatalf("读回方块 %d，期望 %d", got, len(blocks))
	}
	if len(v.NBT) != len(ents) {
		t.Fatalf("读回 NBT %d 个，期望 %d", len(v.NBT), len(ents))
	}

	byKind := map[string]int{}
	for _, nb := range v.NBT {
		byKind[nb.Kind]++
	}
	want := map[string]int{"command_block": 1, "container": 1, "sign": 1}
	for k, n := range want {
		if byKind[k] != n {
			t.Fatalf("kind %s = %d，期望 %d（全部：%v）", k, byKind[k], n, byKind)
		}
	}

	// 命令文本逐字节一致
	found := false
	for _, nb := range v.NBT {
		if nb.Kind != "command_block" {
			continue
		}
		var m map[string]any
		if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
			t.Fatalf("读回的命令方块 NBT 解不开: %v", err)
		}
		if got, _ := m["Command"].(string); got != "say 123" {
			t.Fatalf("命令文本 %q，期望 \"say 123\"", got)
		}
		if nb.X != 1 || nb.Y != 0 || nb.Z != 1 {
			t.Fatalf("命令方块坐标 (%d,%d,%d)，期望 (1,0,1)", nb.X, nb.Y, nb.Z)
		}
		found = true
	}
	if !found {
		t.Fatal("读回的 NBT 里没有命令方块")
	}
}

// 源存档的真实布局也回归一下：9 字节键 + 多记录拼接
func TestDecodeNEMCBlockEntitiesConcat(t *testing.T) {
	a := marshalLE(t, map[string]any{"id": "Chest", "x": int32(1), "y": int32(-62), "z": int32(1)})
	b := marshalLE(t, map[string]any{"id": "Sign", "x": int32(2), "y": int32(-62), "z": int32(2)})
	val := append(append([]byte(nil), a...), b...)

	ents, err := decodeNEMCBlockEntities(val)
	if err != nil {
		t.Fatalf("decodeNEMCBlockEntities: %v", err)
	}
	if len(ents) != 2 {
		t.Fatalf("解出 %d 条，期望 2 条", len(ents))
	}
	if ents[0].ID != "Chest" || ents[1].ID != "Sign" {
		t.Fatalf("id 不对: %q %q", ents[0].ID, ents[1].ID)
	}
	if ents[0].Y != -62 || ents[1].X != 2 || ents[1].Z != 2 {
		t.Fatalf("坐标不对: %+v %+v", ents[0], ents[1])
	}
	// 原始字节必须精确切分
	if len(ents[0].Raw) != len(a) || len(ents[1].Raw) != len(b) {
		t.Fatalf("原始区间不对: %d/%d vs %d/%d", len(ents[0].Raw), len(ents[1].Raw), len(a), len(b))
	}

	// 坏数据必须报错（不能静默吞）
	if _, err := decodeNEMCBlockEntities(val[:len(val)-1]); err == nil {
		t.Fatal("截断的值应该报错")
	}
}
