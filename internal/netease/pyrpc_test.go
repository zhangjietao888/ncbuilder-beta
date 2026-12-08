package netease

import (
	"strings"
	"testing"
)

func TestSequenceSkipsMCPByDefault(t *testing.T) {
	names := NewPlan(true).Names()
	for _, n := range names {
		if n == "ClientLoadAddonsFinishedFromGac" {
			t.Fatal("跳过 MCP 时不该包含 ClientLoadAddonsFinishedFromGac")
		}
	}
	if len(names) != 5 {
		t.Fatalf("跳过 MCP 应有 5 包，实际 %d：%v", len(names), names)
	}
	// 顺序也要固定
	want := []string{"SyncUsingMod", "SyncVipSkinUUID", "GetLoadedInstances",
		"ArenaGamePlayerFinishLoad", "PlayerUiInit"}
	for i, w := range want {
		if names[i] != w {
			t.Fatalf("第 %d 包 = %q，应为 %q（顺序固定）", i+1, names[i], w)
		}
	}
}

func TestSequenceWithMCP(t *testing.T) {
	names := NewPlan(false).Names()
	if len(names) != 6 {
		t.Fatalf("不跳过应有 6 包，实际 %d", len(names))
	}
	found := false
	for i, n := range names {
		if n == "ClientLoadAddonsFinishedFromGac" {
			found = true
			if i != 2 {
				t.Errorf("ClientLoadAddonsFinishedFromGac 应在第 3 位，实际第 %d 位", i+1)
			}
		}
	}
	if !found {
		t.Fatal("不跳过时应包含 ClientLoadAddonsFinishedFromGac")
	}
}

func TestOnlyOneStepIsMCPRelated(t *testing.T) {
	plan := NewPlan(false)
	n := 0
	for _, s := range plan.Steps {
		if s.MCPRelated {
			n++
			if s.Name != "ClientLoadAddonsFinishedFromGac" {
				t.Errorf("MCP 相关包不该是 %q", s.Name)
			}
			if !s.Optional {
				t.Error("MCP 包应标记为可选（可省略）")
			}
		}
	}
	if n != 1 {
		t.Fatalf("MCP 相关包应恰好 1 个，实际 %d", n)
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	for _, s := range NewPlan(false).Steps {
		a := Render(s)
		b := Render(s)
		if string(a) != string(b) {
			t.Fatalf("%s 两次渲染不一致（字段顺序没稳定）", s.Name)
		}
		if len(a) < 4 {
			t.Fatalf("%s 载荷太短：%d 字节", s.Name, len(a))
		}
	}
}

func TestPlanStringMarksMCP(t *testing.T) {
	s := NewPlan(false).String()
	if !strings.Contains(s, "") {
		t.Error("计划文本应标记 MCP 相关包")
	}
	s2 := NewPlan(true).String()
	if strings.Contains(s2, "ClientLoadAddonsFinishedFromGac") {
		t.Error("跳过模式下计划里不该出现该包")
	}
	if !strings.Contains(s2, "省略") {
		t.Error("跳过模式下应说明省略了什么")
	}
}
