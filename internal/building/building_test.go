package building

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// -- 切片几何 ----------------------------------------------

func TestSliceAllTilesWithinTarget(t *testing.T) {
	cases := [][2]int{{100, 90}, {219, 336}, {16, 16}, {17, 16}, {16, 17}, {1, 1}, {1000, 3}}
	for _, c := range cases {
		w, l := c[0], c[1]
		tiles := SliceXZ(w, l, 16, nil)
		if len(tiles) == 0 {
			t.Fatalf("%dx%d 切出 0 块", w, l)
		}
		for _, tile := range tiles {
			if tile.W() > 16 || tile.L() > 16 {
				t.Fatalf("%dx%d: 块 %s 超过 16x16", w, l, tile)
			}
			if tile.W() <= 0 || tile.L() <= 0 {
				t.Fatalf("%dx%d: 块 %s 尺寸非正", w, l, tile)
			}
		}
	}
}

// 覆盖性 + 不重叠：把每个块的 XZ 覆盖成集合，必须正好等于整片区域
func TestSliceCoversExactly(t *testing.T) {
	for _, c := range [][2]int{{100, 90}, {219, 336}, {33, 17}, {64, 64}} {
		w, l := c[0], c[1]
		tiles := SliceXZ(w, l, 16, nil)

		seen := make(map[[2]int]int, w*l)
		for _, t2 := range tiles {
			for z := t2.Z0; z < t2.Z1; z++ {
				for x := t2.X0; x < t2.X1; x++ {
					seen[[2]int{x, z}]++
				}
			}
		}
		if len(seen) != w*l {
			t.Fatalf("%dx%d: 覆盖 %d 格，应为 %d", w, l, len(seen), w*l)
		}
		for k, n := range seen {
			if n != 1 {
				t.Fatalf("%dx%d: 格 %v 被覆盖 %d 次", w, l, k, n)
			}
		}
	}
}

// 递归切到 16x16 后，块数应当接近「按面积上界」且边长都 ≤16
func TestSliceTileCountSane(t *testing.T) {
	tiles := SliceXZ(100, 90, 16, nil)
	// 100x90 最少要 ceil(100/16)*ceil(90/16)=7*6=42 块；四叉切分不会超过 4 倍
	if len(tiles) < 42 || len(tiles) > 42*4 {
		t.Fatalf("100x90 切出 %d 块，超出合理范围 [42,%d]", len(tiles), 42*4)
	}
}

func TestSliceAlreadySmall(t *testing.T) {
	tiles := SliceXZ(16, 16, 16, nil)
	if len(tiles) != 1 {
		t.Fatalf("16x16 应当只切出 1 块，实际 %d", len(tiles))
	}
	if tiles[0].Depth != 0 {
		t.Errorf("未切分时深度应为 0，实际 %d", tiles[0].Depth)
	}
}

// 一边超尺寸时只切那一边，不能产生 0 宽的块
func TestSliceOneAxisOnly(t *testing.T) {
	tiles := SliceXZ(40, 10, 16, nil)
	for _, tile := range tiles {
		if tile.L() != 10 {
			t.Fatalf("Z 方向本来就不超，不该被切：%s", tile)
		}
		if tile.W() > 16 {
			t.Fatalf("X 方向超了：%s", tile)
		}
	}
}

// -- 进度事件 ----------------------------------------------

func TestCutEventsMatchTotal(t *testing.T) {
	for _, c := range [][2]int{{100, 90}, {219, 336}, {16, 16}, {33, 17}} {
		w, l := c[0], c[1]
		var cuts []Cut
		SliceXZ(w, l, 16, func(cu Cut) { cuts = append(cuts, cu) })

		want := CountCuts(w, l, 16)
		if len(cuts) != want {
			t.Fatalf("%dx%d: 实际 %d 刀，CountCuts 说 %d 刀", w, l, len(cuts), want)
		}
		for i, cu := range cuts {
			if cu.Step != i+1 {
				t.Fatalf("第 %d 个事件 Step=%d，应连续递增", i, cu.Step)
			}
			if cu.Total != want {
				t.Fatalf("事件 Total=%d，应为 %d", cu.Total, want)
			}
			if cu.Children != 2 && cu.Children != 4 {
				t.Fatalf("第 %d 刀产出 %d 块，应 2 或 4", cu.Step, cu.Children)
			}
		}
	}
}

func TestCutPercentMonotonic(t *testing.T) {
	var last float64
	SliceXZ(219, 336, 16, func(cu Cut) {
		p := cu.Percent()
		if p < last {
			t.Fatalf("进度回退：%v -> %v", last, p)
		}
		if p <= 0 || p > 100 {
			t.Fatalf("进度越界：%v", p)
		}
		last = p
	})
	if last < 99.9 {
		t.Errorf("最后一刀进度只有 %v，应接近 100", last)
	}
}

func TestCutDepthIncreases(t *testing.T) {
	maxDepth := -1
	SliceXZ(100, 90, 16, func(cu Cut) {
		if cu.Depth > maxDepth {
			maxDepth = cu.Depth
		}
	})
	// 100 -> 50 -> 25 -> 13：三次切分就到 ≤16，深度最多 3
	if maxDepth < 1 || maxDepth > 4 {
		t.Fatalf("最大深度 %d，超出预期", maxDepth)
	}
}

func TestSliceEmptyInput(t *testing.T) {
	if tiles := SliceXZ(0, 10, 16, nil); tiles != nil {
		t.Fatal("宽度 0 应返回 nil")
	}
	if n := CountCuts(0, 10, 16); n != 0 {
		t.Fatalf("宽度 0 的刀数应为 0，实际 %d", n)
	}
}

// -- 文件读取 ----------------------------------------------

// makeSchematic 造一个最小 .schematic（Java 大端 NBT + gzip）
func makeSchematic(t *testing.T, w, h, l int, blocks, data []byte, offX, offY, offZ int32) string {
	t.Helper()
	m := map[string]any{
		"Width":     int16(w),
		"Height":    int16(h),
		"Length":    int16(l),
		"Blocks":    blocks,
		"Data":      data,
		"WEOffsetX": offX,
		"WEOffsetY": offY,
		"WEOffsetZ": offZ,
	}
	raw, err := nbt.MarshalEncoding(m, nbt.BigEndian)
	if err != nil {
		t.Fatalf("构造 NBT 失败: %v", err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "test.schematic")
	if err := os.WriteFile(p, gz.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenMCEdit(t *testing.T) {
	// 2x1x2：(0,0,0)=stone, (1,0,1)=stone，其余空气
	blocks := []byte{1, 0, 0, 1}
	data := []byte{0, 0, 0, 0}
	p := makeSchematic(t, 2, 1, 2, blocks, data, -3, -2, -1)

	v, err := Open(p)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if v.Width != 2 || v.Height != 1 || v.Length != 2 {
		t.Fatalf("尺寸 %dx%dx%d", v.Width, v.Height, v.Length)
	}
	if v.Offset != [3]int{-3, -2, -1} {
		t.Fatalf("偏移 %v", v.Offset)
	}
	if got := v.Blocks(); got != 2 {
		t.Fatalf("方块数 %d，应为 2", got)
	}
	if v.Air(0, 0, 0) {
		t.Error("(0,0,0) 不该是空气")
	}
	// 布局 (y*Length + z)*Width + x -> (1,0,1) 落在 index 3
	if v.Air(1, 0, 1) {
		t.Error("(1,0,1) 不该是空气（索引布局应为 (y*L+z)*W+x）")
	}
	if !v.Air(1, 0, 0) {
		t.Error("(1,0,0) 应为空气")
	}
}

func TestOpenRejectsBadFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.schematic")
	os.WriteFile(p, []byte("not a schematic"), 0o644)
	if _, err := Open(p); err == nil {
		t.Fatal("垃圾数据应当报错")
	}
}

func TestFillBlockCountsSumsToTotal(t *testing.T) {
	// 造一个 40x2x40 的实心块，切完后各块方块数之和应等于总体积
	const w, h, l = 40, 2, 40
	blocks := make([]byte, w*h*l)
	for i := range blocks {
		blocks[i] = 1
	}
	p := makeSchematic(t, w, h, l, blocks, make([]byte, w*h*l), 0, 0, 0)
	v, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	tiles := SliceXZ(v.Width, v.Length, 16, nil)
	FillBlockCounts(v, tiles)

	var sum int64
	for _, tile := range tiles {
		sum += tile.Blocks
	}
	if sum != v.Blocks() {
		t.Fatalf("各块之和 %d ≠ 总体积 %d", sum, v.Blocks())
	}
	if v.Blocks() != int64(w*h*l) {
		t.Fatalf("总体积 %d，应为 %d", v.Blocks(), w*h*l)
	}
}

func TestVolumeIndexLayout(t *testing.T) {
	// 直接构造 Volume 验证索引换算
	v := &Volume{Width: 3, Height: 2, Length: 5, Palette: []string{"", "stone"}}
	v.Index = make([]int32, v.Width*v.Height*v.Length)
	v.Index[(1*5+3)*3+2] = 1 // y=1, z=3, x=2
	if !v.Air(2, 0, 3) {
		t.Error("y=0 应为空气")
	}
	if v.Air(2, 1, 3) {
		t.Error("y=1,z=3,x=2 应非空气")
	}
	if got := v.NameAt(2, 1, 3); got != "stone" {
		t.Errorf("名字 = %q", got)
	}
	if !reflect.ValueOf(v.Index).IsValid() {
		t.Fatal("unreachable")
	}
}
