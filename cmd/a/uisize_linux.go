//go:build linux

package main

import (
	"syscall"
	"unsafe"
)

type winSize struct {
	Row, Col, Xpixel, Ypixel uint16
}

// termWidth 取终端列数；拿不到时返回 80。
func termWidth() int {
	var ws winSize
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(1), uintptr(0x5413), uintptr(unsafe.Pointer(&ws)))
	if errno != 0 || ws.Col == 0 {
		return 80
	}
	return int(ws.Col)
}
