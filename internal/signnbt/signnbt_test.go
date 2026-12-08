package signnbt

import "testing"

func TestNearestDye(t *testing.T) {
	cases := []struct {
		rgb  [3]uint8
		idx  int
		note string
	}{
		{[3]uint8{0, 0, 0}, 3, "纯黑 -> 黑色"},
		{[3]uint8{255, 0, 0}, 5, "纯红 -> 红色"},
		{[3]uint8{176, 46, 38}, 5, "红色染料自己"},
		{[3]uint8{255, 255, 255}, 0, "纯白 -> 白色"},
		{[3]uint8{240, 240, 240}, 0, "白色染料自己"},
		{[3]uint8{0, 255, 0}, 8, "纯绿 -> 黄绿色（255,0,0 距离更近）"},
		{[3]uint8{250, 130, 30}, 6, "橙"},
	}
	for _, c := range cases {
		got := DyeIndex(c.rgb)
		if got != c.idx {
			t.Errorf("%s: DyeIndex(%v) = %d, 期望 %d", c.note, c.rgb, got, c.idx)
		}
	}
}

func TestDecodeEncodeRoundtrip(t *testing.T) {
	vals := []int32{-16777216, -1, 0, 16711680, 0x00FF00FF}
	for _, v := range vals {
		rgb, rgba := DecodeRGBA(v)
		back := EncodeRGBA(rgba[0], rgba[1], rgba[2], rgba[3])
		if back != v {
			t.Errorf("roundtrip 失败: %d -> %v/%v -> %d", v, rgb, rgba, back)
		}
	}
}

func TestParseSideNewFormat(t *testing.T) {
	m := map[string]any{
		"IsWaxed": byte(0),
		"FrontText": map[string]any{
			"Text":              "永恒",
			"SignTextColor":     int32(-16777216),
			"IgnoreLighting":    byte(0),
			"PersistFormatting": byte(1),
			"TextOwner":         "",
			"HideGlowOutline":   byte(0),
		},
		"BackText": map[string]any{
			"Text":              "",
			"SignTextColor":     int32(16711680),
			"IgnoreLighting":    byte(1),
			"PersistFormatting": byte(1),
		},
	}
	f := ParseSide(m, "FrontText")
	if !f.Exists || f.Text != "永恒" {
		t.Fatalf("正面解析失败: %+v", f)
	}
	if f.ColorDyeIndex != 3 {
		t.Errorf("正面颜色应为黑(3)，得到 %d", f.ColorDyeIndex)
	}
	b := ParseSide(m, "BackText")
	// 背面文字为空 -> 按源码重置为黑色、不发光
	if b.Text != "" {
		t.Errorf("背面文字应为空，得到 %q", b.Text)
	}
	if b.ColorDyeIndex != 3 {
		t.Errorf("空文本应重置为黑色(3)，得到 %d", b.ColorDyeIndex)
	}
	if b.IgnoreLighting != 0 {
		t.Errorf("空文本应重置 IgnoreLighting=0，得到 %d", b.IgnoreLighting)
	}
}

func TestParseSideLegacyFormat(t *testing.T) {
	m := map[string]any{
		"Text":           "旧格式文字",
		"SignTextColor":  int32(-16777216),
		"IgnoreLighting": byte(0),
	}
	f := ParseSide(m, "FrontText")
	if !f.Exists || f.Text != "旧格式文字" {
		t.Fatalf("旧格式解析失败: %+v", f)
	}
	// 旧格式没有背面
	b := ParseSide(m, "BackText")
	if b.Exists {
		t.Errorf("旧格式不该有背面，得到 %+v", b)
	}
}

func TestSameSideTextOnly(t *testing.T) {
	a := Side{Exists: true, Text: "字", ColorDyeIndex: 3}
	b := Side{Exists: true, Text: "字", ColorDyeIndex: 5}
	if !SameSide(a, b, CompareOpts{TextOnly: true}) {
		t.Error("只比文字时应视为相同")
	}
	if SameSide(a, b, CompareOpts{}) {
		t.Error("比颜色时应视为不同")
	}
}

func TestColorNormalizationHidesRawDiff(t *testing.T) {
	// 源文件写纯红 (255,0,0)，导出回来是红色染料 (176,46,38)
	// 归一后应当算同一个颜色
	srcRGB, _ := DecodeRGBA(EncodeRGBA(255, 0, 0, 255))
	outRGB, _ := DecodeRGBA(EncodeRGBA(176, 46, 38, 255))
	src := Side{Exists: true, Text: "x", ColorRGB: srcRGB, ColorDyeIndex: DyeIndex(srcRGB)}
	out := Side{Exists: true, Text: "x", ColorRGB: outRGB, ColorDyeIndex: DyeIndex(outRGB)}
	if !SameSide(src, out, CompareOpts{}) {
		t.Errorf("归一后应相同：源 %v(%d) 导出 %v(%d)",
			src.ColorRGB, src.ColorDyeIndex, out.ColorRGB, out.ColorDyeIndex)
	}
}
