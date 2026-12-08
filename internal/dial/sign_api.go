package dial

// 给 cmd 层用的告示牌 NBT 小工具（内部函数是 unexported 的）。
//
// 用途：验证「导入通道能否写告示牌文字」--构造 NBT 写入、再把服务端回声解出来比对。

import (
	"time"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// BuildSignNBTMap 构造告示牌方块实体 NBT（FrontText/BackText 新结构）。
func BuildSignNBTMap(x, y, z int32, front, back string) map[string]any {
	return buildSignNBT(x, y, z, front, back)
}

// SignTextOf 从一段原始小端 NBT 里取告示牌的正面/背面文字。
// 解不出来时返回空字符串（不报错，调用方按"没文字"处理）。
func SignTextOf(raw []byte) (front, back string) {
	if len(raw) == 0 {
		return "", ""
	}
	var m map[string]any
	if err := nbt.UnmarshalEncoding(raw, &m, nbt.LittleEndian); err != nil {
		return "", ""
	}
	return signSideText(m)
}

// SendRawBlockActorData 直接把一个 NBT map 作为 BlockActorData 发出去，
// 不经过任何「按 Kind 重组字段」的逻辑。用于排查「是我们编码错还是服务端清洗」。
func (c *Conn) SendRawBlockActorData(x, y, z int, m map[string]any) error {
	pos := protocol.BlockPos{int32(x), int32(y), int32(z)}
	return c.WritePacket(&packet.BlockActorData{
		Position: pos,
		NBTData:  toEncodable(m).(map[string]any),
	})
}

// ClearHandPub 供 cmd 层调用：清空手持。
func (c *Conn) ClearHandPub() error { return c.clearHand() }

// WaitSignOpenPub 供 cmd 层调用：等 OpenSign。
func (c *Conn) WaitSignOpenPub(pos protocol.BlockPos, timeout time.Duration) (bool, bool) {
	return c.waitSignOpen(pos, timeout)
}

// SpawnPosition 服务端在 StartGame 里给我们的出生位置。
// 用途：`test ~ ~ ~` 这类相对坐标必须以**服务端认可的位置**为基准，
// 而 c.Position() 是本地维护的（没 tp 过时可能是未初始化值）。
func (c *Conn) SpawnPosition() (float64, float64, float64) {
	gd := c.GameData()
	return float64(gd.PlayerPosition[0]), float64(gd.PlayerPosition[1]), float64(gd.PlayerPosition[2])
}

// BuildSignNBT 导出给 cmd 层用（signab 实验要直接构造告示牌 NBT）
func BuildSignNBT(x, y, z int32, front, back string) map[string]any {
	return buildSignNBT(x, y, z, front, back)
}
