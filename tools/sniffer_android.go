//go:build linux

package main

import (
	"encoding/binary"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const ethPAll = 0x0003

func htons(v uint16) uint16 { return v<<8 | v>>8 }

func main() {
	out := "/data/local/tmp/cap2.pcap"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(ethPAll)))
	if err != nil {
		panic(err)
	}
	// 显式绑定 ifindex=0：所有网卡（之前不绑定只收到了 lo）
	if err := syscall.Bind(fd, &syscall.SockaddrLinklayer{Protocol: htons(ethPAll), Ifindex: 0}); err != nil {
		panic(err)
	}
	f, err := os.Create(out)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	hdr := make([]byte, 24)
	binary.LittleEndian.PutUint32(hdr[0:], 0xa1b2c3d4)
	binary.LittleEndian.PutUint16(hdr[4:], 2)
	binary.LittleEndian.PutUint16(hdr[6:], 4)
	binary.LittleEndian.PutUint32(hdr[16:], 65535)
	binary.LittleEndian.PutUint32(hdr[20:], 1)
	f.Write(hdr)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	buf := make([]byte, 65536)
	rec := make([]byte, 16)
	n := 0
	for {
		select {
		case <-sig:
			f.Sync()
			os.Stderr.WriteString("captured " + itoa(n) + " packets\n")
			return
		default:
		}
		rn, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil || rn <= 0 {
			continue
		}
		now := time.Now()
		binary.LittleEndian.PutUint32(rec[0:], uint32(now.Unix()))
		binary.LittleEndian.PutUint32(rec[4:], uint32(now.Nanosecond()/1000))
		binary.LittleEndian.PutUint32(rec[8:], uint32(rn))
		binary.LittleEndian.PutUint32(rec[12:], uint32(rn))
		f.Write(rec)
		f.Write(buf[:rn])
		n++
	}
}

func itoa(v int) string {
	if v == 0 { return "0" }
	var b [20]byte
	i := len(b)
	for v > 0 { i--; b[i] = byte('0' + v%10); v /= 10 }
	return string(b[i:])
}
