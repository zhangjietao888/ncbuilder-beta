//go:build windows

package raknet

import (
	"errors"
	"syscall"
)

// Winsock error codes for transient UDP errors.
const (
	wsaeConnRefused = syscall.Errno(10061) // ECONNREFUSED
	wsaeHostUnreach = syscall.Errno(10065) // EHOSTUNREACH
	wsaeNetUnreach  = syscall.Errno(10051) // ENETUNREACH
	wsaeConnReset   = syscall.Errno(10054) // ECONNRESET
	wsaeConnAborted = syscall.Errno(10053) // ECONNABORTED
	wsaeMsgSize     = syscall.Errno(10040) // WSAEMSGSIZE（message too long）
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
		case wsaeConnRefused, wsaeHostUnreach, wsaeNetUnreach, wsaeConnReset, wsaeConnAborted:
			return true
		}
	}
	return false
}

// isOversizedUDPRead 判断错误是不是「收到了一个超过缓冲区的 UDP 数据报」。
//
// 和瞬时错误区分开：这种包丢掉继续读就行，不该消耗重试次数。
func isOversizedUDPRead(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == wsaeMsgSize
	}
	return false
}
