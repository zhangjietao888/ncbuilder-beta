package main

// itemprobe：探测本服「命令通道」对物品 NBT/组件的支持程度。
//
// 背景（docs/写入限制 §三）：旧式 replaceitem NBT 语法全失败；
// 但 1.20.50+ 的 Bedrock 支持新的物品组件语法，且 NetEase 版本不一定同步。
// 这里把候选语法逐个发出去，看服务端回执是成功还是 [fail]，为「不改名铁砧」找依据。

import (
	"fmt"
	"strings"

	"nc/internal/dial"
)

func (a *App) cmdItemProbe(args []string) error {
	if a.conn == nil || a.conn.Dead() {
		return fmt.Errorf("还没连上服务器")
	}
	cmds := []string{
		// 新组件语法（1.20.50+）
		`give @s diamond_sword 1 0 {"minecraft:custom_name":"NC徽记A"}`,
		`replaceitem entity @s slot.hotbar 0 diamond_sword 1 0 {"minecraft:custom_name":"NC徽记B"}`,
		// 组件名不带命名空间
		`replaceitem entity @s slot.hotbar 0 diamond_sword 1 0 {"custom_name":"NC徽记C"}`,
		// 旧式嵌套 NBT（已知失败，做对照）
		`replaceitem entity @s slot.hotbar 0 diamond_sword 1 0 {"display":{"Name":"NC徽记D"}}`,
		// 附魔：命令通道（PB 做法）
		`enchant @s sharpness 5`,
		// 书面内容组件（讲台/书）
		`give @s written_book 1 0 {"minecraft:written_book_content":{"title":"NC","author":"NC","pages":["hello"]}}`,
	}
	if len(args) > 0 {
		cmds = []string{strings.Join(args, " ")}
	}
	for i, c := range cmds {
		msg, ok, hasResult, _ := a.conn.SendCommandResult(c, dial.CmdTimeout())
		fmt.Printf("  [%d] %s\n      -> ok=%v hasResult=%v msg=%q\n", i+1, c, ok, hasResult, msg)
	}
	return nil
}
