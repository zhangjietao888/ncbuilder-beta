package building

import (
	"strings"
	"testing"
)

// 基岩 /setblock、/fill 要求「方块名 状态方括号」之间有空格：
//
//	setblock 1 2 3 minecraft:chest ["minecraft:cardinal_direction"="north"]
//
// 少了这个空格，整条命令会被当成未知方块名而失败 -- 表现就是带状态的方块
// （告示牌 / 箱子 / 楼梯 / 熔炉）导入后全是空气，只剩方块实体。
func TestCmdBlockHasSpaceBeforeStates(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   `minecraft:chest["minecraft:cardinal_direction"="north"]`,
			want: `minecraft:chest ["minecraft:cardinal_direction"="north"]`,
		},
		{
			in:   `minecraft:birch_standing_sign["ground_sign_direction"=13]`,
			want: `minecraft:birch_standing_sign ["ground_sign_direction"=13]`,
		},
		{
			in:   "minecraft:stone",
			want: "minecraft:stone",
		},
		{
			in:   "",
			want: "",
		},
	}
	for _, c := range cases {
		if got := cmdBlock(c.in); got != c.want {
			t.Fatalf("cmdBlock(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// 生成的命令串里必须能直接看到那个空格
func TestSetblockCommandSpacing(t *testing.T) {
	cmd := fill("setblock", 1, 2, 3, 0, 0, 0, `minecraft:chest["minecraft:cardinal_direction"="north"]`)
	if !strings.Contains(cmd, `minecraft:chest ["minecraft:cardinal_direction"="north"]`) {
		t.Fatalf("setblock 命令缺少空格: %q", cmd)
	}
	f := fill("fill", 0, 0, 0, 1, 1, 1, `minecraft:oak_stairs["weirdo_direction"=2]`)
	if !strings.Contains(f, `minecraft:oak_stairs ["weirdo_direction"=2]`) {
		t.Fatalf("fill 命令缺少空格: %q", f)
	}
}
