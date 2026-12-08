package dial

// 验证：告示牌 NBT 经 gophertunnel 按「网络小端」编码后，能否原样解回文本。
// 这一步排掉「我们编码错了」的可能：如果往返后 Text 还在，说明发出去的字节是对的。

import (
	"bytes"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func TestSignNBTRoundTripNetwork(t *testing.T) {
	m := buildSignNBT(100, 64, 200, "测试文本ABC", "背面")

	var buf bytes.Buffer
	if err := nbt.NewEncoderWithEncoding(&buf, nbt.NetworkLittleEndian).Encode(m); err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	t.Logf("编码后 %d 字节", buf.Len())

	var back map[string]any
	if err := nbt.NewDecoderWithEncoding(bytes.NewReader(buf.Bytes()), nbt.NetworkLittleEndian).Decode(&back); err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	ft, ok := back["FrontText"].(map[string]any)
	if !ok {
		t.Fatalf("FrontText 不是 compound: %T", back["FrontText"])
	}
	text, ok := ft["Text"].(string)
	if !ok {
		t.Fatalf("Text 不是 string: %T", ft["Text"])
	}
	if text != "测试文本ABC" {
		t.Fatalf("文本往返丢失：期望 %q，得到 %q", "测试文本ABC", text)
	}
	t.Logf("往返正确：FrontText.Text = %q", text)
}

// 同样验证「小端」编码（部分代码路径用它做中间格式）
func TestSignNBTRoundTripLittle(t *testing.T) {
	m := buildSignNBT(100, 64, 200, "中间格式", "")

	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("小端编码失败: %v", err)
	}
	var back map[string]any
	if err := nbt.UnmarshalEncoding(raw, &back, nbt.LittleEndian); err != nil {
		t.Fatalf("小端解码失败: %v", err)
	}
	ft, _ := back["FrontText"].(map[string]any)
	if ft == nil {
		t.Fatalf("小端往返后 FrontText 丢了")
	}
	if s, _ := ft["Text"].(string); s != "中间格式" {
		t.Fatalf("小端往返文本丢失: %q", s)
	}
	t.Logf("小端往返正确")
}
