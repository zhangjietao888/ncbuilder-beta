package dial

// 对照实验用：按需发一条 MovePlayer，让 cmd 层能以任意频率重复发送，
// 从而区分「AuthInput 内容问题」与「高频发包本身的问题」。

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// SendMoveLoopOnce 发一条 MovePlayer（MoveModeReset），位置取当前记录值。
func (c *Conn) SendMoveLoopOnce() error {
	return c.sendMovePlayer(packet.MoveModeReset)
}
