package netease

// 网易租赁服的「AI 命令」通道。
//
// 为什么需要：标准 Bedrock 的 packet.CommandRequest 在租赁服上不被接受，
// 发出去服务端直接关连接（实测：第一条 fill 就让连接断掉）。
// PhoenixBuilder 把这套实现整个换掉了，注释写着
// "The implementation of command execution has been replaced with sending Netease ai commands"。
//
// 具体形态（fastbuilder/game_control/game_interface/commands.go + py_rpc 定义）：
//
//	event  := ExecuteCommandEvent{CommandLine, CommandRequestID}
//	module := AICommand{Module: DefaultModule{Event: &event}}
//	park   := Minecraft{Default: Default{Module: &module}}
//	packet.PyRpc{Value: py_rpc.Marshal(&ModEvent{Package: &park, Type: ModEventClientToServer})}
//
// 展开成 msgpack 就是：
//
//	["ModEventC2S", ["Minecraft", "aiCommand", "ExecuteCommandEvent",
//	                 {"cmd": "<命令>", "uuid": "<uuid 字符串>"}], nil]
//
// 注意 ModEvent 的 module 是 "aiCommand"，不是 "aiPartnerCommand"
// （后者是权限事件里出现的模块名，别混）。

import (
	"crypto/rand"
	"fmt"
)

// AIModule / AIEvent 常量
const (
	// AIModule 执行命令用的 mod 模块名
	AIModule = "aiCommand"
	// AIEvent 执行命令用的事件名
	AIEvent = "ExecuteCommandEvent"
)

// NewUUID 生成一个 v4 UUID 字符串。
//
// 自己实现是为了不给这个包增加依赖；格式与 google/uuid 一致。
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 退化成时间相关的伪随机（正常不会走到这里）
		for i := range b {
			b[i] = byte(i * 7)
		}
	}
	b[6] = (b[6] & 0x0F) | 0x40 // version 4
	b[8] = (b[8] & 0x3F) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// AICommandValue 构造 AI 命令的 msgpack 值
func AICommandValue(command, requestID string) any {
	return []any{
		"ModEventC2S",
		[]any{
			"Minecraft",
			AIModule,
			AIEvent,
			map[string]any{
				"cmd":  command,
				"uuid": requestID,
			},
		},
		nil,
	}
}

// EncodeAICommand 编成可以直接发的 PyRpc 载荷
func EncodeAICommand(command, requestID string) ([]byte, error) {
	return EncodePyRpc(AICommandValue(command, requestID))
}
