package building

import (
	"os"
	"testing"
)

// TestOpenRealBDXWithCommandBlocks 回归：真实 .bdx（含 27 号指令命令方块）
// 曾因为命令方块数据多读 1 个 bool 导致流对不齐，最后报「未知指令 0x02」。
// 样例：cmd/a/testdata/色盲派对精美版.bdx（102x43x82）。
func TestOpenRealBDXWithCommandBlocks(t *testing.T) {
	const p = "../../cmd/a/testdata/色盲派对精美版.bdx"
	if _, err := os.Stat(p); err != nil {
		t.Skip("样例不存在:", err)
	}
	v, err := Open(p)
	if err != nil {
		t.Fatalf("解析真实 BDX 失败: %v", err)
	}
	if v.Width != 102 || v.Height != 43 || v.Length != 82 {
		t.Fatalf("尺寸不对: %dx%dx%d", v.Width, v.Height, v.Length)
	}
}
