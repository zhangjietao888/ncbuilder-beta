package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseExportSpec(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want exportSpec
	}{
		{
			name: "没给目录",
			args: []string{"我的建筑", "0", "64", "0", "63", "127", "63"},
			want: exportSpec{name: "我的建筑.mcworld", from: [3]int{0, 64, 0}, to: [3]int{63, 127, 63}},
		},
		{
			name: "给了目录",
			args: []string{"我的建筑", "0", "64", "0", "63", "127", "63", `D:\备份`},
			want: exportSpec{name: "我的建筑.mcworld", from: [3]int{0, 64, 0}, to: [3]int{63, 127, 63}, dir: `D:\备份`},
		},
		{
			name: "文件名带空格",
			args: []string{"我", "的建筑", "0", "0", "0", "1", "1", "1"},
			want: exportSpec{name: "我 的建筑.mcworld", from: [3]int{0, 0, 0}, to: [3]int{1, 1, 1}},
		},
		{
			name: "已带扩展名",
			args: []string{"abc.MCWORLD", "-1", "-64", "-1", "0", "0", "0"},
			want: exportSpec{name: "abc.MCWORLD", from: [3]int{-1, -64, -1}, to: [3]int{0, 0, 0}},
		},
		{
			name: "目录带空格",
			args: []string{"x", "0", "0", "0", "1", "1", "1", `D:\我的`, "备份"},
			want: exportSpec{name: "x.mcworld", from: [3]int{0, 0, 0}, to: [3]int{1, 1, 1}, dir: `D:\我的 备份`},
		},
		{
			name: "文件名里带导入范围",
			args: []string{"我的建筑@[600,120,600]~[631,135,631]", "600", "120", "600", "631", "135", "631"},
			want: exportSpec{name: "我的建筑@[600,120,600]~[631,135,631].mcworld",
				from: [3]int{600, 120, 600}, to: [3]int{631, 135, 631}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseExportSpec(c.args)
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if got != c.want {
				t.Fatalf("解析结果不对\n got=%+v\nwant=%+v", got, c.want)
			}
		})
	}
}

func TestParseExportSpecErrors(t *testing.T) {
	bad := [][]string{
		nil,
		{"只有文件名"},
		{"名字", "0", "0", "0"},
		{"名字", "0", "0", "0", "1", "1", "x"},
		{`带\斜杠`, "0", "0", "0", "1", "1", "1"},
		{"", "0", "0", "0", "1", "1", "1"},
	}
	for i, args := range bad {
		if _, err := parseExportSpec(args); err == nil {
			t.Fatalf("第 %d 组参数应当报错：%v", i, args)
		}
	}
}

func TestHumanSize(t *testing.T) {
	cases := map[int64]string{
		0:       "0 B",
		1023:    "1023 B",
		1024:    "1.0 KB",
		1536:    "1.5 KB",
		1 << 20: "1.0 MB",
	}
	for in, want := range cases {
		if got := humanSize(in); got != want {
			t.Fatalf("humanSize(%d) = %q，期望 %q", in, got, want)
		}
	}
}

// TestExportTargetPath savepath：空 / 目录 / .mcworld 文件三种写法
func TestExportTargetPath(t *testing.T) {
	const exeDir = `C:\nc`
	cases := []struct {
		name string
		spec exportSpec
		want string
	}{
		{
			name: "没给 savepath -> exe 目录",
			spec: exportSpec{name: "我的建筑.mcworld"},
			want: filepath.Join(exeDir, "我的建筑.mcworld"),
		},
		{
			name: "savepath 是目录",
			spec: exportSpec{name: "我的建筑.mcworld", dir: `D:\备份`},
			want: filepath.Join(`D:\备份`, "我的建筑.mcworld"),
		},
		{
			name: "savepath 是 .mcworld 文件 -> 文件名以它为准",
			spec: exportSpec{name: "我的建筑.mcworld", dir: `D:\备份\最终.mcworld`},
			want: `D:\备份\最终.mcworld`,
		},
		{
			name: "savepath 是 .MCWORLD 大写也认",
			spec: exportSpec{name: "x.mcworld", dir: `D:\备份\FINAL.MCWORLD`},
			want: `D:\备份\FINAL.MCWORLD`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := exportTargetPath(c.spec, exeDir); got != c.want {
				t.Fatalf("路径不对\n got=%q\nwant=%q", got, c.want)
			}
		})
	}
}

// TestNoDoubleExtension 名字里已经有 .mcworld 时不能再追加一次
func TestNoDoubleExtension(t *testing.T) {
	for _, in := range []string{"我的建筑", "我的建筑.mcworld", "我的建筑.MCWORLD", "我的建筑.McWorld"} {
		spec, err := parseExportSpec([]string{in, "0", "0", "0", "1", "1", "1"})
		if err != nil {
			t.Fatalf("解析 %q 失败: %v", in, err)
		}
		if n := strings.Count(strings.ToLower(spec.name), ".mcworld"); n != 1 {
			t.Fatalf("文件名 %q 里的 .mcworld 出现 %d 次", spec.name, n)
		}
	}
}
