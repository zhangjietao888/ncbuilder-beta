// structpush：用结构模板通道把带 NBT 的方块推给服务端（见 internal/dial/structpush.go）
//
// 用法（REPL）：
//
//	structpush <x> <y> <z> [名字]      推一个含「箱子(带改名附魔物品) + 告示牌(带文字)」的 3x3x3 结构
//
// 推完之后用 /structure load <名字> <x> <y> <z> 摆进世界。
package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"nc/internal/dial"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func (a *App) cmdStructPush(args []string) error {
	if a.conn == nil || a.conn.Dead() {
		return fmt.Errorf("还没连上服务器（进服之后再推结构）")
	}
	if len(args) < 3 {
		return fmt.Errorf("用法：structpush <x> <y> <z> [名字]")
	}
	var xyz [3]int
	for i := 0; i < 3; i++ {
		v, err := strconv.Atoi(args[i])
		if err != nil {
			return fmt.Errorf("坐标 %q 不是整数", args[i])
		}
		xyz[i] = v
	}
	name := "mystructure:ncprobe"
	if len(args) >= 4 {
		name = args[3]
	}

	// NC_PUSH_MIN=1：只推 1x1x1 石头，用来判断「结构通道本身通不通」
	if os.Getenv("NC_PUSH_MIN") != "" {
		tmpl := dial.StructTemplate{
			Size: [3]int32{1, 1, 1},
			Blocks: map[[3]int32]dial.StructBlock{
				{0, 0, 0}: {Name: "minecraft:stone"},
			},
		}
		if err := a.conn.PushStructure(name, protocol.BlockPos{int32(xyz[0]), int32(xyz[1]), int32(xyz[2])}, tmpl); err != nil {
			return err
		}
		fmt.Printf("  已推送最小结构 %s（1x1x1 石头）\n", name)
		return nil
	}

	// 3x3x3 结构：y=0 石头地板，y=1 放箱子（带改名+附魔物品）和告示牌（带文字）
	blocks := map[[3]int32]dial.StructBlock{}
	for x := int32(0); x < 3; x++ {
		for z := int32(0); z < 3; z++ {
			blocks[[3]int32{x, 0, z}] = dial.StructBlock{Name: "minecraft:stone"}
		}
	}
	// 箱子：Items 里放一件带 customName 和 ench 的物品
	blocks[[3]int32{0, 1, 0}] = dial.StructBlock{
		Name:   "minecraft:chest",
		States: map[string]any{"minecraft:cardinal_direction": "north"},
		NBT: map[string]any{
			"id": "Chest",
			"x":  int32(0), "y": int32(1), "z": int32(0),
			"Findable": uint8(0),
			"Items": []any{
				map[string]any{
					"Name":        "minecraft:diamond_sword",
					"Count":       uint8(1),
					"Damage":      int16(0),
					"Slot":        uint8(0),
					"WasPickedUp": uint8(0),
					"tag": map[string]any{
						"display": map[string]any{
							"Name": "§b雨川之刃",
						},
						"ench": []any{
							map[string]any{"id": int16(9), "lvl": int16(5)},
						},
					},
				},
			},
		},
	}
	// 告示牌：只写 FrontText/BackText 的 Text（与官方客户端一致的最小写法）
	blocks[[3]int32{1, 1, 0}] = dial.StructBlock{
		Name:   "minecraft:birch_standing_sign",
		States: map[string]any{"ground_sign_direction": int32(13)},
		NBT: map[string]any{
			"id": "Sign",
			"x":  int32(1), "y": int32(1), "z": int32(0),
			"IsWaxed": uint8(0),
			"FrontText": map[string]any{
				"IgnoreLighting":    uint8(0),
				"SignTextColor":     int32(-16777216),
				"Text":              "永恒",
				"PersistFormatting": uint8(1),
				"TextOwner":         "",
				"HideGlowOutline":   uint8(0),
			},
			"BackText": map[string]any{
				"IgnoreLighting":    uint8(0),
				"SignTextColor":     int32(-16777216),
				"Text":              "",
				"PersistFormatting": uint8(1),
				"TextOwner":         "",
				"HideGlowOutline":   uint8(0),
			},
		},
	}

	tmpl := dial.StructTemplate{Size: [3]int32{3, 3, 3}, Blocks: blocks}
	if err := a.conn.PushStructure(name, protocol.BlockPos{int32(xyz[0]), int32(xyz[1]), int32(xyz[2])}, tmpl); err != nil {
		return err
	}
	fmt.Printf("  已推送结构 %s（3x3x3，含箱子+告示牌）\n", name)
	fmt.Printf("    接着执行：/structure load %s %d %d %d\n", name, xyz[0], xyz[1], xyz[2])
	return nil
}

// cmdStructGet 结构导出通道：/structure save 后请求模板数据，落盘成 .mcstructure
//
//	structget <x1> <y1> <z1> <x2> <y2> <z2> [名字]
func (a *App) cmdStructGet(args []string) error {
	if len(args) < 6 {
		return fmt.Errorf("用法：structget <x1> <y1> <z1> <x2> <y2> <z2> [名字]")
	}
	var v [6]int
	for i := 0; i < 6; i++ {
		n, err := strconv.Atoi(args[i])
		if err != nil {
			return fmt.Errorf("坐标要是整数：%s", args[i])
		}
		v[i] = n
	}
	name := "ncget"
	if len(args) >= 7 {
		name = args[6]
	}
	x1, y1, z1 := minInt(v[0], v[3]), minInt(v[1], v[4]), minInt(v[2], v[5])
	x2, y2, z2 := maxInt(v[0], v[3]), maxInt(v[1], v[4]), maxInt(v[2], v[5])

	fmt.Printf("  保存结构 %s（%dx%dx%d）...\n", name, x2-x1+1, y2-y1+1, z2-z1+1)
	if err := a.conn.SendCommand(fmt.Sprintf("structure save %s %d %d %d %d %d %d",
		name, x1, y1, z1, x2, y2, z2)); err != nil {
		return fmt.Errorf("发 structure save 失败: %w", err)
	}
	time.Sleep(1500 * time.Millisecond)

	size := protocol.BlockPos{int32(x2 - x1 + 1), int32(y2 - y1 + 1), int32(z2 - z1 + 1)}
	pos := protocol.BlockPos{int32(x1), int32(y1), int32(z1)}
	// 服务端对「名字带不带命名空间 / 用哪种请求类型」反应不同，逐个试
	type cand struct {
		name string
		typ  byte
	}
	cands := []cand{
		{"mystructure:" + name, 1},
		{name, 1},
		{"mystructure:" + name, 3},
		{name, 3},
	}
	var tmpl map[string]any
	var lastErr error
	for _, cd := range cands {
		t, err := a.conn.RequestStructureType(cd.name, pos, size, cd.typ, 6*time.Second)
		if err != nil {
			lastErr = err
			fmt.Printf("  . 名字=%s 类型=%d -> %v\n", cd.name, cd.typ, err)
			continue
		}
		tmpl = t
		fmt.Printf("  名字=%s 类型=%d 有响应\n", cd.name, cd.typ)
		break
	}
	if tmpl == nil {
		return fmt.Errorf("所有组合都没响应（最后错误：%v）", lastErr)
	}
	fmt.Printf("  收到结构模板，顶层字段：")
	for k := range tmpl {
		fmt.Printf("%s ", k)
	}
	fmt.Println()
	// 落盘成标准 .mcstructure（小端 NBT）
	raw, err := nbt.MarshalEncoding(tmpl, nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("编码结构 NBT 失败: %w", err)
	}
	out := fmt.Sprintf("%s.mcstructure", name)
	if err := os.WriteFile(out, raw, 0o644); err != nil {
		return fmt.Errorf("写文件失败: %w", err)
	}
	fmt.Printf("  已写出 %s（%d 字节）\n", out, len(raw))
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
