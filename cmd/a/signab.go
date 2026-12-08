package main

// signab：一键跑完告示牌 NBT 的 5 组 A/B，并自动比对结果。
//
// 背景：服务端会「保留非文本字段、重置文本块」，所以需要逐个试出哪一组字段组合
// 能让 Text 留下来。以前是手工一轮一轮跑（每轮都要登录、放牌、写入、导出、看 NBT），
// 一次实验要十几分钟且容易漏组。
//
// 现在：一条命令把所有组合写完，再自动导出、解析、打印结论表。
//
// 用法：
//
//	signab <x> <y> <z>          在该点沿 +X 每隔 2 格放一块告示牌，共 5 块
//	signab <x> <y> <z> --keep   实验结束不删 tickarea/不改回环境变量（排障用）
//
// 输出示例：
//
//	  +--------------+----------+----------+--------+
//	  | 组合         | 期望     | 实际     | 结论   |
//	  +--------------+----------+----------+--------+
//	  | 基线         | ABBASE   | ABBASE   | 保留   |
//	  | 上蜡         | ABWAX    |          | 清空   |
//	  ...
//
// 判定：导出文件里该坐标的 FrontText.Text 与写入值一致 = 保留；为空 = 被服务端清空。

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"nc/internal/building"
	"nc/internal/dial"
	"nc/internal/nbtx"
)

// signABCase 一组实验
type signABCase struct {
	label string      // 展示名
	text  string      // 写入的正面文字（同时也是判据）
	env   [][2]string // 需要设置的开关（key, value）
}

func (a *App) cmdSignAB(args []string) error {
	if len(args) < 3 {
		fmt.Println("  用法: signab <x> <y> <z>")
		fmt.Println("        在该点沿 +X 每隔 2 格放 5 块告示牌，跑 5 组 NBT 组合并自动比对")
		return nil
	}
	x, err1 := strconv.Atoi(args[0])
	y, err2 := strconv.Atoi(args[1])
	z, err3 := strconv.Atoi(args[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return fmt.Errorf("坐标要是整数")
	}

	cases := []signABCase{
		{label: "基线", text: "ABBASE", env: nil},
		{label: "上蜡", text: "ABWAX", env: [][2]string{{"NC_SIGN_WAXED", "1"}}},
		{label: "不写锁字段", text: "ABNOLOCK", env: [][2]string{{"NC_SIGN_LOCK", "none"}}},
		{label: "锁=0", text: "ABLOCK0", env: [][2]string{{"NC_SIGN_LOCK", "0"}}},
		{label: "FilteredText=正文", text: "ABFILT", env: [][2]string{{"NC_SIGN_FILTERED", "1"}}},
		{label: "TextOwner=昵称", text: "ABOWNER", env: [][2]string{{"NC_SIGN_OWNER", os.Getenv("NC_OWNER_NAME")}}},
	}

	type placed struct {
		c   signABCase
		pos protocol.BlockPos
	}
	var all []placed

	fmt.Printf("  开始 5 组告示牌 NBT 实验，基准点 (%d,%d,%d)\n", x, y, z)

	for i, c := range cases {
		// 设置/清理环境变量
		for _, kv := range c.env {
			_ = os.Setenv(kv[0], kv[1])
		}
		px := x + i*2
		pos := protocol.BlockPos{int32(px), int32(y), int32(z)}

		// (1) 放一块告示牌
		if err := a.conn.SendCommand(fmt.Sprintf("setblock %d %d %d minecraft:standing_sign", px, y, z)); err != nil {
			fmt.Printf("  %s 放置失败: %v\n", c.label, err)
			continue
		}
		time.Sleep(400 * time.Millisecond)

		// (2) 写 NBT（走与导入完全相同的通道）
		nb := building.BlockNBT{
			Kind: "sign",
			Name: "minecraft:standing_sign",
			X:    0, Y: 0, Z: 0,
		}
		m := dial.BuildSignNBT(int32(px), int32(y), int32(z), c.text, "")
		raw, encErr := nbt.MarshalEncoding(m, nbt.LittleEndian)
		if encErr != nil {
			fmt.Printf("  %s 编码失败: %v\n", c.label, encErr)
			continue
		}
		nb.Raw = raw
		if err := a.conn.SendBlockNBT(nb, px, y, z); err != nil {
			fmt.Printf("  %s 写入失败: %v\n", c.label, err)
			continue
		}
		fmt.Printf("  %-16s (%d,%d,%d) 写入 %q\n", c.label, px, y, z, c.text)
		all = append(all, placed{c: c, pos: pos})

		// 清理环境变量，避免影响下一组
		for _, kv := range c.env {
			_ = os.Unsetenv(kv[0])
		}
		time.Sleep(600 * time.Millisecond)
	}

	if len(all) == 0 {
		return fmt.Errorf("一组都没写成功")
	}

	// NC_SIGN_AB_NOEXPORT=1：不导出，只把每块的位置和内容打出来，由人肉眼确认。
	// 用途：导出器在某些区域解不出方块实体，肉眼反馈比导出更快。
	if os.Getenv("NC_SIGN_AB_NOEXPORT") != "" {
		fmt.Println()
		fmt.Println("  === 请到游戏里逐块查看正面文字 ===")
		for _, p := range all {
			fmt.Printf("    (%d,%d,%d)  期望 %q\n", p.pos.X(), p.pos.Y(), p.pos.Z(), p.c.text)
		}
		fmt.Println("  （有字的组合 = 服务端接受了这次写入）")
		return nil
	}

	// (3) 导出覆盖区域（含全部 5 块）
	fmt.Println("  导出校验区域...")
	minX := x - 2
	maxX := x + len(cases)*2 + 2
	dir, err := os.MkdirTemp("", "nc-signab-")
	if err != nil {
		return err
	}
	// 校验用的导出是中间产物，返回时清理
	defer os.RemoveAll(dir)
	name := "signab"
	if err := a.cmdExport([]string{name,
		strconv.Itoa(minX), strconv.Itoa(y - 8), strconv.Itoa(z - 8),
		strconv.Itoa(maxX), strconv.Itoa(y + 8), strconv.Itoa(z + 8), dir}); err != nil {
		return fmt.Errorf("导出失败: %w", err)
	}
	outPath := filepath.Join(dir, name+".mcworld")
	if _, e := os.Stat(outPath); e != nil {
		ents, _ := os.ReadDir(dir)
		for _, f := range ents {
			if strings.HasSuffix(strings.ToLower(f.Name()), ".mcworld") {
				outPath = filepath.Join(dir, f.Name())
				break
			}
		}
	}

	// (4) 解析导出，取出每块告示牌的实际文字
	got := map[[3]int]string{}
	if v, err := building.Open(outPath); err == nil {
		for _, nb := range v.NBT {
			if nb.Kind != "sign" {
				continue
			}
			dec, derr := nbtx.DecodeLittleEndian(nb.Raw)
			if derr != nil {
				continue
			}
			mm, _ := dec.(map[string]any)
			got[[3]int{nb.X, nb.Y, nb.Z}] = signFrontText(mm)
		}
	}

	// (5) 打印结论表
	fmt.Println()
	fmt.Println("  +----------------+----------+----------+--------+")
	fmt.Println("  | 组合           | 期望     | 实际     | 结论   |")
	fmt.Println("  +----------------+----------+----------+--------+")
	kept := 0
	for _, p := range all {
		want := p.c.text
		actual := got[[3]int{int(p.pos.X()), int(p.pos.Y()), int(p.pos.Z())}]
		verdict := "清空"
		if actual == want {
			verdict = "保留"
			kept++
		} else if actual != "" {
			verdict = "被改写"
		}
		fmt.Printf("  | %-14s | %-8s | %-8s | %-6s |\n", p.c.label, want, actual, verdict)
	}
	fmt.Println("  +----------------+----------+----------+--------+")
	fmt.Printf("\n  %d/%d 组保住了文本\n", kept, len(all))
	if kept > 0 {
		fmt.Println("  找到可用组合 -- 用对应开关重新导入告示牌即可")
	} else {
		fmt.Println("  五组全被清空 -- 说明服务端清洗与这些字段无关，得走编辑会话（OpenSign）")
	}
	return nil
}

// signFrontText 从告示牌 NBT 里取正面文字（兼容 string / []byte / 嵌套 compound）
func signFrontText(m map[string]any) string {
	get := func(v any) string {
		switch t := v.(type) {
		case string:
			return t
		case []byte:
			return string(t)
		case map[string]any:
			for _, k := range []string{"Text", "text"} {
				if s, ok := t[k].(string); ok {
					return s
				}
				if b, ok := t[k].([]byte); ok {
					return string(b)
				}
			}
		}
		return ""
	}
	if v, ok := m["FrontText"]; ok {
		return get(v)
	}
	for _, k := range []string{"Text", "text"} {
		if v, ok := m[k]; ok {
			return get(v)
		}
	}
	return ""
}
