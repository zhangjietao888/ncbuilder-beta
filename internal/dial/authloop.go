package dial

// authloop / moveloop 用的循环间隔。
//
// 这个符号原本在 aim.go 里（我加的拨测代码），刚才为了回到存档基线把 aim.go
// 整份还原了，所以单开一个小文件把它补回来，避免动存档里的逻辑。

import (
	"os"
	"strconv"
	"time"
)

// AuthLoopInterval authloop/moveloop 的发送间隔，默认 200ms，
// 可用 NC_AUTH_LOOP_MS 覆盖。
func AuthLoopInterval() time.Duration {
	if v := os.Getenv("NC_AUTH_LOOP_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 200 * time.Millisecond
}
