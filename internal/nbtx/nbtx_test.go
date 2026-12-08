package nbtx

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

// 常见 SNBT 样本：覆盖类型后缀、嵌套 compound、list、数组、转义引号
var snbtSamples = []string{
	`{Name:"minecraft:stone",Count:1b}`,
	`{a:1b,b:2s,c:3,d:4L,e:1.5f,f:2.5d,g:"str"}`,
	`{list:[{x:1},{x:2}],nums:[1,2,3]}`,
	`{arr:[I;1,2,3],larr:[L;4L,5L]}`,
	`{nested:{deep:{val:1b}},empty:{}}`,
	`{quote:'he said "hi"',nl:"a\nb"}`,
	`{}`,
}

func TestParseSNBTRoundTrip(t *testing.T) {
	for _, s := range snbtSamples {
		v, err := ParseSNBT(s)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", s, err)
		}
		back, err := ToSNBT(v)
		if err != nil {
			t.Fatalf("渲染 %s 失败: %v", s, err)
		}
		// 再解析一遍，两次的树必须一致（不比较文本，因为格式会规范ised）
		v2, err := ParseSNBT(back)
		if err != nil {
			t.Fatalf("二次解析 %s（原文 %s）失败: %v", back, s, err)
		}
		if !reflect.DeepEqual(v, v2) {
			t.Fatalf("round trip 后结构不一致\n原文: %s\n中间: %s\n%v\n%v", s, back, v, v2)
		}
	}
}

func TestParseSNBTTypes(t *testing.T) {
	v, err := ParseSNBT(`{b:1b,s:2s,i:3,l:4L,f:1.5f,d:2.5d,str:"x"}`)
	if err != nil {
		t.Fatal(err)
	}
	m := v.(map[string]any)
	checks := map[string]string{
		"b": "uint8", "s": "int16", "i": "int32", "l": "int64",
		"f": "float32", "d": "float64", "str": "string",
	}
	for k, want := range checks {
		got := reflect.TypeOf(m[k]).Kind().String()
		if got != want {
			t.Errorf("%s 的类型是 %s（%T），应为 %s", k, got, m[k], want)
		}
	}
}

// ToSNBT 的输出必须能被 ParseSNBT 读回 -- 包括 int 数组。
// Tnze 会把 int 数组写成 [I;1I,2I]，而它自己不认这个后缀，
// 不做归一化的话「渲染再解析」直接失败。
func TestIntArrayOutputIsParseable(t *testing.T) {
	v, err := ParseSNBT(`{arr:[I;1,2,3]}`)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	text, err := ToSNBT(v)
	if err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	if strings.Contains(text, "1I") || strings.Contains(text, "2I") {
		t.Errorf("输出里还带着 I 后缀: %s", text)
	}
	if _, err := ParseSNBT(text); err != nil {
		t.Fatalf("输出无法被读回: %v （输出：%s）", err, text)
	}
}

func TestParseSNBTRejectsGarbage(t *testing.T) {
	for _, bad := range []string{`{a:`, `[1,`, `{a:1b`, `{"a":}`} {
		if _, err := ParseSNBT(bad); err == nil {
			t.Errorf("%q 应当解析失败", bad)
		}
	}
}

// 裸 token 在 SNBT 里是合法的「无引号字符串」，不是语法错误。
// 这条测试固定住这个认知，避免以后把它误当异常。
func TestParseSNBTBareString(t *testing.T) {
	v, err := ParseSNBT(`stone`)
	if err != nil {
		t.Fatalf("裸字符串应当合法: %v", err)
	}
	if s, ok := v.(string); !ok || s != "stone" {
		t.Fatalf("裸字符串解析结果 = %v (%T)", v, v)
	}
}

// Tnze/go-mc v1.20.2 的坑：L 数组元素必须带 L 后缀。
func TestLongArrayNeedsSuffix(t *testing.T) {
	if _, err := ParseSNBT(`[L;4,5]`); err == nil {
		t.Error("按当前库的行为，[L;4,5] 应当失败（不带后缀）")
	}
	v, err := ParseSNBT(`[L;4L,5L]`)
	if err != nil {
		t.Fatalf("[L;4L,5L] 应当成功: %v", err)
	}
	// gophertunnel 会把它解成定长数组 [N]int64，所以用反射判断，不写死具体类型
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Array && rv.Kind() != reflect.Slice {
		t.Fatalf("解析结果不是数组/切片: %T", v)
	}
	if rv.Len() != 2 || rv.Index(0).Int() != 4 || rv.Index(1).Int() != 5 {
		t.Fatalf("数组内容不对: %v", v)
	}
	// I/B 数组不带后缀是合法的
	if _, err := ParseSNBT(`[I;1,2,3]`); err != nil {
		t.Errorf("[I;1,2,3] 应当成功: %v", err)
	}
	if _, err := ParseSNBT(`[B;1b,2b]`); err != nil {
		t.Errorf("[B;1b,2b] 应当成功: %v", err)
	}
}

func TestNetworkLERoundTrip(t *testing.T) {
	v, err := ParseSNBT(`{Name:"minecraft:diamond_sword",Count:1b,Damage:0s,tag:{Enchantments:[{id:9s,lvl:5s}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	bin, err := EncodeNetworkLE(v)
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	if len(bin) == 0 {
		t.Fatal("编码结果为空")
	}
	back, err := DecodeNetworkLE(bin)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if !reflect.DeepEqual(v, back) {
		t.Fatalf("网络 NBT round trip 不一致\n%v\n%v", v, back)
	}
}

func TestNetworkLEToSNBT(t *testing.T) {
	original := `{a:1b,b:"hello"}`
	v, _ := ParseSNBT(original)
	bin, err := EncodeNetworkLE(v)
	if err != nil {
		t.Fatal(err)
	}
	text, err := NetworkLEToSNBT(bin)
	if err != nil {
		t.Fatalf("转换失败: %v", err)
	}
	if !strings.Contains(text, "hello") || !strings.Contains(text, "a") {
		t.Errorf("SNBT 输出不含预期内容: %s", text)
	}
	// 再走回去必须等价
	v2, err := ParseSNBT(text)
	if err != nil {
		t.Fatalf("回解析失败: %v (%s)", err, text)
	}
	if !reflect.DeepEqual(v, v2) {
		t.Fatalf("往返不一致\n%v\n%v", v, v2)
	}
}

func TestSNBTToNetworkLE(t *testing.T) {
	bin, err := SNBTToNetworkLE(`{x:1}`)
	if err != nil {
		t.Fatalf("转换失败: %v", err)
	}
	v, err := DecodeNetworkLE(bin)
	if err != nil {
		t.Fatalf("解回来失败: %v (hex=%s)", err, hex.EncodeToString(bin))
	}
	if v.(map[string]any)["x"] != int32(1) {
		t.Errorf("x = %v (%T)", v.(map[string]any)["x"], v.(map[string]any)["x"])
	}
}

func TestDecodeRejectsRandomBytes(t *testing.T) {
	if _, err := DecodeNetworkLE([]byte{0xff, 0xff, 0xff}); err == nil {
		t.Fatal("乱码应当解析失败")
	}
}
