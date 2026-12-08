package netease

import (
	"encoding/hex"
	"testing"
)

// 这两段是从真实会话里抓到的载荷（dump-session.txt 里 ID 200 的两条）。
// 用真实字节做测试，比构造样本更能反映线上形状。
const (
	// ["ModEventS2C", ["Minecraft", "aiPartnerCommand", "PermissionStateInit", {"permission": {...}}], nil]
	modEventHex = "b00193c40b4d6f644576656e7453324394c4094d696e656372616674c4106169506172746e6572436f6d6d616e64c4135065726d697373696f6e5374617465496e697481c40a7065726d697373696f6e88c40874656c65706f7274c3c40e6f70656e636f6e7461696e657273c3c4046d696e65c3c4056275696c64c3c4026f70c3c40a61747461636b6d6f6273c3c410646f6f7273616e647377697463686573c3c40d61747461636b706c6179657273c3c008d49400"
	// ["S2CHeartBeat", [{"is_64": nil, "t": 1795843355, "is_android": nil}], nil]
	heartbeatHex = "2f93c40c5332434865617274426561749183c40569735f3634c0c40174ce6b0a651bc40a69735f616e64726f6964c0c008d49400"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeHeartbeat(t *testing.T) {
	payload := mustHex(t, heartbeatHex)
	f, err := DecodeFrame(payload)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if f.Header != PyRpcOperationTypeRecv {
		t.Errorf("operationType = 0x%08x，应为 Recv(0x%08x)", f.Header, PyRpcOperationTypeRecv)
	}
	if got := msgName(f.Body); got != MsgS2CHeartBeat {
		t.Fatalf("消息名 = %q，应为 S2CHeartBeat", got)
	}
	ts, ok := HeartbeatT(payload)
	if !ok {
		t.Fatal("取不到 t")
	}
	if ts != 1795843355 {
		t.Errorf("t = %d，应为 1795843355", ts)
	}
}

func TestHeartbeatReply(t *testing.T) {
	payload := mustHex(t, heartbeatHex)
	reply, isHB, err := HeartbeatReply(payload)
	if err != nil {
		t.Fatalf("生成回包失败: %v", err)
	}
	if !isHB {
		t.Fatal("应当识别为心跳")
	}

	f, err := DecodeFrame(reply)
	if err != nil {
		t.Fatalf("回包解析失败: %v", err)
	}
	if got := msgName(f.Body); got != MsgC2SHeartBeat {
		t.Fatalf("回包消息名 = %q，应为 C2SHeartBeat", got)
	}
	if f.Header != PyRpcOperationTypeSend {
		t.Errorf("回包 operationType = 0x%08x，应为 Send(0x%08x)", f.Header, PyRpcOperationTypeSend)
	}

	// t 必须原样回显 -- 服务端一般靠它判断是不是新回的包
	arr := f.Body.([]any)
	list := arr[1].([]any)
	m := list[0].(map[string]any)
	if got, _ := m["t"].(uint64); got != 1795843355 {
		t.Errorf("回包 t = %v，应原样回显 1795843355", m["t"])
	}
	// 其它字段也要带上（is_64 / is_android），值可以为 nil
	if _, ok := m["is_64"]; !ok {
		t.Error("回包丢了 is_64 字段")
	}
	if _, ok := m["is_android"]; !ok {
		t.Error("回包丢了 is_android 字段")
	}
}

func TestHeartbeatReplyIdempotentish(t *testing.T) {
	// 回包本身不应再被当成心跳（避免自激）
	payload := mustHex(t, heartbeatHex)
	reply, _, err := HeartbeatReply(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, isHB, _ := HeartbeatReply(reply); isHB {
		t.Fatal("C2SHeartBeat 不该再被判为需要回复的请求")
	}
}

func TestModEventIsNotHeartbeat(t *testing.T) {
	payload := mustHex(t, modEventHex)
	f, err := DecodeFrame(payload)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got := msgName(f.Body); got != MsgModEventS2C {
		t.Fatalf("消息名 = %q，应为 ModEventS2C", got)
	}
	if _, isHB, _ := HeartbeatReply(payload); isHB {
		t.Fatal("ModEventS2C 不该被当成心跳")
	}
	if f.Header != PyRpcOperationTypeRecv {
		t.Errorf("operationType = 0x%08x，应为 Recv(0x%08x)", f.Header, PyRpcOperationTypeRecv)
	}
}

func TestModEventPermissionTable(t *testing.T) {
	payload := mustHex(t, modEventHex)
	f, _ := DecodeFrame(payload)
	arr := f.Body.([]any)
	if len(arr) < 2 {
		t.Fatalf("结构长度不足: %d", len(arr))
	}
	inner := arr[1].([]any)
	if len(inner) < 4 {
		t.Fatalf("内层长度不足: %d", len(inner))
	}
	// inner[0..2] 是三个名字，inner[3] 是权限表
	if s := string(inner[0].([]byte)); s != "Minecraft" {
		t.Errorf("inner[0] = %q", s)
	}
	if s := string(inner[2].([]byte)); s != "PermissionStateInit" {
		t.Errorf("inner[2] = %q", s)
	}
	perm := inner[3].(map[string]any)["permission"].(map[string]any)
	for _, k := range []string{"teleport", "mine", "build", "op", "attackmobs"} {
		v, ok := perm[k]
		if !ok {
			t.Errorf("权限表缺少 %q", k)
			continue
		}
		if v != true {
			t.Errorf("权限 %q = %v，应为 true", k, v)
		}
	}
}

func TestSplitFrameRejectsEmpty(t *testing.T) {
	if _, _, err := SplitFrame(nil); err == nil {
		t.Fatal("空载荷应当报错")
	}
	if _, _, err := SplitFrame([]byte{0x80, 0x80, 0x80, 0x80, 0x80}); err == nil {
		t.Fatal("超长 varint 应当报错")
	}
}

func TestMsgpackRoundTrip(t *testing.T) {
	// 心跳结构 round trip：解 -> 编 -> 再解，内容一致
	payload := mustHex(t, heartbeatHex)
	f, _ := DecodeFrame(payload)
	re, err := EncodeFrame(f)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := DecodeFrame(re)
	if err != nil {
		t.Fatalf("重编码后解不开: %v", err)
	}
	if msgName(f2.Body) != MsgS2CHeartBeat {
		t.Errorf("round trip 后消息名变成 %q", msgName(f2.Body))
	}
	if f2.Header != f.Header {
		t.Errorf("round trip 后 operationType 变了: 0x%08x -> 0x%08x", f.Header, f2.Header)
	}
}

func TestMsgpackTypes(t *testing.T) {
	cases := []any{
		nil, true, false, "hi", []byte("bin"), uint64(1795843355), int64(-5), float64(1.5),
		[]any{uint64(1), "two", nil},
		map[string]any{"a": uint64(1), "b": []byte("x")},
	}
	for _, c := range cases {
		b, err := Marshal(c)
		if err != nil {
			t.Fatalf("%T 编码失败: %v", c, err)
		}
		if _, err := Unmarshal(b); err != nil {
			t.Fatalf("%T 解码失败: %v (hex=%x)", c, err, b)
		}
	}
}
