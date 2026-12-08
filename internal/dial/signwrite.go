package dial

// 告示牌文字写入 -- 走官方客户端的正规链路。
//
// 为什么不能直接发 BlockActorData
// ------------------------------
// 服务端（BDS）对告示牌的方块实体数据有**编辑授权**：只有当这个玩家当前正在
// 编辑这块告示牌时，它才把 BlockActorData 里的 FrontText / BackText 写进世界。
// 凭空发一条 BlockActorData 会被整条丢弃 -- 表现就是「方块在、文字全空」。
//
// 授权是点击换来的：
//
//	ClickBlock(告示牌)  -> 服务端 OpenSign{Position, FrontSide}
//	（此时客户端拿到编辑权）
//	BlockActorData{整块 NBT}  -> 只改被编辑那一侧，另一侧保留原值
//
// 编辑另一侧要再点一次（服务端会按你点的面决定 FrontSide）。
//
// 所以本文件的流程是：空手 -> 站到方块旁对准 -> 点击 -> 等 OpenSign ->
// 立刻回 BlockActorData -> 换一面再来一次。等不到 OpenSign 说明点击没被认，
// 会按 1.5s x 2 次重试，并换面再试（服务端会用 FrontSide 告诉我们点的是哪一面）。

import (
	"fmt"
	"os"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// signFaceAttempts 每个面最多点几次（含首次）
const signFaceAttempts = 2

// 读回验证的时序（单元测试里会调小）
var (
	verifyFarSleep  = 600 * time.Millisecond
	verifyBackSleep = 1500 * time.Millisecond
	verifyTimeout   = 3 * time.Second
)

// WriteSignText 给 (pos) 的告示牌写正反面文字。
//
// 内部自己完成：清手 -> 对准 -> 点击 -> 等 OpenSign -> 回 BlockActorData -> 换面再来。
// front / back 都写（空串表示这一面写成空）。
func (c *Conn) WriteSignText(pos protocol.BlockPos, front, back string) error {
	return c.WriteSign(pos, front, back, nil)
}

// WriteSign 同 WriteSignText，但可以带一份「原始 NBT」作为底稿。
//
// 底稿用来保留颜色 / 是否涂蜡 / 实体 id（悬挂告示牌的 id 是 HangingSign）等
// 与文字无关的属性；坐标与两侧文字一律以本次参数为准。
func (c *Conn) WriteSign(pos protocol.BlockPos, front, back string, base map[string]any) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	c.startPositionSync()
	defer c.stopPositionSync()

	// (1) 空手：手上有方块时点击会被理解成「放方块」，服务端就不发 OpenSign
	if err := c.clearHand(); err != nil {
		return err
	}
	time.Sleep(120 * time.Millisecond)

	// (2) 先点一面：这一次点击既是「标定正面朝哪边」，也直接拿来写那一侧
	face, gotFront, err := c.openSign(pos, 0)
	if err != nil {
		return err
	}
	if gotFront {
		c.rememberSignFace(pos, face)
	} else {
		// 点的是背面 -> 正面在对面
		face = oppositeFace(face)
		c.rememberSignFace(pos, face)
	}

	// (3) 先写当前已经拿到授权的那一侧（省一次点击）
	var firstErr error
	if err := c.writeSignData(pos, signNBT(pos, front, back, base)); err != nil {
		firstErr = err
	}

	// (4) 换到另一面，写另一侧
	other := oppositeFace(face)
	if _, _, err := c.openSign(pos, other); err != nil {
		// 另一侧写不进去不算致命：至少这一侧已经落地
		c.netLog("告示牌另一面没打开（(%d,%d,%d) face=%d）: %v", pos.X(), pos.Y(), pos.Z(), other, err)
		if firstErr != nil {
			return firstErr
		}
		return nil
	}
	if err := c.writeSignData(pos, signNBT(pos, front, back, base)); err != nil && firstErr == nil {
		firstErr = err
	}
	if firstErr != nil {
		return firstErr
	}

	// (5) 验证（可选）：跑远再回来逼服务端重推方块实体，读回文字比对
	if os.Getenv("NC_VERIFY_SIGN") != "" {
		ok, err := c.VerifySignText(pos, front)
		if err != nil {
			c.logf("[告示牌] 读回失败（(%d,%d,%d)）：%v", pos.X(), pos.Y(), pos.Z(), err)
		} else if !ok {
			c.logf("[告示牌] 读回的文字与预期不一致（(%d,%d,%d) 期望 %q）", pos.X(), pos.Y(), pos.Z(), front)
		} else {
			c.netLog("告示牌读回一致：(%d,%d,%d) %q", pos.X(), pos.Y(), pos.Z(), front)
		}
	}
	return nil
}

// VerifySignText 读回服务端上告示牌的文字，判断是否等于 wantFront。
//
// 为什么要「跑远再回来」：服务端只在**区块第一次发给这个连接**时推方块实体
// （BlockActorData）。写完文字立刻读是读不到的，必须让区块卸载再重新下发。
//
// 返回 (是否一致, 错误)。读不到方块实体时返回 (false, error)，调用方据此区分
// 「写错了」和「服务端没推」。
func (c *Conn) VerifySignText(pos protocol.BlockPos, wantFront string) (bool, error) {
	x, y, z := c.Position()
	if err := c.sendCmd(fmt.Sprintf("tp %d %d %d", pos.X()+600, pos.Y(), pos.Z())); err != nil {
		return false, err
	}
	time.Sleep(verifyFarSleep)
	if err := c.sendCmd(fmt.Sprintf("tp %.2f %.2f %.2f", x, y, z)); err != nil {
		return false, err
	}
	time.Sleep(verifyBackSleep)

	deadline := time.Now().Add(verifyTimeout)
	for {
		if text, ok := signTextAt(pos); ok {
			return text == wantFront, nil
		}
		if time.Now().After(deadline) {
			return false, fmt.Errorf("没收到 (%d,%d,%d) 的方块实体数据", pos.X(), pos.Y(), pos.Z())
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// signTextAt 从方块实体缓存里取某坐标告示牌的正面文字
//
// 缓存由 PacketFunc 填（cacheActorPacket）：服务端推的 BlockActorData 是
// 「位置 + 网络小端 NBT」，库里只实现了编码没有解码，所以只能自己解。
func signTextAt(pos protocol.BlockPos) (string, bool) {
	for _, e := range ActorCacheSnapshot() {
		if e.X != int(pos.X()) || e.Y != int(pos.Y()) || e.Z != int(pos.Z()) {
			continue
		}
		var m map[string]any
		if err := nbt.UnmarshalEncoding(e.Raw, &m, nbt.LittleEndian); err != nil {
			continue
		}
		if t := sideText(m, true); t != "" {
			return t, true
		}
		return "", true
	}
	return "", false
}

// EditSignSide 兼容旧接口：点击 -> 等 OpenSign -> 把 nbt 整块发回去。
//
// nbt 里 x/y/z 会被改写成 pos，缺 FrontText / BackText 时补默认结构。
// front 只用来决定「先站到哪一侧点」。
func (c *Conn) EditSignSide(pos protocol.BlockPos, front bool, nbt map[string]any) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	c.startPositionSync()
	defer c.stopPositionSync()

	if err := c.clearHand(); err != nil {
		return err
	}
	time.Sleep(120 * time.Millisecond)

	face := c.signFrontFace(pos)
	if !front {
		face = oppositeFace(face)
	}
	gotFace, gotFront, err := c.openSign(pos, face)
	if err != nil {
		// 退回老办法：直接发。至少不会把方块弄丢。
		if werr := c.writeSignData(pos, normalizeSignNBT(pos, nbt)); werr != nil {
			return fmt.Errorf("写告示牌失败: %v / %w", err, werr)
		}
		return nil
	}
	if gotFront != front {
		c.netLog("服务端打开的是另一面（想要 front=%v，实际 %v，点的是 face=%d）", front, gotFront, gotFace)
	}
	return c.writeSignData(pos, normalizeSignNBT(pos, nbt))
}

// openSign 点一面并等 OpenSign（最多 signFaceAttempts 次）。
//
// face 传 0 表示「还不知道正面在哪」，按默认起始面开始试，失败逐面轮换。
// 返回实际点击的面与「服务端说这是不是正面」。
func (c *Conn) openSign(pos protocol.BlockPos, face int32) (usedFace int32, front bool, err error) {
	candidates := make([]int32, 0, 4)
	if face == 0 {
		face = c.signFrontFace(pos)
	}
	candidates = append(candidates, face)
	for _, f := range horizontalFaces {
		if f != face {
			candidates = append(candidates, f)
		}
	}

	var lastErr error
	tried := face
	for i, f := range candidates {
		tried = f
		// 第一个候选（已知/优先面）多给一次机会，其余面各点一次
		attempts := 1
		if i == 0 {
			attempts = signFaceAttempts
		}
		for a := 0; a < attempts; a++ {
			c.drainSign()
			if cerr := c.clickAt(pos, f, containerTarget{}); cerr != nil {
				return f, false, cerr
			}
			gotFront, ok := c.waitSignOpen(pos, clickTimeout)
			if ok {
				return f, gotFront, nil
			}
			lastErr = fmt.Errorf("服务端没有回 OpenSign（(%d,%d,%d) face=%d 第 %d 次）",
				pos.X(), pos.Y(), pos.Z(), f, a+1)
			c.netLog("%v", lastErr)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("点击没有换来 OpenSign（(%d,%d,%d)）", pos.X(), pos.Y(), pos.Z())
	}
	return tried, false, lastErr
}

// writeSignData 回写整块告示牌实体
//
// 注意：不在这里加 nbtSent -- 那个计数按「NBT 方块数」算，一块告示牌会写两次
// （正反面各一次），计数由调用方（blocknbt.go）按块 +1。
func (c *Conn) writeSignData(pos protocol.BlockPos, nbt map[string]any) error {
	if err := c.writeOut(&packet.BlockActorData{Position: pos, NBTData: nbt}); err != nil {
		return fmt.Errorf("回写告示牌 BlockActorData 失败: %w", err)
	}
	c.netLog("-> BlockActorData (%d,%d,%d) front=%q back=%q",
		pos.X(), pos.Y(), pos.Z(), sideText(nbt, true), sideText(nbt, false))
	return nil
}

// signFrontFace 取「正面朝哪一面」的已知结论；未知时给一个默认起始面。
//
// 默认东面（5）：样本里墙面告示牌多是 facing_direction=4/5 的东西向。
func (c *Conn) signFrontFace(pos protocol.BlockPos) int32 {
	st := c.state()
	st.mu.Lock()
	defer st.mu.Unlock()
	if f, ok := st.signFront[signKey(pos)]; ok && f != 0 {
		return f
	}
	return 5
}

// rememberSignFace 记住某块告示牌的正面朝向（服务端 FrontSide 反推出来的）
func (c *Conn) rememberSignFace(pos protocol.BlockPos, face int32) {
	if face == 0 {
		return
	}
	st := c.state()
	st.mu.Lock()
	st.signFront[signKey(pos)] = face
	st.mu.Unlock()
}

func signKey(pos protocol.BlockPos) string {
	return fmt.Sprintf("%d,%d,%d", pos.X(), pos.Y(), pos.Z())
}

// signNBT 构造告示牌方块实体的完整 NBT。
//
// 结构（1.20+，服务端只认这个形状）：
//
//	id / isMovable / x / y / z
//	FrontText = {Text, SignTextColor, IgnoreLighting, HideGlow, PersistFormatting, TextOwner}
//	BackText  = 同上
func signNBT(pos protocol.BlockPos, front, back string, base map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	if _, ok := out["id"]; !ok {
		out["id"] = "Sign"
	}
	if _, ok := out["isMovable"]; !ok {
		out["isMovable"] = uint8(1)
	}
	out["x"] = int32(pos.X())
	out["y"] = int32(pos.Y())
	out["z"] = int32(pos.Z())
	out["FrontText"] = signSideCompound(compoundOf(base, "FrontText"), front)
	out["BackText"] = signSideCompound(compoundOf(base, "BackText"), back)
	// 旧格式顶层字段留着会和 FrontText 冲突，清掉
	delete(out, "Text")
	delete(out, "SignTextColor")
	// IsWaxed（涂蜡）不发：涂蜡的告示牌是**不可编辑**的，把它一起写回去会让
	// 另一侧再也改不了。它只是外观属性，导入时丢掉无妨。
	delete(out, "IsWaxed")
	return toEncodable(out).(map[string]any)
}

// normalizeSignNBT 把调用方给的 NBT 规整成可发送的形状（补 id / 坐标 / 两侧结构）
func normalizeSignNBT(pos protocol.BlockPos, nbt map[string]any) map[string]any {
	if nbt == nil {
		nbt = map[string]any{}
	}
	out := map[string]any{}
	for k, v := range nbt {
		out[k] = v
	}
	// 旧格式（单个 Text 字符串）先升级成 FrontText/BackText
	upgradeSignNBT(out)
	if _, ok := out["id"]; !ok {
		out["id"] = "Sign"
	}
	if _, ok := out["isMovable"]; !ok {
		out["isMovable"] = uint8(1)
	}
	out["x"] = int32(pos.X())
	out["y"] = int32(pos.Y())
	out["z"] = int32(pos.Z())
	if _, ok := out["FrontText"]; !ok {
		out["FrontText"] = signSideCompound(nil, "")
	}
	if _, ok := out["BackText"]; !ok {
		out["BackText"] = signSideCompound(nil, "")
	}
	return toEncodable(out).(map[string]any)
}

// signSideCompound 构造一侧的文字复合结构（保留底稿里的颜色等属性）
func signSideCompound(base map[string]any, text string) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	out["Text"] = text
	if _, ok := out["SignTextColor"]; !ok {
		out["SignTextColor"] = int32(-16777216)
	}
	if _, ok := out["IgnoreLighting"]; !ok {
		out["IgnoreLighting"] = uint8(0)
	}
	if _, ok := out["HideGlow"]; !ok {
		out["HideGlow"] = uint8(0)
	}
	if _, ok := out["PersistFormatting"]; !ok {
		out["PersistFormatting"] = uint8(0)
	}
	if _, ok := out["TextOwner"]; !ok {
		out["TextOwner"] = ""
	}
	return out
}

// compoundOf 取底稿里的某个复合字段（没有或类型不对就返回 nil）
func compoundOf(base map[string]any, key string) map[string]any {
	if base == nil {
		return nil
	}
	switch v := base[key].(type) {
	case map[string]any:
		return v
	}
	return nil
}

// sideText 读 NBT 里某一侧的文字（排障用）
func sideText(nbt map[string]any, front bool) string {
	key := "BackText"
	if front {
		key = "FrontText"
	}
	if m := compoundOf(nbt, key); m != nil {
		if s, ok := m["Text"].(string); ok {
			return s
		}
	}
	if front {
		if s, ok := nbt["Text"].(string); ok {
			return s
		}
	}
	return ""
}
