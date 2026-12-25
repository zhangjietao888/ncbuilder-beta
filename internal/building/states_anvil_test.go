package building

import "testing"

// Bedrock 1.20.30 起铁砧的 direction 整型状态改名为 minecraft:cardinal_direction 字符串。
// 2026-12-18 实测：旧写法 ["direction"=1] 的 setblock 返回 executeResult=false，
// 地铁指令区.bdx 里 24 个铁砧全部缺失。
func TestAnvilDirectionToCardinal(t *testing.T) {
	cases := map[string]string{
		`["direction"=0]`: "south",
		`["direction"=1]`: "west",
		`["direction"=2]`: "north",
		`["direction"=3]`: "east",
	}
	for in, want := range cases {
		got, ok := javaStateToBedrock("minecraft:anvil", in)
		if !ok {
			t.Fatalf("%s 应能转换", in)
		}
		wantStr := `["cardinal_direction"="` + want + `"]`
		if got != wantStr {
			t.Fatalf("%s -> %s，应为 %s", in, got, wantStr)
		}
	}
}
