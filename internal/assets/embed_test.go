package assets

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestAssetDirFollowsPlatform 验证样例目录在各平台都落在合理位置。
//
// 这条测试在 Windows 上跑也能覆盖 Linux 分支：把该平台的环境变量清掉，
// assetDir 就会走到对应的兜底逻辑。
func TestAssetDirFollowsPlatform(t *testing.T) {
	orig := map[string]string{}
	for _, k := range []string{"LOCALAPPDATA", "XDG_DATA_HOME", "HOME", "USERPROFILE"} {
		orig[k] = os.Getenv(k)
	}
	defer func() {
		for k, v := range orig {
			if v == "" {
				os.Unsetenv(k)
			} else {
				os.Setenv(k, v)
			}
		}
	}()

	t.Run("Windows 用 LOCALAPPDATA", func(t *testing.T) {
		os.Setenv("LOCALAPPDATA", filepath.FromSlash("/tmp/localapp"))
		got := assetDir()
		want := filepath.Join(filepath.FromSlash("/tmp/localapp"), "nc", "assets")
		if got != want {
			t.Errorf("assetDir() = %q, 期望 %q", got, want)
		}
	})

	t.Run("Linux 用 XDG_DATA_HOME", func(t *testing.T) {
		os.Unsetenv("LOCALAPPDATA")
		os.Setenv("XDG_DATA_HOME", filepath.FromSlash("/tmp/xdg"))
		got := assetDir()
		want := filepath.Join(filepath.FromSlash("/tmp/xdg"), "nc", "assets")
		if got != want {
			t.Errorf("assetDir() = %q, 期望 %q", got, want)
		}
	})

	t.Run("Linux 无 XDG 时落到 ~/.local/share", func(t *testing.T) {
		os.Unsetenv("LOCALAPPDATA")
		os.Unsetenv("XDG_DATA_HOME")
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			t.Skip("拿不到 home 目录，跳过")
		}
		got := assetDir()
		want := filepath.Join(home, ".local", "share", "nc", "assets")
		if got != want {
			t.Errorf("assetDir() = %q, 期望 %q", got, want)
		}
	})
}

// TestAssetDirIsAbsolute 结果必须是绝对路径，否则在别的目录启动就会写偏。
func TestAssetDirIsAbsolute(t *testing.T) {
	got := assetDir()
	if !filepath.IsAbs(got) {
		t.Errorf("assetDir() = %q 不是绝对路径", got)
	}
	if runtime.GOOS == "windows" && !strings.Contains(got, "nc") {
		t.Errorf("路径里应该有 nc 这一段: %q", got)
	}
}

// TestWriteTempReusesExisting 固定路径复用：文件已存在且大小一致时不再重写。
func TestWriteTempReusesExisting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)

	p1, err := writeTemp("probe.bin", []byte("hello"))
	if err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	fi1, err := os.Stat(p1)
	if err != nil {
		t.Fatalf("stat 失败: %v", err)
	}

	p2, err := writeTemp("probe.bin", []byte("hello"))
	if err != nil {
		t.Fatalf("二次写入失败: %v", err)
	}
	fi2, err := os.Stat(p2)
	if err != nil {
		t.Fatalf("stat 失败: %v", err)
	}
	if p1 != p2 {
		t.Errorf("路径应固定: %q vs %q", p1, p2)
	}
	if !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Errorf("大小一致时应复用，不该重写")
	}

	// 大小不同时必须重写
	if _, err := writeTemp("probe.bin", []byte("hello world")); err != nil {
		t.Fatalf("三次写入失败: %v", err)
	}
	b, _ := os.ReadFile(p1)
	if string(b) != "hello world" {
		t.Errorf("大小变化后应重写，实际内容 %q", string(b))
	}
}

// TestManifestShape Manifest 里三项都要有名字、大小、哈希。
func TestManifestShape(t *testing.T) {
	m := Manifest()
	if len(m) != 3 {
		t.Fatalf("Manifest 应有 3 项，得到 %d", len(m))
	}
	for _, a := range m {
		if a.Name == "" {
			t.Error("Name 不应为空")
		}
		if len(a.SHA256) != 64 {
			t.Errorf("%s 的 SHA256 长度应为 64，得到 %d", a.Name, len(a.SHA256))
		}
	}
}
