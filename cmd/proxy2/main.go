package main

// 双进程实时代理（绕开 gophertunnel 网易压缩流的进程级全局状态）：
//   listen 进程：接受官方客户端，把 C2S/S2C 原始包通过本机 TCP 管道转发
//   dial   进程：作为客户端连真实服务器，把 S2C 包回传
// 管道帧格式：uint32 长度 + 原始包字节。

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"flag"
	"io"
	"log"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/auth"
	"nc/internal/dial"
)

type chainFile struct {
	Chain       string `json:"chain"`
	Address     string `json:"address"`
	UID         int64  `json:"uid"`
	DisplayName string `json:"display_name"`
	Identity    struct {
		DisplayName string `json:"DisplayName"`
		Identity    string `json:"Identity"`
		XUID        string `json:"XUID"`
		TitleID     string `json:"TitleID"`
	} `json:"identity"`
	KeyPEM string `json:"key_pem"`
}

func loadChain(path string) (chainFile, *ecdsa.PrivateKey, *auth.IdentityData) {
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	var cf chainFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		log.Fatal(err)
	}
	blk, _ := pem.Decode([]byte(cf.KeyPEM))
	if blk == nil {
		log.Fatal("bad key pem")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		log.Fatal(err)
	}
	key := k.(*ecdsa.PrivateKey)
	id := &auth.IdentityData{DisplayName: cf.Identity.DisplayName, Identity: cf.Identity.Identity, XUID: cf.Identity.XUID, TitleID: cf.Identity.TitleID}
	return cf, key, id
}

func writeFrame(w io.Writer, b []byte) error {
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(b)))
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err := w.Write(b)
	return err
}

func readFrame(r io.Reader) ([]byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(h[:])
	if n > 4<<20 {
		return nil, io.ErrUnexpectedEOF
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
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

func headerBytes(id uint32) []byte {
	var buf []byte
	for {
		b := byte(id & 0x7f)
		id >>= 7
		if id != 0 {
			b |= 0x80
		}
		buf = append(buf, b)
		if id == 0 {
			break
		}
	}
	return buf
}

func oneShotExit() {
	if os.Getenv("NC_ONESHOT") != "" {
		os.Exit(0)
	}
}

func main() {
	mode := flag.String("mode", "listen", "listen|dial")
	pipeAddr := flag.String("pipe", "127.0.0.1:19140", "pipe address")
	chainPath := flag.String("chain", "/tmp/chain.json", "chain file")
	flag.Parse()

	if *mode == "dial" {
		runDial(*pipeAddr, *chainPath)
		return
	}
	runListen(*pipeAddr)
}

func runDial(pipeAddr, chainPath string) {
	cf, key, id := loadChain(chainPath)
	log.Printf("dial mode: chain %s uid %d, pipe %s", cf.Address, cf.UID, pipeAddr)
	ln, err := net.Listen("tcp", pipeAddr)
	if err != nil {
		log.Fatal(err)
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			continue
		}
		go func(c net.Conn) {
			defer c.Close()
			var wmu sync.Mutex
			dumpPath := "/tmp/proxy_c2s.bin"
			dump, _ := os.OpenFile(dumpPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			defer func() {
				if dump != nil {
					dump.Close()
				}
			}()
			tap := func(pid uint32, payload []byte) {
				full := append(headerBytes(pid), payload...)
				wmu.Lock()
				_ = writeFrame(c, full)
				wmu.Unlock()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60e9)
			defer cancel()
			up, err := dial.Dial(ctx, dial.Options{
				Address: cf.Address, Identity: id, ClientKey: key,
				ChainData: cf.Chain, Timeout: 30e9, UID: cf.UID,
				AutoHeartbeat: true, ForceSpawnInit: true, SkipMCPCheck: true,
				AutoSubChunk: true, PacketDelay: 150_000_000,
				Tap: tap,
				S2CHook: func(pk packet.Packet) {
					switch pk.ID() {
					case 0x03, 0x06, 0x07, 0x8f, 0xc1:
						return
					}
					var buf bytes.Buffer
					hdr := packet.Header{PacketID: pk.ID()}
					_ = hdr.Write(&buf)
					pk.Marshal(protocol.NewWriter(&buf, 0))
					wmu.Lock()
					_ = writeFrame(c, buf.Bytes())
					wmu.Unlock()
				},
				Trace: true,
				Logf: func(format string, args ...any) {
					log.Printf("[dial] "+format, args...)
				},
			})
			if err != nil {
				log.Printf("upstream dial: %v", err)
				oneShotExit()
				return
			}
			log.Printf("upstream connected, relaying")
			errc := make(chan error, 1)
			go func() {
				n := 0
				for {
					b, err := readFrame(c)
					if err != nil {
						errc <- err
						return
					}
					id, _ := readVarint(b)
					// 过滤登录阶段包与移动包：重复 Login/NetworkSettings 会被服务端当异常；移动由上游自己保持
					switch id {
					case 0x01, 0xc1, 0x02, 0x03, 0x04, 0x8f, 0x90:
						continue
					}
					if n < 30 {
						log.Printf("[c2s] id=%d len=%d", id, len(b))
						n++
					}
					if dump != nil {
						var hdr [4]byte
						binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
						dump.Write(hdr[:])
						dump.Write(b)
					}
					if _, err := up.Inner().Write(b); err != nil {
						errc <- err
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
			}()
			<-errc
			log.Printf("dial session end")
			up.Close()
			oneShotExit()
		}(conn)
	}
}

var (
	pipeMu   sync.Mutex
	pipeConn atomic.Pointer[net.Conn]
)

func runListen(pipeAddr string) {
	cfg := minecraft.ListenConfig{
		AuthenticationDisabled: true,
		Compression:            packet.NeteaseCompression,
		ErrorLog:               slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
	}
	l, err := cfg.Listen("raknet", "0.0.0.0:19132")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listen mode: listening 19132, pipe %s", pipeAddr)
	for {
		raw, err := l.Accept()
		if err != nil {
			continue
		}
		cc, _ := raw.(*minecraft.Conn)
		if cc == nil {
			raw.Close()
			continue
		}
		go func(cc *minecraft.Conn) {
			log.Printf("client ACCEPTED %s", cc.RemoteAddr())
			pipe, err := net.Dial("tcp", pipeAddr)
			if err != nil {
				log.Printf("pipe dial: %v", err)
				cc.Close()
				oneShotExit()
				return
			}
			defer pipe.Close()
			pipeConn.Store(&pipe)
			// 用 PacketHook 抓客户端所有解码后的包（含被库内部消费的），再编码成线格式转发
			cc.PacketHook = func(pk packet.Packet) {
				var buf bytes.Buffer
				hdr := packet.Header{PacketID: pk.ID()}
				_ = hdr.Write(&buf)
				pk.Marshal(protocol.NewWriter(&buf, 0))
				pipeMu.Lock()
				_ = writeFrame(pipe, buf.Bytes())
				pipeMu.Unlock()
			}
			var wmu sync.Mutex
			// S2C：管道 -> 客户端
			go func() {
				n := 0
				for {
					b, err := readFrame(pipe)
					if err != nil {
						log.Printf("s2c pipe end: %v", err)
						cc.Close()
						return
					}
					if n < 5 {
						log.Printf("s2c frame %d len=%d", n, len(b))
						n++
					}
					wmu.Lock()
					_, werr := cc.Write(b)
					wmu.Unlock()
					if werr != nil {
						log.Printf("s2c client write: %v", werr)
						return
					}
				}
			}()
			// C2S 已由 PacketFunc 转发；这里只泵包以感知断开
			buf := make([]byte, 1<<20)
			for {
				if _, err := cc.Read(buf); err != nil {
					log.Printf("client read end: %v", err)
					break
				}
			}
			log.Printf("listen session end")
			cc.Close()
			oneShotExit()
		}(cc)
	}
}
