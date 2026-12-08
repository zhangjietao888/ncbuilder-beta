package netease

// PyRpc -- 网易在 Bedrock 协议里插的私有包。
//
// 线上结构（对照 OmineDev/neomega-core 的 packet.PyRpc.Marshal 与实测抓包）：
//
//	varint(msgpack 长度) | msgpack 字节 | uint32 LE operationType
//
// 注意最后 4 字节是**小端序的固定常量**：
//
//	0x05db23ae  客户端 -> 服务端
//	0x0094d408  服务端 -> 客户端
//
// 实测抓到的 S2C 心跳尾部正是 08 d4 94 00（小端 0x0094d408）。
// 之前只当"多余的 4 字节"忽略掉，回包也漏了它 -- 那种包服务端不会认。
//
// packet id 用 200 (0xc8)：这是实测抓到的值。neomega 的表里写 195，那是它自己
// 那套编号；在我们的协议版本（898）里 195/198/199 都被官方包占用了。

import (
	"fmt"
)

const (
	// NeteaseJSONPacketID NeteaseJson 的 packet id。
	// 来源：neo-omega-kernel 的 id.go（IDNeteaseJson），值 203；与 PyRpc 相邻。
	NeteaseJSONPacketID = 203

	// PyRpcPacketID PyRpc 的 Bedrock packet id（实测）
	PyRpcPacketID = 200

	// PyRpcOperationTypeSend 客户端 -> 服务端
	PyRpcOperationTypeSend uint32 = 0x05db23ae
	// PyRpcOperationTypeRecv 服务端 -> 客户端
	PyRpcOperationTypeRecv uint32 = 0x0094d408
)

// EncodePyRpc 把 msgpack 值编成 PyRpc 载荷
func EncodePyRpc(value any) ([]byte, error) {
	mp, err := Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("msgpack: %w", err)
	}
	out := make([]byte, 0, len(mp)+8)
	out = appendVaruint(out, uint32(len(mp)))
	out = append(out, mp...)
	// operationType：小端 uint32。
	// 注意先赋给变量再转 byte -- 常量直接转 byte 会因溢出编译失败。
	op := PyRpcOperationTypeSend
	out = append(out, byte(op), byte(op>>8), byte(op>>16), byte(op>>24))
	return out, nil
}

// DecodePyRpc 拆出 msgpack 字节与 operationType
func DecodePyRpc(payload []byte) (mp []byte, opType uint32, err error) {
	if len(payload) < 5 {
		return nil, 0, fmt.Errorf("PyRpc 载荷太短（%d 字节）", len(payload))
	}
	// varint 长度
	var n uint32
	var shift uint
	i := 0
	for i < len(payload) {
		c := payload[i]
		i++
		n |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			break
		}
		shift += 7
		if shift > 28 {
			return nil, 0, fmt.Errorf("varint 长度过长")
		}
	}
	if int(n) > len(payload)-i-4 {
		return nil, 0, fmt.Errorf("声明长度 %d 超过剩余 %d", n, len(payload)-i-4)
	}
	mp = payload[i : i+int(n)]
	tail := payload[i+int(n):]
	if len(tail) < 4 {
		return nil, 0, fmt.Errorf("缺少 operationType")
	}
	opType = uint32(tail[0]) | uint32(tail[1])<<8 | uint32(tail[2])<<16 | uint32(tail[3])<<24
	return mp, opType, nil
}

// EncodePyRpcValue 用解码出的 msgpack 值重新封装（换 operationType）
func EncodePyRpcValue(value any, opType uint32) ([]byte, error) {
	mp, err := Marshal(value)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(mp)+8)
	out = appendVaruint(out, uint32(len(mp)))
	out = append(out, mp...)
	out = append(out, byte(opType), byte(opType>>8), byte(opType>>16), byte(opType>>24))
	return out, nil
}
