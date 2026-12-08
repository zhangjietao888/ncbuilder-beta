package dial

// 告示牌写入链路的单元测试：动作序列 + 字段 + OpenSign 依赖。
//
// 断言要点（都是线上踩过的坑）：
//   - 点击前必须先 tp 到方块旁（服务端校验触及距离）
//   - 交互本体挂在 PlayerAuthInput 上（InputFlagPerformItemInteraction）
//   - 没有 OpenSign 就不能发 BlockActorData（发了也会被丢弃）
//   - BlockActorData 的坐标必须是目标坐标，结构是 FrontText/BackText 复合体

import (
	"bytes"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func testPos() protocol.BlockPos { return protocol.BlockPos{23, 2, 3} }

// TestWriteSignTextSequence 一次成功写入：tp -> 空手 -> 点击(3 面各一) -> BlockActorData
func TestWriteSignTextSequence(t *testing.T) {
	c, f := newFakeDialConn(t)
	pos := testPos()

	// 服务端：每次带交互的 PlayerAuthInput 就回一条 OpenSign
	// （第一次当正面、第二次当背面，模拟站在正面一侧点两次的情形）
	var clicks int
	f.onWrite = func(conn *Conn, pk packet.Packet) {
		auth, ok := pk.(*packet.PlayerAuthInput)
		if !ok || !auth.InputData.Load(packet.InputFlagPerformItemInteraction) {
			return
		}
		clicks++
		if auth.ItemInteractionData.BlockPosition != pos {
			t.Errorf("交互坐标不对：%v", auth.ItemInteractionData.BlockPosition)
		}
		// 第一次点击时服务端说是正面，之后都是背面（模拟换到另一面）
		sendOpenSign(conn, pos, clicks == 1)
	}

	if err := c.WriteSignText(pos, "永恒", ""); err != nil {
		t.Fatalf("WriteSignText 失败: %v", err)
	}

	// (1) 先 tp：命令里必须带 tp 到方块旁（不是原地点击）
	if missing := f.missingCommands("tp "); len(missing) > 0 {
		t.Errorf("缺少命令 %v（点击前必须先传送到方块旁）", missing)
	}
	// (2) 空手
	if missing := f.missingCommands("replaceitem entity @s slot.hotbar 0 air"); len(missing) > 0 {
		t.Errorf("缺少命令 %v", missing)
	}
	// (3) 点击序列：StartItemUseOn -> PlayerAuthInput(交互) -> InventoryTransaction -> StopItemUseOn
	var sawStart, sawStop, sawTxn bool
	for _, pk := range f.packets() {
		if isPlayerAction(pk, protocol.PlayerActionStartItemUseOn) {
			sawStart = true
		}
		if isPlayerAction(pk, protocol.PlayerActionStopItemUseOn) {
			sawStop = true
		}
		if _, ok := pk.(*packet.InventoryTransaction); ok {
			sawTxn = true
		}
	}
	if !sawStart || !sawStop || !sawTxn {
		t.Errorf("点击序列不完整：start=%v stop=%v txn=%v", sawStart, sawStop, sawTxn)
	}
	// (4) 交互本体：ClickBlock + 坐标 + 触发了 ItemInteraction 位
	acts := f.interactions()
	if len(acts) == 0 {
		t.Fatal("没有任何挂在 PlayerAuthInput 上的交互（服务端不会处理）")
	}
	for _, a := range acts {
		if a.ActionType != protocol.UseItemActionClickBlock {
			t.Errorf("ActionType = %d，应为 ClickBlock", a.ActionType)
		}
		if a.BlockPosition != pos {
			t.Errorf("BlockPosition = %v，应为 %v", a.BlockPosition, pos)
		}
	}
	// (5) 两次 BlockActorData（正反各一次），坐标与文字都要对
	bads := f.collect(isBlockActorDataAt(pos))
	if len(bads) == 0 {
		t.Fatal("没有发 BlockActorData")
	}
	for _, pk := range bads {
		bad := pk.(*packet.BlockActorData)
		if id, _ := bad.NBTData["id"].(string); id != "Sign" {
			t.Errorf("id = %q，应为 Sign", id)
		}
		if got, want := bad.NBTData["x"], int32(pos.X()); got != want {
			t.Errorf("x = %v，应为 %v", got, want)
		}
		front, _ := bad.NBTData["FrontText"].(map[string]any)
		if front == nil {
			t.Fatalf("缺 FrontText：%v", bad.NBTData)
		}
		if front["Text"] != "永恒" {
			t.Errorf("FrontText.Text = %v，应为 永恒", front["Text"])
		}
	}
	// (6) 顺序：BlockActorData 必须在点击之后
	idxClick, idxData := -1, -1
	for i, pk := range f.packets() {
		if idxClick < 0 && isAuthInput(pk) {
			idxClick = i
		}
		if idxData < 0 && isBlockActorDataAt(pos)(pk) {
			idxData = i
		}
	}
	if idxClick < 0 || idxData < 0 || idxData < idxClick {
		t.Errorf("顺序不对：clicks=%d blockActorData=%d", idxClick, idxData)
	}
}

// TestWriteSignFailsWithoutOpenSign 服务端不回 OpenSign 时必须报错，且不能发 BlockActorData。
func TestWriteSignFailsWithoutOpenSign(t *testing.T) {
	c, f := newFakeDialConn(t)
	pos := testPos()
	// 服务端什么也不回
	f.onWrite = nil

	err := c.WriteSignText(pos, "永恒", "")
	if err == nil {
		t.Fatal("没有 OpenSign 时应当报错")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("OpenSign")) {
		t.Errorf("错误信息应提到 OpenSign：%v", err)
	}
	if n := f.count(isBlockActorDataAt(pos)); n != 0 {
		t.Errorf("没有授权时不应发 BlockActorData，实际发了 %d 条", n)
	}
	// 第一个面点 signFaceAttempts 次，再逐面各一次
	wantClicks := signFaceAttempts + 3
	if n := len(f.interactions()); n != wantClicks {
		t.Errorf("点击次数 = %d，应为 %d（每面重试）", n, wantClicks)
	}
}

// TestWriteSignRetriesUntilOpenSign 第一次点击没回 OpenSign，第二次回了 -> 应成功。
func TestWriteSignRetriesUntilOpenSign(t *testing.T) {
	c, f := newFakeDialConn(t)
	pos := testPos()
	var clicks int
	f.onWrite = func(conn *Conn, pk packet.Packet) {
		auth, ok := pk.(*packet.PlayerAuthInput)
		if !ok || !auth.InputData.Load(packet.InputFlagPerformItemInteraction) {
			return
		}
		clicks++
		if clicks >= 2 {
			sendOpenSign(conn, pos, clicks == 2)
		}
	}
	if err := c.WriteSignText(pos, "爱", ""); err != nil {
		t.Fatalf("重试后应当成功: %v", err)
	}
	if clicks < 2 {
		t.Errorf("点击次数 = %d，应 >= 2", clicks)
	}
	if n := f.count(isBlockActorDataAt(pos)); n == 0 {
		t.Error("拿到 OpenSign 之后应当回 BlockActorData")
	}
}

// TestWriteSignIgnoresOtherPositions 别的坐标的 OpenSign 不能算数。
func TestWriteSignIgnoresOtherPositions(t *testing.T) {
	c, f := newFakeDialConn(t)
	pos := testPos()
	other := protocol.BlockPos{pos.X() + 1, pos.Y(), pos.Z()}
	var clicks int
	f.onWrite = func(conn *Conn, pk packet.Packet) {
		auth, ok := pk.(*packet.PlayerAuthInput)
		if !ok || !auth.InputData.Load(packet.InputFlagPerformItemInteraction) {
			return
		}
		clicks++
		// 一直只回「别的告示牌」
		sendOpenSign(conn, other, true)
	}
	if err := c.WriteSignText(pos, "x", ""); err == nil {
		t.Fatal("只收到其它坐标的 OpenSign 时应当报错")
	}
	if n := f.count(isBlockActorDataAt(pos)); n != 0 {
		t.Errorf("不应向目标坐标发 BlockActorData，实际 %d 条", n)
	}
}

// TestSignNBTShape 检查告示牌 NBT 的形状（1.20+ 结构）与底稿属性继承。
func TestSignNBTShape(t *testing.T) {
	pos := protocol.BlockPos{-5, 70, 12}
	base := map[string]any{
		"id":        "Sign",
		"isMovable": uint8(1),
		"IsWaxed":   uint8(1),
		"FrontText": map[string]any{
			"SignTextColor":  int32(-816214),
			"IgnoreLighting": int8(1),
		},
	}
	nbt := signNBT(pos, "永恒", "爱", base)

	for _, k := range []string{"id", "isMovable", "x", "y", "z", "FrontText", "BackText"} {
		if _, ok := nbt[k]; !ok {
			t.Errorf("缺字段 %s", k)
		}
	}
	if nbt["x"] != int32(-5) || nbt["y"] != int32(70) || nbt["z"] != int32(12) {
		t.Errorf("坐标没改写成目标坐标：%v %v %v", nbt["x"], nbt["y"], nbt["z"])
	}
	// 涂蜡标记必须被剥掉：涂蜡告示牌不可编辑，写回去会让另一侧再也改不了
	if _, ok := nbt["IsWaxed"]; ok {
		t.Errorf("IsWaxed 应被剥掉，实际还在：%v", nbt["IsWaxed"])
	}
	front := nbt["FrontText"].(map[string]any)
	if front["Text"] != "永恒" {
		t.Errorf("FrontText.Text = %v", front["Text"])
	}
	if front["SignTextColor"] != int32(-816214) {
		t.Errorf("颜色没继承：%v", front["SignTextColor"])
	}
	// int8 必须归一化成 uint8，否则 gophertunnel 编码会 panic
	if _, ok := front["IgnoreLighting"].(uint8); !ok {
		t.Errorf("IgnoreLighting 类型 = %T，应为 uint8", front["IgnoreLighting"])
	}
	// 四行以外的默认字段要补齐
	for _, k := range []string{"HideGlow", "PersistFormatting", "TextOwner"} {
		if _, ok := front[k]; !ok {
			t.Errorf("FrontText 缺默认字段 %s", k)
		}
	}
	back := nbt["BackText"].(map[string]any)
	if back["Text"] != "爱" {
		t.Errorf("BackText.Text = %v", back["Text"])
	}
}

// TestNormalizeSignNBTUpgradesLegacy 旧格式（单 Text 字符串）要升级成 FrontText/BackText。
func TestNormalizeSignNBTUpgradesLegacy(t *testing.T) {
	pos := protocol.BlockPos{1, 2, 3}
	nbt := normalizeSignNBT(pos, map[string]any{
		"id":   "Sign",
		"Text": "第一行\n第二行",
	})
	front, ok := nbt["FrontText"].(map[string]any)
	if !ok {
		t.Fatalf("没升级成 FrontText：%v", nbt)
	}
	if front["Text"] != "第一行\n第二行" {
		t.Errorf("文字没迁移：%v", front["Text"])
	}
	if _, ok := nbt["BackText"]; !ok {
		t.Error("缺 BackText")
	}
	if _, ok := nbt["Text"]; ok {
		t.Error("旧字段 Text 应被清掉")
	}
}

// TestOpenSignWireIsVarintNotFixedInt32 回归测试：
//
// 曾经在 PacketFunc 里按「3xint32 小端 + bool」解析 OpenSign 原始载荷，
// 结果永远对不上坐标（BlockPos 在协议里是 varint 编码的 UBlockPos）。
// 这条测试把当时的假设写死：小坐标的载荷只有 4 字节，而固定 4 字节解要读 13 字节。
func TestOpenSignWireIsVarintNotFixedInt32(t *testing.T) {
	pos := protocol.BlockPos{23, 2, 3}
	body := bytes.Buffer{}
	w := protocol.NewWriter(&body, 0)
	payload := packet.OpenSign{Position: pos, FrontSide: true}
	payload.Marshal(w)
	raw := body.Bytes()

	// 正确解：UBlockPos(varint, varint, varint) + bool
	r := protocol.NewReader(bytes.NewReader(raw), 0, false)
	var got protocol.BlockPos
	var front bool
	r.UBlockPos(&got)
	r.Bool(&front)
	if got != pos || !front {
		t.Fatalf("varint 解码失败：%v front=%v", got, front)
	}

	// 老实现假设的是「3xint32 小端 + bool」= 13 字节；实际只有 4 字节，
	// 说明当时那段按固定宽度解析的代码读到的是后面别的内容（必然错位）。
	if len(raw) != 4 {
		t.Fatalf("varint 载荷长度 = %d，应为 4（23/2/3 各 1 字节 + bool）", len(raw))
	}
	if len(raw) >= 13 {
		t.Error("载荷长度 >= 13，固定 int32 假设就成立了，这条回归测试的前提要重写")
	}
	// 反过来：把 varint 载荷当固定 int32 解，得到的 x 必然不是 23
	legacyX := int32(uint32(raw[0]) | uint32(raw[1])<<8 | uint32(raw[2])<<16)
	if legacyX == pos.X() {
		t.Errorf("按固定 int32 解竟然也对（%d），前提失效", legacyX)
	}
}

// TestClickBlockAimsBeforeClick 点击前必须先把位置/朝向同步好。
func TestClickBlockAimsBeforeClick(t *testing.T) {
	c, f := newFakeDialConn(t)
	c.SetPosition(0, 64, 0)
	pos := protocol.BlockPos{10, 64, 10}
	if err := c.ClickBlock(pos, 3); err != nil {
		t.Fatalf("ClickBlock 失败: %v", err)
	}
	// 发过 tp 命令（standAndAim）
	if missing := f.missingCommands("tp "); len(missing) > 0 {
		t.Errorf("缺少 tp 命令：%v", missing)
	}
	// 交互里带的是「tp 之后」的位置，不是旧位置
	acts := f.interactions()
	if len(acts) == 0 {
		t.Fatal("没有交互")
	}
	got := acts[len(acts)-1].Position
	if got[0] == 0 && got[2] == 0 {
		t.Errorf("交互位置还是旧坐标 (%.1f,%.1f,%.1f)，说明没同步 SetPosition", got[0], got[1], got[2])
	}
	if acts[len(acts)-1].BlockFace != 3 {
		t.Errorf("BlockFace = %d，应为 3", acts[len(acts)-1].BlockFace)
	}
	// 位置上报循环开过：PlayerAuthInput 不止一条（交互那条 + 心跳）
	time.Sleep(80 * time.Millisecond)
	c.stopPositionSync()
	if n := f.count(isAuthInput); n < 2 {
		t.Errorf("PlayerAuthInput 只有 %d 条，位置同步似乎没跑", n)
	}
}

// TestVerifySignTextReadsActorCache 「跑远再回来 + 读方块实体」这条验证路：
// 服务端重推的 BlockActorData 要能被解出来，并与期望文字比对。
func TestVerifySignTextReadsActorCache(t *testing.T) {
	// 把用户配置目录指到临时目录，避免污染真实的 %APPDATA%\nc\actorcache.jsonl
	t.Setenv("AppData", t.TempDir())
	c, _ := newFakeDialConn(t)
	pos := protocol.BlockPos{9001, 77, 9001}
	pushActorData(t, pos, "永恒")

	ok, err := c.VerifySignText(pos, "永恒")
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	if !ok {
		t.Error("读回的文字应当与预期一致")
	}
	// 期望值不同 -> 必须判为不一致
	ok2, err := c.VerifySignText(pos, "别的")
	if err != nil {
		t.Fatalf("第二次读回失败: %v", err)
	}
	if ok2 {
		t.Error("文字不一致时不该判成功")
	}
	// 从没推过的坐标 -> 报错（区别于「写了但不对」）
	if _, err := c.VerifySignText(protocol.BlockPos{1, 1, 1}, "x"); err == nil {
		t.Error("没有方块实体数据时应当报错")
	}
}

// pushActorData 模拟服务端推一条 BlockActorData（位置 + 网络小端 NBT）
//
// 布局与 parseBlockActorData 一致：3 个 varint32（y 按有符号 zigzag 解）+ NBT。
func pushActorData(t *testing.T, pos protocol.BlockPos, text string) {
	t.Helper()
	m := map[string]any{
		"id":        "Sign",
		"isMovable": uint8(1),
		"x":         int32(pos.X()),
		"y":         int32(pos.Y()),
		"z":         int32(pos.Z()),
		"FrontText": map[string]any{
			"Text":          text,
			"SignTextColor": int32(-16777216),
		},
	}
	buf := bytes.Buffer{}
	w := protocol.NewWriter(&buf, 0)
	x, y, z := pos.X(), pos.Y(), pos.Z()
	w.Varint32(&x)
	w.Varint32(&y)
	w.Varint32(&z)
	w.NBT(&m, nbt.NetworkLittleEndian)
	cacheActorPacket(packet.IDBlockActorData, buf.Bytes())
}
