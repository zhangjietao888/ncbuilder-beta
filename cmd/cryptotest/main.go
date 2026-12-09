package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
)

// datagram captured from mock15 (client -> server, first encrypted packet after 0x03)
const dgramHex = "8408000060006008000003000000fe943849dc254cec77b97a3c"

func main() {
	keyDER, _ := os.ReadFile("/tmp/listener_key.der")
	privAny, err := x509.ParsePKCS8PrivateKey(keyDER)
	if err != nil {
		fmt.Println("priv err", err)
		return
	}
	priv := privAny.(*ecdsa.PrivateKey)
	fmt.Println("server key ok")

	login, _ := os.ReadFile("/tmp/login.bin")
	// proto int32 + varint connLen
	req := login[7:] // known layout from earlier analysis
	chainLen := int(int32(binary.LittleEndian.Uint32(req[0:4])))
	chainJSON := req[4 : 4+chainLen]
	saltB64 := ""
	{
		h, _ := os.ReadFile("/tmp/handshake.bin")
		parts := split(string(h), '.')
		payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims struct {
			Salt string `json:"salt"`
		}
		if err := json.Unmarshal(payload, &claims); err != nil {
			fmt.Println("jwt err", err)
		}
		saltB64 = claims.Salt
	}
	salt, err := base64.RawStdEncoding.DecodeString(saltB64)
	if err != nil {
		fmt.Println("salt decode", err)
		return
	}
	fmt.Println("salt len", len(salt), "saltB64 len", len(saltB64))

	// parse chain JSON for token0 x5u
	var outer map[string]any
	if err := json.Unmarshal(chainJSON, &outer); err != nil {
		fmt.Println("chain err", err)
		return
	}
	var tokens []string
	if c, ok := outer["Certificate"].(string); ok && c != "" {
		var cert struct {
			Chain []string `json:"chain"`
		}
		if err := json.Unmarshal([]byte(c), &cert); err == nil {
			tokens = cert.Chain
		}
	}
	if len(tokens) == 0 {
		if arr, ok := outer["chain"].([]any); ok {
			for _, t := range arr {
				if str, ok := t.(string); ok {
					tokens = append(tokens, str)
				}
			}
		}
	}
	if len(tokens) == 0 {
		fmt.Println("no tokens; outer keys:", keys(outer))
		return
	}
	fmt.Println("chain tokens", len(tokens))
	hdr, _ := base64.RawURLEncoding.DecodeString(split(tokens[0], '.')[0])
	var header struct {
		X5u string `json:"x5u"`
	}
	_ = json.Unmarshal(hdr, &header)
	clientKeyDER, err := base64.RawURLEncoding.DecodeString(header.X5u)
	if err != nil {
		clientKeyDER, err = base64.StdEncoding.DecodeString(header.X5u)
	}
	if err != nil {
		fmt.Println("x5u decode", err)
		return
	}
	pubAny, err := x509.ParsePKIXPublicKey(clientKeyDER)
	if err != nil {
		fmt.Println("pub parse", err)
		return
	}
	clientPub := pubAny.(*ecdsa.PublicKey)
	fmt.Println("client pub curve", clientPub.Curve.Params().Name)

	x, _ := clientPub.Curve.ScalarMult(clientPub.X, clientPub.Y, priv.D.Bytes())
	xb := x.Bytes()
	fmt.Println("shared x len", len(xb))
	padded := make([]byte, 48)
	copy(padded[48-len(xb):], xb)

	dgram, _ := hex.DecodeString(dgramHex)
	// find header 0xfe, payload after it
	idx := -1
	for i, b := range dgram {
		if b == 0xfe {
			idx = i
			break
		}
	}
	if idx < 0 {
		fmt.Println("no fe marker")
		return
	}
	payload := dgram[idx+1:]
	fmt.Println("encrypted payload len", len(payload))

	cands := map[string][]byte{}
	cands["sha256(salt||padX)"] = sum(salt, padded)
	cands["sha256(padX||salt)"] = sum(padded, salt)
	cands["sha256(saltB64||padX)"] = sum([]byte(saltB64), padded)
	cands["sha256(saltB64||x)"] = sum([]byte(saltB64), xb)
	cands["sha256(x||salt)"] = sum(xb, salt)
	cands["sha256(salt||x)"] = sum(salt, xb)
	cands["sha256(salt||pad48X)"] = sum(salt, padded)

	for name, key := range cands {
		plain, ok := tryDecrypt(key, payload)
		fmt.Printf("%-24s ok=%v plain=%x\n", name, ok, plain)
	}
}

func split(s string, sep byte) []string {
	var out []string
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			out = append(out, s[last:i])
			last = i + 1
		}
	}
	out = append(out, s[last:])
	return out
}
func sum(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}
func tryDecrypt(key, payload []byte) ([]byte, bool) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, false
	}
	iv := make([]byte, 16)
	copy(iv, key[:12])
	iv[12], iv[13], iv[14], iv[15] = 0, 0, 0, 2
	stream := cipher.NewCTR(block, iv)
	out := make([]byte, len(payload))
	stream.XORKeyStream(out, payload)
	if len(out) < 8 {
		return out, false
	}
	sum := out[len(out)-8:]
	h := sha256.New()
	var ctr [8]byte
	binary.LittleEndian.PutUint64(ctr[:], 0)
	h.Write(ctr[:])
	h.Write(out[:len(out)-8])
	h.Write(key)
	ok := hex.EncodeToString(h.Sum(nil)[:8]) == hex.EncodeToString(sum)
	return out[:len(out)-8], ok
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

var _ = pem.Decode
