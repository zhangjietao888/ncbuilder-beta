package main

// actordump / actorwatch：打印服务端推下来的方块实体数据（BlockActorData）。
//
// 用途：官方客户端改告示牌/开箱子时，服务端会把方块实体 NBT 推给附近玩家；
// 我们的机器人只要站在旁边，就能抓到「服务端当前认可的真实 NBT」。
// 这是不需要抓包/解密的「实际游戏数据」观察口。

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"

	"nc/internal/dial"
)

func (a *App) cmdActorDump(args []string) error {
	radius := 64.0
	if len(args) > 0 {
		if _, err := fmt.Sscanf(args[0], "%f", &radius); err != nil {
			fmt.Println("  用法: actordump [半径]")
			return nil
		}
	}
	entries := dial.ActorCacheSnapshot()
	if len(entries) == 0 {
		fmt.Println("  (缓存为空：附近还没有服务端推下来的方块实体)")
		return nil
	}
	shown := 0
	for _, e := range entries {
		if radius > 0 {
			px, py, pz := a.conn.Position()
			dx := float64(e.X) - px
			dy := float64(e.Y) - py
			dz := float64(e.Z) - pz
			if dx*dx+dy*dy+dz*dz > radius*radius {
				continue
			}
		}
		shown++
		fmt.Printf("  (%d,%d,%d) raw=%d 字节\n", e.X, e.Y, e.Z, len(e.Raw))
		dumpNBTText(e.Raw)
	}
	fmt.Printf("  共 %d 条缓存，显示 %d 条（半径 %.0f）\n", len(entries), shown, radius)
	return nil
}

func dumpNBTText(raw []byte) {
	var m map[string]any
	if err := nbt.UnmarshalEncoding(raw, &m, nbt.LittleEndian); err != nil {
		fmt.Printf("    (解析失败: %v) head=%x\n", err, raw[:minInt(24, len(raw))])
		return
	}
	if id, ok := m["id"].(string); ok {
		fmt.Printf("    id=%s\n", id)
	}
	if t := textOf(m["FrontText"]); t != "" {
		fmt.Printf("    FrontText=%q\n", t)
	}
	if t := textOf(m["BackText"]); t != "" {
		fmt.Printf("    BackText=%q\n", t)
	}
	if items, ok := m["Items"].([]any); ok {
		fmt.Printf("    Items=%d\n", len(items))
		for i, it := range items {
			if i >= 8 {
				break
			}
			im, _ := it.(map[string]any)
			fmt.Printf("      [%d] Name=%v Count=%v Slot=%v keys=%d\n", i, im["Name"], im["Count"], im["Slot"], len(im))
		}
	}
	if s, ok := m["Command"].(string); ok && s != "" {
		fmt.Printf("    Command=%q\n", s)
	}
}

// cmdActorWatch 监听 n 秒，只打印新出现/内容变化的方块实体
func textOf(v any) string {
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

func (a *App) cmdActorWatch(args []string) error {
	seconds := 20
	if len(args) > 0 {
		if _, err := fmt.Sscanf(args[0], "%d", &seconds); err != nil {
			fmt.Println("  用法: actorwatch [秒数]")
			return nil
		}
	}
	prev := map[string]string{}
	snap := func() map[string]string {
		out := map[string]string{}
		for _, e := range dial.ActorCacheSnapshot() {
			key := fmt.Sprintf("%d,%d,%d", e.X, e.Y, e.Z)
			out[key] = string(e.Raw)
		}
		return out
	}
	base := snap()
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	fmt.Printf("  监听 %d 秒（等官方客户端在附近改告示牌/开箱子）...\n", seconds)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		for k, raw := range snap() {
			if prev[k] == raw {
				continue
			}
			if base[k] == raw {
				continue
			}
			prev[k] = raw
			fmt.Printf("  [变化] (%s) raw=%d\n", k, len(raw))
			dumpNBTText([]byte(raw))
		}
	}
	fmt.Println("  监听结束")
	return nil
}

var _ = os.Getenv
var _ = strings.TrimSpace
