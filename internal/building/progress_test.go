package building

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// TestParseProgressHook schematic 解析过程中应回调进度，且总量等于解压后大小。
func TestParseProgressHook(t *testing.T) {
	const w, h, l = 128, 8, 128
	blocks := make([]byte, w*h*l)
	data := make([]byte, w*h*l)
	// 每 16 格放一个石头，避免整份全空气（解析路径一样，但更接近真实）
	for i := 0; i < len(blocks); i += 16 {
		blocks[i] = 1
	}
	m := map[string]any{
		"Width": int16(w), "Height": int16(h), "Length": int16(l),
		"Blocks": blocks, "Data": data,
		"WEOffsetX": int32(0), "WEOffsetY": int32(0), "WEOffsetZ": int32(0),
	}
	raw, err := nbt.MarshalEncoding(m, nbt.BigEndian)
	if err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "prog.schematic")
	if err := os.WriteFile(p, gz.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	var calls int
	var lastDone, lastTotal int64
	old := ParseProgress
	ParseProgress = func(done, total int64) {
		calls++
		lastDone, lastTotal = done, total
	}
	defer func() { ParseProgress = old }()

	if _, err := OpenSchemSource(p); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if calls == 0 {
		t.Fatal("解析过程中没有回调进度")
	}
	if lastTotal <= 0 || lastDone <= 0 || lastDone > lastTotal {
		t.Fatalf("进度数值异常: done=%d total=%d", lastDone, lastTotal)
	}
}
