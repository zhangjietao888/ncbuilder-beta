package dial

import (
	"os"
	"strconv"
	"time"
)

// RunCommandRetry 发一条命令并等回执；没回执就重试（服务端限流时很常见）。
//
// 返回最后一次的回执文本与是否拿到回执。
func (c *Conn) RunCommandRetry(cmd string, attempts int, timeout time.Duration) (string, bool) {
	if attempts < 1 {
		attempts = 1
	}
	var last string
	for i := 0; i < attempts; i++ {
		msg, ok, hasResult, _ := c.SendCommandResult(cmd, timeout)
		if hasResult && ok {
			return msg, true
		}
		last = msg
		time.Sleep(2 * time.Second)
	}
	return last, false
}

// CmdTimeout 命令回执的等待时间。
//
// 实测这个租赁服在繁忙时 /gamerule 都要 7 秒才回，原来写死 8 秒会大量误判「没回执」。
// NC_CMD_TIMEOUT_MS 可覆盖，默认 20000。
func CmdTimeout() time.Duration {
	if v := os.Getenv("NC_CMD_TIMEOUT_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 20 * time.Second
}
