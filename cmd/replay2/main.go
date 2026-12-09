package main

// replay2：带「请求-响应」的快照回放服务端。
// - 启动时把非区块包一次推给客户端（StartGame/注册表等）
// - 客户端 RequestChunkRadius 时补发录制里的 LevelChunk 壳 + ChunkRadiusUpdated
// - 客户端 SubChunkRequest 时，用录制里同坐标的子区块数据组装 SubChunk 回包

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"nc/internal/netease"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type recPkt struct {
	id   uint32
	body []byte
}

type key3 struct{ x, y, z int32 }

var (
	tplShell   *packet.LevelChunk
	tplCenterY int32
	tplSpawn   protocol.BlockPos
	tplCol     = map[int32]protocol.SubChunkEntry{}
	sentChunks = map[key3]bool{}
	mu         sync.Mutex
	subByKey   = map[key3]protocol.SubChunkEntry{}
	centerSet  = map[key3]bool{}
)

func loadRec(path string) ([]recPkt, error) {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []recPkt
	off := 0
	for off+8 <= len(d) {
		id := binary.LittleEndian.Uint32(d[off:])
		n := binary.LittleEndian.Uint32(d[off+4:])
		off += 8
		if int(n) > len(d)-off {
			break
		}
		out = append(out, recPkt{id, append([]byte(nil), d[off:off+int(n)]...)})
		off += int(n)
	}
	return out, nil
}

func skipLogin(id uint32) bool {
	switch id {
	case 0x03, 0x06, 0x07, 0x8f:
		return true
	}
	return false
}

func headerBytes(id uint32) []byte {
	var buf bytes.Buffer
	hdr := packet.Header{PacketID: id}
	_ = hdr.Write(&buf)
	return buf.Bytes()
}

func marshalPacket(pk packet.Packet) []byte {
	var buf bytes.Buffer
	buf.Write(headerBytes(pk.ID()))
	w := protocol.NewWriter(&buf, 0)
	pk.Marshal(w)
	return buf.Bytes()
}

func indexSubChunks(pkts []recPkt) {
	firstSub := true
	for _, p := range pkts {
		if p.id == 11 { // StartGame：记录出生点
			sg := &packet.StartGame{}
			sg.Marshal(protocol.NewReader(bytes.NewReader(p.body), 0, false))
			tplSpawn = protocol.BlockPos{int32(sg.PlayerPosition[0]), int32(sg.PlayerPosition[1]), int32(sg.PlayerPosition[2])}
		}
		if p.id == 0x3a && tplShell == nil {
			lc := &packet.LevelChunk{}
			lc.Marshal(protocol.NewReader(bytes.NewReader(p.body), 0, false))
			tplShell = lc
		}
		if p.id != 174 {
			continue
		}
		pk := &packet.SubChunk{}
		pk.Marshal(protocol.NewReader(bytes.NewReader(p.body), 0, false))
		center := key3{pk.Position.X(), pk.Position.Y(), pk.Position.Z()}
		mu.Lock()
		if firstSub {
			firstSub = false
			tplCenterY = center.y
			for _, e := range pk.SubChunkEntries {
				tplCol[center.y+int32(e.Offset[1])] = e
			}
			log.Printf("template chunk at %v with %d subchunk layers", center, len(tplCol))
		}
		centerSet[center] = true
		for _, e := range pk.SubChunkEntries {
			abs := key3{center.x + int32(e.Offset[0]), center.y + int32(e.Offset[1]), center.z + int32(e.Offset[2])}
			subByKey[abs] = e
		}
		mu.Unlock()
	}
}

func main() {
	recPath := "/tmp/rec.bin"
	if len(os.Args) > 1 {
		recPath = os.Args[1]
	}
	pkts, err := loadRec(recPath)
	if err != nil {
		log.Fatal(err)
	}
	indexSubChunks(pkts)
	log.Printf("loaded %d packets, %d subchunk cells", len(pkts), len(subByKey))

	c2s, _ := os.OpenFile("/tmp/replay2_c2s.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	defer c2s.Close()

	cfg := minecraft.ListenConfig{
		AuthenticationDisabled: true,
		Compression:            packet.NeteaseCompression,
		ErrorLog:               slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	l, err := cfg.Listen("raknet", "0.0.0.0:19132")
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	log.Printf("replay2 listening 0.0.0.0:19132")
	for {
		raw, err := l.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		cc, _ := raw.(*minecraft.Conn)
		if cc == nil {
			raw.Close()
			continue
		}
		go handle(cc, pkts, c2s)
	}
}

func readVarint(b []byte) (uint32, int) {
	var v uint32
	var shift uint
	for i := 0; i < len(b) && i < 5; i++ {
		v |= uint32(b[i]&0x7f) << shift
		if b[i]&0x80 == 0 {
			return v, i + 1
		}
		shift += 7
	}
	return 0, 1
}

var rpcReplies []recPkt

func handle(cc *minecraft.Conn, pkts []recPkt, c2s *os.File) {
	if rpcReplies == nil {
		for _, p := range pkts {
			if p.id == 0xc8 || p.id == 0xcb {
				rpcReplies = append(rpcReplies, p)
			}
		}
		log.Printf("loaded %d recorded PyRpc replies", len(rpcReplies))
	}
	var spawnPkts []recPkt
	sentSpawn := false
	log.Printf("ACCEPTED %s", cc.RemoteAddr())
	// 1) 先推所有非区块包（保留录制顺序）
	nChunk := 0
	for _, p := range pkts {
		if skipLogin(p.id) {
			continue
		}
		if p.id == 0x3a || p.id == 174 || p.id == 0x79 || p.id == 0x46 {
			nChunk++
			continue
		}
		if p.id == 2 && len(p.body) >= 4 && binary.BigEndian.Uint32(p.body) == 3 {
			// PlayerSpawn 要等区块发完再发，否则客户端会卡在生成世界
			spawnPkts = append(spawnPkts, p)
			continue
		}
		if _, err := cc.Write(append(headerBytes(p.id), p.body...)); err != nil {
			log.Printf("write %d: %v", p.id, err)
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	log.Printf("initial replay done (skipped %d chunk packets)", nChunk)

	// 2) 响应客户端请求（只按原始包 ID 解码我们关心的两类，避免库解码其他包时 panic）
	buf := make([]byte, 1<<20)
	for {
		n, err := cc.Read(buf)
		if err != nil {
			log.Printf("c2s end: %v", err)
			if os.Getenv("NC_ONESHOT") != "" {
				os.Exit(0)
			}
			return
		}
		b := buf[:n]
		id, hlen := readVarint(b)
		fmt.Fprintf(c2s, "id=%d len=%d\n", id, n)
		if dump, derr := os.OpenFile("/tmp/replay2_c2s.bin", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); derr == nil {
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], uint32(n))
			dump.Write(hdr[:])
			dump.Write(b)
			dump.Close()
		}
		switch id {
		case packet.IDRequestChunkRadius:
			pk := &packet.RequestChunkRadius{}
			pk.Marshal(protocol.NewReader(bytes.NewReader(b[hlen:]), 0, false))
			log.Printf("RequestChunkRadius radius=%d", pk.ChunkRadius)
			// 先按客户端请求的半径回 ChunkRadiusUpdated，再发区块
			cru := &packet.ChunkRadiusUpdated{ChunkRadius: pk.ChunkRadius}
			if _, err := cc.Write(marshalPacket(cru)); err != nil {
				log.Printf("chunk radius write: %v", err)
			}
			sendLevelChunks(cc, pkts)
			// 发布中心覆盖客户端请求半径
			pub := &packet.NetworkChunkPublisherUpdate{Position: tplSpawn, Radius: uint32(pk.ChunkRadius) * 16}
			if _, err := cc.Write(marshalPacket(pub)); err != nil {
				log.Printf("publisher write: %v", err)
			}
			if !sentSpawn {
				sentSpawn = true
				for _, p := range spawnPkts {
					if _, err := cc.Write(append(headerBytes(p.id), p.body...)); err != nil {
						log.Printf("spawn write: %v", err)
					}
				}
				log.Printf("sent %d spawn packets after chunks", len(spawnPkts))
			}
		case 113: // SetLocalPlayerAsInitialised：再补一次 PlayerSpawn，确保客户端进入可操作状态
			for _, p := range spawnPkts {
				if _, err := cc.Write(append(headerBytes(p.id), p.body...)); err != nil {
					log.Printf("spawn write: %v", err)
				}
			}
			// 再补一次区块发布中心，避免客户端认为区块未发布
			if tplShell != nil {
				pub := &packet.NetworkChunkPublisherUpdate{Position: protocol.BlockPos{0, 100, 0}, Radius: 512}
				_ = pub
			}
			log.Printf("re-sent %d spawn packets after SetLocalPlayerAsInitialised", len(spawnPkts))
		case 200:
			handlePyRpc(cc, b[hlen:])
		case 203, 236, 312, 321:
			if len(rpcReplies) > 0 {
				for _, rp := range rpcReplies {
					_, _ = cc.Write(append(headerBytes(rp.id), rp.body...))
				}
			}
		case packet.IDSubChunkRequest:
			pk := &packet.SubChunkRequest{}
			pk.Marshal(protocol.NewReader(bytes.NewReader(b[hlen:]), 0, false))
			resp := buildSubChunkResponse(pk)
			if resp != nil {
				if _, err := cc.Write(marshalPacket(resp)); err != nil {
					log.Printf("subchunk write: %v", err)
				}
			}
			sendChunkAround(cc, pk)
		}
	}
}

func sendLevelChunks(cc *minecraft.Conn, pkts []recPkt) {
	n := 0
	for _, p := range pkts {
		if p.id != 0x3a {
			continue
		}
		if _, err := cc.Write(append(headerBytes(p.id), p.body...)); err != nil {
			log.Printf("chunk replay %d: %v", p.id, err)
			return
		}
		n++
		time.Sleep(time.Millisecond)
	}
	log.Printf("sent %d chunk/publisher packets", n)
}

func buildSubChunkResponse(req *packet.SubChunkRequest) *packet.SubChunk {
	resp := &packet.SubChunk{Dimension: req.Dimension, Position: req.Position}
	center := key3{req.Position.X(), req.Position.Y(), req.Position.Z()}
	mu.Lock()
	defer mu.Unlock()
	for _, off := range req.Offsets {
		abs := key3{center.x + int32(off[0]), center.y + int32(off[1]), center.z + int32(off[2])}
		e, ok := subByKey[abs]
		if !ok {
			// 录制范围外：用模板列的地形，按绝对 Y 复制
			y := center.y + int32(off[1])
			if te, tok := tplCol[y]; tok {
				e = te
				ok = true
			}
		}
		if !ok {
			continue
		}
		e.Offset = off
		resp.SubChunkEntries = append(resp.SubChunkEntries, e)
	}
	if len(resp.SubChunkEntries) == 0 {
		return nil
	}
	return resp
}

// 在请求中心附近补发 LevelChunk 壳 + 区块发布中心，让客户端能继续加载新区块。
func sendChunkAround(cc *minecraft.Conn, req *packet.SubChunkRequest) {
	if tplShell == nil {
		return
	}
	cx, cz := req.Position.X(), req.Position.Z()
	// 发布中心（块坐标）
	pub := &packet.NetworkChunkPublisherUpdate{
		Position: protocol.BlockPos{cx*16 + 8, 100, cz*16 + 8},
		Radius:   256,
	}
	if _, err := cc.Write(marshalPacket(pub)); err != nil {
		return
	}
	for dx := int32(-4); dx <= 4; dx++ {
		for dz := int32(-4); dz <= 4; dz++ {
			key := key3{cx + dx, 0, cz + dz}
			mu.Lock()
			if sentChunks[key] {
				mu.Unlock()
				continue
			}
			sentChunks[key] = true
			mu.Unlock()
			lc := *tplShell
			lc.Position = protocol.ChunkPos{key.x, key.z}
			lc.Dimension = req.Dimension
			if _, err := cc.Write(marshalPacket(&lc)); err != nil {
				return
			}
		}
	}
}

var pyLogN int

func pyLogCount() int { pyLogN++; return pyLogN }

func toStr(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	}
	return ""
}

// handlePyRpc 应答网易私有通道（id 200）的客户端事件。
func handlePyRpc(cc *minecraft.Conn, payload []byte) {
	f, err := netease.DecodeFrame(payload)
	if err != nil {
		return
	}
	arr, ok := f.Body.([]any)
	if !ok || len(arr) == 0 {
		return
	}
	name := ""
	switch n := arr[0].(type) {
	case string:
		name = n
	case []byte:
		name = string(n)
	}
	reply := func(v any) {
		log.Printf("[pyrpc] s2c reply for %q", name)
		out, err := netease.EncodePyRpcValue(v, netease.PyRpcOperationTypeSend)
		if err != nil {
			return
		}
		_, _ = cc.Write(append(headerBytes(200), out...))
	}
	perm := func() any {
		p := map[any]any{}
		for _, k := range []string{"teleport", "opencontainers", "mine", "build", "op", "attackmobs", "doorsandswitches", "attackplayers"} {
			p[k] = true
		}
		return []any{[]byte("ModEventS2C"), []any{[]byte("Minecraft"), []byte("aiPartnerCommand"), []byte("PermissionStateInit"), map[any]any{"permission": p}}, nil}
	}
	if pyLogCount() < 8 {
		log.Printf("[pyrpc] body=%v", f.Body)
	}
	switch name {
	case "C2SHeartBeat":
		a := append([]any(nil), arr...)
		a[0] = []byte("S2CHeartBeat")
		reply(a)
	case "arenaGamePlayerFinishLoad", "PlayerUiInit":
		reply(perm())
	case "ModEventC2S":
		// 解析 ["Minecraft", system, event, data]
		var path []any
		if len(arr) > 1 {
			path, _ = arr[1].([]any)
		}
		if len(path) >= 3 {
			system := toStr(path[1])
			evName := toStr(path[2])
			var data any = map[any]any{}
			if evName == "RequestPermissionState" {
				p := map[any]any{}
				for _, k := range []string{"teleport", "opencontainers", "mine", "build", "op", "attackmobs", "doorsandswitches", "attackplayers"} {
					p[k] = true
				}
				data = map[any]any{"permission": p}
			}
			reply([]any{[]byte("ModEventS2C"), []any{[]byte("Minecraft"), []byte(system), []byte(evName), data}, nil})
		} else {
			reply(perm())
		}
	}
}
