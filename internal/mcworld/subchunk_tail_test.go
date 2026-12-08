package mcworld

// 真实载荷回归：租赁服（10000000 / 1.21.130）下发的、含方块实体尾巴的子区块。
//
// 样本来自线上抓包（chunk 375,0,375）：一个 stone 平台 + 命令方块 / 箱子 / 木桶。
// 用途：保证「切尾巴 -> 方块能解」「尾巴 -> 实体 id/坐标能解」两条不回归。

import (
	"os"
	"testing"

	"nc/internal/worldgrab"
)

func TestSplitRealSubChunkWithEntities(t *testing.T) {
	payload, err := os.ReadFile("testdata/subchunk_with_entities.bin")
	if err != nil {
		t.Fatalf("读样本失败: %v", err)
	}
	sub, tail, ok := SplitNEMCSubChunk(payload)
	if !ok {
		t.Fatal("真实载荷应该被识别成网易 v9 子区块")
	}
	if len(sub) != 1670 {
		t.Fatalf("子区块部分 %d 字节，期望 1670", len(sub))
	}
	if len(tail) != 216 {
		t.Fatalf("尾巴 %d 字节，期望 216", len(tail))
	}

	// 不切尾巴 -> 网易 v9 解码器必然失败（这就是老代码「方块全丢」的根因）
	if _, _, err := worldgrab.DecodeSubChunkGrid(payload, nil); err == nil {
		t.Fatal("原样整段应该解不开（尾巴不是子区块格式的一部分）")
	}
	// 切掉尾巴 -> 能解，且 stone 平台在
	grid, st, err := worldgrab.DecodeSubChunkGrid(sub, nil)
	if err != nil {
		t.Fatalf("切尾巴后仍解不开: %v", err)
	}
	if st.Bits != 3 || st.Blocks != 67 {
		t.Fatalf("解码统计不对: %+v", st)
	}
	if grid[0].Name != "stone" && grid[1].Name != "stone" {
		t.Fatalf("前两格不是 stone: %q %q", grid[0].Name, grid[1].Name)
	}

	ents, err := DecodeSubChunkEntities(tail)
	if err != nil {
		t.Fatalf("解尾巴失败: %v", err)
	}
	if len(ents) != 3 {
		t.Fatalf("实体 %d 条，期望 3 条", len(ents))
	}
	got := map[string][3]int{}
	for _, e := range ents {
		got[e.ID] = [3]int{e.X, e.Y, e.Z}
		if len(e.Raw) == 0 {
			t.Fatalf("%s 没有原始字节", e.ID)
		}
	}
	for id, want := range map[string][3]int{
		"CommandBlock": {6001, 1, 6001},
		"Chest":        {6003, 1, 6001},
		"Barrel":       {6007, 1, 6001},
	} {
		if got[id] != want {
			t.Fatalf("%s 坐标 %v，期望 %v", id, got[id], want)
		}
	}
}

func TestSplitNEMCSubChunkNoTail(t *testing.T) {
	// 手动造一个「整层同方块、无尾巴」的最小 v9 载荷
	payload := []byte{9, 1, 0, 0}
	sub, tail, ok := SplitNEMCSubChunk(payload)
	if !ok || len(sub) != 4 || len(tail) != 0 {
		t.Fatalf("ok=%v sub=%d tail=%d", ok, len(sub), len(tail))
	}
	// 非网易载荷：不认，原样返回
	sub, _, ok = SplitNEMCSubChunk([]byte{1, 2, 3, 4})
	if ok || len(sub) != 4 {
		t.Fatalf("不该认这段载荷: ok=%v", ok)
	}
}
