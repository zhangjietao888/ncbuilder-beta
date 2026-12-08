package naccount

import (
	"encoding/hex"
	"testing"
)

// TestChaCha8Vectors 用 Python 参考实现算出的固定向量校验 ChaCha8
func TestChaCha8Vectors(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	cases := []struct {
		counter uint32
		want    string
	}{
		{0, "3ea028a6a0abac3174ca47d1c923a877e11e9eaf1c900a1555704e4707f68fab93ac6f9d9a0a74bf5a9bd2d2bf0ec5c109f02e3be9d408ea7cdddc0ef04dca49"},
		{1, "318d770b596cba7ac0367a14a5194c1bb8f878bdd30e02681df7c80539fe00629140a4c9210f71db0054329b323da34edfe62a77a6292c61c0cdb24ef3387458"},
	}
	for _, c := range cases {
		ch := newChaCha8(key)
		ch.ctr = c.counter
		got := hex.EncodeToString(ch.block())
		if got != c.want {
			t.Fatalf("counter=%d\n  期望 %s\n  实际 %s", c.counter, c.want, got)
		}
	}
}
