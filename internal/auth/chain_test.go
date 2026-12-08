package auth

import (
	"crypto/ecdsa"
	"encoding/base64"
	"strings"
	"testing"
)

func TestBuildChainVerifies(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	c, err := BuildChain(key, Identity{UID: "1234567890", DisplayName: "测试号", ServerID: "10000000"})
	if err != nil {
		t.Fatalf("签链失败: %v", err)
	}
	if len(c.Tokens) != 2 {
		t.Fatalf("应有 2 段链，实际 %d", len(c.Tokens))
	}
	for i, tok := range c.Tokens {
		if _, err := VerifyJWT(tok, &key.PublicKey); err != nil {
			t.Fatalf("t%d 验签失败: %v", i+1, err)
		}
	}
}

func TestChainTamperFails(t *testing.T) {
	key, _ := GenerateKey()
	c, _ := BuildChain(key, Identity{UID: "1234567890", DisplayName: "a", ServerID: "10000000"})

	parts := strings.Split(c.Tokens[1], ".")
	pb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	tamperedPayload := strings.Replace(string(pb), `"uid":1234567890`, `"uid":9999999999`, 1)
	if tamperedPayload == string(pb) {
		t.Fatal("篡改没生效，测试本身有问题")
	}
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(tamperedPayload)) + "." + parts[2]

	if _, err := VerifyJWT(tampered, &key.PublicKey); err == nil {
		t.Fatal("篡改后竟然验签通过")
	}
}

func TestChainWrongKeyFails(t *testing.T) {
	k1, _ := GenerateKey()
	k2, _ := GenerateKey()
	c, _ := BuildChain(k1, Identity{UID: "1", DisplayName: "a"})
	if _, err := VerifyJWT(c.Tokens[1], &k2.PublicKey); err == nil {
		t.Fatal("用别的公钥竟然验签通过")
	}
}

func TestBuildChainRequiresNumericUID(t *testing.T) {
	key, _ := GenerateKey()
	if _, err := BuildChain(key, Identity{UID: "abc", DisplayName: "a"}); err == nil {
		t.Fatal("非数字 uid 应当报错（服务端会拒绝这种链）")
	}
}

func TestParseIdentityRoundTrip(t *testing.T) {
	key, _ := GenerateKey()
	c, _ := BuildChain(key, Identity{UID: "1234567890", DisplayName: "零号", ServerID: "10000000"})
	d, err := ParseIdentity(c.Tokens[1])
	if err != nil {
		t.Fatal(err)
	}
	if d.UID != 1234567890 {
		t.Errorf("uid = %d", d.UID)
	}
	if d.DisplayName != "零号" {
		t.Errorf("displayName = %q", d.DisplayName)
	}
	if d.NetEaseSID != "10000000:RentalGame" {
		t.Errorf("netease_sid = %q（租赁服应为 <sid>:RentalGame）", d.NetEaseSID)
	}
	// XUID = 10000000 + uid
	if d.XUID != "1244567890" {
		t.Errorf("XUID = %q", d.XUID)
	}
}

func TestNetworkGameSID(t *testing.T) {
	key, _ := GenerateKey()
	c, _ := BuildChain(key, Identity{UID: "42", DisplayName: "a"}) // 不给 ServerID
	d, _ := ParseIdentity(c.Tokens[1])
	if d.NetEaseSID != "42:NetworkGame" {
		t.Errorf("netease_sid = %q，应为 42:NetworkGame", d.NetEaseSID)
	}
}

func TestES384SignatureIsRawRS(t *testing.T) {
	key, _ := GenerateKey()
	c, _ := BuildChain(key, Identity{UID: "1", DisplayName: "a"})
	parts := strings.Split(c.Tokens[0], ".")
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	// ES384 的 JWT 签名必须是 r||s 各 48 字节，共 96 -- 不是 DER
	if len(sig) != 96 {
		t.Fatalf("签名长度 %d，应为 96（r||s 原始拼接）", len(sig))
	}
}

func TestKeyIsP384(t *testing.T) {
	key, _ := GenerateKey()
	if key.Curve.Params().BitSize != 384 {
		t.Fatalf("曲线位数 %d，应为 384", key.Curve.Params().BitSize)
	}
	var _ *ecdsa.PrivateKey = key
}

func TestLoadConfigRejectsMismatchedPrefix(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/netease.json"
	// engine 和 prefix 不配套
	cfg := `{"netease":{"version":{"engine":"9.9.9.999999","patch":"9.9.99.999999"},
	          "pe_const_prefix":"3.10.5.301327"}}`
	if err := writeFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("prefix 与 engine 不配套时应当报错")
	}
}

func TestLoadConfigAutoCompose(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/netease.json"
	cfg := `{"netease":{
	  "version":{"engine":"3.10.5.301327","patch":"3.10.19.302253"},
	  "pe_const_prefix":"PUT-CONST-PREFIX-FROM-OFFICIAL-CLIENT",
	  "pe_const_prefix_parts":{"engine_hash":"393dfdf6f78831f80a7e6aa305b21227",
	                           "patch_hash":"916028ee5335965963f69f8ded338e422b3e7ca013bb30a74d822579860c042b"}}}`
	if err := writeFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("应能自动重拼: %v", err)
	}
	if c.Version.Source != "auto" {
		t.Errorf("来源 = %q，应为 auto", c.Version.Source)
	}
	if !strings.HasPrefix(c.Version.ConstPrefix, "3.10.5.301327") {
		t.Errorf("拼出来的 prefix 不以 engine 开头: %s", c.Version.ConstPrefix)
	}
	if len(c.Version.ConstPrefix) != 123 {
		t.Errorf("prefix 长度 %d，应为 123", len(c.Version.ConstPrefix))
	}
}
