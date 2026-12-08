package dial

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestParseNetworkStackLatency 校验手工解 S2C NetworkStackLatency 的布局：
// int64-LE Timestamp | bool NeedsResponse。
func TestParseNetworkStackLatency(t *testing.T) {
	payload := make([]byte, 9)
	binary.LittleEndian.PutUint64(payload[:8], uint64(1700000000123))
	payload[8] = 1
	ts, need, ok := parseNetworkStackLatency(payload)
	if !ok || !need || ts != 1700000000123 {
		t.Fatalf("解析结果 = (%d, %v, %v)，期望 (1700000000123, true, true)", ts, need, ok)
	}

	payload[8] = 0
	if _, need, ok := parseNetworkStackLatency(payload); !ok || need {
		t.Fatalf("NeedsResponse=false 时解析成 need=%v ok=%v", need, ok)
	}

	// 只有 8 字节：时间戳能拿到，NeedsResponse 视为 false
	if ts, need, ok := parseNetworkStackLatency(payload[:8]); !ok || need || ts != 1700000000123 {
		t.Fatalf("8 字节载荷解析成 (%d, %v, %v)", ts, need, ok)
	}
	// 太短：直接放弃（不能瞎猜，猜错会回一个错的 timestamp）
	if _, _, ok := parseNetworkStackLatency([]byte{1, 2, 3}); ok {
		t.Fatal("3 字节载荷不该被接受")
	}
}

// TestFullEnabled 校验 Options.FullPackets 的三态：nil = 开（一键退回靠显式 false）。
func TestFullEnabled(t *testing.T) {
	if !fullEnabled(Options{}) {
		t.Fatal("未设置时应默认开启")
	}
	if !fullEnabled(Options{FullPackets: Bool(true)}) {
		t.Fatal("显式 true 时应开启")
	}
	if fullEnabled(Options{FullPackets: Bool(false)}) {
		t.Fatal("显式 false 时应关闭")
	}
}

// TestFullPacketsMarshal 确认补的包能真的编出字节。
//
// 重点在 PlayerAuthInput.InputData：protocol.Bitset 的零值内部 *big.Int 是 nil，
// 直接 Marshal 会 panic -- 必须用 protocol.NewBitset 建。这条测试就是钉这个点。
func TestFullPacketsMarshal(t *testing.T) {
	pa := &packet.PlayerAuthInput{
		InputData:        protocol.NewBitset(packet.PlayerAuthInputBitsetSize),
		InputMode:        packet.InputModeTouch,
		PlayMode:         packet.PlayModeNormal,
		InteractionModel: packet.InteractionModelTouch,
		Tick:             1,
	}
	buf := &bytes.Buffer{}
	w := protocol.NewWriter(buf, 0)
	pa.Marshal(w)
	if buf.Len() == 0 {
		t.Fatal("PlayerAuthInput 编出 0 字节")
	}

	buf.Reset()
	mp := &packet.MovePlayer{
		EntityRuntimeID: 1,
		Mode:            packet.MoveModeReset,
		OnGround:        true,
		Tick:            1,
	}
	mp.Marshal(protocol.NewWriter(buf, 0))
	if buf.Len() == 0 {
		t.Fatal("MovePlayer 编出 0 字节")
	}

	buf.Reset()
	nl := &packet.NetworkStackLatency{Timestamp: 123, NeedsResponse: false}
	nl.Marshal(protocol.NewWriter(buf, 0))
	if buf.Len() != 9 {
		t.Fatalf("NetworkStackLatency 编出 %d 字节，期望 9", buf.Len())
	}
	if got := int64(binary.LittleEndian.Uint64(buf.Bytes()[:8])); got != 123 {
		t.Fatalf("时间戳编成 %d，期望 123", got)
	}
}
