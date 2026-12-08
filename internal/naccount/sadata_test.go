package naccount

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRenderSADataRoundTrip 钉住「按模板自己的设备重写 -> 逐字节还原」。
//
// 这条测试同时在守三件事：
//  1. 键序：官方 sa_data 的键是按字母排的，Go 的 map 序列化也按字母排，不能乱
//  2. 数字格式：ram/rom 是 1.6e10 这种大整数，走 float64 会变成 1.61875968e+10
//  3. 结尾换行：官方 sa_data 末尾带 \n
func TestRenderSADataRoundTrip(t *testing.T) {
	tpl, err := loadTemplate()
	if err != nil {
		t.Fatalf("模板加载失败: %v", err)
	}
	if !strings.HasSuffix(tpl.SAData, "\n") {
		t.Fatal("模板 sa_data 应以换行结尾（官方抓包就是这样）")
	}
	if got := renderSAData(tpl, Device{UDID: "b3e4c2da9ad55926"}); got != tpl.SAData {
		t.Fatalf("原地重写不一致\n got=%q\nwant=%q", got, tpl.SAData)
	}
}

// TestRenderSADataDeviceSwitch 换设备时只能改 udid / first_udid，其余字段原样。
func TestRenderSADataDeviceSwitch(t *testing.T) {
	tpl, err := loadTemplate()
	if err != nil {
		t.Fatalf("模板加载失败: %v", err)
	}
	// 邮箱链路那套设备（deviceEmail）
	const udid = "68D05D041E933D539226E4D6096247F5"
	got := renderSAData(tpl, Device{UDID: udid})

	var before, after map[string]any
	if err := json.Unmarshal([]byte(tpl.SAData), &before); err != nil {
		t.Fatalf("模板 sa_data 不是合法 JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(got), &after); err != nil {
		t.Fatalf("重写后的 sa_data 不是合法 JSON: %v", err)
	}
	if after["udid"] != udid || after["first_udid"] != udid {
		t.Fatalf("udid 没替换成设备值: udid=%v first_udid=%v", after["udid"], after["first_udid"])
	}
	if len(before) != len(after) {
		t.Fatalf("字段数变了: %d -> %d", len(before), len(after))
	}
	for k, v := range before {
		if k == "udid" || k == "first_udid" {
			continue
		}
		if after[k] != v {
			t.Fatalf("字段 %s 被改动: %v -> %v", k, v, after[k])
		}
	}
	if strings.Contains(got, "e+") {
		t.Fatalf("大整数被写成科学计数法: %s", got)
	}
	if !strings.HasSuffix(got, "\n") {
		t.Fatal("重写后丢了结尾换行")
	}
}

// TestTemplateHeaders 确认模板里带上了官方请求头（HAR 原文）。
func TestTemplateHeaders(t *testing.T) {
	tpl, err := loadTemplate()
	if err != nil {
		t.Fatalf("模板加载失败: %v", err)
	}
	if got := tpl.Headers["user-agent"]; got != "libhttpclient/1.0.0.0" {
		t.Fatalf("user-agent = %q", got)
	}
	if got := tpl.Headers["content-type"]; got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
	if got := tpl.Headers["accept-encoding"]; got != "gzip" {
		t.Fatalf("accept-encoding = %q", got)
	}
	// content-length 只做记录，不参与请求（由 net/http 按 body 实际长度写）
	if v, ok := tpl.Headers["content-length"]; !ok || !strings.Contains(v, "net/http") {
		t.Fatalf("content-length 应标注为自动生成，实际 %q", v)
	}
}
