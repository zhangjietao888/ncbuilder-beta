package dial

// 接线测试：SendBlockNBT（导入时写方块实体的入口）必须真的走到
// 告示牌 / 容器的正规链路，而不是老的「凭空发 BlockActorData / replaceitem」。

import (
	"bytes"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/building"
)

// signBlockNBT 造一份告示牌源 NBT（小端，与 .mcworld 里的形状一致）
func signBlockNBT(t *testing.T, front, back string) building.BlockNBT {
	t.Helper()
	m := map[string]any{
		"id":        "Sign",
		"isMovable": uint8(1),
		"x":         int32(0),
		"y":         int32(0),
		"z":         int32(0),
		"FrontText": map[string]any{
			"Text":          front,
			"SignTextColor": int32(-16777216),
		},
		"BackText": map[string]any{
			"Text":          back,
			"SignTextColor": int32(-16777216),
		},
	}
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("编码源 NBT 失败: %v", err)
	}
	return building.BlockNBT{
		Name: `minecraft:birch_standing_sign["ground_sign_direction"=8]`,
		Raw:  raw,
		Kind: "sign",
	}
}

// TestSendBlockNBTSignGoesThroughClick 告示牌：必须可点击 -> OpenSign -> BlockActorData
func TestSendBlockNBTSignGoesThroughClick(t *testing.T) {
	// 正规链路（点击开编辑器）默认关闭：服务端对点击回 reason=180 会掐断连接。
	// 测试里显式打开。
	// 老测试验证的是「点击开编辑器」那条链路，这里关掉新的 PB 姿势
	t.Setenv("NC_SIGN_PB", "0")
	t.Setenv("NC_SIGN_LEGIT", "1")
	c, f := newFakeDialConn(t)
	nb := signBlockNBT(t, "永恒", "")
	pos := protocol.BlockPos{23, 2, 3}

	var clicks int
	f.onWrite = func(conn *Conn, pk packet.Packet) {
		auth, ok := pk.(*packet.PlayerAuthInput)
		if !ok || !auth.InputData.Load(packet.InputFlagPerformItemInteraction) {
			return
		}
		clicks++
		sendOpenSign(conn, auth.ItemInteractionData.BlockPosition, clicks == 1)
	}

	if err := c.SendBlockNBT(nb, int(pos.X()), int(pos.Y()), int(pos.Z())); err != nil {
		t.Fatalf("SendBlockNBT 失败: %v", err)
	}
	// 点击链路走过了
	if clicks == 0 {
		t.Fatal("没有发起点击：告示牌文字注定写不进去")
	}
	// 写进去的文字正确
	var got []string
	for _, pk := range f.collect(isBlockActorDataAt(pos)) {
		bad := pk.(*packet.BlockActorData)
		got = append(got, sideText(bad.NBTData, true))
	}
	if len(got) == 0 {
		t.Fatal("没有发 BlockActorData")
	}
	for _, s := range got {
		if s != "永恒" {
			t.Errorf("FrontText = %q，应为 永恒", s)
		}
	}
	// 统计按「方块数」算，一块告示牌只 +1
	if n := c.NBTSent(); n != 1 {
		t.Errorf("NBTSent = %d，应为 1", n)
	}
	if n := f.count(isBlockActorDataAt(pos)); n != 2 {
		t.Errorf("BlockActorData 条数 = %d，应为 2（正反各一次）", n)
	}
}

// TestSendBlockNBTSignWithoutTextSkipsClick 没文字的告示牌不该再点一遍
func TestSendBlockNBTSignWithoutTextSkipsClick(t *testing.T) {
	c, f := newFakeDialConn(t)
	nb := signBlockNBT(t, "", "")
	f.onWrite = nil
	if err := c.SendBlockNBT(nb, 1, 2, 3); err != nil {
		t.Fatalf("SendBlockNBT 失败: %v", err)
	}
	if n := len(f.interactions()); n != 0 {
		t.Errorf("空告示牌不该点击，实际点了 %d 次", n)
	}
	if n := f.count(isBlockActorDataAt(protocol.BlockPos{1, 2, 3})); n != 0 {
		t.Errorf("空告示牌不该发 BlockActorData，实际 %d 条", n)
	}
}

// containerBlockNBT 造一份带改名 / 附魔的箱子源 NBT
func containerBlockNBT(t *testing.T) building.BlockNBT {
	t.Helper()
	m := map[string]any{
		"id": "Chest",
		"x":  int32(0), "y": int32(0), "z": int32(0),
		"Items": []any{
			map[string]any{
				"Name": "minecraft:diamond_sword", "Count": uint8(1), "Damage": int16(0), "Slot": uint8(0),
				"tag": map[string]any{
					"display": map[string]any{"Name": "永恒之剑"},
					"ench":    []any{map[string]any{"id": int16(9), "lvl": int16(5)}},
				},
			},
		},
	}
	raw, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		t.Fatalf("编码源 NBT 失败: %v", err)
	}
	return building.BlockNBT{
		Name: `minecraft:chest["facing_direction"=3]`,
		Raw:  raw,
		Kind: "container",
	}
}

// TestSendBlockNBTContainerGoesThroughItemStackRequest 容器：必须走 give/附魔/铁砧/Place
func TestSendBlockNBTContainerGoesThroughItemStackRequest(t *testing.T) {
	// 正规容器链路默认关闭（服务端对点击不响应，导入会被卡死），测试里显式打开
	t.Setenv("NC_CONTAINER_LEGIT", "1")
	c, f := newFakeDialConn(t)
	srv := &fakeServer{t: t, mustOpen: true}
	f.onWrite = srv.hook
	nb := containerBlockNBT(t)

	if err := c.SendBlockNBT(nb, 5, 6, 7); err != nil {
		t.Fatalf("SendBlockNBT 失败: %v", err)
	}
	// 不再是 replaceitem
	for _, pk := range f.packets() {
		if rp, ok := pk.(*rawPacket); ok && bytes.Contains(rp.payload, []byte("replaceitem block")) {
			t.Error("还在用 replaceitem（改名/附魔会丢）")
			break
		}
	}
	// 走了 give + 附魔 + 铁砧
	if missing := f.missingCommands("give @s minecraft:diamond_sword 1 0", "enchant @s 9 5"); len(missing) > 0 {
		t.Errorf("缺少命令：%v", missing)
	}
	// 最后一条请求是把物品放进容器的 Place，且带着改名后的 netID
	reqs := f.stackRequests()
	if len(reqs) == 0 {
		t.Fatal("没有 ItemStackRequest")
	}
	last := reqs[len(reqs)-1]
	put, ok := last.Actions[len(last.Actions)-1].(*protocol.PlaceStackRequestAction)
	if !ok {
		t.Fatalf("最后一条动作不是 Place：%v", plainActions(last))
	}
	if put.Destination.Container.ContainerID != contGeneric || put.Destination.Slot != 0 {
		t.Errorf("目标槽 = %d/%d，应为 7/0",
			put.Destination.Container.ContainerID, put.Destination.Slot)
	}
	if put.Source.StackNetworkID == 0 {
		t.Error("源 netID = 0，服务端会判 InvalidItemNetId")
	}
	if n := c.NBTSent(); n != 1 {
		t.Errorf("NBTSent = %d，应为 1", n)
	}
}

// TestSendBlockNBTContainerFallsBackWhenClickFails 点击失败要退回 replaceitem，而不是整份导入失败
func TestSendBlockNBTContainerFallsBackWhenClickFails(t *testing.T) {
	c, f := newFakeDialConn(t)
	f.onWrite = nil // 服务端不回 ContainerOpen
	// 缩短重试时间，避免测试拖太久
	old := clickTimeout
	clickTimeout = 20 * 1e6 // 20ms
	t.Cleanup(func() { clickTimeout = old })

	nb := containerBlockNBT(t)
	if err := c.SendBlockNBT(nb, 5, 6, 7); err != nil {
		t.Fatalf("点击失败时应回退而不是报错: %v", err)
	}
	sawReplace := false
	for _, pk := range f.packets() {
		if rp, ok := pk.(*rawPacket); ok && bytes.Contains(rp.payload, []byte("replaceitem block")) {
			sawReplace = true
		}
	}
	if !sawReplace {
		t.Error("回退路径没有发 replaceitem（物品会一件都没有）")
	}
}
