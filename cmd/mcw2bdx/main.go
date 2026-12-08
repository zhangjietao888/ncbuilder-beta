// mcw2bdx 把 .mcworld 转成 PhoenixBuilder 能吃的 BDX（BRBDP）文件。
//
// 为什么要这么绕：nc 直接写 NBT（告示牌文字、物品改名/附魔）在这个租赁服上不被接受，
// 而 PB 的 bdump 导入器有完整实现（点击放置 + BlockActorData / give + 附魔 + 铁砧改名 + ISR）。
// BDX 里每个方块可以携带自己的方块实体 NBT（命令 ID 41），正好能把我们要的数据带过去。
//
// 文件格式（照 PB 的 fastbuilder/bdump）：
//
//	"BD@"                       <- 未压缩的文件头
//	brotli( "BDX\0\0" + 命令流 + "XE" )
//
// 命令流里每条命令 = 1 字节 ID + 载荷（多字节整数一律大端）：
//
//	1  CreateConstantString       零结尾字符串（字符串池，按出现顺序编号 0,1,2...）
//	21 AddInt32XValue             光标 x 增量（int32 大端）
//	23 AddInt32YValue             光标 y 增量
//	25 AddInt32ZValue             光标 z 增量
//	5  PlaceBlockWithBlockStates  (方块名ID, 状态串ID) uint16 + uint16
//	41 PlaceBlockWithNBTData      (方块名ID, 状态串ID) uint16 + uint16 + 小端 NBT
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/andybalholm/brotli"

	"nc/internal/building"
)

func putID(buf *bytes.Buffer, id uint16) { buf.WriteByte(byte(id)) }

func cmdString(buf *bytes.Buffer, s string) {
	putID(buf, 1)
	buf.WriteString(s)
	buf.WriteByte(0)
}

func cmdAdd32(buf *bytes.Buffer, id uint16, v int32) {
	putID(buf, id)
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(v))
	buf.Write(b[:])
}

func cmdPlaceStates(buf *bytes.Buffer, nameID, statesID uint16) {
	putID(buf, 5)
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], nameID)
	buf.Write(b[:])
	binary.BigEndian.PutUint16(b[:], statesID)
	buf.Write(b[:])
}

func cmdPlaceNBT(buf *bytes.Buffer, nameID, statesID uint16, raw []byte) {
	putID(buf, 41)
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], nameID)
	buf.Write(b[:])
	binary.BigEndian.PutUint16(b[:], statesID)
	buf.Write(b[:])
	// PB 的 PlaceBlockWithNBTData.Unmarshal 在这里会**多读 2 个字节**（它自己的 bug：
	// 读完 statesID 后又 ReadAtLeast(buf, 2) 一次才去解 NBT）。
	// 不补这两个填充字节，NBT 整体错位 2 字节，PB 就报
	// 「cannot unmarshalTag TAG_String into map[string]interface{}」并中断整条命令流。
	buf.Write([]byte{0, 0})
	buf.Write(raw)
}

// splitName 把 "minecraft:chest[\"facing_direction\"=2]" 拆成名字和状态串
func splitName(full string) (name, states string) {
	if i := strings.IndexByte(full, '['); i >= 0 {
		return full[:i], full[i:]
	}
	return full, ""
}

func main() {
	if len(os.Args) < 3 {
		fmt.Println("用法: mcw2bdx <输入.mcworld> <输出.bdx>")
		os.Exit(2)
	}
	in, out := os.Args[1], os.Args[2]

	v, err := building.Open(in)
	if err != nil {
		fmt.Println("读存档失败:", err)
		os.Exit(1)
	}
	fmt.Printf("  体积 %dx%dx%d\n", v.Width, v.Height, v.Length)

	// 收集方块 + 按坐标排序（BDX 靠光标增量移动，顺序影响效率）
	type cell struct {
		x, y, z int
		name    string
		states  string
		nbt     []byte
	}
	nbtAt := map[[3]int][]byte{}
	for _, nb := range v.NBT {
		if len(nb.Raw) > 0 {
			nbtAt[[3]int{nb.X, nb.Y, nb.Z}] = nb.Raw
		}
	}

	var cells []cell
	nameSet := map[string]bool{}
	stateSet := map[string]bool{}
	for y := 0; y < v.Height; y++ {
		for z := 0; z < v.Length; z++ {
			for x := 0; x < v.Width; x++ {
				idx := v.Index[(y*v.Length+z)*v.Width+x]
				if int(idx) < 0 || int(idx) >= len(v.Palette) {
					continue
				}
				full := v.Palette[idx]
				if full == "" || full == "minecraft:air" {
					continue
				}
				n, st := splitName(full)
				cells = append(cells, cell{x: x, y: y, z: z, name: n, states: st, nbt: nbtAt[[3]int{x, y, z}]})
				nameSet[n] = true
				if st != "" {
					stateSet[st] = true
				}
			}
		}
	}
	fmt.Printf("  方块 %d 个（带 NBT %d 个），方块名 %d 种，状态串 %d 种\n",
		len(cells), len(nbtAt), len(nameSet), len(stateSet))

	sort.Slice(cells, func(i, j int) bool {
		if cells[i].y != cells[j].y {
			return cells[i].y < cells[j].y
		}
		if cells[i].z != cells[j].z {
			return cells[i].z < cells[j].z
		}
		return cells[i].x < cells[j].x
	})

	var body bytes.Buffer
	// (1) 字符串池：先方块名，再状态串
	nameID := map[string]uint16{}
	var names []string
	for n := range nameSet {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		nameID[n] = uint16(len(nameID))
		cmdString(&body, n)
	}
	stateBase := uint16(len(nameID))
	stateID := map[string]uint16{}
	var states []string
	for s := range stateSet {
		states = append(states, s)
	}
	sort.Strings(states)
	for i, s := range states {
		stateID[s] = stateBase + uint16(i)
		cmdString(&body, s)
	}
	emptyStates := stateBase + uint16(len(states))
	cmdString(&body, "") // 空状态串（无状态的方块用它）

	// (2) 方块：光标增量 + 放置
	cur := [3]int32{0, 0, 0}
	for _, c := range cells {
		tgt := [3]int32{int32(c.x), int32(c.y), int32(c.z)}
		if d := tgt[0] - cur[0]; d != 0 {
			cmdAdd32(&body, 21, d)
			cur[0] = tgt[0]
		}
		if d := tgt[1] - cur[1]; d != 0 {
			cmdAdd32(&body, 23, d)
			cur[1] = tgt[1]
		}
		if d := tgt[2] - cur[2]; d != 0 {
			cmdAdd32(&body, 25, d)
			cur[2] = tgt[2]
		}
		nid := nameID[c.name]
		sid := emptyStates
		if c.states != "" {
			sid = stateID[c.states]
		}
		// NC_BDX_NO_NBT=1：只放方块，不带方块实体 NBT。
		// 用途：NBT 那条通道还没打通时，先把建筑完整摆出来（用户建议的顺序）。
		if len(c.nbt) > 0 && os.Getenv("NC_BDX_NO_NBT") != "" {
			cmdPlaceStates(&body, nid, sid)
			continue
		}
		if len(c.nbt) > 0 {
			// 用**原始** NBT 字节（标准小端、带根名）：
			// 实测 PB 的 nbt 解码器对这两种编码都能解，而原始字节是最保真的。
			// 注意 cmdPlaceNBT 会在前面补 2 字节填充，对齐 PB Unmarshal 里那处多读。
			cmdPlaceNBT(&body, nid, sid, c.nbt)
		} else {
			cmdPlaceStates(&body, nid, sid)
		}
	}

	// (3) 打包：BD@ + brotli(BDX\0\0 + 命令流 + XE)
	f, err := os.Create(out)
	if err != nil {
		fmt.Println("建文件失败:", err)
		os.Exit(1)
	}
	defer f.Close()
	f.WriteString("BD@")
	bw := brotli.NewWriter(f)
	bw.Write([]byte("BDX"))
	bw.Write([]byte{0, 0})
	// PB 读完 "BDX\0" 四个字节后还会读一个零结尾的作者串--我们自己写的那第二个 0
	// 正好就是它（作者为空），所以在这里**不要**再塞名字，否则命令流整体错位
	// （实测：Unknown Command ID: 110，即把 'n' 当成了命令 ID）。
	bw.Write(body.Bytes())
	bw.Write([]byte{88}) // Terminate 命令（ID 88）
	if err := bw.Close(); err != nil {
		fmt.Println("压缩写盘失败:", err)
		os.Exit(1)
	}
	st, _ := os.Stat(out)
	fmt.Printf("  已写出 %s（%.2f MB）\n", out, float64(st.Size())/1024/1024)
}
