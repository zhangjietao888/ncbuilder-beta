package dial

// 子区块尾巴里的方块实体 -> .mcworld 能直接写的 NBT。
//
// 背景：租赁服**不会**把容器（箱子/木桶/潜影盒/漏斗/熔炉...）、旗帜、比较器的
// BlockActorData 推给客户端（实测只有命令方块 / 告示牌 / 讲台 / 结构方块 / 唱机
// 会被推）。但每个子区块载荷的尾巴里都有一条 `{__tag, id, x, y, z}` 记录，
// 所以「哪个位置有什么方块实体」服务端是给了的，缺的只是那些方块实体的明细。
//
// 容器明细（物品列表）藏在 __tag 里，实测布局（线上抓包 + 27 件物品的箱子核对过）：
//
//	[u8 x10 固定头，实测恒为 00 01 00 00 01 00 00 00 00 00]
//	逐件物品:
//	  [varint 记录长度]   <- 覆盖「槽位之后」的字节数
//	  [u8 槽位]
//	  [varint 名字长度][名字]
//	  [int32 数量]
//	  [u8 WasPickedUp]
//	  [小端 NBT compound]   <- 物品附加数据（Block/display/ench 都在里面）
//
// 记录长度和名字长度都是 varint：27 件物品的箱子里单件记录 3983 字节，
// 长度字节是 8f 1f（两字节），按 u8 读会直接把整块解崩 -- 这就是之前多件容器
// 一件物品都解不出来的原因。
//
// 命令方块/旗帜/比较器的 __tag 是另一套按类型定制的布局（没有公开文档），
// 这里只保证 id + 坐标 + （容器）物品列表，命令文本一律以 BlockActorData 为准。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"nc/internal/mcworld"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// 容器类方块实体 id（这些的 __tag 里有物品列表）
var containerTailIDs = map[string]bool{
	"Chest": true, "Barrel": true, "ShulkerBox": true, "Hopper": true,
	"Furnace": true, "BlastFurnace": true, "Smoker": true, "Dropper": true,
	"Dispenser": true, "BrewingStand": true, "Crafter": true,
}

// tailEntityNBT 把一条尾巴记录变成小端 NBT（id/坐标 + 容器物品）
// tailCurPos 当前正在解析的容器坐标（NC_LOG_TAIL 调试用）
var tailCurPos [3]int

// tailCurID 当前解析的实体 id（调试用）
var tailCurID string

func tailEntityNBT(e mcworld.EntityRef) ([]byte, bool) {
	if e.ID == "" {
		return nil, false
	}
	m := map[string]any{
		"id": e.ID,
		"x":  int32(e.X),
		"y":  int32(e.Y),
		"z":  int32(e.Z),
	}
	tailCurPos = [3]int{e.X, e.Y, e.Z}
	tailCurID = e.ID
	if containerTailIDs[e.ID] {
		if items, ok := containerItemsFromTail(e.Fields["__tag"], e.ID == "BrewingStand"); ok && len(items) > 0 {
			m["Items"] = items
		}
	}
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		return nil, false
	}
	return raw, true
}

// containerItemsFromTail 从 __tag 里解物品列表
//
// __tag 的头部长度没写在协议里（实测容器是 10 字节），这里在 8..12 之间试，
// 只有「正好把整段吃完」且每条记录都自洽的那一个偏移才算命中。
func containerItemsFromTail(v any, allowPad bool) ([]any, bool) {
	var blob []byte
	switch t := v.(type) {
	case string:
		blob = []byte(t)
	case []byte:
		blob = t
	default:
		return nil, false
	}
	if os.Getenv("NC_LOG_TAIL_CALL") != "" {
		fmt.Printf("[tail-call] (%d,%d,%d) id=%s blob=%d\n", tailCurPos[0], tailCurPos[1], tailCurPos[2], tailCurID, len(blob))
	}
	if len(blob) < 8 {
		return nil, false
	}
	// 头部长度**不固定**（箱子 10 字节、漏斗 3 字节...）。用「声明的物品区长度」
	// 反推：偏移 + varint 长度 + 1(槽位) + 声明长度 == blob 末尾（允许补 0），
	// 这样每种容器都能自洽，不用猜固定头长。
	if want := os.Getenv("NC_DUMP_TAIL_POS"); want != "" {
		match := want == "all" ||
			(strings.HasPrefix(want, "id:") && tailCurID == strings.TrimPrefix(want, "id:")) ||
			fmt.Sprintf("%d,%d,%d", tailCurPos[0], tailCurPos[1], tailCurPos[2]) == want
		if match {
			fmt.Printf("[tail-dump] (%d,%d,%d) id=%s %d 字节: %x\n",
				tailCurPos[0], tailCurPos[1], tailCurPos[2], tailCurID, len(blob), blob)
		}
	}
	var best []any
	bestOK := false
	for off := 0; off <= 16; off++ {
		if off >= len(blob) {
			break
		}
		modes := []bool{false}
		if allowPad {
			// 只有酿造台的记录间会夹 0x00 填充；别的容器开这个模式会多解析出假物品
			modes = append(modes, true)
		}
		for _, skipPad := range modes {
			items, q, ok := parseContainerItems(blob, off, len(blob), skipPad)
			if !ok {
				continue
			}
			// 允许末尾补字节（不同容器补 0 或补 tag 字节）。原来是 8，
			// 但实测有些容器最后一件后面留了更多字节，导致「少解析一件」的候选反而被选中，
			// 表现为「每个容器恰好少 1 件」。放宽到 32，并仍然取「件数最多」的那个候选。
			if len(blob)-q > 32 {
				continue
			}
			if os.Getenv("NC_LOG_TAIL") != "" {
				fmt.Printf("[tail] (%d,%d,%d) off=%d 件数=%d 剩余=%d\n",
					tailCurPos[0], tailCurPos[1], tailCurPos[2], off, len(items), len(blob)-q)
			}
			if !bestOK || len(items) > len(best) {
				best, bestOK = items, true
			}
		}
	}
	return best, bestOK
}

// parseContainerItems 从 off 开始解物品区
//
// 实测布局（27 件物品的真实箱子核对过）：
//
//	[varint 物品区总长]（不参与逐条校验）
//	逐件: [u8 槽位][varint 名字长度][名字][int32 数量][u8 WasPickedUp][网络 NBT compound]
func parseContainerItems(blob []byte, p0, end int, skipPad bool) ([]any, int, bool) {
	p := p0
	if p >= end {
		return nil, p, true // 空容器
	}
	var items []any
	for p < end {
		// 尾部可能有补的 0（实测每段末尾多一个 0x00），当成结束
		if allZero(blob[p:]) {
			break
		}
		slot := int(blob[p])
		p++
		nameLen, np, err := readUVarint(blob, p)
		if err != nil || nameLen <= 0 || np+int(nameLen)+6 > len(blob) {
			if end-p <= 8 {
				return items, p, true // 末尾补字节，容忍
			}
			return nil, p, false
		}
		p = np
		name := string(blob[p : p+int(nameLen)])
		p += int(nameLen)
		if p+5 > len(blob) {
			if end-p <= 8 {
				return items, p, true
			}
			return nil, p, false
		}
		count := int(int32(binary.LittleEndian.Uint32(blob[p:])))
		p += 4
		p++ // WasPickedUp
		// 没有 NBT 的物品在这里是单个 0x00（不是 compound）。
		// 原来直接交给 readCompoundLE，会解析失败并把「最后一件」丢掉，
		// 表现就是「每个容器恰好少 1 件」。
		var itemNBT map[string]any
		if p < len(blob) && blob[p] == 0 {
			p++
		} else {
			var np int
			var err error
			itemNBT, np, err = readCompoundLE(blob, p)
			if err != nil {
				if end-p <= 8 {
					return items, p, true
				}
				return nil, p, false
			}
			p = np
		}
		if name == "" || count <= 0 || slot < 0 || slot > 255 {
			return nil, p, false
		}
		item := map[string]any{
			"Name":  name,
			"Count": uint8(count),
			"Slot":  uint8(slot),
		}
		if itemNBT != nil {
			if d, ok := itemNBT["Damage"]; ok {
				item["Damage"] = d
			}
			if len(itemNBT) > 0 {
				item["tag"] = nbtEncodableValue(itemNBT)
			}
		}
		items = append(items, item)
		// 记录之间可能夹一个 0x00 填充（酿造台等容器实测如此）。
		// 只在「后面还有内容」时跳，避免把真正的结束符吃掉。
		if skipPad && p < len(blob) && blob[p] == 0 && p+1 < len(blob) && blob[p+1] != 0 {
			p++
		}
	}
	return items, p, true
}

// allZero 后面是不是全 0（容器 blob 末尾会补 0）
func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// readUVarint 读无符号 varint（子区块尾巴里长度字段都是这种）
func readUVarint(b []byte, p int) (uint32, int, error) {
	var v uint32
	var shift uint
	for {
		if p >= len(b) {
			return 0, p, fmt.Errorf("varint 越界")
		}
		c := b[p]
		p++
		v |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			return v, p, nil
		}
		shift += 7
		if shift > 35 {
			return 0, p, fmt.Errorf("varint 过长")
		}
	}
}

// readCompoundNBT 读一个 compound，返回解析结果与结束位置
//
// 注意编码：这是**网络** NBT（varint 长度/整数），不是存档里的定长小端 --
// 物品里的 Block/states 用定长小端解会在读到 "String" 时炸掉（实测）。
func readCompoundLE(b []byte, p int) (map[string]any, int, error) {
	if p >= len(b) || b[p] != 0x0a {
		return nil, p, fmt.Errorf("不是 compound（类型 %d）", b[p])
	}
	r := bytes.NewReader(b[p:])
	var m map[string]any
	if err := nbt.NewDecoderWithEncoding(r, nbt.NetworkLittleEndian).Decode(&m); err != nil {
		return nil, p, err
	}
	consumed := len(b[p:]) - r.Len()
	if consumed <= 0 {
		return nil, p, fmt.Errorf("NBT 没消费字节")
	}
	return m, p + consumed, nil
}
