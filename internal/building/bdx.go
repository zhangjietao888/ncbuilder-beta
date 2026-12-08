package building

// BDX / BDump v3 读取。
//
// 格式来自 PhoenixBuilder 的 docs/bdump/bdump-cn.md：
//
//	文件头 "BD@"  -> 内容是 brotli 压缩（"BDZ" 是 gzip，老文件）
//	解压后以 "BDX\0" 开头，紧跟作者名（\0 结尾），然后是一条条指令
//
// 指令是「画笔」模型：大部分指令只移动画笔坐标，放置类指令才落方块。
// 所有数字都是**大端**。

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andybalholm/brotli"
)

// bdxReader 逐字节读大端数字
type bdxReader struct {
	b   []byte
	pos int
}

func (r *bdxReader) left() int { return len(r.b) - r.pos }

func (r *bdxReader) u8() (uint8, error) {
	if r.left() < 1 {
		return 0, io.ErrUnexpectedEOF
	}
	v := r.b[r.pos]
	r.pos++
	return v, nil
}

func (r *bdxReader) u16() (uint16, error) {
	if r.left() < 2 {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.BigEndian.Uint16(r.b[r.pos:])
	r.pos += 2
	return v, nil
}

func (r *bdxReader) i16() (int16, error) { v, err := r.u16(); return int16(v), err }

func (r *bdxReader) u32() (uint32, error) {
	if r.left() < 4 {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.BigEndian.Uint32(r.b[r.pos:])
	r.pos += 4
	return v, nil
}

func (r *bdxReader) i32() (int32, error) { v, err := r.u32(); return int32(v), err }

// cstr 读以 \0 结尾的字符串
func (r *bdxReader) cstr() (string, error) {
	i := bytes.IndexByte(r.b[r.pos:], 0)
	if i < 0 {
		return "", io.ErrUnexpectedEOF
	}
	s := string(r.b[r.pos : r.pos+i])
	r.pos += i + 1
	return s, nil
}

func (r *bdxReader) skip(n int) error {
	if r.left() < n {
		return io.ErrUnexpectedEOF
	}
	r.pos += n
	return nil
}

// OpenBDX 解析 .bdx 内容
func OpenBDX(raw []byte) (*Volume, error) {
	body := raw
	if len(raw) >= 3 {
		switch string(raw[:3]) {
		case "BD@":
			br := brotli.NewReader(bytes.NewReader(raw[3:]))
			out, err := io.ReadAll(br)
			if err != nil {
				return nil, fmt.Errorf("brotli 解压失败: %w", err)
			}
			body = out
		case "BDZ":
			zr, err := gzip.NewReader(bytes.NewReader(raw[3:]))
			if err != nil {
				return nil, fmt.Errorf("gzip 解压失败: %w", err)
			}
			defer zr.Close()
			out, err := io.ReadAll(zr)
			if err != nil {
				return nil, fmt.Errorf("读取解压内容失败: %w", err)
			}
			body = out
		}
	}
	if len(body) < 4 || string(body[:4]) != "BDX\x00" {
		return nil, fmt.Errorf("不是 BDX 内容（缺少 BDX\\0 头）")
	}

	r := &bdxReader{b: body, pos: 4}
	author, err := r.cstr()
	if err != nil {
		return nil, fmt.Errorf("读作者名失败: %w", err)
	}
	_ = author

	// 方块池：BDX 里 ID 从 0 开始，我们的 Volume 里 0 表示空气，所以整体后移一位
	pool := make([]string, 0, 64)

	// pendingNBT 待挂到方块上的 NBT
	type pendingNBT struct {
		x, y, z int
		name    string
		raw     []byte
		kind    string
		// cb 来自 26/27 号指令的命令方块数据（raw 为空时用它）
		cb *CommandBlockNBT
		// items 来自 40 号指令的容器物品
		items []ChestItem
	}
	var nbts []pendingNBT

	type placed struct {
		x, y, z int
		name    string
	}
	var (
		blocks           []placed
		bx, by, bz       int
		minX, minY, minZ = 1 << 30, 1 << 30, 1 << 30
		maxX, maxY, maxZ = -(1 << 30), -(1 << 30), -(1 << 30)
	)

	// 调试：跟踪某个方块名的放置（NC_BDX_TRACK=lever）
	track := os.Getenv("NC_BDX_TRACK")
	tracked := 0
	place := func(name string) {
		if track != "" && tracked < 12 && strings.Contains(name, track) {
			fmt.Fprintf(os.Stderr, "[track] %s\n", name)
			tracked++
		}
		if bx < minX {
			minX = bx
		}
		if by < minY {
			minY = by
		}
		if bz < minZ {
			minZ = bz
		}
		if bx > maxX {
			maxX = bx
		}
		if by > maxY {
			maxY = by
		}
		if bz > maxZ {
			maxZ = bz
		}
		blocks = append(blocks, placed{bx, by, bz, name})
	}

	// 方块状态字符串：BDX 给的是 JSON 形式 ["color": "orange"]，
	// Bedrock 的 setblock 要的是 ["color"="orange"]。
	// 不能按 ":" 做全局替换 -- 那样会把「值」里的引号也吃掉，
	// 必须按逗号切开，逐项把 `"key": value` 换成 `"key"=value`。
	stateToBedrock := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" || s == "[]" {
			return ""
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
		if s == "" {
			return ""
		}
		parts := strings.Split(s, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			kv := strings.SplitN(p, ":", 2)
			if len(kv) != 2 {
				continue
			}
			k := strings.TrimSpace(kv[0])
			if !strings.HasPrefix(k, `"`) {
				k = `"` + strings.Trim(k, `"`) + `"`
			}
			v := strings.TrimSpace(kv[1])
			out = append(out, k+"="+v)
		}
		if len(out) == 0 {
			return ""
		}
		return "[" + strings.Join(out, ",") + "]"
	}

	// 读命令方块数据（26/27 号指令）：u32 模式 + 3 个字符串 + i32 延迟 + 5 个 bool
	readCommandBlockData := func() (*CommandBlockNBT, error) {
		mode, err := r.u32()
		if err != nil {
			return nil, err
		}
		cmd, err := r.cstr()
		if err != nil {
			return nil, err
		}
		custom, err := r.cstr()
		if err != nil {
			return nil, err
		}
		last, err := r.cstr()
		if err != nil {
			return nil, err
		}
		delay, err := r.i32()
		if err != nil {
			return nil, err
		}
		bools := make([]bool, 5)
		for i := range bools {
			v, err := r.u8()
			if err != nil {
				return nil, err
			}
			bools[i] = v != 0
		}
		return &CommandBlockNBT{
			Mode: mode, Command: cmd, CustomName: custom, LastOutput: last,
			TickDelay:          delay,
			ExecuteOnFirstTick: bools[0],
			TrackOutput:        bools[1],
			Conditional:        bools[2],
			NeedsRedstone:      bools[3],
		}, nil
	}

	// 跳过命令方块数据（mode + 3 字符串 + int + 5 bool）
	skipCommandBlock := func() error {
		if err := r.skip(4); err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			if _, err := r.cstr(); err != nil {
				return err
			}
		}
		if err := r.skip(4); err != nil {
			return err
		}
		return r.skip(5)
	}

	trace := os.Getenv("NC_BDX_DEBUG") != ""
	// 统计各种 NBT 指令出现次数（NC_BDX_STATS=1 时打印）
	stats := map[string]int{}
	statsOn := os.Getenv("NC_BDX_STATS") != ""
	defer func() {
		if statsOn && len(stats) > 0 {
			fmt.Fprintf(os.Stderr, "[bdx] NBT 指令统计: %v\n", stats)
		}
	}()
	ring := make([]string, 0, 16)
	note := func(s string) {
		if !trace {
			return
		}
		ring = append(ring, s)
		if len(ring) > 12 {
			ring = ring[1:]
		}
	}
	fail := func(format string, a ...any) error {
		if trace {
			fmt.Fprintf(os.Stderr, "[bdx] 最近的指令：\n")
			for _, x := range ring {
				fmt.Fprintf(os.Stderr, "    %s\n", x)
			}
		}
		return fmt.Errorf(format, a...)
	}
	_ = fail

	for {
		if r.left() <= 0 {
			break
		}
		cmdStart := r.pos
		id, err := r.u8()
		if err != nil {
			break
		}
		note(fmt.Sprintf("0x%06x id=0x%02x", cmdStart, id))
		switch id {
		case 1: // CreateConstantString
			s, err := r.cstr()
			if err != nil {
				return nil, fmt.Errorf("读方块池字符串失败: %w", err)
			}
			pool = append(pool, s)
		case 5: // PlaceBlockWithBlockStates(poolID, statesID)
			pid, err := r.u16()
			if err != nil {
				return nil, err
			}
			sid, err := r.u16()
			if err != nil {
				return nil, err
			}
			if track != "" && tracked < 12 && int(pid) < len(pool) && strings.Contains(pool[pid], track) {
				nm, st := "", ""
				if int(pid) < len(pool) {
					nm = pool[pid]
				}
				if int(sid) < len(pool) {
					st = pool[sid]
				}
				fmt.Fprintf(os.Stderr, "[track5] %s states=%q\n", nm, st)
				tracked++
			}
			// 5 号指令自带状态串（放在同一个池里），以前丢掉了 --
			// 拉杆/活板门/楼梯这类方块全靠它决定朝向
			name5 := ""
			if int(pid) < len(pool) {
				name5 = normalizeBlockName(pool[pid])
				if int(sid) < len(pool) {
					if st := stateToBedrock(pool[sid]); st != "" {
						name5 += st
					}
				}
				place(name5)
			}
		case 6: // AddInt16ZValue0
			v, err := r.u16()
			if err != nil {
				return nil, err
			}
			bz += int(v)
		case 7: // PlaceBlock(poolID, data)
			pid, err := r.u16()
			if err != nil {
				return nil, err
			}
			dataVal, err := r.u16()
			if err != nil {
				return nil, err
			}
			if track != "" && tracked < 12 && int(pid) < len(pool) && strings.Contains(pool[pid], track) {
				fmt.Fprintf(os.Stderr, "[track7] %s data=%d\n", pool[pid], dataVal)
				tracked++
			}
			if int(pid) < len(pool) {
				place(normalizeBlockName(pool[pid]))
			}
		case 8: // AddZValue0
			bz++
		case 9: // NOP
		case 12: // AddInt32ZValue0
			v, err := r.u32()
			if err != nil {
				return nil, err
			}
			bz += int(v)
		case 13: // PlaceBlockWithBlockStates(poolID, statesString)
			pid, err := r.u16()
			if err != nil {
				return nil, err
			}
			st, err := r.cstr()
			if err != nil {
				return nil, err
			}
			if int(pid) < len(pool) {
				n := normalizeBlockName(pool[pid])
				if s := stateToBedrock(st); s != "" {
					n = n + s
				}
				place(n)
			}
		case 14:
			bx++
		case 15:
			bx--
		case 16:
			by++
		case 17:
			by--
		case 18:
			bz++
		case 19:
			bz--
		case 20:
			v, err := r.i16()
			if err != nil {
				return nil, err
			}
			bx += int(v)
		case 21:
			v, err := r.i32()
			if err != nil {
				return nil, err
			}
			bx += int(v)
		case 22:
			v, err := r.i16()
			if err != nil {
				return nil, err
			}
			by += int(v)
		case 23:
			v, err := r.i32()
			if err != nil {
				return nil, err
			}
			by += int(v)
		case 24:
			v, err := r.i16()
			if err != nil {
				return nil, err
			}
			bz += int(v)
		case 25:
			v, err := r.i32()
			if err != nil {
				return nil, err
			}
			bz += int(v)
		case 26: // SetCommandBlockData：给画笔位置的方块补命令方块数据
			stats["26 SetCommandBlockData"]++
			cb, err := readCommandBlockData()
			if err != nil {
				return nil, err
			}
			nbts = append(nbts, pendingNBT{
				x: bx, y: by, z: bz,
				name: "minecraft:command_block",
				cb:   cb,
				kind: "command_block",
			})
		case 27: // PlaceBlockWithCommandBlockData
			stats["27 PlaceBlockWithCommandBlockData"]++
			pid, err := r.u16()
			if err != nil {
				return nil, err
			}
			if _, err := r.u16(); err != nil {
				return nil, err
			}
			var name string
			if int(pid) < len(pool) {
				name = normalizeBlockName(pool[pid])
				place(name)
			}
			cb, err := readCommandBlockData()
			if err != nil {
				return nil, err
			}
			nbts = append(nbts, pendingNBT{
				x: bx, y: by, z: bz, name: name, cb: cb, kind: "command_block",
			})
		case 28:
			v, err := r.u8()
			if err != nil {
				return nil, err
			}
			bx += int(int8(v))
		case 29:
			v, err := r.u8()
			if err != nil {
				return nil, err
			}
			by += int(int8(v))
		case 30:
			v, err := r.u8()
			if err != nil {
				return nil, err
			}
			bz += int(int8(v))
		case 31: // UseRuntimeIDPool
			return nil, fmt.Errorf("BDX 使用了运行时 ID 池（poolId 由 u8 指定），暂不支持；请用不含该指令的导出")
		case 32: // PlaceRuntimeBlock
			return nil, fmt.Errorf("BDX 使用了运行时 ID 方块（PlaceRuntimeBlock），暂不支持")
		case 33: // placeBlockWithRuntimeId
			return nil, fmt.Errorf("BDX 使用了运行时 ID 方块（placeBlockWithRuntimeId），暂不支持")
		case 34, 35: // 运行时 ID + 命令方块数据
			return nil, fmt.Errorf("BDX 使用了运行时 ID 方块（命令方块变体），暂不支持")
		case 36: // PlaceCommandBlockWithCommandBlockData(data, ...)
			stats["36 PlaceCommandBlockWithCommandBlockData"]++
			if _, err := r.u16(); err != nil {
				return nil, err
			}
			place("minecraft:command_block")
			if err := skipCommandBlock(); err != nil {
				return nil, err
			}
		case 37, 38: // 运行时 ID + 箱子数据
			return nil, fmt.Errorf("BDX 使用了运行时 ID 方块（箱子变体），暂不支持")
		case 39: // AssignDebugData
			n, err := r.u32()
			if err != nil {
				return nil, err
			}
			if err := r.skip(int(n)); err != nil {
				return nil, err
			}
		case 40: // PlaceBlockWithChestData
			pid, err := r.u16()
			if err != nil {
				return nil, err
			}
			if _, err := r.u16(); err != nil {
				return nil, err
			}
			var name40 string
			if int(pid) < len(pool) {
				name40 = normalizeBlockName(pool[pid])
				place(name40)
			}
			// ChestData: itemName(cstr) + count(u8) + data(u16) + slot(u8)
			itemName, err := r.cstr()
			if err != nil {
				return nil, err
			}
			cnt, err := r.u8()
			if err != nil {
				return nil, err
			}
			dataVal, err := r.u16()
			if err != nil {
				return nil, err
			}
			slot, err := r.u8()
			if err != nil {
				return nil, err
			}
			if name40 != "" {
				nbts = append(nbts, pendingNBT{
					x: bx, y: by, z: bz, name: name40, kind: "container",
					items: []ChestItem{{Name: itemName, Count: int(cnt), Data: int(dataVal), Slot: int(slot)}},
				})
			}
		case 41: // PlaceBlockWithNBTData
			stats["41 PlaceBlockWithNBTData"]++
			pid, err := r.u16()
			if err != nil {
				return nil, err
			}
			st1, err := r.u16()
			if err != nil {
				return nil, err
			}
			if _, err := r.u16(); err != nil {
				return nil, err
			}
			// 方块状态字符串也在同一个池里（形如 ["facing_direction": 2]），
			// 拼到方块名后面，setblock 才会保留朝向等信息。
			statesStr := ""
			if int(st1) < len(pool) {
				statesStr = stateToBedrock(pool[st1])
			}
			if os.Getenv("NC_BDX_LEVER") != "" && int(pid) < len(pool) &&
				strings.Contains(pool[pid], "lever") && stats["lever"] < 6 {
				stats["lever"]++
				fmt.Fprintf(os.Stderr, "[lever] 原始=%q 转换后=%q\n", pool[st1], statesStr)
			}
			var nbtName string
			if int(pid) < len(pool) {
				nbtName = normalizeBlockName(pool[pid])
				if statesStr != "" {
					nbtName += statesStr
				}
				place(nbtName)
			}
			if trace {
				hi := cmdStart + 32
				if hi > len(r.b) {
					hi = len(r.b)
				}
				fmt.Fprintf(os.Stderr, "[bdx] 41 号指令字节 0x%x..0x%x: % x\n", cmdStart, hi, r.b[cmdStart:hi])
			}
			n, err := skipNBTLE(r.b, r.pos)
			if err != nil {
				return nil, fail("跳过 41 号指令的 NBT 失败(位置 %d): %w", cmdStart, err)
			}
			// 保留原始 NBT，供后面写命令方块/告示牌/容器用
			nbts = append(nbts, pendingNBT{
				x: bx, y: by, z: bz,
				name: nbtName,
				raw:  append([]byte(nil), r.b[r.pos:r.pos+n]...),
				kind: classifyNBT(r.b[r.pos : r.pos+n]),
			})
			r.pos += n
		case 'X': // Terminate（0x58，也写作 XE）
			goto done
		case 90: // isSigned
			if _, err := r.u8(); err != nil {
				return nil, err
			}
			goto done
		default:
			return nil, fail("BDX 未知指令 0x%02x（位置 0x%x）", id, cmdStart)
		}
	}
done:

	if len(blocks) == 0 {
		return nil, fmt.Errorf("BDX 里没有任何方块")
	}

	w := maxX - minX + 1
	h := maxY - minY + 1
	l := maxZ - minZ + 1
	if w <= 0 || h <= 0 || l <= 0 || w*h*l > 400_000_000 {
		return nil, fmt.Errorf("BDX 尺寸异常：%dx%dx%d", w, h, l)
	}

	v := &Volume{
		Width: w, Height: h, Length: l,
		Format:  "BDX (BDump v3/v4)",
		Palette: []string{""},
		Index:   make([]int32, w*h*l),
	}
	idx := map[string]int32{"": 0}
	for _, b := range blocks {
		i, ok := idx[b.name]
		if !ok {
			i = int32(len(v.Palette))
			idx[b.name] = i
			v.Palette = append(v.Palette, b.name)
		}
		x, y, z := b.x-minX, b.y-minY, b.z-minZ
		if x < 0 || y < 0 || z < 0 || x >= w || y >= h || z >= l {
			continue
		}
		v.Index[(y*l+z)*w+x] = i
	}
	// 挂 NBT
	byKind := map[string]int{}
	for _, nb := range nbts {
		x, y, z := nb.x-minX, nb.y-minY, nb.z-minZ
		if x < 0 || y < 0 || z < 0 || x >= w || y >= h || z >= l {
			continue
		}
		byKind[nb.kind]++
		v.NBT = append(v.NBT, BlockNBT{
			X: x, Y: y, Z: z, Name: nb.name, Raw: nb.raw, Kind: nb.kind,
			CB: nb.cb, Items: nb.items,
		})
	}
	if len(v.NBT) > 0 {
		v.Format += fmt.Sprintf("，NBT %d 个（%s）", len(v.NBT), summarizeKinds(byKind))
		// 命令方块按模式细分 -- 模式是由方块名决定的，这里顺带核对
		imp, rep, cha := 0, 0, 0
		for _, nb := range v.NBT {
			base := nb.Name
			if i := strings.Index(base, "["); i >= 0 {
				base = base[:i]
			}
			switch base {
			case "minecraft:repeating_command_block":
				rep++
			case "minecraft:chain_command_block":
				cha++
			case "minecraft:command_block":
				imp++
			}
		}
		if imp+rep+cha > 0 {
			v.Format += fmt.Sprintf("，模式：脉冲 %d / 循环 %d / 链式 %d", imp, rep, cha)
		}
	}
	return v, nil
}

// classifyNBT 按 NBT 里的键粗分类
func classifyNBT(b []byte) string {
	has := func(key string) bool { return bytes.Contains(b, []byte(key)) }
	switch {
	case has("Command"):
		return "command_block"
	case has("Items") || has("CookTime"):
		return "container"
	case has("FrontText") || has("Text") || has("SignText"):
		return "sign"
	}
	return "other"
}

// summarizeKinds 把分类统计拼成一行
func summarizeKinds(m map[string]int) string {
	order := []string{"command_block", "container", "sign", "other"}
	parts := make([]string, 0, len(m))
	for _, k := range order {
		if n, ok := m[k]; ok {
			label := map[string]string{
				"command_block": "命令方块", "container": "容器", "sign": "告示牌", "other": "其它",
			}[k]
			parts = append(parts, fmt.Sprintf("%s %d", label, n))
		}
	}
	if len(parts) == 0 {
		return "无"
	}
	return strings.Join(parts, " / ")
}

// normalizeBlockName 补上 minecraft: 前缀（BDX 里可能只写短名）
func normalizeBlockName(n string) string {
	n = strings.TrimSpace(n)
	if n == "" {
		return ""
	}
	if strings.HasPrefix(n, "legacy:") {
		var id, data int
		if _, err := fmt.Sscanf(n, "legacy:%d:%d", &id, &data); err == nil {
			return LegacyName(id, data)
		}
	}
	// 只看「方块名部分」有没有命名空间：状态串里也带冒号
	// （如 furnace["minecraft:cardinal_direction"="south"]），
	// 用整串判断会把这种方块当成已有前缀、漏补 minecraft:。
	base := n
	if i := strings.Index(base, "["); i >= 0 {
		base = base[:i]
	}
	if !strings.Contains(base, ":") {
		return "minecraft:" + n
	}
	return n
}

// skipNBTLE 量出一段小端 NBT 的字节长度（不解析内容）。
//
// 用于 BDX 41 号指令（PlaceBlockWithNBTData）：方块实体数据后面没有长度前缀，
// 只能按 NBT 的标签结构一段段走完。
//
// 注意根节点：先是 1 字节类型（通常 0x0a compound），**然后还有根名字**
// （u16 小端长度 + 字节，通常为空），再是子标签。之前漏了根名字那一步，
// 结果把名字长度当成标签类型，报「未知 NBT 标签类型 16」。
func skipNBTLE(b []byte, pos int) (int, error) {
	start := pos
	if pos >= len(b) {
		return 0, io.ErrUnexpectedEOF
	}
	typ := b[pos]
	pos++
	if typ == 0 { // 空
		return pos - start, nil
	}
	// 根名字
	if pos+2 > len(b) {
		return 0, io.ErrUnexpectedEOF
	}
	nameLen := int(binary.LittleEndian.Uint16(b[pos:]))
	pos += 2 + nameLen
	if pos > len(b) {
		return 0, io.ErrUnexpectedEOF
	}
	if typ == 10 { // compound：后面是一串子标签
		n, err := skipNBTCompoundLE(b, pos, false)
		if err != nil {
			return 0, err
		}
		pos += n
	} else {
		np, err := skipNBTPayloadLE(b, pos, typ)
		if err != nil {
			return 0, err
		}
		pos = np
	}
	return pos - start, nil
}

// skipNBTCompoundLE 跳过一个 compound（root 时先读 1 字节类型）
func skipNBTCompoundLE(b []byte, pos int, root bool) (int, error) {
	begin := pos
	for {
		if pos >= len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		typ := b[pos]
		pos++
		if typ == 0 { // TAG_End
			break
		}
		// 名字：u16 LE 长度 + 字节
		if pos+2 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		nameLen := int(binary.LittleEndian.Uint16(b[pos:]))
		pos += 2 + nameLen
		if pos > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		np, err := skipNBTPayloadLE(b, pos, typ)
		if err != nil {
			return 0, err
		}
		pos = np
		if !root && typ == 0 {
			break
		}
	}
	return pos - begin, nil
}

// skipNBTPayloadLE 跳过一个指定类型的 payload
func skipNBTPayloadLE(b []byte, pos int, typ byte) (int, error) {
	fixed := map[byte]int{1: 1, 2: 2, 3: 4, 4: 8, 5: 4, 6: 8}
	if n, ok := fixed[typ]; ok {
		if pos+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return pos + n, nil
	}
	switch typ {
	case 7: // byte array
		if pos+4 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(b[pos:]))
		pos += 4
		if pos+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return pos + n, nil
	case 8: // string
		if pos+2 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint16(b[pos:]))
		pos += 2
		if pos+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return pos + n, nil
	case 9: // list
		if pos+5 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		elem := b[pos]
		count := int(binary.LittleEndian.Uint32(b[pos+1:]))
		pos += 5
		for i := 0; i < count; i++ {
			np, err := skipNBTPayloadLE(b, pos, elem)
			if err != nil {
				return 0, err
			}
			pos = np
		}
		return pos, nil
	case 10: // compound
		n, err := skipNBTCompoundLE(b, pos, false)
		if err != nil {
			return 0, err
		}
		return pos + n, nil
	case 11: // int array
		if pos+4 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(b[pos:])) * 4
		pos += 4
		if pos+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return pos + n, nil
	case 12: // long array
		if pos+4 > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		n := int(binary.LittleEndian.Uint32(b[pos:])) * 8
		pos += 4
		if pos+n > len(b) {
			return 0, io.ErrUnexpectedEOF
		}
		return pos + n, nil
	}
	return 0, fmt.Errorf("未知 NBT 标签类型 %d", typ)
}

// CommandBlockNBT 命令方块数据（26/27 号指令内联给出，没有原始 NBT）
type CommandBlockNBT struct {
	Mode               uint32 // 0 脉冲 1 循环 2 链
	Command            string
	CustomName         string
	LastOutput         string
	TickDelay          int32
	ExecuteOnFirstTick bool
	TrackOutput        bool
	Conditional        bool
	NeedsRedstone      bool
}

// ChestItem 箱子里的一个物品（40 号指令）
type ChestItem struct {
	Name  string
	Count int
	Data  int
	Slot  int
}
