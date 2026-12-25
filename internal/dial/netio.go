package dial

// 发包出口与几个「按连接取状态」的小工具。
//
// 为什么要有 sink：告示牌 / 容器的正规链路是多步的（对准 -> 点击 -> 等 OpenSign ->
// 回 BlockActorData，或 取物 -> 改名 -> Place -> Close），离线要能断言「发了哪些包、
// 什么顺序、字段对不对」。把出口抽成接口，单测里塞一个记录器就能跑，不需要真账号。

import (
	"os"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// packetWriter 发包出口的抽象（生产环境由 *minecraft.Conn 满足）
type packetWriter interface {
	WritePacket(pk packet.Packet) error
}

// writeOut 统一出口：sink 优先，其次底层连接。
func (c *Conn) writeOut(pk packet.Packet) error {
	if c.sink != nil {
		return c.sink.WritePacket(pk)
	}
	return c.inner.WritePacket(pk)
}

// writeBatchOut 将多个包放进同一个压缩批次，规避 inbound handler 在两包之间
// 触发 Flush 导致批次被拆散（官方 rec2063 四包同批）。
func (c *Conn) writeBatchOut(pks []packet.Packet) error {
	if c.sink != nil {
		for _, pk := range pks {
			if err := c.sink.WritePacket(pk); err != nil {
				return err
			}
		}
		return nil
	}
	if bw, ok := any(c.inner).(interface{ WritePacketBatch([]packet.Packet) error }); ok {
		return bw.WritePacketBatch(pks)
	}
	for _, pk := range pks {
		if err := c.inner.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

// logf nil 安全的日志（测试里 Logf 可能是 nil）
func (c *Conn) logf(format string, args ...any) {
	if c.Logf == nil {
		return
	}
	c.Logf(format, args...)
}

// netLog 交互链路日志：NC_LOG_NET=1 时输出。
//
// 排障顺序：先看有没有「-> 点击」，再看有没有「<- OpenSign」，最后看
// 「-> BlockActorData」。缺哪一段就说明卡在哪一步。
func (c *Conn) netLog(format string, args ...any) {
	if os.Getenv("NC_LOG_NET") == "" {
		return
	}
	c.logf("[net] "+format, args...)
}

// runtimeID 玩家运行时 ID（测试里没有底层连接 -> 0）
func (c *Conn) runtimeID() uint64 {
	if c.inner == nil {
		return 0
	}
	return c.inner.GameData().EntityRuntimeID
}

// gameItems 服务端下发的物品运行时 ID 表（测试里为空）
func (c *Conn) gameItems() []protocol.ItemEntry {
	if c.inner == nil {
		return nil
	}
	return c.inner.GameData().Items
}

// itemRuntimeID 物品名 -> 运行时 ID
//
// 只在「背包快照里查不到真实物品栈」时兜底用（例如刚进服还没收到交易包）。
func (c *Conn) itemRuntimeID(name string) (int32, bool) {
	want := strings.TrimPrefix(strings.TrimSpace(name), "minecraft:")
	if want == "" {
		return 0, false
	}
	for _, it := range c.gameItems() {
		if strings.TrimPrefix(it.Name, "minecraft:") == want {
			return int32(it.RuntimeID), true
		}
	}
	return 0, false
}

// sendCmd 下发一条命令（走 AI 命令通道；未配置就是普通 CommandRequest）
func (c *Conn) sendCmd(cmd string) error { return c.SendCommand(cmd) }
