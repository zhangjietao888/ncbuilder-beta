package assets

// 内嵌的三种格式样例 -- 用来快速验证导入器在升级后是否仍然支持这些文件类型：
//
//	sample5.mcworld    网易 .mcworld（134x7x55，10903 方块）
//	subway.bdx         凤凰 .bdx（86x31x111）
//	dragon.schematic   Java .schematic（481x256x700）
//
// 开源版不再把这些文件编进二进制（它们合起来 15 MB，且含具体建筑内容）。
// 改成运行时从 assets 目录按需读取：文件不在就返回空，`test` 命令会给出提示。
//
// 想用 `test` 命令做格式回归的话，把自己的样例放到下面这三个路径之一：
//
//	%LOCALAPPDATA%\nc\assets\sample5@[0,-64,0]~[133,-58,54].mcworld
//	%LOCALAPPDATA%\nc\assets\subway.bdx
//	%LOCALAPPDATA%\nc\assets\dragon.schematic
//
// 或者直接用 `load <文件> set <x> <y> <z>` 指定任意路径，不需要这一步。

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// 样例文件名（固定，便于断点复用）
const (
	Sample5Name   = "sample5@[0,-64,0]~[133,-58,54].mcworld"
	SubwayBDXName = "subway.bdx"
	DragonName    = "dragon.schematic"
)

// assetDir 样例目录。
//
// 按平台依次找：
//
//	Windows   %LOCALAPPDATA%\nc\assets
//	Linux     $XDG_DATA_HOME/nc/assets 或 ~/.local/share/nc/assets
//	  (Termux 上 $XDG_DATA_HOME 通常没设，会落到 ~/.local/share)
//	兜底      系统缓存目录，再兜底临时目录
func assetDir() string {
	// Windows
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "nc", "assets")
	}
	// XDG（Linux / Termux）
	if base := os.Getenv("XDG_DATA_HOME"); base != "" {
		return filepath.Join(base, "nc", "assets")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "nc", "assets")
	}
	// 最后兜底
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "nc", "assets")
	}
	return filepath.Join(os.TempDir(), "nc", "assets")
}

// loadAsset 从样例目录读一个文件；读不到返回 nil（不报错）
func loadAsset(name string) []byte {
	b, err := os.ReadFile(filepath.Join(assetDir(), name))
	if err != nil {
		return nil
	}
	return b
}

// Sample5 返回内嵌的 .mcworld 字节；开源版未内嵌，通常返回 nil
var Sample5 = loadAsset(Sample5Name)

// SubwayBDX 返回 .bdx 字节
var SubwayBDX = loadAsset(SubwayBDXName)

// DragonSchematic 返回 .schematic 字节
var DragonSchematic = loadAsset(DragonName)

// writeTemp 把一个字节切片落到**固定路径**后返回。
//
// 为什么不能用 os.MkdirTemp：导入断点（%APPDATA%\a\import_state.json）记录的是
// 源文件的绝对路径。如果用随机临时目录，每次运行路径都不一样，
// reload1 会因为「断点里的文件不在了」而拒绝续导 -- 大建筑永远导不完。
// 固定到 %LOCALAPPDATA%\nc\assets\<名字> 后，多次运行路径一致，断点可复用。
func writeTemp(name string, data []byte) (string, error) {
	dir := assetDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	if fi, err := os.Stat(p); err == nil && fi.Size() == int64(len(data)) {
		return p, nil // 已存在且大小一致，直接复用
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return "", err
	}
	return p, nil
}

// WriteSample5 展开 .mcworld 到磁盘
func WriteSample5() (string, error) {
	return writeTemp(Sample5Name, Sample5)
}

// WriteSubwayBDX 展开 .bdx 到磁盘
func WriteSubwayBDX() (string, error) {
	return writeTemp(SubwayBDXName, SubwayBDX)
}

// WriteDragonSchematic 展开 .schematic 到磁盘
func WriteDragonSchematic() (string, error) {
	return writeTemp(DragonName, DragonSchematic)
}

// Manifest 返回样例资源的大小与 SHA-256，用于跨环境核对「建筑文件是否完整」。
// 只做计算、不改动字节，也不依赖任何外部路径。
func Manifest() []AssetInfo {
	out := []AssetInfo{
		{Name: Sample5Name, Data: Sample5},
		{Name: SubwayBDXName, Data: SubwayBDX},
		{Name: DragonName, Data: DragonSchematic},
	}
	for i := range out {
		sum := sha256.Sum256(out[i].Data)
		out[i].Size = int64(len(out[i].Data))
		out[i].SHA256 = hex.EncodeToString(sum[:])
		out[i].Data = nil
	}
	return out
}

// AssetInfo 样例资源的完整性信息
type AssetInfo struct {
	Name   string
	Data   []byte
	Size   int64
	SHA256 string
}
