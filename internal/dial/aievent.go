package dial

// AI 事件探测：向网易私有通道发一条 ModEventC2S，用来自查「AI 伙伴支持哪些事件」。
//
// 背景：命令能走通靠的是 ModEventC2S / aiCommand / ExecuteCommandEvent。
// 方块交互（开容器、编辑告示牌）走标准 Bedrock 交互包会被服务端掐断，
// 所以唯一可能的路是「AI 伙伴自有事件」。这里给一个通用发包口，便于逐个试事件名。

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/netease"
)

// SendAIEvent 发送 ["ModEventC2S", ["Minecraft", module, event, payload], nil]
func (c *Conn) SendAIEvent(module, event string, payload map[string]any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	value := []any{
		"ModEventC2S",
		[]any{"Minecraft", module, event, payload},
		nil,
	}
	body, err := netease.EncodePyRpc(value)
	if err != nil {
		return err
	}
	return c.inner.WritePacket(&rawPacket{
		id:      uint32(netease.PyRpcPacketID),
		payload: body,
	})
}

// SendAICommandRaw 用 aiCommand/ExecuteCommandEvent 发一条命令，返回错误
func (c *Conn) SendAICommandRaw(cmd string) error {
	body, err := netease.EncodeAICommand(cmd, netease.NewUUID())
	if err != nil {
		return err
	}
	return c.inner.WritePacket(&rawPacket{
		id:      uint32(netease.PyRpcPacketID),
		payload: body,
	})
}

var _ = packet.IDClientCacheStatus
