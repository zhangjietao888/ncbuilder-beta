package main

// testsign：验证「导入通道能不能写告示牌文字」。
//
// 为什么单独测：告示牌文字一直是 0/45，而导入时走的是 SendBlockNBT -> BlockActorData
// 这条路（与命令方块、容器共用），已成功写入 899 个方块实体。所以要分开确认：
//   (1) 命令把方块摆上 -> (2) SendBlockNBT 写 FrontText -> (3) 服务端是否把文字存住并回声
//
// 判定方式：写完后读服务端推回来的 BlockActorData 缓存（ActorCacheSnapshot），
// 里面 FrontText.Text 等于我们写的值 -> 这条路能写告示牌；否则说明服务端丢弃。

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/building"
	"nc/internal/dial"
)

func (a *App) cmdTestSign(args []string) error {
	if len(args) < 4 {
		fmt.Println("  用法: testsign <x> <y> <z> <文字>")
		return nil
	}
	x, _ := strconv.Atoi(args[0])
	y, _ := strconv.Atoi(args[1])
	z, _ := strconv.Atoi(args[2])
	text := strings.Join(args[3:], " ")

	// (1) 先把方块摆上（standing_sign）
	msg, ok, _, _ := a.conn.SendCommandResult(
		fmt.Sprintf("setblock %d %d %d minecraft:standing_sign", x, y, z), dial.CmdTimeout())
	fmt.Printf("  setblock 回执: ok=%v msg=%q\n", ok, msg)
	time.Sleep(500 * time.Millisecond)

	// (2) 构造告示牌 NBT 并写入
	m := dial.BuildSignNBTMap(int32(x), int32(y), int32(z), text, "")
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("编码告示牌 NBT 失败: %w", err)
	}
	nb := building.BlockNBT{
		Name: "minecraft:standing_sign",
		Raw:  raw,
		Kind: "sign",
	}
	if err := a.conn.SendBlockNBT(nb, x, y, z); err != nil {
		return fmt.Errorf("SendBlockNBT 失败: %w", err)
	}
	fmt.Printf("  已写入告示牌 NBT (%d,%d,%d) 文字=%q，等服务端回声...\n", x, y, z, text)
	time.Sleep(1500 * time.Millisecond)

	// (3) 读服务端回推的方块实体数据
	found := false
	for _, e := range dial.ActorCacheSnapshot() {
		if e.X == x && e.Y == y && e.Z == z {
			found = true
			front, back := dial.SignTextOf(e.Raw)
			fmt.Printf("  <- 服务端回声: FrontText=%q BackText=%q raw=%d 字节\n",
				front, back, len(e.Raw))
		}
	}
	if !found {
		fmt.Println("  服务端没有推回该位置的 BlockActorData（缓存里没有）")
	}
	return nil
}
