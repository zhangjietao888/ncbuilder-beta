package naccount

// link 连接上的 GameStart 上报。
//
// 依据：FunAuth（github.com/yeah-god/FunAuth）的 auth/login.go 里，
// 租赁服登录完成后会构造一份 GameStartPayload，注释明确写着
// 「在 Minecraft 连接建立后再发送」：
//
//	{
//	  "game_info":   "{\"min_level\":..,\"room_name\":..,\"gameType\":\"RentalGame\",
//	                   \"res_name\":..,\"ownerName\":..,\"ownerId\":..,\"id\":..}",
//	  "strict_mode": true,
//	  "game_type":   10,
//	  "is_free_play": false,
//	  "game_id":     "<serverID>",
//	  "play_iids":   []
//	}
//
// 我们的 nc 从来没发过这一步（只做了「authentication-v2 之前绑一次 link 会话」），
// 怀疑这正是服务端不把我们当正常玩家的原因。

import (
	"crypto/aes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
)

// GameStartPayload 构造与 FunAuth 一致的负载。
func GameStartPayload(serverID, serverCode, ownerID, ownerName string, minLevel int) map[string]any {
	gameInfo := map[string]any{
		"min_level": minLevel,
		"room_name": serverCode,
		"gameType":  "RentalGame",
		"res_name":  serverCode,
		"ownerName": ownerName,
		"ownerId":   ownerID,
		"id":        serverID,
	}
	gi, _ := json.Marshal(gameInfo)
	return map[string]any{
		"game_info":    string(gi),
		"strict_mode":  true,
		"game_type":    10,
		"is_free_play": false,
		"game_id":      serverID,
		"play_iids":    []string{},
	}
}

// LinkSendGameStart 在 link 上做 LoginV2 然后发一条 GameStart，返回服务端回应。
//
// method 可换（"GameStart" / "game_start" / "StartGame"），用于试探服务端认哪个。
func LinkSendGameStart(uid, token, method string, payload any, serverID int) (string, error) {
	pub, err := parseRSAPublic(linkServerPub)
	if err != nil {
		return "", fmt.Errorf("linkserver 公钥解析失败: %w", err)
	}
	priv, err := parseRSAPrivate(linkServerPriv)
	if err != nil {
		return "", fmt.Errorf("linkserver 私钥解析失败: %w", err)
	}
	clientKey := make([]byte, 16)
	if _, err := rand.Read(clientKey); err != nil {
		return "", err
	}
	blob, err := rsa.EncryptPKCS1v15(rand.Reader, pub, clientKey)
	if err != nil {
		return "", err
	}

	var lastErr error
	hosts := refreshLinkHosts()
	if len(hosts) > 6 {
		hosts = hosts[:6]
	}
	for _, h := range hosts {
		host, _ := h[0].(string)
		port, _ := h[1].(int)
		out, err := linkGameStartOnce(fmt.Sprintf("%s:%d", host, port), uid, token,
			clientKey, blob, priv, method, payload, serverID)
		if err == nil {
			return out, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用 link 节点")
	}
	return "", lastErr
}

func linkGameStartOnce(addr, uid, token string, clientKey, blob []byte, priv *rsa.PrivateKey,
	method string, payload any, serverID int) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 8*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))

	if _, err := conn.Write(append(append([]byte{}, blob...), linkMagic...)); err != nil {
		return "", err
	}
	srv := make([]byte, 0, 512)
	buf := make([]byte, 512)
	for len(srv) < 256 {
		n, rerr := conn.Read(buf)
		if rerr != nil {
			if len(srv) >= 256 {
				break
			}
			return "", rerr
		}
		srv = append(srv, buf[:n]...)
	}
	serverKey, err := rsa.DecryptPKCS1v15(rand.Reader, priv, srv[:256])
	if err != nil {
		return "", fmt.Errorf("解服务端公钥失败: %w", err)
	}

	send := newChaCha8(append(append([]byte{}, clientKey...), serverKey...))
	recv := newChaCha8(append(append([]byte{}, serverKey...), clientKey...))

	// (1) LoginV2
	block, err := aes.NewCipher(md5Sum(token))
	if err != nil {
		return "", err
	}
	s2 := make([]byte, 16)
	block.Encrypt(s2, clientKey)
	var uidNum int64
	fmt.Sscanf(uid, "%d", &uidNum)
	v2, _ := json.Marshal(struct {
		S1    string `json:"s1"`
		S2    string `json:"s2"`
		UID   int64  `json:"uid"`
		IsZip bool   `json:"is_zip"`
	}{hex.EncodeToString(clientKey), hex.EncodeToString(s2), uidNum, false})
	if err := linkWrite(conn, send, packLinkMessage(0, "LoginV2", string(v2))); err != nil {
		return "", err
	}
	first, err := linkRead(conn, recv)
	if err != nil {
		return "", fmt.Errorf("LoginV2 无回包: %w", err)
	}
	if !strings.Contains(first, "\"code\":0") && !strings.Contains(first, "\"code\": 0") {
		return "", fmt.Errorf("LoginV2 被拒: %s", trunc(first))
	}

	// (2) GameStart
	body, _ := json.Marshal(payload)
	if err := linkWrite(conn, send, packLinkMessage(serverID, method, string(body))); err != nil {
		return "", err
	}
	out, err := linkRead(conn, recv)
	if err != nil {
		return "", fmt.Errorf("%s 无回包: %w", method, err)
	}
	return out, nil
}

// linkWrite 按协议先写 1 字节 0x00，再写 varint(len)+密文
func linkWrite(conn net.Conn, send *chacha8, packed []byte) error {
	if _, err := conn.Write([]byte{0x00}); err != nil {
		return err
	}
	ct := send.crypt(packed)
	_, err := conn.Write(append(varint(len(ct)), ct...))
	return err
}

// linkRead 读一条 varint(len)+密文 的消息
func linkRead(conn net.Conn, recv *chacha8) (string, error) {
	n, err := readVarintConn(conn)
	if err != nil {
		return "", err
	}
	body := make([]byte, n)
	if _, err := readFull(conn, body); err != nil {
		return "", err
	}
	// 解出来的可能是二进制帧，取其中可读的 JSON 片段
	plain := recv.crypt(body)
	if i := strings.Index(string(plain), "{"); i >= 0 {
		return string(plain[i:]), nil
	}
	return string(plain), nil
}
