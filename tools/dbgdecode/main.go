package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func main() {
	d, _ := os.ReadFile("/tmp/rec.bin")
	off := 0
	for off+8 <= len(d) {
		id := binary.LittleEndian.Uint32(d[off:])
		n := int(binary.LittleEndian.Uint32(d[off+4:]))
		off += 8
		body := d[off : off+n]
		off += n
		switch id {
		case 70:
			pk := &packet.ChunkRadiusUpdated{}
			pk.Marshal(protocol.NewReader(bytes.NewReader(body), 0, false))
			fmt.Printf("ChunkRadiusUpdated radius=%d\n", pk.ChunkRadius)
		case 121:
			pk := &packet.NetworkChunkPublisherUpdate{}
			pk.Marshal(protocol.NewReader(bytes.NewReader(body), 0, false))
			fmt.Printf("Publisher pos=%v radius=%d saved=%d\n", pk.Position, pk.Radius, len(pk.SavedChunks))
		}
	}
}
