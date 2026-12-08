package dial

import "os"

// 告示牌方块实体：完全照抄真客户端抓到的字段表。
//
// 抓包来源：BlockActorData(id=56)，324 字节，服务端把玩家改过的告示牌推给附近玩家。
//
// 下面这些开关是为了做 A/B（服务端会「保留非文本字段、重置文本块」，需要逐个试出可用的组合）：
//
//	NC_SIGN_FILTERED=1   FilteredText 也写成正文（有些版本用过滤结果覆盖正文）
//	NC_SIGN_PERSIST=0    PersistFormatting = 0
//	NC_SIGN_WAXED=1      IsWaxed = 1（上蜡后服务端可能不再走「编辑提交」的清洗路径）
//	NC_SIGN_LOCK=none    完全不写 LockedForEditingBy 字段
//	NC_SIGN_LOCK=0       LockedForEditingBy = 0
//	NC_SIGN_LOCK=-1      LockedForEditingBy = -1
//
// 默认值与真客户端抓包一致：FilteredText=""、PersistFormatting=1、IsWaxed=0、LockedForEditingBy=1

// signSideText 从源 NBT 里取出正面/背面的文字（兼容 1.20+ 与旧格式）
func signSideText(nbt map[string]any) (front, back string) {
	get := func(v any) string {
		switch t := v.(type) {
		case string:
			return t
		case map[string]any:
			if s, ok := t["Text"].(string); ok {
				return s
			}
			if s, ok := t["Text"].([]byte); ok {
				return string(s)
			}
		}
		return ""
	}
	front = get(nbt["FrontText"])
	back = get(nbt["BackText"])
	if front == "" && back == "" {
		if s, ok := nbt["Text"].(string); ok {
			front = s
		}
	}
	return front, back
}

// signSide 构造单面的复合体（字段顺序与真客户端一致）
func signSide(text string) map[string]any {
	filtered := ""
	if os.Getenv("NC_SIGN_FILTERED") != "" {
		filtered = text
	}
	persist := uint8(1)
	if os.Getenv("NC_SIGN_PERSIST") == "0" {
		persist = 0
	}
	// NC_SIGN_OWNER：TextOwner 填谁。服务端可能要求"写入者"字段与请求身份一致
	// 才认这次文本，所以留一个可配置入口做对照。
	owner := os.Getenv("NC_SIGN_OWNER")
	return map[string]any{
		"Text":              text,
		"FilteredText":      filtered,
		"HideGlowOutline":   uint8(0),
		"IgnoreLighting":    uint8(0),
		"PersistFormatting": persist,
		"SignTextColor":     int32(-1), // 0xFFFFFFFF -> 客户端显示为白
		"TextOwner":         owner,
	}
}

// buildSignNBT 生成和真客户端完全一致的告示牌方块实体 NBT
func buildSignNBT(x, y, z int32, front, back string) map[string]any {
	m := map[string]any{
		"id":        "Sign",
		"isMovable": uint8(1),
		"x":         x,
		"y":         y,
		"z":         z,
		"FrontText": signSide(front),
		"BackText":  signSide(back),
		"IsWaxed":   waxValue(),
	}
	// NC_SIGN_LOCK=none 时完全不写这个字段（对照：服务端可能靠它判断"是否正在被编辑"）
	if lv, ok := lockValueOpt(); ok {
		m["LockedForEditingBy"] = lv
	}
	return m
}

// waxValue IsWaxed，默认 0（与抓包一致）
func waxValue() uint8 {
	if os.Getenv("NC_SIGN_WAXED") != "" {
		return 1
	}
	return 0
}

// lockValueOpt 返回 (值, 是否写入)。none 表示不写这个字段。
func lockValueOpt() (int64, bool) {
	switch os.Getenv("NC_SIGN_LOCK") {
	case "none":
		return 0, false
	case "0":
		return 0, true
	case "-1":
		return -1, true
	}
	return 1, true
}

// lockValue 兼容旧调用
func lockValue() int64 {
	v, _ := lockValueOpt()
	return v
}
