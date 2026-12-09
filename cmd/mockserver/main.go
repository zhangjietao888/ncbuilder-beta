package main

// 本地 mock RakNet 服务端：只用来看官方客户端会不会与我们(明文)完成握手/Login。
// 用 nc 仓库里打了补丁的 gophertunnel / go-raknet（不是 PhoenixBuilder）。

import (
	"log"
	"log/slog"
	"net"
	"os"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func main() {
	addr := "0.0.0.0:19132"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	cfg := minecraft.ListenConfig{
		ErrorLog:               slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})),
		AuthenticationDisabled: true,
		Compression:            packet.NeteaseCompression,
		PacketFunc: func(h packet.Header, payload []byte, src, dst net.Addr) {
			log.Printf("PKT id=0x%02x len=%d src=%s dst=%s", h.PacketID, len(payload), src, dst)
			if f, err := os.OpenFile("/tmp/mockpkts.bin", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				f.Write([]byte{byte(h.PacketID >> 8), byte(h.PacketID), byte(len(payload) >> 24), byte(len(payload) >> 16), byte(len(payload) >> 8), byte(len(payload))})
				f.Write(payload)
				f.Close()
			}
			if h.PacketID == packet.IDServerToClientHandshake {
				_ = os.WriteFile("/tmp/handshake.bin", payload, 0o644)
			}
			if h.PacketID == packet.IDLogin {
				log.Printf("LOGIN payload head=%x", payload[:min(64, len(payload))])
				_ = os.WriteFile("/tmp/login.bin", payload, 0o644)
			}
		},
	}
	l, err := cfg.Listen("raknet", addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	log.Printf("mock listening on %s", addr)
	for {
		raw, err := l.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		conn, _ := raw.(*minecraft.Conn)
		log.Printf("ACCEPTED %s", raw.RemoteAddr())
		if conn == nil {
			raw.Close()
			continue
		}
		go func(c *minecraft.Conn) {
			for {
				pk, err := c.ReadPacket()
				if err != nil {
					log.Printf("read %s: %v", c.RemoteAddr(), err)
					_ = c.Close()
					return
				}
				log.Printf("READ %T", pk)
				time.Sleep(10 * time.Millisecond)
			}
		}(conn)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
