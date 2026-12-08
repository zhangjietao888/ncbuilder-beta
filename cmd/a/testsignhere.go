package main

// testsignhere：在指定（或脚下）位置摆一块告示牌并写入文字，
// 用来验证「导入通道（SendBlockNBT -> BlockActorData）能不能写告示牌文字」。
//
// 关键教训（2026-12-03 实测）：
//   . tp 在**服务端**生效，但本地 Position() 不一定跟着变。
//     于是 NBT 被写到旧坐标的方块上 -> 服务端找不到方块 -> 整条丢弃 -> 文字为空。
//   . 所以这里支持显式给坐标，并在 tp 后同步本地位置（SetPosition），
//     保证「放方块」与「写 NBT」用的是同一个坐标。
//   . 另外 setblock 必须落在**已加载区块**：空地（未加载）会静默失败。

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
	"nc/internal/dial"
)

func (a *App) cmdTestSignHere(args []string) error {
	if len(args) < 1 {
		fmt.Println("  用法: testsignhere <文字> [x y z]")
		return nil
	}

	// 可选坐标：testsignhere <文字> x y z （文字里可以带空格，坐标是最后三个数字）
	var x, y, z int
	textParts := args
	if len(args) >= 4 {
		if xa, e1 := strconv.Atoi(args[len(args)-3]); e1 == nil {
			if ya, e2 := strconv.Atoi(args[len(args)-2]); e2 == nil {
				if za, e3 := strconv.Atoi(args[len(args)-1]); e3 == nil {
					x, y, z = xa, ya, za
					textParts = args[:len(args)-3]
				}
			}
		}
	}
	text := strings.Join(textParts, " ")

	explicit := len(textParts) < len(args)
	if explicit {
		// 先 tp 过去，再**同步本地位置**（否则 NBT 会写到旧坐标）
		cmd := fmt.Sprintf("/tp @s %d %d %d", x, y, z)
		if err := a.conn.SendAICommandRaw(cmd); err != nil {
			fmt.Println("  发 AI tp 失败:", err)
		} else {
			fmt.Printf("  已发 AI %s，并同步本地位置\n", cmd)
		}
		a.conn.SetPosition(float64(x), float64(y), float64(z))
		time.Sleep(1500 * time.Millisecond)
	} else {
		px, py, pz := a.conn.Position()
		x = int(math.Floor(px))
		y = int(math.Floor(py)) - 1
		z = int(math.Floor(pz))
	}

	fmt.Printf("  目标方块 (%d,%d,%d)，文字=%q\n", x, y, z, text)

	// (1) 摆方块（AI 命令通道，相对坐标对当前服务端位置生效）
	if explicit {
		if err := a.conn.SendAICommandRaw(fmt.Sprintf("/setblock %d %d %d minecraft:standing_sign", x, y, z)); err != nil {
			fmt.Println("  发 AI setblock 失败:", err)
		}
	} else {
		if err := a.conn.SendAICommandRaw("/setblock ~ ~-1 ~ minecraft:standing_sign"); err != nil {
			fmt.Println("  发 AI setblock 失败:", err)
		}
	}
	time.Sleep(800 * time.Millisecond)

	// (2) 写方块实体 NBT（坐标必须与 (1) 完全一致，否则服务端丢弃）
	m := dial.BuildSignNBTMap(int32(x), int32(y), int32(z), text, "")
	// TextOwner 实验：服务端能建出 FrontText 结构但把 Text 清空，
	// 怀疑它按 TextOwner 校验作者身份。用 NC_SIGN_OWNER 覆盖两面的 TextOwner。
	if owner := strings.TrimSpace(os.Getenv("NC_SIGN_OWNER")); owner != "" {
		for _, side := range []string{"FrontText", "BackText"} {
			if s, ok := m[side].(map[string]any); ok {
				s["TextOwner"] = owner
			}
		}
		fmt.Printf("  （TextOwner 覆盖为 %q）\n", owner)
	}
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("编码告示牌 NBT 失败: %w", err)
	}
	if err := a.conn.SendBlockNBT(building.BlockNBT{
		Name: "minecraft:standing_sign",
		Raw:  raw,
		Kind: "sign",
	}, x, y, z); err != nil {
		return fmt.Errorf("SendBlockNBT 失败: %w", err)
	}
	fmt.Println("  已写入告示牌 NBT，等服务端回声...")
	time.Sleep(1500 * time.Millisecond)

	// (3) 读服务端回推的方块实体
	found := false
	for _, e := range dial.ActorCacheSnapshot() {
		if e.X == x && e.Y == y && e.Z == z {
			found = true
			front, back := dial.SignTextOf(e.Raw)
			fmt.Printf("  <- 服务端回声: FrontText=%q BackText=%q raw=%d 字节\n", front, back, len(e.Raw))
		}
	}
	if !found {
		fmt.Printf("  缓存里没有 (%d,%d,%d) 的 BlockActorData（共缓存 %d 条）\n", x, y, z, dial.ActorCacheLen())
	}
	return nil
}
