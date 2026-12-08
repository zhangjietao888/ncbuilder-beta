package naccount

import (
	"encoding/base64"
	"encoding/binary"
)

// peSign 是 pe-authentication 用的自研签名（移植自 self_sign2.py）。
//
// 输入 message，输出 base64 字符串。算法：把 message 每 4 字节切成一个 32 位槽，
// 反转字节序后放进 64 位槽数组，补 0xabcde987 到 64 的整数倍，然后跑 8 轮类 MD4 混合。
func peSign(message string) string {
	const (
		m64 = ^uint64(0)
		m32 = uint64(0xFFFFFFFF)
	)
	signs := make([]uint64, 0, 128)
	data := []byte(message)
	for i := 0; i < len(data); i += 4 {
		var chunk [4]byte
		copy(chunk[:], data[i:min(i+4, len(data))])
		w := binary.LittleEndian.Uint32(chunk[:])
		// _rev32：按大端解释后取值（等价于字节反转）
		signs = append(signs, uint64(rev32(w)))
	}
	for len(signs)%64 != 0 {
		signs = append(signs, 0xabcde987)
	}

	a, b, c, d := uint64(0x67452301), uint64(0xefcdab89), uint64(0x98badcfe), uint64(0x10325476)
	k := [4]uint64{0x655b59c3, 0x8f0ccc92, 0xffeff47d, 0x85845dd1}
	s := [4]uint{4, 7, 11, 3}
	rot := func(v uint64, n uint) uint64 { return ((v << n) | (v >> (64 - n))) & m64 }

	n := len(signs)
	for round := 0; round < 8; round++ {
		for base := 0; base < n; base += 4 {
			x6 := signs[base]
			x5 := c & b
			t6 := d & (^b & m64)

			a = (a + k[0]) & m64
			x5 = t6 | x5
			x7 := c & (^d & m64)
			a = (a + x5) & m64
			x5 = d & b
			tmp := c ^ d
			a = (a + x6) & m64
			x5 = (x5 | x7) & m64
			a = rot(a, s[0])
			x5 = (k[1] + x5) & m64
			a = (a + b) & m64

			x6b := (a + x6) & m64
			x5 = (x6b + x5) & m64
			x5 = rot(x5, s[1])
			b = (x5 + b) & m64

			x5 = (x6b + k[2]) & m64
			tmp = tmp ^ b
			dor := b | d
			cn := (x5 + tmp) & m64
			x5 = (x6b + k[3]) & m64
			cn = rot(cn, s[2])
			cn = (cn + b) & m64

			dn := cn ^ dor
			dn = (x5 + dn) & m64
			dn = rot(dn, s[3])
			dn = (dn + b) & m64

			a, b, c, d = a&m32, b&m32, cn&m32, dn&m32
		}
	}

	out := make([]byte, 16)
	binary.LittleEndian.PutUint32(out[0:], uint32(a&m32))
	binary.LittleEndian.PutUint32(out[4:], uint32(b&m32))
	binary.LittleEndian.PutUint32(out[8:], uint32(c&m32))
	binary.LittleEndian.PutUint32(out[12:], uint32(d&m32))
	return base64.StdEncoding.EncodeToString(out)
}

// rev32 字节反转
func rev32(x uint32) uint32 {
	return uint32(x&0xFF)<<24 | uint32(x&0xFF00)<<8 | uint32(x&0xFF0000)>>8 | uint32(x>>24)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
