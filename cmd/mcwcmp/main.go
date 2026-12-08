// mcwcmp 直接扫 NBT raw 字节，统计命令方块里的命令文本与容器物品，用于源/导出对比。
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"nc/internal/building"
)

// 在小端 NBT 里找 "Command" 标签名，返回它的字符串值
func findCommand(raw []byte) string {
	for _, pat := range []string{"Command", "CommandBlock"} {
		idx := strings.Index(string(raw), pat)
		if idx < 0 {
			continue
		}
		// [name][u16 len][string]
		p := idx + len(pat)
		if p+2 > len(raw) {
			continue
		}
		n := int(binary.LittleEndian.Uint16(raw[p : p+2]))
		if n <= 0 || n > 8192 || p+2+n > len(raw) {
			continue
		}
		s := raw[p+2 : p+2+n]
		if isPrintable(s) {
			return string(s)
		}
	}
	return ""
}

func isPrintable(b []byte) bool {
	for _, c := range b {
		if c < 9 || (c > 13 && c < 32) || c == 0x7f {
			return false
		}
	}
	return true
}

// countOccurrences 统计子串出现次数
func countOccurrences(hay []byte, needle string) int {
	return strings.Count(string(hay), needle)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: mcwcmp <文件.mcworld>")
		os.Exit(2)
	}
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("失败:", err)
		os.Exit(1)
	}
	cmdTotal, cmdWithText := 0, 0
	cmdTexts := map[string]int{}
	itemish := 0
	for _, nb := range v.NBT {
		if nb.Kind == "command_block" {
			cmdTotal++
			c := findCommand(nb.Raw)
			if c != "" {
				cmdWithText++
				cmdTexts[c]++
			}
		}
		if nb.Kind == "container" {
			// 物品记录里通常有 "Count" / "Name"
			itemish += countOccurrences(nb.Raw, "Count")
		}
	}
	fmt.Printf("文件 %s\n", os.Args[1])
	fmt.Printf("  方块 %d  NBT %d\n", v.Blocks(), len(v.NBT))
	fmt.Printf("  命令方块 %d，其中有命令文本 %d\n", cmdTotal, cmdWithText)
	fmt.Printf("  容器 raw 里 Count 标记 %d 个\n", itemish)
	fmt.Println("  命令文本样本（前 5 条，长度≤60）:")
	shown := 0
	for t := range cmdTexts {
		if len(t) > 60 {
			continue
		}
		fmt.Printf("    %q\n", t)
		shown++
		if shown >= 5 {
			break
		}
	}
}
