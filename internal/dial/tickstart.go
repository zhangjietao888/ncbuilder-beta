package dial

// tick 起始值：真实客户端的 PlayerAuthInput.Tick 是几百万级的，
// 我们从 0 开始递增可能被服务端判为异常（例如按「与本地下发的 tick 差值」校验）。
// 用 NC_AUTH_TICK_START 指定一个大的起始值做对照实验。

import (
	"os"
	"strconv"
)

// AuthTickStartValue 读取 NC_AUTH_TICK_START（缺省 0，表示沿用原有行为）。
func AuthTickStartValue() int64 {
	if v := os.Getenv("NC_AUTH_TICK_START"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// SeedAuthTick 把当前 tick 计数器设成给定值（<=0 时不动）。
func (c *Conn) SeedAuthTick(v int64) {
	if v <= 0 {
		return
	}
	st := c.state()
	st.aimMu.Lock()
	st.tick = uint64(v)
	st.aimMu.Unlock()
}
