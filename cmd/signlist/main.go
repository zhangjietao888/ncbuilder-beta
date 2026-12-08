package main

// signlist：把存档里所有告示牌的文字 + 世界坐标列成清单（方便人工补写）。
import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
	"nc/internal/signnbt"
)

func text(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if s, ok := t["Text"].(string); ok {
			return s
		}
	}
	return ""
}

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		os.Exit(1)
	}
	var ox, oy, oz int
	fmt.Sscanf(os.Args[2], "%d", &ox)
	fmt.Sscanf(os.Args[3], "%d", &oy)
	fmt.Sscanf(os.Args[4], "%d", &oz)

	sort.Slice(v.NBT, func(i, j int) bool {
		a, b := v.NBT[i], v.NBT[j]
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		if a.Z != b.Z {
			return a.Z < b.Z
		}
		return a.X < b.X
	})
	n := 0
	for _, nb := range v.NBT {
		if !strings.Contains(nb.Name, "sign") {
			continue
		}
		var m map[string]any
		if len(nb.Raw) > 0 {
			_ = nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian)
		}
		// 走统一解析：兼容新旧格式，并把颜色归一到 16 染料色
		fs := signnbt.ParseSide(m, "FrontText")
		bs := signnbt.ParseSide(m, "BackText")
		n++
		fmt.Printf("%2d\t%d %d %d\t正面=%q\t背面=%q\t正面色=%s\t背面色=%s\t%s\n",
			n, nb.X+ox, nb.Y+oy, nb.Z+oz, fs.Text, bs.Text,
			dyeLabel(fs), dyeLabel(bs), nb.Name)
	}
	fmt.Printf("合计 %d 块告示牌\n", n)
}

// dyeLabel 颜色给人看的形式（空文本不显示）
func dyeLabel(s signnbt.Side) string {
	if !s.Exists || s.Text == "" {
		return "-"
	}
	return fmt.Sprintf("%d", s.ColorDyeIndex)
}
