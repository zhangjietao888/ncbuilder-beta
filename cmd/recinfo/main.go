package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"sort"

	"bytes"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func main() {
	path := "/tmp/rec.bin"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	d, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("read:", err)
		return
	}
	srv := packet.NewServerPool()
	name := func(pool packet.Pool, id uint32) string {
		if f, ok := pool[id]; ok {
			return fmt.Sprintf("%T", f())
		}
		return "?"
	}
	type stat struct{ count, tot, min, max int }
	stats := map[uint32]*stat{}
	off := 0
	for off+8 <= len(d) {
		id := binary.LittleEndian.Uint32(d[off:])
		n := int(binary.LittleEndian.Uint32(d[off+4:]))
		off += 8
		if off+n > len(d) {
			break
		}
		s := stats[id]
		if s == nil {
			s = &stat{min: n, max: n}
			stats[id] = s
		}
		s.count++
		s.tot += n
		if n < s.min {
			s.min = n
		}
		if n > s.max {
			s.max = n
		}
		off += n
	}
	ids := make([]int, 0, len(stats))
	for id := range stats {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	fmt.Printf("total packets with headers? parsed ok, %d distinct ids\n", len(ids))
	// SubChunk 详情
	off = 0
	shown := 0
	for off+8 <= len(d) && shown < 3 {
		id := binary.LittleEndian.Uint32(d[off:])
		n := int(binary.LittleEndian.Uint32(d[off+4:]))
		off += 8
		body := d[off : off+n]
		off += n
		if id != 174 {
			continue
		}
		pk := &packet.SubChunk{}
		rd := protocol.NewReader(bytes.NewReader(body), 0, false)
		pk.Marshal(rd)
		fmt.Printf("SubChunk cache=%v dim=%d center=%v entries=%d\n", pk.CacheEnabled, pk.Dimension, pk.Position, len(pk.SubChunkEntries))
		for i, e := range pk.SubChunkEntries {
			if i >= 3 {
				break
			}
			fmt.Printf("   entry off=%v result=%d raw=%d hmt=%d rhmt=%d\n", e.Offset, e.Result, len(e.RawPayload), e.HeightMapType, e.RenderHeightMapType)
		}
		shown++
	}
	for _, idi := range ids {
		id := uint32(idi)
		s := stats[id]
		fmt.Printf("id=%-3d (0x%02x) %-42s count=%-5d avg=%-6d min=%-5d max=%-6d\n",
			id, id, name(srv, id), s.count, s.tot/s.count, s.min, s.max)
	}
}
