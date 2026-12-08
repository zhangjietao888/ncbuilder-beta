package main

import (
	"strings"
	"testing"
	"time"

	"nc/internal/building"
)

// 同一份蓝图导到不同落点，必须是两份独立的进度
func TestTileKeyIsolatesOrigin(t *testing.T) {
	a := tileKeyFor("load1", `C:\x\a.schematic`, [3]int{764345, -60, -872435})
	b := tileKeyFor("load1", `C:\x\a.schematic`, [3]int{764576, -60, 538592})
	if a == b {
		t.Fatalf("不同落点拿到同一个键：%s", a)
	}
	// 同落点必须稳定
	if a != tileKeyFor("load1", `C:\x\a.schematic`, [3]int{764345, -60, -872435}) {
		t.Fatal("同落点的键不稳定")
	}
	// 和旧算法也要隔离
	if tileKeyFor("load", `C:\x\a.schematic`, [3]int{1, 2, 3}) == tileKeyFor("load1", `C:\x\a.schematic`, [3]int{1, 2, 3}) {
		t.Fatal("两套算法的键撞了")
	}
	t.Logf("load1: %s", a)
}

// 2700x2700 按 64 整格切，应该是 43x43
func TestTileTotalFor(t *testing.T) {
	rects := building.MidSplitRects(2700, 2700, load1Tile)
	if len(rects) != 1849 {
		t.Fatalf("期望 1849 片，得到 %d", len(rects))
	}
	if got := tileTotalFor("load1", 2700, 2700); got != 1849 {
		t.Fatalf("tileTotalFor 期望 1849，得到 %d", got)
	}
	// 首片必须整 64
	r := rects[0]
	if r.X1-r.X0 != 64 || r.Z1-r.Z0 != 64 {
		t.Fatalf("首片不是 64x64：%+v", r)
	}
	// 最后一片取余数 12
	last := rects[len(rects)-1]
	if last.X1 != 2700 || last.X0 != 2688 {
		t.Fatalf("末片 X 范围不对：%+v", last)
	}
}

// 机器人坐标反推片号
func TestTileIndexAt(t *testing.T) {
	origin := [3]int{764345, -60, -872435}
	if got := tileIndexAt("load1", 2700, 2700, origin, origin[0]+10, origin[2]+10); got != 0 {
		t.Fatalf("左上角应在第 0 片，得到 %d", got)
	}
	// 第二列第一行：切块是 X 外层、Z 内层，所以是 0*43 + 1？不，X 先走
	// 2700/64 = 43 段 Z，所以 X+70 落在 X 段 1、Z 段 0 -> 1*43 + 0 = 43
	if got := tileIndexAt("load1", 2700, 2700, origin, origin[0]+70, origin[2]+10); got != 43 {
		t.Fatalf("X+70 应在第 43 片，得到 %d", got)
	}
	// 建筑外
	if got := tileIndexAt("load1", 2700, 2700, origin, origin[0]-50, origin[2]); got != -1 {
		t.Fatalf("建筑外应返回 -1，得到 %d", got)
	}
}

// advance 只累加，不能动 base / start，否则速度会归零
func TestProgressAdvance(t *testing.T) {
	p := &progress{total: 1000}
	p.setDone(100) // 续导起点
	base := p.base
	start := p.start
	time.Sleep(5 * time.Millisecond)
	for i := 0; i < 10; i++ {
		p.advance(20)
	}
	if p.done != 300 {
		t.Fatalf("done 期望 300，得到 %d", p.done)
	}
	if p.base != base {
		t.Fatalf("advance 改了 base：%d -> %d", base, p.base)
	}
	if !p.start.Equal(start) {
		t.Fatal("advance 重置了 start，速度会被归零")
	}
	if p.done-p.base != 200 {
		t.Fatalf("本会话增量期望 200，得到 %d", p.done-p.base)
	}
	// 上限钳制
	p.advance(999999)
	if p.done != p.total {
		t.Fatalf("advance 没把 done 钳到 total：%d", p.done)
	}
}

// setDone 本身就是"重置基准"，文档化它的语义防止再被误用
func TestSetDoneResetsBaseline(t *testing.T) {
	p := &progress{total: 1000}
	p.advance(50)
	p.setDone(400)
	if p.base != 400 || p.done != 400 {
		t.Fatalf("setDone 应同时把 base/done 设成 400，得到 base=%d done=%d", p.base, p.done)
	}
}

// 进服等待默认 10 秒
func TestJoinDelayDefault(t *testing.T) {
	t.Setenv("NC_JOIN_DELAY_MS", "")
	got := joinDelayFromEnv()
	if got != 10*time.Second {
		t.Fatalf("默认等待期望 10s，得到 %v", got)
	}
}

// 环境变量能覆盖进服等待
func TestJoinDelayEnv(t *testing.T) {
	t.Setenv("NC_JOIN_DELAY_MS", "3000")
	if got := joinDelayFromEnv(); got != 3*time.Second {
		t.Fatalf("期望 3s，得到 %v", got)
	}
}

// 续导默认倒推 3 片，且不会退成负数
func TestApplyBackoff(t *testing.T) {
	t.Setenv("NC_RELOAD_BACKOFF_TILES", "")
	if s, b := applyBackoff(10); s != 7 || b != 3 {
		t.Fatalf("start=10 期望 (7,3)，得到 (%d,%d)", s, b)
	}
	if s, b := applyBackoff(2); s != 0 || b != 2 {
		t.Fatalf("start=2 期望 (0,2)，得到 (%d,%d)", s, b)
	}
	if s, b := applyBackoff(0); s != 0 || b != 0 {
		t.Fatalf("start=0 期望 (0,0)，得到 (%d,%d)", s, b)
	}
	t.Setenv("NC_RELOAD_BACKOFF_TILES", "0")
	if s, b := applyBackoff(10); s != 10 || b != 0 {
		t.Fatalf("关闭回退时期望 (10,0)，得到 (%d,%d)", s, b)
	}
	t.Setenv("NC_RELOAD_BACKOFF_TILES", "7")
	if s, b := applyBackoff(10); s != 3 || b != 7 {
		t.Fatalf("回退 7 期望 (3,7)，得到 (%d,%d)", s, b)
	}
}

// load1 永远从 0 开始，reload1 才用存档片数
func TestResumeStart(t *testing.T) {
	if got := resumeStart(false, 11); got != 0 {
		t.Fatalf("load1 应该从 0 开始，得到 %d", got)
	}
	if got := resumeStart(true, 11); got != 11 {
		t.Fatalf("reload1 应该用存档 11，得到 %d", got)
	}
	if got := resumeStart(true, -5); got != 0 {
		t.Fatalf("负值应钳到 0，得到 %d", got)
	}
}

// 自动续导只在"导入被异常断开"时触发
func TestShouldAutoResume(t *testing.T) {
	cp := &importCheckpoint{File: `C:\a.schematic`, Server: "10000000"}
	// 正常情况：异常断开 + 断点在身 + 同服 -> 触发
	if !shouldAutoResume(true, cp, "10000000") {
		t.Fatal("异常断开应触发自动续导")
	}
	// 没有异常断开（用户自己停的、或只是残留断点）-> 不触发
	if shouldAutoResume(false, cp, "10000000") {
		t.Fatal("非异常断开不该触发")
	}
	// 换服 -> 不触发
	if shouldAutoResume(true, cp, "40012345") {
		t.Fatal("换服不该触发")
	}
	// 没有断点 -> 不触发
	if shouldAutoResume(true, nil, "10000000") {
		t.Fatal("没有断点不该触发")
	}
}

// reload1 的两个前提：有任务在身 + 是同一个服务器
func TestCheckpointUsable(t *testing.T) {
	// 没有断点 -> 不能续导
	if ok, why := checkpointUsable(nil, "10000000"); ok || why == "" {
		t.Fatalf("空断点应拒绝，得到 ok=%v why=%q", ok, why)
	}
	if ok, _ := checkpointUsable(&importCheckpoint{}, "10000000"); ok {
		t.Fatal("没有文件的断点应拒绝")
	}
	// 同服 -> 允许
	cp := &importCheckpoint{File: `C:\a.schematic`, Server: "10000000"}
	if ok, _ := checkpointUsable(cp, "10000000"); !ok {
		t.Fatal("同服应允许")
	}
	// 换服 -> 拒绝，并说明两边服号
	ok, why := checkpointUsable(cp, "40012345")
	if ok || !strings.Contains(why, "10000000") || !strings.Contains(why, "40012345") {
		t.Fatalf("换服应拒绝并提示服号，得到 ok=%v why=%q", ok, why)
	}
	// 老断点没记服务器 -> 允许但提示
	ok, why = checkpointUsable(&importCheckpoint{File: `C:\a.schematic`}, "10000000")
	if !ok || why == "" {
		t.Fatalf("无服务器信息应放行并提示，得到 ok=%v why=%q", ok, why)
	}
}

// 续导速度继承：命令行 > 断点 > 默认
func TestInheritRate(t *testing.T) {
	cp := &importCheckpoint{Rate: 12000}
	// 命令行给了 -> 用命令行的，不继承
	if r, ok := inheritRate(20000, cp); r != 20000 || ok {
		t.Fatalf("命令行优先失败：%v %v", r, ok)
	}
	// 命令行没给 -> 继承断点
	if r, ok := inheritRate(0, cp); r != 12000 || !ok {
		t.Fatalf("断点继承失败：%v %v", r, ok)
	}
	// 断点没记速度 -> 保持 0（走默认 18000）
	if r, ok := inheritRate(0, &importCheckpoint{}); r != 0 || ok {
		t.Fatalf("断点无速度时不该继承：%v %v", r, ok)
	}
	if r, ok := inheritRate(0, nil); r != 0 || ok {
		t.Fatalf("无断点时不该继承：%v %v", r, ok)
	}
}

// 命令里给了速度就不再受 18000 限制，但上限就是这个数
func TestResolveMaxRate(t *testing.T) {
	t.Setenv("NC_LOAD1_MAX_RATE", "")
	if r, src := resolveMaxRate(0); r != 18000 || src != "默认" {
		t.Fatalf("无参数应 18000/默认，得到 %v/%s", r, src)
	}
	// 参数超过 18000：不被默认值压住
	if r, src := resolveMaxRate(30000); r != 30000 || src != "命令参数" {
		t.Fatalf("参数 30000 应生效，得到 %v/%s", r, src)
	}
	// 参数小于 18000：也以参数为准
	if r, _ := resolveMaxRate(9000); r != 9000 {
		t.Fatalf("参数 9000 应生效，得到 %v", r)
	}
	// 没参数时环境变量生效
	t.Setenv("NC_LOAD1_MAX_RATE", "25000")
	if r, src := resolveMaxRate(0); r != 25000 || src != "NC_LOAD1_MAX_RATE" {
		t.Fatalf("环境变量应生效，得到 %v/%s", r, src)
	}
	// 参数优先于环境变量
	if r, _ := resolveMaxRate(40000); r != 40000 {
		t.Fatalf("参数应压过环境变量，得到 %v", r)
	}
}

// 命令末尾那个数字 = 本次导入速度
func TestParseLoadTail(t *testing.T) {
	// 只有坐标
	rest, o, sp, ok := parseLoadTail([]string{"a.schem", "764345", "-60", "-872435"})
	if !ok || o != [3]int{764345, -60, -872435} || sp != 0 || len(rest) != 1 {
		t.Fatalf("纯坐标解析错：rest=%v o=%v sp=%v ok=%v", rest, o, sp, ok)
	}
	// 坐标 + 速度
	rest, o, sp, ok = parseLoadTail([]string{"a.schem", "764345", "-60", "-872435", "12000"})
	if !ok || o != [3]int{764345, -60, -872435} || sp != 12000 || len(rest) != 1 || rest[0] != "a.schem" {
		t.Fatalf("坐标+速度解析错：rest=%v o=%v sp=%v ok=%v", rest, o, sp, ok)
	}
	// set + 坐标 + 速度
	rest, o, sp, ok = parseLoadTail([]string{"a.schem", "set", "100", "20", "300", "9000"})
	if !ok || o != [3]int{100, 20, 300} || sp != 9000 || len(rest) != 2 {
		t.Fatalf("set 情形解析错：rest=%v o=%v sp=%v ok=%v", rest, o, sp, ok)
	}
	// 小数速度
	_, _, sp, ok = parseLoadTail([]string{"a.schem", "1", "2", "3", "8000.5"})
	if !ok || sp != 8000.5 {
		t.Fatalf("小数速度解析错：sp=%v", sp)
	}
	// 没有数字 -> 不算坐标
	if _, _, _, ok = parseLoadTail([]string{"a.schem"}); ok {
		t.Fatal("没有坐标不该返回 ok")
	}
}

// 片间间隔默认 0（已取消），需要时用环境变量加回来
func TestTileGap(t *testing.T) {
	// 默认 400ms：片与片之间留一点间隙，能显著减少服务端周期性掐断（重连次数下降）
	t.Setenv("NC_LOAD1_TILE_GAP_MS", "")
	if got := tileGapFromEnv(); got != 400*time.Millisecond {
		t.Fatalf("默认应为 400ms，得到 %v", got)
	}
	t.Setenv("NC_LOAD1_TILE_GAP_MS", "0")
	if got := tileGapFromEnv(); got != 0 {
		t.Fatalf("显式 0 应为 0，得到 %v", got)
	}
	t.Setenv("NC_LOAD1_TILE_GAP_MS", "1500")
	if got := tileGapFromEnv(); got != 1500*time.Millisecond {
		t.Fatalf("期望 1.5s，得到 %v", got)
	}
}
