// Package signnbt 告示牌 NBT 的规范化与比对。
//
// 算法来自 flowers-for-machines（prism 工具箱用的开源库）：
//
//	nbt_parser/block/sign.go     新旧格式兼容 + 空文本重置
//	utils/color.go               SearchForBestColor / CalculateColorDistance
//	mapping/mc_color.go          16 种染料色表
//
// 为什么要归一化颜色：服务端把 SignTextColor 归一成最近的染料色。
// 源文件里写 (255,0,0)（纯红），落地回来变成 (176,46,38)（红色染料），
// 直接按 int32 比就会误报「不同」。
package signnbt

import (
	"fmt"
	"math"
)

// DyePalette 16 种染料色，顺序与游戏内染料一致
//
//	0 白色 1 淡灰 2 灰 3 黑 4 棕 5 红 6 橙 7 黄
//	8 黄绿 9 绿 10 青 11 淡蓝 12 蓝 13 紫 14 品红 15 粉红
var DyePalette = [][3]uint8{
	{240, 240, 240}, // 白色
	{157, 151, 151}, // 淡灰色
	{71, 79, 82},    // 灰色
	{0, 0, 0},       // 黑色（告示牌默认）
	{131, 84, 50},   // 棕色
	{176, 46, 38},   // 红色
	{249, 128, 29},  // 橙色
	{254, 216, 61},  // 黄色
	{128, 199, 31},  // 黄绿色
	{94, 124, 22},   // 绿色
	{22, 156, 156},  // 青色
	{58, 179, 218},  // 淡蓝色
	{60, 68, 170},   // 蓝色
	{137, 50, 184},  // 紫色
	{199, 78, 189},  // 品红色
	{243, 139, 170}, // 粉红色
}

// DyeNames 与 DyePalette 对应的中文名（日志用）
var DyeNames = []string{
	"白色", "淡灰色", "灰色", "黑色",
	"棕色", "红色", "橙色", "黄色",
	"黄绿色", "绿色", "青色", "淡蓝色",
	"蓝色", "紫色", "品红色", "粉红色",
}

// ColorDistance 两个 RGB 的距离（欧几里得平方，和源码一致）
func ColorDistance(a, b [3]uint8) float64 {
	dr := float64(a[0]) - float64(b[0])
	dg := float64(a[1]) - float64(b[1])
	db := float64(a[2]) - float64(b[2])
	return dr*dr + dg*dg + db*db
}

// NearestDye 把任意 RGB 映射到最近的染料色（源码的 SearchForBestColor）
func NearestDye(rgb [3]uint8) [3]uint8 {
	best := DyePalette[0]
	dist := math.Inf(1)
	for _, v := range DyePalette {
		if d := ColorDistance(rgb, v); d < dist {
			dist = d
			best = v
		}
	}
	return best
}

// DyeIndex 返回归一后的染料编号（0~15），没匹配到返回 -1
func DyeIndex(rgb [3]uint8) int {
	n := NearestDye(rgb)
	for i, v := range DyePalette {
		if v == n {
			return i
		}
	}
	return -1
}

// DecodeRGBA 从 int32 解出 RGB 与 RGBA
func DecodeRGBA(x int32) (rgb [3]uint8, rgba [4]uint8) {
	r := uint8(x >> 16)
	g := uint8(x >> 8)
	b := uint8(x)
	a := uint8(x >> 24)
	return [3]uint8{r, g, b}, [4]uint8{r, g, b, a}
}

// EncodeRGBA 把 RGBA 编成 int32
func EncodeRGBA(r, g, b, a uint8) int32 {
	return int32((uint32(r) << 16) | (uint32(g) << 8) | uint32(b) | (uint32(a) << 24))
}

// Side 告示牌一面（正面或背面）的规范化数据
type Side struct {
	Exists         bool
	Text           string
	ColorRaw       int32    // 原始 SignTextColor
	ColorRGB       [3]uint8 // 解出来的 RGB
	ColorDye       [3]uint8 // 归一后的染料色
	ColorDyeIndex  int      // 染料编号 -1 表示没有
	IgnoreLighting byte
	// 其余字段只在「完整比对」时用
	FilteredText      string
	PersistFormatting byte
	TextOwner         string
	HideGlowOutline   byte
}

// getMap 把 any 安全地当作 map
func getMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// getString 从 map 取字符串（容错：[]byte 也接受）
func getString(m map[string]any, key string) string {
	switch t := m[key].(type) {
	case string:
		return t
	case []byte:
		return string(t)
	}
	return ""
}

// getByte 从 map 取一个字节（各种整数类型都接受）
func getByte(m map[string]any, key string) byte {
	switch v := m[key].(type) {
	case byte: // byte 与 uint8 是同一类型，只能写一次
		return v
	case int8:
		return byte(v)
	case int32:
		return byte(v)
	case int64:
		return byte(v)
	}
	return 0
}

// getInt32 从 map 取 int32（各种整数类型都接受）
func getInt32(m map[string]any, key string) int32 {
	switch v := m[key].(type) {
	case int32:
		return v
	case int64:
		return int32(v)
	case int16:
		return int32(v)
	case int:
		return int32(v)
	case uint32:
		return int32(v)
	}
	return 0
}

// ParseSide 从告示牌 NBT 里解析一侧。
//
// 兼容两种格式（源码 nbt_parser/block/sign.go 的 Parse）：
//
//	新格式（1.20+）：根上有 FrontText / BackText / IsWaxed
//	旧格式        ：根上直接是 Text / SignTextColor / IgnoreLighting
//
// 并且照源码的做法处理空文本：
//
//	文字为空时，IgnoreLighting 强制 0、SignTextColor 强制黑
func ParseSide(m map[string]any, side string) Side {
	if m == nil {
		return Side{}
	}
	var s Side
	hasIsWaxed := false
	if _, ok := m["IsWaxed"]; ok {
		hasIsWaxed = true
	}
	switch side {
	case "FrontText":
		if hasIsWaxed {
			if sub, ok := getMap(m["FrontText"]); ok {
				s.Exists = true
				s.Text = getString(sub, "Text")
				s.FilteredText = getString(sub, "FilteredText")
				s.ColorRaw = getInt32(sub, "SignTextColor")
				s.IgnoreLighting = getByte(sub, "IgnoreLighting")
				s.PersistFormatting = getByte(sub, "PersistFormatting")
				s.TextOwner = getString(sub, "TextOwner")
				s.HideGlowOutline = getByte(sub, "HideGlowOutline")
			}
		} else {
			// 旧格式：整份 NBT 就是正面
			s.Exists = true
			s.Text = getString(m, "Text")
			s.ColorRaw = getInt32(m, "SignTextColor")
			s.IgnoreLighting = getByte(m, "IgnoreLighting")
		}
	case "BackText":
		if hasIsWaxed {
			if sub, ok := getMap(m["BackText"]); ok {
				s.Exists = true
				s.Text = getString(sub, "Text")
				s.FilteredText = getString(sub, "FilteredText")
				s.ColorRaw = getInt32(sub, "SignTextColor")
				s.IgnoreLighting = getByte(sub, "IgnoreLighting")
				s.PersistFormatting = getByte(sub, "PersistFormatting")
				s.TextOwner = getString(sub, "TextOwner")
				s.HideGlowOutline = getByte(sub, "HideGlowOutline")
			}
		}
		// 旧格式没有背面
	}
	// 空文本重置（源码行为）
	if s.Text == "" {
		s.IgnoreLighting = 0
		s.ColorRaw = EncodeRGBA(0, 0, 0, 255)
	}
	s.ColorRGB, _ = DecodeRGBA(s.ColorRaw)
	s.ColorDye = NearestDye(s.ColorRGB)
	s.ColorDyeIndex = DyeIndex(s.ColorRGB)
	return s
}

// CompareOpts 比对选项
type CompareOpts struct {
	// TextOnly 只比文字（默认，最宽松）
	TextOnly bool
	// IgnoreColor 文字相同时，要不要忽略颜色差异
	IgnoreColor bool
	// IgnoreLighting 忽略发光差异
	IgnoreLighting bool
}

// SameSide 判断两侧是否一致
func SameSide(a, b Side, opt CompareOpts) bool {
	if a.Text != b.Text {
		return false
	}
	if opt.TextOnly {
		return true
	}
	if !opt.IgnoreColor {
		// 按归一后的染料色比，而不是原始 int32
		if a.ColorDyeIndex != b.ColorDyeIndex {
			return false
		}
	}
	if !opt.IgnoreLighting {
		if a.IgnoreLighting != b.IgnoreLighting {
			return false
		}
	}
	if a.FilteredText != b.FilteredText {
		return false
	}
	if a.PersistFormatting != b.PersistFormatting {
		return false
	}
	return true
}

// DiffSide 返回两侧的差异描述（空字符串表示一致）
func DiffSide(side string, a, b Side, opt CompareOpts) string {
	if a.Text != b.Text {
		return fmt.Sprintf("%s 文字不同：源 %q 导出 %q", side, a.Text, b.Text)
	}
	if opt.TextOnly {
		return ""
	}
	if !opt.IgnoreColor && a.ColorDyeIndex != b.ColorDyeIndex {
		return fmt.Sprintf("%s 颜色不同：源 %s(%d) 导出 %s(%d)",
			side, dyeName(a.ColorDyeIndex), a.ColorDyeIndex,
			dyeName(b.ColorDyeIndex), b.ColorDyeIndex)
	}
	if !opt.IgnoreLighting && a.IgnoreLighting != b.IgnoreLighting {
		return fmt.Sprintf("%s 发光不同：源 %d 导出 %d", side, a.IgnoreLighting, b.IgnoreLighting)
	}
	if a.FilteredText != b.FilteredText {
		return fmt.Sprintf("%s FilteredText 不同：源 %q 导出 %q", side, a.FilteredText, b.FilteredText)
	}
	if a.PersistFormatting != b.PersistFormatting {
		return fmt.Sprintf("%s PersistFormatting 不同：源 %d 导出 %d",
			side, a.PersistFormatting, b.PersistFormatting)
	}
	return ""
}

func dyeName(i int) string {
	if i < 0 || i >= len(DyeNames) {
		return "未知"
	}
	return DyeNames[i]
}

// Describe 给人看的一行摘要
func (s Side) Describe() string {
	if !s.Exists {
		return "(无此面)"
	}
	return fmt.Sprintf("文字=%q 颜色=%s(%d) 发光=%d",
		s.Text, dyeName(s.ColorDyeIndex), s.ColorDyeIndex, s.IgnoreLighting)
}
