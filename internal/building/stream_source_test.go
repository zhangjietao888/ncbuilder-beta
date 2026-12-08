package building

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// makeTestSchem 生成一个 MCEdit 布局的测试 schematic。
func makeTestSchem(t *testing.T, w, h, l int) string {
	t.Helper()
	blocks := make([]byte, w*h*l)
	data := make([]byte, w*h*l)
	for i := range blocks {
		if i%3 == 0 {
			blocks[i] = 1 // stone
			data[i] = 0
		} else if i%5 == 0 {
			blocks[i] = 5 // planks
			data[i] = 1
		}
	}
	m := map[string]any{
		"Width": int16(w), "Height": int16(h), "Length": int16(l),
		"Blocks": blocks, "Data": data,
		"WEOffsetX": int32(-3), "WEOffsetY": int32(-2), "WEOffsetZ": int32(-1),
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
	p := filepath.Join(t.TempDir(), "stream.schematic")
	if err := os.WriteFile(p, gz.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStreamSourceMatchesFullParse(t *testing.T) {
	const w, h, l = 40, 9, 33
	p := makeTestSchem(t, w, h, l)

	full, err := OpenSchemSource(p)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := OpenStreamSchem(p)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()

	if a, b, c := ss.Size(); a != w || b != h || c != l {
		t.Fatalf("Size=%dx%dx%d", a, b, c)
	}

	fullNonAir, fullTotal := full.Stat()
	nonAir, total := ss.Stat()
	if nonAir != fullNonAir || total != fullTotal {
		t.Fatalf("Stat 不一致：stream=(%d,%d) full=(%d,%d)", nonAir, total, fullNonAir, fullTotal)
	}

	// 取一个非整块区域逐格比对
	reg := Region{X0: 3, Y0: 2, Z0: 1, W: 10, H: 4, L: 7}
	a, err := ss.Region(reg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := full.Region(reg)
	if err != nil {
		t.Fatal(err)
	}
	if a.Width != b.Width || a.Height != b.Height || a.Length != b.Length {
		t.Fatalf("尺寸不一致")
	}
	if a.Offset != b.Offset {
		t.Fatalf("Offset 不一致：%v vs %v", a.Offset, b.Offset)
	}
	for y := 0; y < a.Height; y++ {
		for z := 0; z < a.Length; z++ {
			for x := 0; x < a.Width; x++ {
				ai := a.Index[(y*a.Length+z)*a.Width+x]
				bi := b.Index[(y*b.Length+z)*b.Width+x]
				an, bn := a.Palette[ai], b.Palette[bi]
				if an != bn {
					t.Fatalf("(%d,%d,%d) 不一致：stream=%q full=%q", x, y, z, an, bn)
				}
			}
		}
	}
}
