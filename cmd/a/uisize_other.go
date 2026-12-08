//go:build !linux

package main

import (
	"os"
	"strconv"
)

// termWidth 非 Linux 平台没做 ioctl，优先读 COLUMNS，否则按 80 算。
// 进度行会被 uiFit 进一步截断，所以这个值偏大也不至于折行。
func termWidth() int {
	if v := os.Getenv("COLUMNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 80
}
