// nbtdiff -- 源 .mcworld 与导出 .mcworld 的方块实体逐条对比。
//
// 只读，不改任何东西。比对三样东西：
//
//  1. 告示牌 FrontText.Text / BackText.Text（含旧式顶层 Text）
//  2. 容器里每件物品的 id / Count / Damage / 是否有自定义名 / 是否有附魔
//  3. 物品总数
//
// 两份存档的世界坐标不同，先自动探测平移量（取坐标重合数最大的那个偏移），
// 再逐条按平移后的坐标配对。
//
// 用法：
//
//	nbtdiff -src <源.mcworld> -dst <导出.mcworld> [-dump 3] [-json out.json]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"nc/internal/building"
	pbnbt "nc/internal/pbnbt"
	"nc/internal/signnbt"
)

// unit 一条方块实体（已解出 NBT map + 世界坐标）
type unit struct {
	Pos    [3]int
	ID     string
	Kind   string
	Block  string
	M      map[string]any
	Raw    []byte
	DecErr string
}

func (u unit) label() string {
	return fmt.Sprintf("%s@(%d,%d,%d)", u.ID, u.Pos[0], u.Pos[1], u.Pos[2])
}

// load 打开一份 mcworld，解出全部方块实体
func load(path string) ([]unit, *building.Volume, error) {
	v, err := building.Open(path)
	if err != nil {
		return nil, nil, err
	}
	out := make([]unit, 0, len(v.NBT))
	for _, nb := range v.NBT {
		u := unit{Kind: nb.Kind, Block: nb.Name, Raw: nb.Raw}
		if len(nb.Raw) > 0 {
			var m map[string]any
			if err := pbnbt.UnmarshalEncoding(nb.Raw, &m, pbnbt.LittleEndian); err != nil {
				u.DecErr = err.Error()
				m = nil
			}
			u.M = m
		}
		if u.M != nil {
			u.ID = str(u.M["id"])
			u.Pos = [3]int{int(num(u.M["x"])), int(num(u.M["y"])), int(num(u.M["z"]))}
		} else {
			// 解不出来就用体积内坐标兜底（只用于配对，坐标绝对值不重要，重要的是相对一致）
			u.Pos = [3]int{nb.X, nb.Y, nb.Z}
		}
		out = append(out, u)
	}
	return out, v, nil
}

func str(v any) string { s, _ := v.(string); return s }

func num(v any) int64 {
	switch t := v.(type) {
	case int8:
		return int64(t)
	case uint8:
		return int64(t)
	case int16:
		return int64(t)
	case uint16:
		return int64(t)
	case int32:
		return int64(t)
	case uint32:
		return int64(t)
	case int64:
		return t
	case uint64:
		return int64(t)
	case float32:
		return int64(t)
	case float64:
		return int64(t)
	}
	return 0
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any         { l, _ := v.([]any); return l }

// detectOffset 找让两边坐标重合最多的平移量
func detectOffset(src, dst []unit) [3]int {
	idx := make(map[[3]int]int, len(dst))
	for _, d := range dst {
		idx[d.Pos]++
	}
	type key [3]int
	hist := make(map[key]int, len(src)*4)
	for _, s := range src {
		for _, d := range dst {
			hist[key{d.Pos[0] - s.Pos[0], d.Pos[1] - s.Pos[1], d.Pos[2] - s.Pos[2]}]++
		}
	}
	best := key{}
	bestN := -1
	for k, n := range hist {
		if n > bestN || (n == bestN && lessKey(k, best)) {
			best, bestN = k, n
		}
	}
	return best
}

func lessKey(a, b [3]int) bool {
	if a[0] != b[0] {
		return a[0] < b[0]
	}
	if a[1] != b[1] {
		return a[1] < b[1]
	}
	return a[2] < b[2]
}

// ---- 告示牌 ----

// signSide 取告示牌某一侧的文字（新式 FrontText/BackText，旧式顶层 Text）
// signSide 取某一侧的文字。
//
// 现在统一走 internal/signnbt：那边兼容新旧两种格式，
// 并且照源码处理了「空文本 -> 重置颜色/发光」的情况。
func signSide(m map[string]any, side string) string {
	if m == nil {
		return ""
	}
	return signnbt.ParseSide(m, side).Text
}

// signSideOld 原来的实现，留作对照（不再调用）
func signSideOld(m map[string]any, side string) string {
	if m == nil {
		return ""
	}
	if c, ok := m[side].(map[string]any); ok {
		if t, ok := c["Text"].(string); ok {
			return t
		}
	}
	if side == "FrontText" {
		if t, ok := m["Text"].(string); ok {
			return t
		}
	}
	return ""
}

func isSign(u unit) bool {
	return u.ID == "Sign" || u.ID == "HangingSign" || u.Kind == "sign"
}

// ---- 物品 ----

// itemInfo 一件物品的判据
type itemInfo struct {
	Slot    int
	Name    string
	Count   int
	Damage  int
	Defined bool
	// Custom 有自定义名（display.Name / customName / NameTag 任一）
	Custom     bool
	CustomText string
	// Ench 有附魔（ench / Enchantments 任一，且非空）
	Ench    bool
	EnchIDs []string
}

func itemList(m map[string]any) []itemInfo {
	if m == nil {
		return nil
	}
	raw := asList(m["Items"])
	out := make([]itemInfo, 0, len(raw))
	for _, v := range raw {
		e := asMap(v)
		if e == nil {
			continue
		}
		it := itemInfo{
			Slot:   int(num(e["Slot"])),
			Name:   str(e["Name"]),
			Count:  int(num(e["Count"])),
			Damage: int(num(e["Damage"])),
		}
		if it.Count == 0 {
			it.Count = 1
		}
		it.Defined = it.Name != ""
		// 自定义名：tag 里的 display.Name 优先，其次 tag.customName / NameTag。
		// 注意顶层 Name 是物品 id，不能当自定义名。
		tag := asMap(e["tag"])
		if disp := asMap(tag["display"]); disp != nil {
			if n := str(disp["Name"]); n != "" {
				it.Custom = true
				it.CustomText = n
			}
		}
		if !it.Custom {
			if n := str(tag["customName"]); n != "" {
				it.Custom = true
				it.CustomText = n
			}
		}
		if !it.Custom {
			if n := str(tag["NameTag"]); n != "" {
				it.Custom = true
				it.CustomText = n
			}
		}
		// 附魔：tag.ench（基岩）或 tag.Enchantments（Java 风）
		for _, k := range []string{"ench", "Enchantments"} {
			l := asList(tag[k])
			if len(l) == 0 {
				continue
			}
			it.Ench = true
			for _, ev := range l {
				em := asMap(ev)
				if em == nil {
					continue
				}
				it.EnchIDs = append(it.EnchIDs,
					fmt.Sprintf("%s:%d", str(em["id"]), num(em["lvl"])))
			}
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

// ---- 报告 ----

// signPair 一面告示牌在源/导出两侧的文字
type signPair struct {
	sPos          [3]int
	sFront, sBack string
	dFront, dBack string
	matched       bool
}

// contPair 一个容器在源/导出两侧的物品列表
type contPair struct {
	sPos    [3]int
	sItems  []itemInfo
	dItems  []itemInfo
	matched bool
}

func main() {
	fs := flag.NewFlagSet("nbtdiff", flag.ExitOnError)
	srcPath := fs.String("src", "", "源 mcworld")
	dstPath := fs.String("dst", "", "导出 mcworld")
	dump := fs.Int("dump", 0, "打印前 N 条方块实体原始结构（0 不打印）")
	dumpKind := fs.String("dumpkind", "", "只 dump 这一类（container / sign / Chest / Sign ...）")
	keys := fs.Bool("keys", false, "统计源存档里容器物品 NBT 的键路径（排查用）")
	jsonOut := fs.String("json", "", "把汇总数字写到 JSON 文件")
	verbose := fs.Bool("v", false, "打印逐条差异（最多 40 条）")
	fs.Parse(os.Args[1:])
	if *srcPath == "" || *dstPath == "" {
		fmt.Println("用法: nbtdiff -src <源.mcworld> -dst <导出.mcworld> [-dump N] [-json out.json]")
		os.Exit(2)
	}

	src, sv, err := load(*srcPath)
	if err != nil {
		fmt.Println("读源失败:", err)
		os.Exit(1)
	}
	dst, dv, err := load(*dstPath)
	if err != nil {
		fmt.Println("读导出失败:", err)
		os.Exit(1)
	}

	fmt.Printf("源   %s\n  方块 %d  NBT %d\n", *srcPath, sv.Blocks(), len(src))
	fmt.Printf("导出 %s\n  方块 %d  NBT %d\n\n", *dstPath, dv.Blocks(), len(dst))

	if *dump > 0 {
		n := 0
		for _, u := range src {
			if n >= *dump {
				break
			}
			if *dumpKind != "" && u.Kind != *dumpKind && u.ID != *dumpKind && u.Block != *dumpKind {
				continue
			}
			fmt.Printf("---- [源] %s kind=%s block=%s ----\n", u.label(), u.Kind, u.Block)
			fmt.Println(pretty(u.M, 0))
			fmt.Println()
			n++
		}
	}

	if *keys {
		reportItemKeys(src)
		return
	}

	off := detectOffset(src, dst)
	fmt.Printf("坐标平移量（源 -> 导出）：(%d,%d,%d)\n\n", off[0], off[1], off[2])

	// ---- 告示牌 ----
	var signs []signPair
	for _, u := range src {
		if !isSign(u) {
			continue
		}
		p := [3]int{u.Pos[0] + off[0], u.Pos[1] + off[1], u.Pos[2] + off[2]}
		sp := signPair{sPos: p, sFront: signSide(u.M, "FrontText"), sBack: signSide(u.M, "BackText")}
		for _, d := range dst {
			if d.Pos == p && isSign(d) {
				sp.matched = true
				sp.dFront = signSide(d.M, "FrontText")
				sp.dBack = signSide(d.M, "BackText")
				break
			}
		}
		signs = append(signs, sp)
	}
	signTotal := len(signs)
	signsWithText := 0
	signFrontOK, signBackOK, signBothOK := 0, 0, 0
	for _, sp := range signs {
		if sp.sFront == "" && sp.sBack == "" {
			continue
		}
		signsWithText++
		fOK := sp.matched && sp.sFront == sp.dFront
		bOK := sp.matched && sp.sBack == sp.dBack
		if fOK {
			signFrontOK++
		}
		if bOK {
			signBackOK++
		}
		if fOK && bOK {
			signBothOK++
		}
	}
	fmt.Println("== 告示牌 ==")
	fmt.Printf("  告示牌总数 源 %d / 导出侧配对成功 %d\n", signTotal, countMatchedSigns(signs, dst, off))
	fmt.Printf("  源里带文字（正/背任一非空）%d 个\n", signsWithText)
	fmt.Printf("  导出后 FrontText.Text 逐字一致  %d / %d\n", signFrontOK, signsWithText)
	fmt.Printf("  导出后 BackText.Text  逐字一致  %d / %d\n", signBackOK, signsWithText)
	fmt.Printf("  导出后 双面都一致                %d / %d\n", signBothOK, signsWithText)

	// 展示若干条实际对比（有文字的优先）
	shown := 0
	for _, sp := range signs {
		if sp.sFront == "" && sp.sBack == "" {
			continue
		}
		if *verbose || sp.sFront != sp.dFront || sp.sBack != sp.dBack {
			if shown < 12 {
				fmt.Printf("    (%d,%d,%d) 源前=%q 背后=%q | 导出前=%q 后背=%q\n",
					sp.sPos[0], sp.sPos[1], sp.sPos[2], sp.sFront, sp.sBack, sp.dFront, sp.dBack)
				shown++
			}
		}
	}
	if shown == 0 {
		fmt.Println("    （全部一致）")
	}
	fmt.Println()

	// ---- 容器物品 ----
	var conts []contPair
	for _, u := range src {
		if len(asList(u.M["Items"])) == 0 && u.Kind != "container" {
			continue
		}
		p := [3]int{u.Pos[0] + off[0], u.Pos[1] + off[1], u.Pos[2] + off[2]}
		cp := contPair{sPos: p, sItems: itemList(u.M)}
		for _, d := range dst {
			if d.Pos == p {
				cp.matched = true
				cp.dItems = itemList(d.M)
				break
			}
		}
		conts = append(conts, cp)
	}

	srcItems, dstItems := 0, 0
	srcCustom, dstCustom := 0, 0
	srcEnch, dstEnch := 0, 0
	srcItemCustom, dstItemCustom := 0, 0
	srcItemEnch, dstItemEnch := 0, 0
	contCustomSrc, contCustomOK := 0, 0
	contEnchSrc, contEnchOK := 0, 0
	disappeared := 0
	var customLosses, enchLosses []string

	for _, cp := range conts {
		if !cp.matched {
			disappeared++
			srcItems += len(cp.sItems)
			srcItemCustom += countCustom(cp.sItems)
			srcItemEnch += countEnch(cp.sItems)
			if hasCustom(cp.sItems) {
				contCustomSrc++
			}
			if hasEnch(cp.sItems) {
				contEnchSrc++
			}
			continue
		}
		srcItems += len(cp.sItems)
		dstItems += len(cp.dItems)
		srcItemCustom += countCustom(cp.sItems)
		dstItemCustom += countCustom(cp.dItems)
		srcItemEnch += countEnch(cp.sItems)
		dstItemEnch += countEnch(cp.dItems)
		sc, dc := hasCustom(cp.sItems), hasCustom(cp.dItems)
		se, de := hasEnch(cp.sItems), hasEnch(cp.dItems)
		srcCustom += b2i(sc)
		dstCustom += b2i(dc)
		srcEnch += b2i(se)
		dstEnch += b2i(de)
		if sc {
			contCustomSrc++
			if dc {
				contCustomOK++
			} else if len(customLosses) < 8 {
				customLosses = append(customLosses, fmt.Sprintf("(%d,%d,%d) 源 %d 件带名 %q",
					cp.sPos[0], cp.sPos[1], cp.sPos[2], countCustom(cp.sItems), firstCustom(cp.sItems)))
			}
		}
		if se {
			contEnchSrc++
			if de {
				contEnchOK++
			} else if len(enchLosses) < 8 {
				enchLosses = append(enchLosses, fmt.Sprintf("(%d,%d,%d) 源 %d 件带附魔 %v",
					cp.sPos[0], cp.sPos[1], cp.sPos[2], countEnch(cp.sItems), firstEnch(cp.sItems)))
			}
		}
	}

	fmt.Println("== 容器物品 ==")
	fmt.Printf("  源容器（含 Items）%d 个，配对 %d 个，整块没出现在导出里 %d 个\n",
		len(conts), len(conts)-disappeared, disappeared)
	fmt.Printf("  物品件数：源 %d  ->  导出 %d\n", srcItems, dstItems)
	fmt.Printf("  含自定义名的容器：源 %d  ->  导出仍含 %d\n", contCustomSrc, contCustomOK)
	fmt.Printf("  含附魔的容器：    源 %d  ->  导出仍含 %d\n", contEnchSrc, contEnchOK)
	fmt.Printf("  带名物品件数：    源 %d  ->  导出 %d\n", srcItemCustom, dstItemCustom)
	fmt.Printf("  带附魔物品件数：  源 %d  ->  导出 %d\n", srcItemEnch, dstItemEnch)
	if len(customLosses) > 0 {
		fmt.Println("  丢名的容器样本：")
		for _, s := range customLosses {
			fmt.Println("    " + s)
		}
	}
	if len(enchLosses) > 0 {
		fmt.Println("  丢附魔的容器样本：")
		for _, s := range enchLosses {
			fmt.Println("    " + s)
		}
	}

	// ---- 命令方块（回归基线） ----
	srcCmd, dstCmd := 0, 0
	for _, u := range src {
		if u.ID == "CommandBlock" || u.Kind == "command_block" {
			srcCmd++
		}
	}
	for _, u := range dst {
		if u.ID == "CommandBlock" || u.Kind == "command_block" {
			dstCmd++
		}
	}
	fmt.Println()
	fmt.Println("== 命令方块（基线） ==")
	fmt.Printf("  源 %d 个 -> 导出 %d 个\n", srcCmd, dstCmd)

	if *jsonOut != "" {
		rep := map[string]any{
			"signs_total":        signTotal,
			"signs_with_text":    signsWithText,
			"signs_front_ok":     signFrontOK,
			"signs_back_ok":      signBackOK,
			"signs_both_ok":      signBothOK,
			"containers_src":     len(conts),
			"containers_matched": len(conts) - disappeared,
			"items_src":          srcItems,
			"items_dst":          dstItems,
			"cont_custom_src":    contCustomSrc,
			"cont_custom_ok":     contCustomOK,
			"cont_ench_src":      contEnchSrc,
			"cont_ench_ok":       contEnchOK,
			"item_custom_src":    srcItemCustom,
			"item_custom_dst":    dstItemCustom,
			"item_ench_src":      srcItemEnch,
			"item_ench_dst":      dstItemEnch,
			"offset":             off[:],
			"cmd_src":            srcCmd,
			"cmd_dst":            dstCmd,
		}
		b, _ := json.MarshalIndent(rep, "", "  ")
		_ = os.WriteFile(*jsonOut, b, 0o644)
		fmt.Println("\n汇总已写入", *jsonOut)
	}
}

func countMatchedSigns(sp []signPair, dst []unit, off [3]int) int {
	n := 0
	for _, s := range sp {
		if s.matched {
			n++
		}
	}
	return n
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// walkKeys 递归收集 map 里的键路径（用于排查真实 NBT 结构）
func walkKeys(v any, prefix string, out map[string]int) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			p := prefix + "." + k
			if prefix == "" {
				p = k
			}
			out[p]++
			walkKeys(val, p, out)
		}
	case []any:
		for _, e := range t {
			walkKeys(e, prefix+"[]", out)
		}
	}
}

// reportItemKeys 统计所有容器物品条目里出现过的键路径
func reportItemKeys(src []unit) {
	counts := map[string]int{}
	samples := map[string]string{}
	itemCount := 0
	for _, u := range src {
		items := asList(u.M["Items"])
		for _, v := range items {
			e := asMap(v)
			if e == nil {
				continue
			}
			itemCount++
			out := map[string]int{}
			walkKeys(e, "", out)
			for k, n := range out {
				counts[k] += n
			}
			// 记下 display.Name / customName / ench 的真实值样本
			if tag := asMap(e["tag"]); tag != nil {
				if disp := asMap(tag["display"]); disp != nil {
					if s, ok := disp["Name"].(string); ok && s != "" && samples["tag.display.Name"] == "" {
						samples["tag.display.Name"] = s
					}
				}
				if s, ok := tag["customName"].(string); ok && s != "" && samples["tag.customName"] == "" {
					samples["tag.customName"] = s
				}
				for _, k := range []string{"ench", "Enchantments"} {
					l := asList(tag[k])
					if len(l) > 0 && samples["tag."+k] == "" {
						b, _ := json.Marshal(l)
						samples["tag."+k] = string(b)
					}
				}
			}
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	fmt.Printf("容器物品条目总数 %d，键路径 %d 种\n", itemCount, len(keys))
	for _, k := range keys {
		fmt.Printf("  %8d  %s\n", counts[k], k)
	}
	fmt.Println("\n关键样本：")
	for _, k := range []string{"tag.display.Name", "tag.customName", "tag.ench", "tag.Enchantments"} {
		v, ok := samples[k]
		if !ok {
			fmt.Printf("  %-20s （无）\n", k)
			continue
		}
		if len(v) > 120 {
			v = v[:120] + "..."
		}
		fmt.Printf("  %-20s %s\n", k, v)
	}
}

func countCustom(items []itemInfo) int {
	n := 0
	for _, it := range items {
		if it.Custom {
			n++
		}
	}
	return n
}

func countEnch(items []itemInfo) int {
	n := 0
	for _, it := range items {
		if it.Ench {
			n++
		}
	}
	return n
}

func hasCustom(items []itemInfo) bool { return countCustom(items) > 0 }
func hasEnch(items []itemInfo) bool   { return countEnch(items) > 0 }

func firstCustom(items []itemInfo) string {
	for _, it := range items {
		if it.Custom {
			return it.CustomText
		}
	}
	return ""
}

func firstEnch(items []itemInfo) []string {
	for _, it := range items {
		if it.Ench {
			return it.EnchIDs
		}
	}
	return nil
}

// pretty 打印 NBT map（递归、缩进）
func pretty(v any, depth int) string {
	pad := strings.Repeat("  ", depth)
	var b strings.Builder
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("{\n")
		for _, k := range keys {
			b.WriteString(pad + "  " + k + ": ")
			b.WriteString(pretty(t[k], depth+1))
			b.WriteString("\n")
		}
		b.WriteString(pad + "}")
	case []any:
		if len(t) > 4 {
			b.WriteString(fmt.Sprintf("[%d 项] %s...", len(t), pretty(t[0], depth+1)))
			return b.String()
		}
		b.WriteString("[\n")
		for _, e := range t {
			b.WriteString(pad + "  " + pretty(e, depth+1) + "\n")
		}
		b.WriteString(pad + "]")
	case string:
		b.WriteString(fmt.Sprintf("%q", t))
	default:
		b.WriteString(fmt.Sprintf("%v (%T)", t, t))
	}
	return b.String()
}
