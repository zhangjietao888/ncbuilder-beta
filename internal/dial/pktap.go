package dial

// 入站包计数的轻量探针（只在显式注册后才有开销）。
//
// 用途：判定「点了告示牌之后服务端到底回了哪些包」--
// 这是「点击姿势对不对」的直接证据，比看日志猜可靠。
// 默认没有注册，PacketFunc 里那行就是一个 nil 判断。

import "sync/atomic"

// PacketTap 入站包的观察者：包 ID + 载荷长度
type PacketTap func(id uint32, size int)

var packetTap atomic.Pointer[PacketTap]

// SetPacketTap 注册/注销（传 nil 注销）入站包观察者
func SetPacketTap(f PacketTap) {
	if f == nil {
		packetTap.Store(nil)
		return
	}
	packetTap.Store(&f)
}

// tapInbound PacketFunc 里调用；没注册时是空转
func tapInbound(id uint32, size int) {
	if p := packetTap.Load(); p != nil {
		(*p)(id, size)
	}
}
