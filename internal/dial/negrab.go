package dial

// 排障用：网易自定义通道（packet id 200）原始载荷的落盘序号与写盘工具。
// NC_GRAB_NE=<目录> 时，dial.go 的 PacketFunc 会把每条载荷写成 ne_<序号>_<长度>.bin，
// 便于离线把整场会话的 ModEventS2C 事件全部解出来（日志里的 Brief 会截断）。

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
)

var neSeqCounter int

// grabNEFrame 把一条自定义通道载荷落盘；目录为空时什么都不做。
func grabNEFrame(dir string, payload []byte) {
	if dir == "" {
		return
	}
	neSeqCounter++
	fn := filepath.Join(dir, fmt.Sprintf("ne_%05d_%d.bin", neSeqCounter, len(payload)))
	_ = os.WriteFile(fn, payload, 0o644)
}

// 出生信号：由 PacketFunc（能看到 PlayStatus 的地方）置位，
// SpawnAndJoin 轮询这两个原子量，避免用 ReadPacket 和库抢包。
var spawnSeenAtom atomic.Bool

// spawnRejectAtom 非 0 表示服务端以某个 PlayStatus 拒绝登录（值是状态码）。
var spawnRejectAtom atomic.Int32
