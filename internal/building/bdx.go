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
	"nc/internal/blockmap"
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
	return openBDXMode(raw, false)
}

// OpenBDXStat 只数方块和尺寸，不建 Index 索引。
//
// 大 BDX（几十万条指令）在 check 这类场景只需要「能不能解析、有多大」，
// 建完整索引纯属浪费内存。
func OpenBDXStat(raw []byte) (*Volume, error) {
	return openBDXMode(raw, true)
}

func openBDXMode(raw []byte, statOnly bool) (*Volume, error) {
	body := raw
	// 有些工具导出的是裸 gzip（1f 8b 开头，没有 BDZ 头）。
	// 这种文件按扩展名是 .bdx，实际内容就是 gzip 过的 BDX，先解开再说。
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("裸 gzip 解压失败: %w", err)
		}
		defer zr.Close()
		out, err := io.ReadAll(zr)
		if err != nil {
			return nil, fmt.Errorf("读取裸 gzip 内容失败: %w", err)
		}
		raw = out
	}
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
	if len(body) == 0 {
		return nil, fmt.Errorf("文件是空的（0 字节）")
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
		missRT           int
		minX, minY, minZ = 1 << 30, 1 << 30, 1 << 30
		maxX, maxY, maxZ = -(1 << 30), -(1 << 30), -(1 << 30)
	)

	// 调试：跟踪某个方块名的放置（NC_BDX_TRACK=lever）
	track := os.Getenv("NC_BDX_TRACK")
	tracked := 0
	place := func(name string) {
		// 空空气不记：air 在 BDX 里是显式指令（用来清空），
		// 但我们导入是从零开始铺，不需要把空气当成方块下发，
		// 记进来只会让调色板变脏、命令数变多。
		if name == "" || name == "minecraft:air" || name == "air" {
			return
		}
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
		bools := make([]bool, 4)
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
				raw5 := ""
				if int(sid) < len(pool) {
					raw5 = pool[sid]
				}
				name5 = modernizeBlock(pool[pid], raw5)
				if name5 != "" {
					place(name5)
				}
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
				n := modernizeBlock(pool[pid], st)
				if n != "" {
					place(n)
				}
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
		case 31: // UseRuntimeIDPool(poolId)
			pid, err := r.u8()
			if err != nil {
				return nil, err
			}
			// 只认 117。
			//
			// 试过让 118 共用 117 的表，实测不行：
			// 同一个 47x31x32 的 BDX，自检报「缺失 5921、不同 1663」——
			// 意思是大部分方块没放上、放上的也和预期不一样。
			// 而 poolId=117 的文件（338286 块）一次过，没有这类问题。
			//
			// 与其把方块导错，不如明确拒绝。真要试可以设
			// NC_BDX_POOL_FALLBACK=1 强制当成 117 处理。
			if pid != 117 {
				if os.Getenv("NC_BDX_POOL_FALLBACK") == "" {
					return nil, fmt.Errorf("这个 BDX 用的是 poolId=%d 的方块编号体系，本程序只支持 117。\n"+
						"        118 与 117 的 ID 语义不同，套用会导出错位方块，所以这里直接拒绝。\n"+
						"        建议：换一份 poolId 117 导出的 BDX，或者让导出方用 117 的映射表重新导出", pid)
				}
			}
		case 32: // PlaceRuntimeBlock(runtimeId u16)
			rid, err := r.u16()
			if err != nil {
				return nil, err
			}
			// 用 BlockByNEMCRuntimeID 而不是只查名字：
			// runtimeId 把状态也编码进去了，只取名字会把朝向全丢掉
			if nm, props, ok := blockmap.BlockByNEMCRuntimeID(uint32(rid)); ok {
				if s := modernizeRuntimeBlock(nm, props); s != "" {
					place(s)
				}
			} else {
				missRT++
			}
		case 33: // placeBlockWithRuntimeId(u32)
			rid, err := r.u32()
			if err != nil {
				return nil, err
			}
			if nm, props, ok := blockmap.BlockByNEMCRuntimeID(rid); ok {
				if s := modernizeRuntimeBlock(nm, props); s != "" {
					place(s)
				}
			} else {
				missRT++
			}
		case 34, 35: // 运行时 ID + 命令方块数据
			var rid uint32
			var err error
			if id == 34 {
				var v uint16
				v, err = r.u16()
				rid = uint32(v)
			} else {
				rid, err = r.u32()
			}
			if err != nil {
				return nil, err
			}
			nm, ok := blockmap.NameByNEMCRuntimeID(rid)
			if ok {
				place(normalizeBlockName(nm))
			} else {
				missRT++
			}
			cb, err := readCommandBlockData()
			if err != nil {
				return nil, err
			}
			nbts = append(nbts, pendingNBT{
				x: bx, y: by, z: bz, name: normalizeBlockName(nm), cb: cb, kind: "command_block",
			})
		case 36: // PlaceCommandBlockWithCommandBlockData(data, mode, command, ...)
			stats["36 PlaceCommandBlockWithCommandBlockData"]++
			// BDXConverter: PlaceCommandBlockWithCommandBlockData
			//   data u16（方块数据值）+ 与 26/27 号相同的命令方块字段：
			//   mode u32、command/customName/lastOutput 三个 cstr、
			//   tickDelay i32、4 个 bool。
			// 以前这里只读了 data 就把整段 skip 掉了 —— 地铁指令区.bdx 的
			// 784 个命令方块因此全成了空壳（命令/名字都没写）。
			data, err := r.u16()
			if err != nil {
				return nil, err
			}
			cb, err := readCommandBlockData()
			if err != nil {
				return nil, err
			}
			cb.Data = data
			// 36 号不带 blockConstantStringID：方块种类由 CommandBlockData.Mode 决定
			// （0 脉冲 / 1 循环 / 2 链式），朝向和条件模式在 BlockData 里：
			//   低 3 位 = facing_direction(0..5)，bit3(8) = conditional_bit。
			// 实测本 BDX：data>=8 的 203 个正好等于 NBT.Conditional 为真的 203 个。
			// 之前一律放 minecraft:command_block（脉冲、朝下），734 个循环/链式全错。
			cbNames := []string{"command_block", "repeating_command_block", "chain_command_block"}
			cbBase := "command_block"
			if int(cb.Mode) < len(cbNames) {
				cbBase = cbNames[cb.Mode]
			}
			facing := data & 7
			condBit := data&8 != 0
			nbName := fmt.Sprintf("minecraft:%s[\"conditional_bit\"=%t,\"facing_direction\"=%d]", cbBase, condBit, facing)
			place(nbName)
			nbts = append(nbts, pendingNBT{
				x: bx, y: by, z: bz, name: nbName, cb: cb, kind: "command_block",
			})
		case 37, 38: // 运行时 ID + 箱子数据
			var rid uint32
			var err error
			if id == 37 {
				var v uint16
				v, err = r.u16()
				rid = uint32(v)
			} else {
				rid, err = r.u32()
			}
			if err != nil {
				return nil, err
			}
			nm, ok := blockmap.NameByNEMCRuntimeID(rid)
			if ok {
				place(normalizeBlockName(nm))
			} else {
				missRT++
			}
			nslot, err := r.u8()
			if err != nil {
				return nil, err
			}
			var items []ChestItem
			for i := 0; i < int(nslot); i++ {
				itemName, err := r.cstr()
				if err != nil {
					return nil, err
				}
				cnt, err := r.u8()
				if err != nil {
					return nil, err
				}
				dv, err := r.u16()
				if err != nil {
					return nil, err
				}
				slot, err := r.u8()
				if err != nil {
					return nil, err
				}
				if itemName != "" {
					items = append(items, ChestItem{Name: itemName, Count: int(cnt), Data: int(dv), Slot: int(slot)})
				}
			}
			if ok && len(items) > 0 {
				nbts = append(nbts, pendingNBT{
					x: bx, y: by, z: bz, name: normalizeBlockName(nm), kind: "container", items: items,
				})
			}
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
			// 40 号的结构和 37/38 一样，物品是个数组：
			//   slotCount(u8) + ChestData × slotCount
			// 每项 ChestData: itemName(cstr) + count(u8) + data(u16) + slotId(u8)
			//
			// 以前这里直接读了一个 ChestData，没有 slotCount。
			// 结果每遇到一条 40 号就少读 1 字节，攒下去整份文件错位，
			// 表现是「BDX 未知指令 0x00」——沙城副本一.bdx 就是这么挂的
			// （3.5 MB、几千条 40 号，读到 0x2bd05 才对不上）。
			slotCount, err := r.u8()
			if err != nil {
				return nil, err
			}
			var items []ChestItem
			for i := 0; i < int(slotCount); i++ {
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
				if itemName != "" {
					items = append(items, ChestItem{
						Name: itemName, Count: int(cnt), Data: int(dataVal), Slot: int(slot),
					})
				}
			}
			if name40 != "" && len(items) > 0 {
				nbts = append(nbts, pendingNBT{
					x: bx, y: by, z: bz, name: name40, kind: "container", items: items,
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
				nbtName = modernizeBlock(pool[pid], pool[st1])
				if nbtName != "" {
					place(nbtName)
				}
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

	if len(blocks) == 0 && !statOnly {
		return nil, fmt.Errorf("BDX 里没有任何放置指令（文件有效，但没往世界里放方块）")
	}
	if len(blocks) == 0 && statOnly {
		return nil, fmt.Errorf("文件是空的（没有任何放置指令）")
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
	}
	if statOnly {
		// 只统计：数一下去重后的方块种类和总方块数，不分配 Index
		seen := make(map[string]struct{})
		for _, b := range blocks {
			seen[b.name] = struct{}{}
		}
		v.StatBlocks = len(blocks)
		v.StatTotal = w * h * l
		for name := range seen {
			v.Palette = append(v.Palette, name)
		}
		return v, nil
	}

	v.Index = make([]int32, w*h*l)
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
	Data               uint16 // BDX 26/27/36 号里的方块 data（数据值；与 mode 的关系待核对）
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
