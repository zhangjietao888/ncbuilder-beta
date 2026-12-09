//go:build !linux

package main

import "fmt"

// 非 Linux 平台（如 Windows CI）不提供 AF_PACKET 抓包，保留占位以免 go build ./... 失败。
func main() {
	fmt.Println("sniffer_android: 仅支持 Linux/Android")
}
