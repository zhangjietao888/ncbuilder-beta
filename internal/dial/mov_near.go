package dial

import (
	"fmt"
	"math"
	"time"
)

// MoveNear 把自己传送到 (x,y,z) 附近，然后**等坐标真的变了**再返回。
//
// 为什么不能只发完命令就点：这个服 /tp 要几十秒才生效，命令回执还经常不回来，
// 于是点击发出去时服务端眼里我们还在老位置，交互被判越距直接忽略。
func (c *Conn) MoveNear(x, y, z float64, timeout time.Duration) error {
	// 优先用 MovePlayer（本服是客户端权威移动，服务端接受它）：
	// /tp 在这个服上经常几十秒才生效甚至不生效，靠它定位点击必然落空。
	if err := c.SendMovePlayerAt(x, y, z); err != nil {
		return fmt.Errorf("发 MovePlayer 失败: %w", err)
	}
	c.SetPosition(x, y, z)
	// 同时发一条 /tp 兜底（服务端若纠正位置，会以 MovePlayer 回来）
	_ = c.SendCommand(fmt.Sprintf("tp %.2f %.2f %.2f", x, y, z))
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		px, py, pz := c.Position()
		dx, dy, dz := px-x, py-y, pz-z
		if math.Sqrt(dx*dx+dy*dy+dz*dz) < 4 {
			return nil
		}
		if c.Dead() {
			return fmt.Errorf("连接已断开")
		}
		time.Sleep(500 * time.Millisecond)
	}
	px, py, pz := c.Position()
	return fmt.Errorf("%s 内没到位（当前 %.1f %.1f %.1f，目标 %.1f %.1f %.1f）",
		timeout, px, py, pz, x, y, z)
}
