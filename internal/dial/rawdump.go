package dial

// 原始载荷落盘（排障用，默认关闭）。
//
// 目的：判定「服务端到底有没有把告示牌文字 / 物品 NBT 存下来」这类问题，
// 唯一可信的证据是**网络原始字节**，不能看我们自己解析出来的结构 --
// 解析器丢字段和服务器没存，表现完全一样。
//
// 开关（环境变量，都是纯排障，不影响正常流程）：
//
//	NC_GRAB_RAW=<目录>      收到的每个 SubChunkEntry.RawPayload 原样落盘，
//	                        文件名 <cx>_<cz>_<sy>_<dim>.bin（子区块绝对坐标 + 维度）
//	                        同目录还会落：
//	                          actor_<x>_<y>_<z>.bin     每条 BlockActorData 的原始载荷
//	                          opensign_<x>_<y>_<z>.bin  服务端回的 OpenSign 原始载荷
//	                          pkts.log                  入站包清单「毫秒 包ID 长度」
//	                          levelchunk/               LevelChunk 的 RawPayload
//
// 落盘位置固定：只有开了 NC_GRAB_RAW 才会建目录、写文件；
// 每条写入都要过一把锁（SubChunk 是抓取泵在写，actor / OpenSign 是读循环在写）。

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

var (
	rawDirOnce sync.Once
	rawDir     string
	rawMu      sync.Mutex
	rawIdx     *os.File
	rawPktF    *os.File
	rawSeen    = map[string]int{}
	rawStart   = time.Now()

	rawSubN   atomic.Int64
	rawActorN atomic.Int64
	rawSignN  atomic.Int64
	rawPktN   atomic.Int64
	rawSentN  atomic.Int64
)

// RawDumpDir 返回原始载荷落盘目录；NC_GRAB_RAW 没开时返回空串。
func RawDumpDir() string {
	rawDirOnce.Do(func() {
		d := strings.TrimSpace(os.Getenv("NC_GRAB_RAW"))
		if d == "" {
			return
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return
		}
		rawDir = d
	})
	return rawDir
}

// rawName 给文件名去重：同名第二次开始加 _2 / _3 后缀（同一坐标可能被推多次）
func rawName(base string) string {
	rawMu.Lock()
	defer rawMu.Unlock()
	n := rawSeen[base]
	rawSeen[base] = n + 1
	if n == 0 {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	return fmt.Sprintf("%s_%d%s", stem, n+1, ext)
}

// rawWrite 落一个文件，并在索引里记一行
func rawWrite(dir, name, kind, extra string, payload []byte) {
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return
	}
	rawMu.Lock()
	defer rawMu.Unlock()
	if rawIdx == nil {
		f, err := os.OpenFile(filepath.Join(dir, "index.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		rawIdx = f
	}
	fmt.Fprintf(rawIdx, "%7dms %-9s %-28s %-24s %d bytes\n",
		time.Since(rawStart).Milliseconds(), kind, name, extra, len(payload))
}

// DumpSubChunkRaw 把一个子区块条目的原始载荷原样落盘。
//
// 文件名按绝对子区块坐标 + 维度：cx_cz_sy_dim.bin。
func DumpSubChunkRaw(cx, cy, cz int32, dim int32, result byte, payload []byte) {
	dir := RawDumpDir()
	if dir == "" || len(payload) == 0 {
		return
	}
	name := rawName(fmt.Sprintf("%d_%d_%d_%d.bin", cx, cz, cy, dim))
	rawWrite(dir, name, "subchunk",
		fmt.Sprintf("result=%d pos=%d,%d,%d", result, cx, cy, cz), payload)
	rawSubN.Add(1)
}

// DumpActorRaw 把一条 BlockActorData 的原始载荷落盘（actor_<x>_<y>_<z>.bin）。
//
// 位置解析和线上一致：x 有符号 varint / y 无符号 varint / z 有符号 varint。
// 解析失败也照样落盘（名字用 unk_<序号>），因为这条正好可能是「格式意外」的证据。
func DumpActorRaw(payload []byte) {
	dir := RawDumpDir()
	if dir == "" || len(payload) == 0 {
		return
	}
	x, y, z, ok := rawActorPos(payload)
	var name string
	if ok {
		name = rawName(fmt.Sprintf("actor_%d_%d_%d.bin", x, y, z))
	} else {
		name = rawName(fmt.Sprintf("actor_unk_%d.bin", rawActorN.Load()+1))
	}
	rawWrite(dir, name, "actor", fmt.Sprintf("pos=%d,%d,%d parsed=%v", x, y, z, ok), payload)
	rawActorN.Add(1)
}

// rawActorPos 只解 BlockActorData 前三个数字（位置），不碰 NBT
func rawActorPos(payload []byte) (x, y, z int32, ok bool) {
	defer func() {
		if rec := recover(); rec != nil {
			ok = false
		}
	}()
	r := protocol.NewReader(bytes.NewBuffer(payload), 0, false)
	var ux, uz int32
	var uy uint32
	r.Varint32(&ux)
	r.Varuint32(&uy)
	r.Varint32(&uz)
	// y 在线上是无符号写法，转回有符号
	vy := int32(uy>>1) ^ -int32(uy&1)
	return ux, vy, uz, true
}

// DumpOpenSignRaw 把服务端回给我们的 OpenSign 原始载荷落盘。
//
// 这个是「点击姿势对不对」的直接证据：服务端认了点击才会回这条包。
func DumpOpenSignRaw(payload []byte) {
	dir := RawDumpDir()
	if dir == "" || len(payload) == 0 {
		return
	}
	var x, y, z int32
	if len(payload) >= 12 {
		x = int32(uint32(payload[0]) | uint32(payload[1])<<8 | uint32(payload[2])<<16 | uint32(payload[3])<<24)
		y = int32(uint32(payload[4]) | uint32(payload[5])<<8 | uint32(payload[6])<<16 | uint32(payload[7])<<24)
		z = int32(uint32(payload[8]) | uint32(payload[9])<<8 | uint32(payload[10])<<16 | uint32(payload[11])<<24)
	}
	name := rawName(fmt.Sprintf("opensign_%d_%d_%d.bin", x, y, z))
	rawWrite(dir, name, "opensign", fmt.Sprintf("pos=%d,%d,%d", x, y, z), payload)
	rawSignN.Add(1)
}

// DumpSentActorRaw 把我们**发出去**的 BlockActorData 原始载荷落盘（sent_actor_<x>_<y>_<z>.bin）。
//
// 和 DumpActorRaw 成对：一个证明「我们发了什么」，一个证明「服务端存了什么、推回来什么」。
func DumpSentActorRaw(payload []byte) {
	dir := RawDumpDir()
	if dir == "" || len(payload) == 0 {
		return
	}
	x, y, z, ok := rawActorPos(payload)
	var name string
	if ok {
		name = rawName(fmt.Sprintf("sent_actor_%d_%d_%d.bin", x, y, z))
	} else {
		name = rawName(fmt.Sprintf("sent_actor_unk_%d.bin", rawSentN.Load()+1))
	}
	rawWrite(dir, name, "sent", fmt.Sprintf("pos=%d,%d,%d parsed=%v", x, y, z, ok), payload)
	rawSentN.Add(1)
}

// LogInboundPacket 记一条入站包「毫秒 包ID 长度」（pkts.log）。
//
// 用途：验证 ClickBlock 之后服务端到底回了什么（ItemStackResponse / ContainerOpen /
// OpenSign / 什么都不回），按包 ID 一眼能看出来。
func LogInboundPacket(id uint32, size int) {
	dir := RawDumpDir()
	if dir == "" {
		return
	}
	line := fmt.Sprintf("%d %d %d\n", time.Since(rawStart).Milliseconds(), id, size)
	rawMu.Lock()
	if rawPktF == nil {
		f, err := os.OpenFile(filepath.Join(dir, "pkts.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			rawPktF = f
		}
	}
	if rawPktF != nil {
		_, _ = rawPktF.WriteString(line)
	}
	rawMu.Unlock()
	rawPktN.Add(1)
}

// RawDumpStats 落盘计数（导出结束时报一行，方便确认开关真的生效了）
func RawDumpStats() (dir string, sub, actor, sign, pkt, sent int64) {
	return RawDumpDir(), rawSubN.Load(), rawActorN.Load(), rawSignN.Load(), rawPktN.Load(), rawSentN.Load()
}
