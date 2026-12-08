package dial

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestGrabIngest 收包侧：坐标还原 + 只认 Success + 维度过滤
func TestGrabIngest(t *testing.T) {
	ing := newGrabIngest()
	sc := &packet.SubChunk{
		Dimension: 0,
		Position:  protocol.SubChunkPos{5, 0, -3},
		SubChunkEntries: []protocol.SubChunkEntry{
			{Offset: protocol.SubChunkOffset{1, 2, -1}, Result: protocol.SubChunkResultSuccess, RawPayload: []byte{8, 1, 0}},
			{Offset: protocol.SubChunkOffset{0, 0, 0}, Result: protocol.SubChunkResultSuccess, RawPayload: nil},       // 空载荷
			{Offset: protocol.SubChunkOffset{0, 3, 0}, Result: protocol.SubChunkResultChunkNotFound, RawPayload: nil}, // 区块没加载
			{Offset: protocol.SubChunkOffset{0, 4, 0}, Result: protocol.SubChunkResultSuccessAllAir, RawPayload: nil}, // 全空气
			{Offset: protocol.SubChunkOffset{0, 5, 0}, Result: protocol.SubChunkResultIndexOutOfBounds},
		},
	}
	ing.add(sc, 0)

	if len(ing.data) != 1 {
		t.Fatalf("只应收集到 1 个有载荷的子区块，得到 %d: %+v", len(ing.data), ing.data)
	}
	got, ok := ing.data[subChunkKey{6, 2, -4}]
	if !ok {
		t.Fatalf("坐标应为 (5+1, 0+2, -3-1) = (6,2,-4)，实际 %+v", ing.data)
	}
	if string(got.payload) != string([]byte{8, 1, 0}) {
		t.Fatalf("载荷不对: %v", got.payload)
	}
	if ing.notFound != 1 {
		t.Fatalf("ChunkNotFound 计数应为 1，得到 %d", ing.notFound)
	}
	// 应答落在两个区块：(6,-4)（x/z 有偏移的那条）和 (5,-3)
	if len(ing.answered) != 2 {
		t.Fatalf("应答区块数应为 2，得到 %d: %v", len(ing.answered), ing.answered)
	}
	if _, ok := ing.answered[[2]int32{5, -3}]; !ok {
		t.Fatalf("应答区块应包含 (5,-3)，实际 %v", ing.answered)
	}
	if _, ok := ing.answered[[2]int32{6, -4}]; !ok {
		t.Fatalf("应答区块应包含 (6,-4)，实际 %v", ing.answered)
	}

	// 维度不符：整条忽略
	before := len(ing.answered)
	ing.add(&packet.SubChunk{
		Dimension:       1,
		Position:        protocol.SubChunkPos{9, 0, 9},
		SubChunkEntries: []protocol.SubChunkEntry{{Result: protocol.SubChunkResultSuccess, RawPayload: []byte{1}}},
	}, 0)
	if len(ing.answered) != before || len(ing.data) != 1 {
		t.Fatalf("别的维度不该收进来")
	}

	// nil 不能崩
	ing.add(nil, 0)
}

// TestGrabCoordHelpers 坐标工具
func TestGrabCoordHelpers(t *testing.T) {
	if a, b := sortInts(5, -3); a != -3 || b != 5 {
		t.Fatalf("sortInts(5,-3) = %d,%d", a, b)
	}
	cases := map[[2]int]int{
		{0, 16}:   0,
		{15, 16}:  0,
		{16, 16}:  1,
		{-1, 16}:  -1,
		{-16, 16}: -1,
		{-17, 16}: -2,
		{600, 16}: 37,
		{631, 16}: 39,
		{-64, 16}: -4,
	}
	for in, want := range cases {
		if got := floorDiv(in[0], in[1]); got != want {
			t.Fatalf("floorDiv(%d,16) = %d，期望 %d", in[0], got, want)
		}
	}
}
