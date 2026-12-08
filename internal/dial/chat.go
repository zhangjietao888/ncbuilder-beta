package dial

// 游戏内对话入口：以聊天的形式在游戏里发言。
//
// 参考实现（PhoenixBuilder 的 SendChat）用的是 packet.Text：
// 类型 TextTypeChat，SourceName 填自己的显示名。

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Say 在游戏里发一条聊天
func (c *Conn) Say(text string) error {
	return c.WritePacket(&packet.Text{
		TextType:         packet.TextTypeChat,
		NeedsTranslation: false,
		SourceName:       c.displayName,
		Message:          text,
		XUID:             c.xuid,
	})
}

// SetChatIdentity 设置发言用的显示名与 XUID（登录后调用一次）
func (c *Conn) SetChatIdentity(displayName, xuid string) {
	c.displayName = displayName
	c.xuid = xuid
}
