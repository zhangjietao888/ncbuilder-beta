//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procSetConsoleOutputCP = kernel32.NewProc("SetConsoleOutputCP")
	procSetConsoleCP       = kernel32.NewProc("SetConsoleCP")
	procGetStdHandle       = kernel32.NewProc("GetStdHandle")
	procGetConsoleMode     = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode     = kernel32.NewProc("SetConsoleMode")
)

const (
	// STD_OUTPUT_HANDLE / STD_ERROR_HANDLE 是 DWORD(-11) / DWORD(-12)
	stdOutputHandle int32 = -11
	stdErrorHandle  int32 = -12
	// ENABLE_VIRTUAL_TERMINAL_PROCESSING
	enableVirtualTerminalProcessing = 0x0004
)

// initConsole 修正 Windows 控制台的显示：
//
//  1. 代码页改成 65001（UTF-8），否则 cmd.exe 默认 936 会把中文打成乱码
//  2. 打开 VT 处理，否则程序里的 ANSI 颜色/进度条会显示成 <-[36m 这种可见转义
//
// 在 Windows Terminal / PowerShell 7 里本来就支持，这两步只是幂等的兜底。
func initConsole() {
	procSetConsoleOutputCP.Call(65001)
	procSetConsoleCP.Call(65001)
	for _, h := range []int32{stdOutputHandle, stdErrorHandle} {
		handle, _, _ := procGetStdHandle.Call(uintptr(h))
		if handle == 0 || handle == ^uintptr(0) {
			continue
		}
		var mode uint32
		if ok, _, _ := procGetConsoleMode.Call(handle, uintptr(unsafe.Pointer(&mode))); ok == 0 {
			continue
		}
		procSetConsoleMode.Call(handle, uintptr(mode|enableVirtualTerminalProcessing))
	}
}
