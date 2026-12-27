package dial

// 方块实体（BlockActorData）缓存。
//
// 为什么需要单独缓存：租赁服只在**区块第一次发给这个连接**时，把该区块里的方块实体
// 用 BlockActorData 推过来。而那通常是「刚进服」的那几秒，抓取远没开始 --
// 等用户敲 export 时，那批包早就在队列里被挤掉了。
//
// 所以这里挂在 PacketFunc 上（它对每个入站包都会回调，不受 ReadPacket 影响），
// 从连接建立那一刻起就把方块实体存成「可以直接写进 .mcworld 的小端 NBT」。
//
// 位置必须自己解：服务端的 BlockPos 是「x 有符号 varint / y **无符号** varint /
// z 有符号 varint」，gophertunnel 按三个有符号解会把 y 解错（y=50 变 25，y=-20
// 变 2147483638）。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"nc/internal/mcworld"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var actorCacheRevision uint64

var (
	actorMu    sync.Mutex
	actorCache []mcworld.BlockEntity
	// actorCacheMax 上限，防止长会话里堆积太多（899 个建筑实体远远够）
	actorCacheMax = 4096
	actorLoaded   bool
)

// actorCachePath 缓存落盘位置（跨会话累积）
//
// 为什么要落盘：服务端只在「区块首次发给这个连接」时推 BlockActorData，而这个账号是
// AI 伙伴实体、tp 常常被拽回原位，一次会话只能覆盖它周围的一小片 -- 跑一次导出收不全
// 82 个命令方块的命令文本。把每次收到的攒到磁盘上，多跑几次就齐了。
func actorCachePath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "nc", "actorcache.jsonl")
}

type actorLine struct {
	X   int    `json:"x"`
	Y   int    `json:"y"`
	Z   int    `json:"z"`
	Raw []byte `json:"raw"`
}

// loadActorCache 首次使用时把磁盘上的缓存读回来
func loadActorCache() {
	if actorLoaded {
		return
	}
	actorLoaded = true
	f, err := os.Open(actorCachePath())
	if err != nil {
		return
	}
	defer f.Close()
	seen := map[[3]int]bool{}
	for _, e := range actorCache {
		seen[[3]int{e.X, e.Y, e.Z}] = true
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	for sc.Scan() {
		var ln actorLine
		if err := json.Unmarshal(sc.Bytes(), &ln); err != nil || len(ln.Raw) == 0 {
			continue
		}
		k := [3]int{ln.X, ln.Y, ln.Z}
		if seen[k] {
			continue
		}
		seen[k] = true
		upsertActorLocked(mcworld.BlockEntity{X: ln.X, Y: ln.Y, Z: ln.Z, Raw: ln.Raw})
	}
}

// saveActor 把一条新记录追加到磁盘（失败无所谓，纯缓存）
func saveActor(e mcworld.BlockEntity) {
	path := actorCachePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	b, err := json.Marshal(actorLine{X: e.X, Y: e.Y, Z: e.Z, Raw: e.Raw})
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
}

// cacheActorPacket PacketFunc 里调用：是 BlockActorData 就解出来存一份
func cacheActorPacket(id uint32, payload []byte) {
	if id != packet.IDBlockActorData || len(payload) == 0 {
		return
	}
	// 排障：原始载荷先落盘（NC_GRAB_RAW=<目录>），解析失败也不影响取证
	DumpActorRaw(payload)
	e, ok := parseBlockActorData(payload)
	if !ok {
		return
	}
	actorMu.Lock()
	loadActorCache()
	// 同一坐标的新包是服务端最新快照，必须覆盖旧值；旧实现只会追加，
	// 达到上限后连更新也丢弃，不能用它判断写入后的读回。
	replaced := false
	for i := range actorCache {
		if actorCache[i].X == e.X && actorCache[i].Y == e.Y && actorCache[i].Z == e.Z {
			actorCache[i] = e
			replaced = true
			break
		}
	}
	if replaced {
		saveActor(e)
		actorCacheRevision++
	} else if len(actorCache) < actorCacheMax {
		actorCache = append(actorCache, e)
		saveActor(e)
		actorCacheRevision++
	}
	actorMu.Unlock()
}

func upsertActorLocked(e mcworld.BlockEntity) {
	for i := range actorCache {
		if actorCache[i].X == e.X && actorCache[i].Y == e.Y && actorCache[i].Z == e.Z {
			actorCache[i] = e
			return
		}
	}
	actorCache = append(actorCache, e)
}

// ActorCacheRevision increments whenever a live server BlockActorData packet
// creates or replaces a cached snapshot. Callers must take a baseline before a
// write and only treat a later revision at the same coordinate as fresh data.
func ActorCacheRevision() uint64 {
	actorMu.Lock()
	defer actorMu.Unlock()
	return actorCacheRevision
}

// ActorCacheAt returns a copy of the latest server snapshot at a position.
// A nonzero revision merely identifies freshness; callers still need to compare
// fields because persistence may normalize or ignore submitted values.
func ActorCacheAt(x, y, z int) ([]byte, bool) {
	actorMu.Lock()
	loadActorCache()
	defer actorMu.Unlock()
	for i := len(actorCache) - 1; i >= 0; i-- {
		e := actorCache[i]
		if e.X == x && e.Y == y && e.Z == z {
			return append([]byte(nil), e.Raw...), true
		}
	}
	return nil, false
}

// parseBlockActorData 解 BlockActorData 原始载荷：位置(x 有符号, y 无符号, z 有符号) + 网络 NBT
//
// protocol.Reader 读越界会 panic（库里就是这么设计的），这里兜住，坏包直接丢。
func parseBlockActorData(payload []byte) (e mcworld.BlockEntity, ok bool) {
	defer func() {
		if rec := recover(); rec != nil {
			e, ok = mcworld.BlockEntity{}, false
		}
	}()
	r := protocol.NewReader(bytes.NewBuffer(append([]byte(nil), payload...)), 0, false)
	var x, z int32
	var uy uint32
	r.Varint32(&x)
	r.Varuint32(&uy)
	r.Varint32(&z)
	var m map[string]any
	r.NBT(&m, nbt.NetworkLittleEndian)
	if len(m) == 0 {
		return mcworld.BlockEntity{}, false
	}
	// y 的写法每个推包不一样（有符号/无符号都见过），先按有符号解再交给 fixActorY 兜底
	vsigned := int32(uy>>1) ^ -int32(uy&1)
	y := vsigned

	enc := nbtEncodableValue(m).(map[string]any)
	enc["x"] = x
	enc["y"] = y
	enc["z"] = z
	raw, err := nbt.MarshalEncoding(enc, nbt.LittleEndian)
	if err != nil {
		return mcworld.BlockEntity{}, false
	}
	return mcworld.BlockEntity{X: int(x), Y: int(y), Z: int(z), Raw: raw}, true
}

// nbtEncodableValue 解码出来是 int8（TAG_Byte），编码器只认 uint8
func nbtEncodableValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = nbtEncodableValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = nbtEncodableValue(val)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = nbtEncodableValue(val)
		}
		return out
	case int8:
		return uint8(t)
	}
	return v
}

// ActorCacheSnapshot 取当前缓存的一份拷贝（按 Y/Z/X 排序）
func ActorCacheSnapshot() []mcworld.BlockEntity {
	actorMu.Lock()
	loadActorCache()
	out := make([]mcworld.BlockEntity, len(actorCache))
	copy(out, actorCache)
	actorMu.Unlock()
	return out
}

// ActorCacheLen 缓存了多少条
func ActorCacheLen() int {
	actorMu.Lock()
	n := len(actorCache)
	actorMu.Unlock()
	return n
}

// ResetActorCache 清空（换服务器/重新抓取时用）
func ResetActorCache() {
	actorMu.Lock()
	actorCache = nil
	actorCacheRevision++
	actorMu.Unlock()
}
