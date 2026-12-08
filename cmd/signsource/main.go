package main

// signsource：检查源存档里告示牌方块的 NBT 是否被读取器收进 v.NBT，
// 以及 NBT 里是否带 Text 字段。这是「导入通道能否写告示牌文字」的前置验证。
import (
	"fmt"
	"os"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
)

func main() {
	v, err := building.Open(os.Args[1])
	if err != nil {
		fmt.Println("", err)
		return
	}
	fmt.Printf("  体积 %dx%dx%d，NBT 条目 %d 条\n", v.Width, v.Height, v.Length, len(v.NBT))

	// 先统计存档里有多少 sign 方块
	signCells := 0
	for _, p := range v.Palette {
		_ = p
	}
	for i := range v.Index {
		idx := v.Index[i]
		if int(idx) < 0 || int(idx) >= len(v.Palette) {
			continue
		}
		if strings.Contains(v.Palette[idx], "sign") {
			signCells++
		}
	}
	fmt.Printf("  调色板里含 sign 的方块格数 %d\n", signCells)

	// 再看 NBT 里哪些是 sign，且带 Text
	signNBT, withText := 0, 0
	for _, nb := range v.NBT {
		var m map[string]any
		if len(nb.Raw) == 0 {
			continue
		}
		if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
			continue
		}
		id, _ := m["id"].(string)
		if strings.Contains(id, "Sign") || strings.Contains(id, "sign") {
			signNBT++
			if _, ok := m["FrontText"]; ok {
				withText++
			}
			if signNBT <= 3 {
				if ft, ok := m["FrontText"].(map[string]any); ok {
					txt, _ := ft["Text"].(string)
					fmt.Printf("    (%d,%d,%d) id=%s FrontText.Text=%q\n", nb.X, nb.Y, nb.Z, id, txt)
				} else {
					fmt.Printf("    (%d,%d,%d) id=%s （无 FrontText）\n", nb.X, nb.Y, nb.Z, id)
				}
			}
		}
	}
	fmt.Printf("  NBT 中的告示牌条目 %d 条，其中带 FrontText 的 %d 条\n", signNBT, withText)
}