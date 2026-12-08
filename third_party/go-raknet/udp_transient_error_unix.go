//go:build !windows

package raknet

import (
	"errors"
	"syscall"
)

// isTransientUDPReadError returns true for read errors on connected UDP sockets
// commonly caused by ICMP errors. These may be due to lossy client networks or
// normal transient conditions, and are safe to retry during the handshake.
func isTransientUDPReadError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ECONNRESET:
			return true
		}
	}
	return false
}

// isOversizedUDPRead 判断错误是不是「收到了一个超过缓冲区的 UDP 数据报」。
//
// 这类错误和 isTransientUDPReadError 不是一回事：
//
//   - 后者是连接层面的瞬时故障（ICMP 错误），重试有意义
//   - 前者只是「这个包塞不下」，把它丢掉继续读就行，重试次数不该被它吃掉
//
// MTU 探测阶段尤其常见：服务端这时可能已经在往外发游戏数据，
// 那些包比探测回包大。之前把 EMSGSIZE 当成普通瞬时错误，
// 十次就耗尽重试预算，结果客户端放弃了、服务端那边会话还在
// （表现就是「机器人已经进服，终端却说连不上」）。
func isOversizedUDPRead(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == syscall.EMSGSIZE
	}
	return false
}
