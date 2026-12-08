package dial

// 按区域抓方块：SubChunkRequest 出去、SubChunk 收回来、解包成 mcworld.Block。
//
// 为什么要自己泵包：登录完成后 gophertunnel 不再把包交给 PacketHook，
// 而是塞进 conn.packets 等 ReadPacket 来取。本客户端平时不读包，
// 通道满了以后解码线程会卡住 -- 所以抓取期间起一个「泵」，
// 只把自己关心的包（SubChunk / ItemRegistry）交给上层，其余丢掉。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/mcworld"
	"nc/internal/mcworld/blk"
	"nc/internal/worldgrab"
)

const (
	// grabTPWait 传送到区域中心后等服务端下发区块的时间
	grabTPWait = 2 * time.Second
	// grabPace 相邻两条 SubChunkRequest 之间的间隔（别把服务端打急）
	grabPace = 120 * time.Millisecond
	// grabIdle 收到最后一条子区块后，再等这么久没有新包就收工
	grabIdle = 1200 * time.Millisecond
	// grabMaxWait 整个抓取的上限
	grabMaxWait = 45 * time.Second
	// grabReadTick 泵包时的读超时（用来周期性检查 ctx）
	grabReadTick = 400 * time.Millisecond
	// grabResendWait 导出 NBT 时先跑远、等区块卸载的时间
	grabResendWait = 700 * time.Millisecond
	// grabSweepWait 扫点时每个点停留多久（等区块 + 方块实体下发）
	grabSweepWait = 450 * time.Millisecond
	// grabSweepStep 扫点间距（≈3 个区块，保证视野能叠上）
	grabSweepStep = 16
	// grabSweepMax 最多扫多少个点（防止超大区域把导出拖死）
	grabSweepMax = 48
)

// sweepPoints 生成覆盖 [minX,minZ]~[maxX,maxZ] 的扫点序列（行优先，中心优先）
func sweepPoints(minX, minZ, maxX, maxZ int) [][2]int {
	var out [][2]int
	for z := minZ + grabSweepStep/2; z <= maxZ; z += grabSweepStep {
		for x := minX + grabSweepStep/2; x <= maxX; x += grabSweepStep {
			out = append(out, [2]int{x, z})
			if len(out) >= grabSweepMax {
				return out
			}
		}
	}
	if len(out) == 0 {
		out = append(out, [2]int{(minX + maxX) / 2, (minZ + maxZ) / 2})
	}
	return out
}

// grabState 保存服务端下发的注册表（运行时 ID -> 方块名）与子区块回调。
//
// 注册表有两路来源：
//   - StartGame 的 Blocks：列表下标就是运行时 ID，带完整 states（优先）
//   - ItemRegistry 的 Items：RuntimeID -> 名字（补空缺）
type grabState struct {
	mu     sync.RWMutex
	pal    *worldgrab.Palette
	sink   func(*packet.SubChunk)
	blocks int // StartGame.Blocks 条数
	items  int // ItemRegistry.Items 条数
	// lcSink 抓取期间收到的 LevelChunk（块实体就在它的 RawPayload 里）
	lcSink func(*packet.LevelChunk)
	// lcSeen 抓取期间收到的 LevelChunk 数（用来区分「服务端没发区块」和「发了但没回子区块」）
	lcSeen atomic.Int64
}

func newGrabState() *grabState {
	return &grabState{pal: worldgrab.NewPalette()}
}

// handle 处理一个已解码的包（登录阶段由 PacketHook 调，抓取期间由泵调）
func (g *grabState) handle(pk packet.Packet) {
	if g == nil {
		return
	}
	switch pk := pk.(type) {
	case *packet.StartGame:
		g.addBlocks(pk.Blocks)
	case *packet.ItemRegistry:
		g.addItems(pk.Items)
	case *packet.SubChunk:
		g.mu.RLock()
		sink := g.sink
		g.mu.RUnlock()
		if sink != nil {
			sink(pk)
		}
	}
}

// addBlocks 登记 StartGame 的方块表：下标即运行时 ID
func (g *grabState) addBlocks(list []protocol.BlockEntry) {
	if len(list) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, b := range list {
		name, states, ok := blk.StateString(b.Name, b.Properties)
		if !ok {
			// 空气之类：保留名字，解码侧会按空气处理
			name = b.Name
			states = ""
		}
		g.pal.Set(uint32(i), name, states)
	}
	g.blocks = len(list)
}

// addItems 登记物品表：RuntimeID -> 名字（不带 states，只补空缺）
func (g *grabState) addItems(list []protocol.ItemEntry) {
	if len(list) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, it := range list {
		if it.RuntimeID < 0 {
			continue
		}
		g.pal.SetIfAbsent(uint32(it.RuntimeID), it.Name, "")
	}
	g.items = len(list)
}

// snapshotFromGameData 抓取开始前补齐注册表并拍快照
func (g *grabState) snapshotFromGameData(gd minecraft.GameData) *worldgrab.Palette {
	if g == nil {
		return worldgrab.NewPalette()
	}
	if len(gd.Items) > 0 {
		g.addItems(gd.Items)
	}
	if len(gd.CustomBlocks) > 0 {
		g.addBlocks(gd.CustomBlocks)
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.pal.Clone()
}

// paletteSize 已登记多少项（排障 / 报错用）
func (g *grabState) paletteSize() int {
	if g == nil {
		return 0
	}
	g.mu.RLock()
	n := g.pal.Len()
	g.mu.RUnlock()
	return n
}

// registryInfo 注册表规模（排障用）：方块表项数、物品表项数、调色板总项数
func (g *grabState) registryInfo() (blocks, items, palette int) {
	if g == nil {
		return 0, 0, 0
	}
	g.mu.RLock()
	blocks, items, palette = g.blocks, g.items, g.pal.Len()
	g.mu.RUnlock()
	return
}

// ---------------------------------------------------------------------------

type grabEvent struct {
	sc    *packet.SubChunk
	reg   *packet.ItemRegistry
	actor *packet.BlockActorData
	err   error
}

// subChunkKey 绝对子区块坐标
type subChunkKey struct{ cx, cy, cz int32 }

// subChunkData 一个子区块的原始载荷
type subChunkData struct {
	payload []byte
	result  byte
}

// grabIngest 收集 SubChunk 应答
type grabIngest struct {
	data     map[subChunkKey]subChunkData
	answered map[[2]int32]struct{} // 收到过应答的区块（用于进度）
	notFound int
}

func newGrabIngest() *grabIngest {
	return &grabIngest{
		data:     make(map[subChunkKey]subChunkData),
		answered: make(map[[2]int32]struct{}),
	}
}

// add 吃一条 SubChunk 应答（维度不对的整条忽略）
func (g *grabIngest) add(sc *packet.SubChunk, dim int32) {
	if sc == nil || sc.Dimension != dim {
		return
	}
	for _, e := range sc.SubChunkEntries {
		key := subChunkKey{
			sc.Position.X() + int32(e.Offset[0]),
			sc.Position.Y() + int32(e.Offset[1]),
			sc.Position.Z() + int32(e.Offset[2]),
		}
		// 只有 Success(1) 的 RawPayload 才是真数据；
		// 其它结果（ChunkNotFound / IndexOutOfBounds / SuccessAllAir）都不当数据用。
		if e.Result != protocol.SubChunkResultSuccess {
			if e.Result == protocol.SubChunkResultChunkNotFound {
				g.notFound++
			}
			g.answered[[2]int32{key.cx, key.cz}] = struct{}{}
			continue
		}
		if len(e.RawPayload) == 0 {
			g.answered[[2]int32{key.cx, key.cz}] = struct{}{}
			continue
		}
		g.data[key] = subChunkData{payload: e.RawPayload, result: e.Result}
		g.answered[[2]int32{key.cx, key.cz}] = struct{}{}
	}
}

// grabPump 持续读包，把 SubChunk / ItemRegistry 交给上层，其它丢掉。
//
// 读超时是刻意设的：ReadPacket 会阻塞，靠 400ms 的读超时让它回到循环里
// 检查 ctx 是否已取消，抓完就退场（不影响之后的正常使用）。
func (c *Conn) grabPump(ctx context.Context, out chan<- grabEvent) {
	for {
		if ctx.Err() != nil {
			return
		}
		_ = c.inner.SetReadDeadline(time.Now().Add(grabReadTick))
		pk, err := c.inner.ReadPacket()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isTimeout(err) || errors.Is(err, context.DeadlineExceeded) {
				continue
			}
			select {
			case out <- grabEvent{err: err}:
			case <-ctx.Done():
			}
			return
		}
		switch pk := pk.(type) {
		case *packet.SubChunk:
			// 排障：每个子区块条目的原始载荷原样落盘（NC_GRAB_RAW=<目录>）
			for _, e := range pk.SubChunkEntries {
				DumpSubChunkRaw(
					pk.Position.X()+int32(e.Offset[0]),
					pk.Position.Y()+int32(e.Offset[1]),
					pk.Position.Z()+int32(e.Offset[2]),
					pk.Dimension, e.Result, e.RawPayload,
				)
			}
			select {
			case out <- grabEvent{sc: pk}:
			case <-ctx.Done():
				return
			}
		case *packet.LevelChunk:
			if c.grab != nil {
				c.grab.lcSeen.Add(1)
				c.grab.mu.RLock()
				sink := c.grab.lcSink
				c.grab.mu.RUnlock()
				if sink != nil {
					sink(pk)
				}
			}
		case *packet.ItemRegistry:
			select {
			case out <- grabEvent{reg: pk}:
			case <-ctx.Done():
				return
			}
		case *packet.BlockActorData:
			// 服务端在「区块首次发给这个连接」时把该区块的方块实体推给客户端，
			// 就是这条包（NC_LOG_ACTOR 看到的 id/Command/FrontText 都来自它）。
			select {
			case out <- grabEvent{actor: pk}:
			case <-ctx.Done():
				return
			}
		}
	}
}

// GetBlock 是一个便捷入口：只抓一个方块的子区块，判断它是不是空气。
// 留给以后做「目标坐标是否已经是目标方块」的校验，本次导出不依赖它。
func (c *Conn) GetBlock(ctx context.Context, x, y, z int) (string, string, bool, error) {
	blocks, err := c.GrabRegion(ctx, x, y, z, x, y, z, nil)
	if err != nil {
		return "", "", false, err
	}
	if len(blocks) == 0 {
		return "", "", true, nil
	}
	return blocks[0].Name, blocks[0].States, false, nil
}

// GrabRegion 拉取世界坐标 [x1,y1,z1]~[x2,y2,z2]（含端点）内的所有非空气方块。
//
// 做法：
//  1. 先 tp 到区域中心 -- 服务端只给玩家附近的区块发数据；
//  2. 按区块发 SubChunkRequest（Position 用区块坐标 + y=0，Offsets 覆盖 -4..19 共 24 层）；
//  3. 收 SubChunk 包，按「中心 + 偏移」还原成绝对子区块坐标；
//  4. 全部到齐（或静默超时）后解码，按目标范围裁剪。
func (c *Conn) GrabRegion(ctx context.Context, x1, y1, z1, x2, y2, z2 int, onProgress func(done, total int)) ([]mcworld.Block, error) {
	blocks, _, err := c.grabRegion(ctx, x1, y1, z1, x2, y2, z2, false, onProgress)
	return blocks, err
}

// GrabRegionNBT 在 GrabRegion 基础上同时收方块实体（NBT）。
//
// 方块实体不在子区块载荷里（子区块尾巴只有 id/坐标），服务端是**用 BlockActorData 包**
// 在区块首次发给这个连接时把整份 NBT 推下来的。所以这里比纯方块抓取多做一件事：
// 先 tp 到远处再 tp 回来，逼服务端把目标区块当成「新区块」重发一遍，
// 否则区块早就发过，方块实体就再也收不到了。
func (c *Conn) GrabRegionNBT(ctx context.Context, x1, y1, z1, x2, y2, z2 int, onProgress func(done, total int)) ([]mcworld.Block, []mcworld.BlockEntity, error) {
	return c.grabRegion(ctx, x1, y1, z1, x2, y2, z2, true, onProgress)
}

func (c *Conn) grabRegion(ctx context.Context, x1, y1, z1, x2, y2, z2 int, wantNBT bool, onProgress func(done, total int)) ([]mcworld.Block, []mcworld.BlockEntity, error) {
	if c == nil || c.inner == nil {
		return nil, nil, errors.New("未连接服务器（先成功进服再导出）")
	}
	if c.Dead() {
		return nil, nil, errors.New("连接已断开（先 reconnect 再导出）")
	}

	// 坐标顺序自动纠正
	minX, maxX := sortInts(x1, x2)
	minY, maxY := sortInts(y1, y2)
	minZ, maxZ := sortInts(z1, z2)

	// 方块实体：先用连接期间缓存下来的（服务端在区块首次下发时推的，进服那几秒就到齐了），
	// 抓取过程中收到的新包再补进来。
	var actors []mcworld.BlockEntity
	actorsSeen, actorsKept := 0, 0
	if wantNBT {
		for _, e := range ActorCacheSnapshot() {
			actorsSeen++
			if e.X < minX || e.X > maxX || e.Y < minY || e.Y > maxY || e.Z < minZ || e.Z > maxZ {
				continue
			}
			actors = append(actors, e)
			actorsKept++
		}
		c.Logf("[抓取] 方块实体缓存：%d 条，落在区域内 %d 条", actorsSeen, actorsKept)
	}

	gd := c.inner.GameData()
	if gd.CustomBlocks == nil && gd.Items == nil {
		// 不影响流程，只提示服务端没下发注册表
		c.Logf("[抓取] 警告：服务端没有下发方块/物品注册表")
	}
	pal := c.grab.snapshotFromGameData(gd)
	dim := gd.Dimension

	// 排障信息（NC_LOG_NET=1 时才打印）
	if c.grab != nil {
		b, it, pn := c.grab.registryInfo()
		c.Logf("[抓取] 注册表：StartGame.Blocks=%d ItemRegistry.Items=%d 调色板=%d 内置NEMC表=%d 维度=%d",
			b, it, pn, worldgrab.NEMCBlockCount, dim)
		c.grab.lcSeen.Store(0)
	}

	// 泵先起来：传送之后服务端会立刻推 LevelChunk / SubChunk / BlockActorData，
	// 泵晚起 2 秒就会把它们堵在 8 格的通道里（方块实体数据量大，堵久了会被丢）。
	pumpCtx, stopPump := context.WithCancel(ctx)
	defer stopPump()
	defer func() { _ = c.inner.SetReadDeadline(time.Time{}) }()
	events := make(chan grabEvent, 256)
	go c.grabPump(pumpCtx, events)

	// (1) 传送到区域中心
	centerX := (minX + maxX) / 2
	centerY := (minY + maxY) / 2
	centerZ := (minZ + maxZ) / 2
	// 要方块实体时先跑远再回来：服务端只在区块「首次」发给这个连接时推 BlockActorData，
	// 同一个连接里区块早就发过了，不逼一次重载就什么都收不到。
	//
	// 光跑远一次还不够 -- 视野只有半径那么点，整块建筑得靠「扫点」逐片拉：
	// 每 48 格传一次（3 个区块），把沿途区块连同方块实体一起收下来。
	if wantNBT {
		farX := centerX + 2048
		if err := c.SendCommand(fmt.Sprintf("tp %d 200 %d", farX, centerZ)); err == nil {
			c.SetPosition(float64(farX), 200, float64(centerZ))
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(grabResendWait):
			}
		}
		for _, p := range sweepPoints(minX, minZ, maxX, maxZ) {
			if err := c.SendCommand(fmt.Sprintf("tp %d 200 %d", p[0], p[1])); err != nil {
				break
			}
			c.SetPosition(float64(p[0]), 200, float64(p[1]))
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(grabSweepWait):
			}
		}
	}
	if err := c.SendCommand(fmt.Sprintf("tp %d %d %d", centerX, centerY, centerZ)); err != nil {
		return nil, nil, fmt.Errorf("传送到区域中心失败（tp 需要 OP / 建造权限）: %w", err)
	}
	c.SetPosition(float64(centerX), float64(centerY), float64(centerZ))
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-time.After(grabTPWait):
	}

	// (2) 发请求（泵在传送前已经起来了，见上）

	// 排障：把 LevelChunk 的 RawPayload 落盘（NC_DUMP_LEVELCHUNK=<目录>）
	//
	// 用途：确认租赁服到底把块实体（命令方块/容器/告示牌）放在哪条包里、
	// 载荷是怎么拼的。只排障时开，正常导出不写文件。
	// 开了 NC_GRAB_RAW 时顺手把 LevelChunk 也存一份（放 <raw>/levelchunk/）
	dumpLCDir := os.Getenv("NC_DUMP_LEVELCHUNK")
	if dumpLCDir == "" {
		if rd := RawDumpDir(); rd != "" {
			dumpLCDir = filepath.Join(rd, "levelchunk")
		}
	}
	if dir := dumpLCDir; dir != "" && c.grab != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			c.Logf("[抓取] 建 LevelChunk dump 目录失败: %v", err)
		} else {
			dumped := 0
			c.grab.mu.Lock()
			c.grab.lcSink = func(lc *packet.LevelChunk) {
				if dumped >= 512 {
					return
				}
				dumped++
				name := filepath.Join(dir, fmt.Sprintf("lc_%d_%d_%d_%d.bin",
					lc.Position.X(), lc.Position.Z(), lc.Dimension, len(lc.RawPayload)))
				_ = os.WriteFile(name, lc.RawPayload, 0o644)
				c.Logf("[抓取] LevelChunk (%d,%d) dim=%d subChunkCount=%d cache=%v blobs=%d payload=%d",
					lc.Position.X(), lc.Position.Z(), lc.Dimension, lc.SubChunkCount,
					lc.CacheEnabled, len(lc.BlobHashes), len(lc.RawPayload))
			}
			c.grab.mu.Unlock()
			defer func() {
				c.grab.mu.Lock()
				c.grab.lcSink = nil
				c.grab.mu.Unlock()
			}()
		}
	}

	cxMin, cxMax := floorDiv(minX, worldgrab.Axis), floorDiv(maxX, worldgrab.Axis)
	czMin, czMax := floorDiv(minZ, worldgrab.Axis), floorDiv(maxZ, worldgrab.Axis)
	chunks := 0
	requested := make(map[[2]int32]struct{})
	for cx := cxMin; cx <= cxMax; cx++ {
		for cz := czMin; cz <= czMax; cz++ {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			req := &packet.SubChunkRequest{
				Dimension: dim,
				Position:  protocol.SubChunkPos{int32(cx), 0, int32(cz)},
			}
			// -64..320 共 24 个子区块（y = -4..19）
			for sy := int32(-4); sy < 20; sy++ {
				req.Offsets = append(req.Offsets, protocol.SubChunkOffset{0, int8(sy), 0})
			}
			if err := c.WritePacket(req); err != nil {
				return nil, nil, fmt.Errorf("发送子区块请求失败: %w", err)
			}
			chunks++
			requested[[2]int32{int32(cx), int32(cz)}] = struct{}{}
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(grabPace):
			}
		}
	}

	ing := newGrabIngest()
	decodeFailed := 0
	var firstDecodeErr error
	unresolved := 0
	unresolvedHashes := map[uint32]bool{}
	payloads := 0
	gotAny := false
	var firstActorErr error
	tailEntities := 0

	// 排障：把原始子区块载荷落盘（NC_DUMP_SUBCHUNK=<目录>）
	dumpDir := os.Getenv("NC_DUMP_SUBCHUNK")
	dumpN := 0
	const dumpMax = 64
	if dumpDir != "" {
		if err := os.MkdirAll(dumpDir, 0o755); err != nil {
			c.Logf("[抓取] 建 dump 目录失败: %v", err)
			dumpDir = ""
		}
	}
	dumpOne := func(key subChunkKey, payload []byte) {
		if dumpDir == "" || dumpN >= dumpMax {
			return
		}
		// 只存带方块实体尾巴的载荷：这正是要分析的对象，别的存了也是噪音
		sub, tail, ok := mcworld.SplitNEMCSubChunk(payload)
		if !ok || len(tail) == 0 || len(sub) == 0 {
			return
		}
		dumpN++
		name := filepath.Join(dumpDir, fmt.Sprintf("tail_%d_%d_%d.bin", key.cx, key.cy, key.cz))
		if err := os.WriteFile(name, payload, 0o644); err != nil {
			c.Logf("[抓取] dump 子区块失败: %v", err)
			return
		}
		c.Logf("[抓取] dump 尾巴载荷 %s（%d 字节，尾巴 %d 字节）", name, len(payload), len(tail))
	}

	report := func() {
		if onProgress == nil {
			return
		}
		// 只数「我们自己请求过」的区块：服务端会顺手推别的区块，
		// 全算进去会出现 259/16 这种超过 100% 的进度。
		done := 0
		for k := range ing.answered {
			if _, ok := requested[k]; ok {
				done++
			}
		}
		if done > chunks {
			done = chunks
		}
		onProgress(done, chunks)
	}
	if onProgress != nil {
		onProgress(0, chunks)
	}

	idle := time.NewTimer(grabIdle)
	defer idle.Stop()
	deadline := time.NewTimer(grabMaxWait)
	defer deadline.Stop()
	resetIdle := func() {
		if !idle.Stop() {
			select {
			case <-idle.C:
			default:
			}
		}
		idle.Reset(grabIdle)
	}

collect:
	for {
		select {
		case <-ctx.Done():
			break collect
		case <-deadline.C:
			break collect
		case <-idle.C:
			if gotAny {
				break collect
			}
			// 还没收到任何东西：继续等，直到总超时
		case ev := <-events:
			switch {
			case ev.err != nil:
				if !gotAny {
					return nil, nil, fmt.Errorf("抓取过程中连接断开: %w", ev.err)
				}
				break collect
			case ev.sc != nil:
				gotAny = true
				if os.Getenv("NC_LOG_SUBCHUNK") != "" {
					c.Logf("[抓取] SubChunk dim=%d pos=%v cache=%v entries=%d",
						ev.sc.Dimension, ev.sc.Position, ev.sc.CacheEnabled, len(ev.sc.SubChunkEntries))
				}
				if dumpDir != "" && ev.sc.Dimension == dim {
					for _, e := range ev.sc.SubChunkEntries {
						if len(e.RawPayload) == 0 {
							continue
						}
						dumpOne(subChunkKey{
							ev.sc.Position.X() + int32(e.Offset[0]),
							ev.sc.Position.Y() + int32(e.Offset[1]),
							ev.sc.Position.Z() + int32(e.Offset[2]),
						}, e.RawPayload)
					}
				}
				ing.add(ev.sc, dim)
				resetIdle()
				report()
			case ev.reg != nil:
				c.grab.addItems(ev.reg.Items)
			case ev.actor != nil:
				// 方块实体（命令方块/容器/告示牌...）：服务端在区块首次下发时推过来，
				// 带完整 NBT。位置要按「x 有符号 varint / y 无符号 varint / z 有符号」
				// 还原（见 actorPos）。
				actorsSeen++
				ax, ay, az := actorPos(ev.actor.Position)
				if int(ax) < minX || int(ax) > maxX || int(ay) < minY || int(ay) > maxY ||
					int(az) < minZ || int(az) > maxZ {
					continue
				}
				nb, err := actorToBlockEntity(ax, ay, az, ev.actor.NBTData)
				if err != nil {
					if firstActorErr == nil {
						firstActorErr = fmt.Errorf("(%d,%d,%d): %w", ax, ay, az, err)
					}
					continue
				}
				actors = append(actors, nb)
				actorsKept++
			}
		}
	}
	resetIdle()

	if len(ing.answered) == 0 {
		if ing.notFound > 0 {
			return nil, nil, fmt.Errorf("服务端返回 ChunkNotFound（%d 个子区块）：该区域没有加载，换个位置或等世界加载后再试", ing.notFound)
		}
		return nil, nil, fmt.Errorf("服务端没有返回任何子区块（期间收到 %d 个 LevelChunk；可能不支持子区块请求，或该区域尚未加载）",
			c.levelChunksSeen())
	}

	// (3) 解码 + 裁剪
	out := make([]mcworld.Block, 0, 4096)
	for key, e := range ing.data {
		if len(e.payload) == 0 {
			continue
		}
		payloads++
		// 子区块载荷后面可能跟着方块实体记录（尾巴）：不切掉的话网易 v9 解码器
		// 会报「解完还剩 N 字节没消费」，整块方块就丢了。
		sub, _, _ := mcworld.SplitNEMCSubChunk(e.payload)
		grid, st, err := worldgrab.DecodeSubChunkGrid(sub, pal)
		if err != nil {
			decodeFailed++
			if firstDecodeErr == nil {
				firstDecodeErr = fmt.Errorf("子区块 (%d,%d,%d): %w", key.cx, key.cy, key.cz, err)
			}
			continue
		}
		unresolved += st.Unresolved
		for h := range st.UnresolvedHashes {
			unresolvedHashes[h] = true
		}
		for i, ref := range grid {
			if ref.Air || ref.Name == "" {
				continue
			}
			x := int(key.cx)*worldgrab.Axis + (i >> 8)
			y := int(key.cy)*worldgrab.Axis + (i & 15)
			z := int(key.cz)*worldgrab.Axis + ((i >> 4) & 15)
			if x < minX || x > maxX || y < minY || y > maxY || z < minZ || z > maxZ {
				continue
			}
			out = append(out, mcworld.Block{X: x, Y: y, Z: z, Name: ref.Name, States: ref.States})
		}
	}

	if wantNBT {
		// (4) 子区块尾巴里的方块实体：位置最可靠（实测 (6001,1,6001) 这种精确值），
		//    内容则用 BlockActorData 的（服务端只推命令方块/告示牌/讲台/结构方块/唱机）。
		//    两者按 (x,z) 对齐：尾巴给坐标，BlockActorData 给 NBT。
		// 键必须带 Y：同一根柱子（同一个 x,z）里往往有多个容器，
		// 只用 (x,z) 做键会让它们互相覆盖，表现为「某些容器丢物品」。
		tailEnts := make(map[[3]int]mcworld.EntityRef, len(ing.data))
		byCol := make(map[[2]int][]mcworld.EntityRef, len(ing.data))
		for _, e := range ing.data {
			if len(e.payload) == 0 {
				continue
			}
			_, tail, ok := mcworld.SplitNEMCSubChunk(e.payload)
			if !ok || len(tail) == 0 {
				continue
			}
			ents, _ := mcworld.DecodeSubChunkEntities(tail)
			for _, ent := range ents {
				if ent.X < minX || ent.X > maxX || ent.Z < minZ || ent.Z > maxZ {
					continue
				}
				if os.Getenv("NC_LOG_TAIL_IDS") != "" {
					c.Logf("[尾巴实体] (%d,%d,%d) id=%s taglen=%d", ent.X, ent.Y, ent.Z, ent.ID, len(fmt.Sprint(ent.Fields["__tag"])))
				}
				tailEnts[[3]int{ent.X, ent.Y, ent.Z}] = ent
				byCol[[2]int{ent.X, ent.Z}] = append(byCol[[2]int{ent.X, ent.Z}], ent)
			}
		}

		// BlockActorData 的 y 有两种写法，尾巴里同 (x,z) 的坐标就是真值
		seen := make(map[[3]int]bool, len(actors)+len(tailEnts))
		fixed := make([]mcworld.BlockEntity, 0, len(actors))
		for _, a := range actors {
			oldY := a.Y
			if cands := byCol[[2]int{a.X, a.Z}]; len(cands) > 0 {
				// 同一柱子可能有多个实体：取 Y 最接近的那个
				best := cands[0]
				bestD := absInt(best.Y - oldY)
				for _, c := range cands[1:] {
					if d := absInt(c.Y - oldY); d < bestD {
						best, bestD = c, d
					}
				}
				a.Y = best.Y
			} else {
				a.Y = int(invertActorY(int32(a.Y)))
			}
			if a.Y != oldY {
				// raw 里的 y 也要跟着改，否则写回 .mcworld 的还是旧位置
				a.Raw = rewriteEntityNBT(a.Raw, a.X, a.Y, a.Z)
			}
			if a.Y < minY || a.Y > maxY {
				continue
			}
			k := [3]int{a.X, a.Y, a.Z}
			if seen[k] {
				continue
			}
			seen[k] = true
			fixed = append(fixed, a)
		}
		actors = fixed

		// 尾巴里有、BlockActorData 里没有的（容器/旗帜/比较器）补一份 id + 坐标（+ 容器物品）
		for _, ent := range tailEnts {
			if ent.Y < minY || ent.Y > maxY {
				continue
			}
			k := [3]int{ent.X, ent.Y, ent.Z}
			raw, ok := tailEntityNBT(ent)
			if !ok {
				continue
			}
			if seen[k] {
				// BlockActorData 里已经有这个方块实体了，但它**不带容器物品**
				// （服务端推的箱子 NBT 只有 id/x/y/z/IsOpened...）。
				// 尾巴里的那份才带 Items -- 用物品更多的那份覆盖。
				if replaced := mergeTailIntoActor(actors, k, raw); replaced {
					tailEntities++
				}
				continue
			}
			seen[k] = true
			actors = append(actors, mcworld.BlockEntity{X: ent.X, Y: ent.Y, Z: ent.Z, Raw: raw})
			tailEntities++
		}
		c.Logf("[抓取] 子区块尾巴补齐方块实体 %d 条（合计 %d）", tailEntities, len(actors))
		// 兜底：实体在、方块却被解成空气的格子，用实体 id 把方块补回来。
		// 实测有 4 个熔炉是这样：服务端有 furnace 方块和实体，
		// 但那个方块状态哈希不在内置 NEMC 表里（33498e41），解码成了空气。
		if os.Getenv("NC_NO_ACTOR_FILL") == "" {
			have := make(map[[3]int]bool, len(out))
			for _, b := range out {
				have[[3]int{b.X, b.Y, b.Z}] = true
			}
			filled := 0
			for _, e := range tailEnts {
				if e.Y < minY || e.Y > maxY {
					continue
				}
				k := [3]int{e.X, e.Y, e.Z}
				if have[k] {
					continue
				}
				if name := blockNameOfEntityID(e.ID); name != "" {
					out = append(out, mcworld.Block{X: e.X, Y: e.Y, Z: e.Z, Name: name})
					have[k] = true
					filled++
				}
			}
			if filled > 0 {
				c.Logf("[抓取] 按方块实体补回 %d 个解码失败的方块", filled)
			}
		}

	}

	if os.Getenv("NC_LOG_UNRESOLVED") != "" && unresolved > 0 {
		hs := make([]string, 0, len(unresolvedHashes))
		for h := range unresolvedHashes {
			hs = append(hs, fmt.Sprintf("%08x", h))
		}
		sort.Strings(hs)
		c.Logf("[抓取] 未解析的方块状态哈希 %d 个: %v", len(hs), hs)
	}

	if len(out) == 0 {
		switch {
		case payloads > 0 && decodeFailed == payloads:
			return nil, nil, fmt.Errorf("子区块数据解不开（%d 个全部失败）: %w", payloads, firstDecodeErr)
		case unresolved > 0 && os.Getenv("NC_EXPORT_STRICT") != "":
			return nil, nil, fmt.Errorf("方块哈希在内置 NEMC 方块表里查不到（%d 格未解析，表 %d 项）：多半是这版新增的方块状态，或载荷格式不认识",
				unresolved, worldgrab.NEMCBlockCount)
		case payloads == 0:
			return nil, nil, errors.New("服务端返回的子区块全是空的（SuccessAllAir），区域里没有方块")
		case unresolved > 0:
			c.Logf("[抓取] 区域里 %d 格全是未解析的方块状态（容错模式：照常输出，缺失部分用空气代替）", unresolved)
		default:
			return nil, nil, fmt.Errorf("区域为空：解出 0 个方块（子区块 %d 个，范围 %d,%d,%d ~ %d,%d,%d）",
				payloads, minX, minY, minZ, maxX, maxY, maxZ)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		if out[i].Z != out[j].Z {
			return out[i].Z < out[j].Z
		}
		return out[i].X < out[j].X
	})
	if firstActorErr != nil {
		c.Logf("[抓取] 方块实体转 NBT 失败一例: %v", firstActorErr)
	}
	if wantNBT {
		c.Logf("[抓取] 方块实体：收到 %d 条 BlockActorData，落在区域内 %d 条", actorsSeen, actorsKept)
	}
	sort.Slice(actors, func(i, j int) bool {
		if actors[i].Y != actors[j].Y {
			return actors[i].Y < actors[j].Y
		}
		if actors[i].Z != actors[j].Z {
			return actors[i].Z < actors[j].Z
		}
		return actors[i].X < actors[j].X
	})
	return out, actors, nil
}

// actorPos 取 BlockActorData 的原始坐标（y 先原样给出，后面用子区块尾巴校准）
func actorPos(p protocol.BlockPos) (x, y, z int32) {
	return p.X(), p.Y(), p.Z()
}

// invertActorY 把 gophertunnel 解出来的 y 反推成服务端写的无符号值
//
// 服务端同一份协议里有两种写法：有的推包 y 是有符号 varint（解出来就对），
// 有的写成了无符号（y=1 解成 -1、y=-20 解成 2147483638）。有子区块尾巴时用尾巴的
// 坐标校准；没有尾巴只能按无符号反推（实测命令方块/告示牌都是这种）。
func invertActorY(v int32) int32 {
	var u uint32
	if v >= 0 {
		u = uint32(v) << 1
	} else {
		u = (uint32(-(v + 1)) << 1) | 1
	}
	return int32(u)
}

// actorToBlockEntity 把一条 BlockActorData 变成可以直接写进 .mcworld 的块实体
func actorToBlockEntity(x, y, z int32, m map[string]any) (mcworld.BlockEntity, error) {
	enc := nbtEncodable(m).(map[string]any)
	// 坐标以包里的位置为准（NBT 里的 x/y/z 有时是相对值或旧的）
	enc["x"] = x
	enc["y"] = y
	enc["z"] = z
	raw, err := nbt.MarshalEncoding(enc, nbt.LittleEndian)
	if err != nil {
		return mcworld.BlockEntity{}, fmt.Errorf("编 NBT 失败: %w", err)
	}
	return mcworld.BlockEntity{X: int(x), Y: int(y), Z: int(z), Raw: raw}, nil
}

// nbtEncodable 把解码出来的 NBT 归一化成编码器认识的类型
//
// 解码给 int8（TAG_Byte），编码只认 uint8；列表元素也可能是 map[string]any / []any。
func nbtEncodable(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = nbtEncodable(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = nbtEncodable(val)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = nbtEncodable(val)
		}
		return out
	case int8:
		return uint8(t)
	}
	return v
}

// levelChunksSeen 抓取期间收到的 LevelChunk 数（nil 安全）
func (c *Conn) levelChunksSeen() int64 {
	if c == nil || c.grab == nil {
		return 0
	}
	return c.grab.lcSeen.Load()
}

// dumpPacketSeen 已经 dump 过的包 ID（每个 ID 只存一份）
var dumpPacketSeen sync.Map

// dumpPacketOnce 调试用：按包 ID 各存一份原始载荷（NC_DUMP_PACKETS=<目录>）
//
// 只在排障时打开。用途：确认服务端到底发了哪些注册表包、StartGame 里有没有方块表。
func dumpPacketOnce(dir string, id uint32, payload []byte) {
	if dir == "" {
		return
	}
	if _, loaded := dumpPacketSeen.LoadOrStore(id, struct{}{}); loaded {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	name := filepath.Join(dir, fmt.Sprintf("pkt_%03d_%d.bin", id, len(payload)))
	_ = os.WriteFile(name, append([]byte(nil), payload...), 0o644)
}

func sortInts(a, b int) (int, int) {
	if a > b {
		return b, a
	}
	return a, b
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// mergeTailIntoActor 用「尾巴里带物品的那份 NBT」覆盖已存在的方块实体。
//
// 为什么需要：服务端主动推的容器 BlockActorData 只有 id/x/y/z 这些字段，
// Items 在里面是空的；容器物品只存在于子区块尾巴的 __tag 里。
// 原逻辑「已见过就跳过」会把物品整段丢掉（实测 8850 件只剩 258 件）。
func mergeTailIntoActor(actors []mcworld.BlockEntity, k [3]int, raw []byte) bool {
	for i := range actors {
		a := &actors[i]
		if a.X != k[0] || a.Y != k[1] || a.Z != k[2] {
			continue
		}
		oldItems := countNBTItems(a.Raw)
		newItems := countNBTItems(raw)
		if newItems > oldItems {
			a.Raw = raw
			return true
		}
		return false
	}
	return false
}

// countNBTItems 数一段方块实体 NBT 里 Items 列表的长度
func countNBTItems(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	var m map[string]any
	if err := nbt.UnmarshalEncoding(raw, &m, nbt.LittleEndian); err != nil {
		return 0
	}
	if list, ok := m["Items"].([]any); ok {
		return len(list)
	}
	return 0
}

// blockNameOfEntityID 方块实体 id -> 方块名（只覆盖解码失败时常见的几种）
func blockNameOfEntityID(id string) string {
	switch id {
	case "Furnace":
		return "minecraft:furnace"
	case "Chest":
		return "minecraft:chest"
	case "Barrel":
		return "minecraft:barrel"
	case "Hopper":
		return "minecraft:hopper"
	case "Dispenser":
		return "minecraft:dispenser"
	case "Dropper":
		return "minecraft:dropper"
	case "BrewingStand":
		return "minecraft:brewing_stand"
	case "ShulkerBox":
		return "minecraft:shulker_box"
	case "Smoker":
		return "minecraft:smoker"
	case "BlastFurnace":
		return "minecraft:blast_furnace"
	case "Sign", "HangingSign":
		return "minecraft:oak_sign"
	}
	return ""
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
