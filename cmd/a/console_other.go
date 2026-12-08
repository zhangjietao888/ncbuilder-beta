//go:build !windows

package main

// initConsole 在非 Windows 平台什么都不用做：终端本身就是 UTF-8 + ANSI。
func initConsole() {}
