package dial

// 对准与位置同步。
//
// 为什么点击前必须先做这两件事
// ----------------------------
//  1. **视线命中**：BDS 把 use-item 当交互处理前会校验「玩家权威位置 + 朝向 +
//     触及距离（生存 4.5 / 创造 5.5 格）」，不满足就静默丢弃 -- 不回任何包。
//     表现就是「ClickBlock 发出去了，等不到 OpenSign」。
//  2. **位置同步**：网易租赁服走服务端权威移动，玩家位置由 PlayerAuthInput
//     每 tick 上报。只发命令 tp 只改服务端的位置，客户端不上报的话服务端
//     仍按旧位置判定，于是永远「离方块太远」。
//
// 这套「tp 到方块旁 2 格 + yaw/pitch 对准方块中心 + 每 50ms 一条 PlayerAuthInput」
// 与 cmd/anvil/main.go 在本服实测通过的那套一致（那边靠它打开了铁砧窗口）。

import (
	"fmt"
	"math"
	"os"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	// standDistance 站立点与方块中心的水平距离（格）。
	// 取 2：既在触及距离内，又不会站进方块里。
	standDistance = 2.0
	// eyeHeight 玩家眼高（脚底到眼睛）
	eyeHeight = 1.62
	// authInputInterval PlayerAuthInput 上报间隔（官方是每 tick 50ms）
	authInputInterval = 50 * time.Millisecond
)

// standSettle 传送之后等服务端把位置同步过来的时间（单元测试里会被调小）
var standSettle = 400 * time.Millisecond

// 四个水平面（Bedrock 面编号：2 北 3 南 4 西 5 东）
var horizontalFaces = [4]int32{3, 2, 5, 4}

// faceNormal 面编号 -> 外法线（单位向量）
//
// Bedrock 的面编号：0 下 1 上 2 北(-Z) 3 南(+Z) 4 西(-X) 5 东(+X)
func faceNormal(face int32) [3]float64 {
	switch face {
	case 0:
		return [3]float64{0, -1, 0}
	case 1:
		return [3]float64{0, 1, 0}
	case 2:
		return [3]float64{0, 0, -1}
	case 4:
		return [3]float64{-1, 0, 0}
	case 5:
		return [3]float64{1, 0, 0}
	}
	return [3]float64{0, 0, 1}
}

// oppositeFace 对面的面
func oppositeFace(face int32) int32 {
	switch face {
	case 0:
		return 1
	case 1:
		return 0
	case 2:
		return 3
	case 3:
		return 2
	case 4:
		return 5
	case 5:
		return 4
	}
	return face
}

// lookAngles 从 from 看向 to 的 (yaw, pitch)，单位为度。
//
// Minecraft 的约定：yaw=0 朝 +Z，绕 Y 轴顺时针增大（朝 +X 是 -90）；
// pitch 正值表示向下看。
func lookAngles(from, to [3]float64) (yaw, pitch float32) {
	dx, dy, dz := to[0]-from[0], to[1]-from[1], to[2]-from[2]
	hz := math.Hypot(dx, dz)
	if hz == 0 && dy == 0 {
		return 0, 0
	}
	const rad2deg = 180 / math.Pi
	yaw = float32(math.Atan2(-dx, dz) * rad2deg)
	pitch = float32(-math.Atan2(dy, hz) * rad2deg)
	return yaw, pitch
}

// blockCenter 方块中心（世界坐标）
func blockCenter(pos protocol.BlockPos) [3]float64 {
	return [3]float64{float64(pos.X()) + 0.5, float64(pos.Y()) + 0.5, float64(pos.Z()) + 0.5}
}

// standPoint 点 face 面时应该站的位置（脚底坐标）
func standPoint(pos protocol.BlockPos, face int32) [3]float64 {
	cx := float64(pos.X()) + 0.5
	cz := float64(pos.Z()) + 0.5
	n := faceNormal(face)
	switch face {
	case 0:
		return [3]float64{cx, float64(pos.Y()) - 2, cz}
	case 1:
		return [3]float64{cx, float64(pos.Y()) + 2, cz}
	}
	// 水平面：站在侧面 2 格，脚底与方块同高（脚底用整数 Y，避免站在半空里下落）
	return [3]float64{cx + n[0]*standDistance, float64(pos.Y()), cz + n[2]*standDistance}
}

// clickedPos 点击点（相对方块基准坐标）：面中心往方块里收一点
func clickedPos(face int32) mgl32.Vec3 {
	n := faceNormal(face)
	return mgl32.Vec3{
		float32(0.5 - n[0]*0.05),
		float32(0.5 - n[1]*0.05),
		float32(0.5 - n[2]*0.05),
	}
}

// standAndAim 把机器人 tp 到 face 面外侧，并把朝向对准方块中心。
//
// tp 之后必须同步本地位置记录（SetPosition），否则接下来发的 PlayerAuthInput
// 会继续上报旧坐标，服务端仍然认为机器人在远处。
func (c *Conn) standAndAim(pos protocol.BlockPos, face int32) error {
	stand := standPoint(pos, face)
	cmd := fmt.Sprintf("tp %.2f %.2f %.2f", stand[0], stand[1], stand[2])
	if err := c.sendCmd(cmd); err != nil {
		return fmt.Errorf("传送到方块旁失败: %w", err)
	}
	c.SetPosition(stand[0], stand[1], stand[2])
	c.aimAt(blockCenter(pos))
	yaw, pitch := c.aimAngles()
	c.netLog("对准 -> tp (%s) yaw=%.1f pitch=%.1f", cmd[3:], yaw, pitch)
	if settle := standSettle; settle > 0 {
		time.Sleep(settle)
	}
	return nil
}

// aimAt 记录朝向（发 PlayerAuthInput 时用）
func (c *Conn) aimAt(target [3]float64) {
	x, y, z := c.Position()
	yaw, pitch := lookAngles([3]float64{x, y + eyeHeight, z}, target)
	st := c.state()
	st.aimMu.Lock()
	st.yaw, st.pitch = yaw, pitch
	st.aimMu.Unlock()
}

// aimAngles 当前记录朝向
func (c *Conn) aimAngles() (yaw, pitch float32) {
	st := c.state()
	st.aimMu.Lock()
	defer st.aimMu.Unlock()
	return st.yaw, st.pitch
}

// aimAtEye 用「眼睛位置」重新对准（tp 之后再点一次时用）
func (c *Conn) aimAtEye(target [3]float64) {
	c.aimAt(target)
}

// startPositionSync 开始每 50ms 上报一次 PlayerAuthInput。
//
// NC_NO_AUTH_INPUT=1 可关掉（A/B 对照：确认服务端到底认不认这套位置上报）。
func (c *Conn) startPositionSync() {
	if os.Getenv("NC_NO_AUTH_INPUT") != "" {
		c.netLog("位置同步已关闭（NC_NO_AUTH_INPUT）")
		return
	}
	st := c.state()
	st.aimMu.Lock()
	if st.syncing {
		st.aimMu.Unlock()
		return
	}
	stop := make(chan struct{})
	st.syncStop = stop
	st.syncing = true
	st.aimMu.Unlock()

	go func() {
		ticker := time.NewTicker(authInputInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if c.Dead() {
					return
				}
				if err := c.sendAuthTick(nil); err != nil {
					return
				}
			}
		}
	}()
}

// stopPositionSync 停止上报
func (c *Conn) stopPositionSync() {
	st := c.state()
	st.aimMu.Lock()
	defer st.aimMu.Unlock()
	if !st.syncing {
		return
	}
	st.syncing = false
	if st.syncStop != nil {
		close(st.syncStop)
		st.syncStop = nil
	}
}

// sendAuthTick 发一条 PlayerAuthInput；interact 非 nil 时把这次交互挂上去。
//
// 官方客户端就是把方块交互放在 PlayerAuthInput 的 ItemInteractionData 里
// （InputFlagPerformItemInteraction = 34），服务端也按这个字段处理交互。
func (c *Conn) sendAuthTick(interact *protocol.UseItemTransactionData) error {
	x, y, z := c.Position()
	st := c.state()
	st.aimMu.Lock()
	yaw, pitch := st.yaw, st.pitch
	st.tick++
	tick := st.tick
	st.aimMu.Unlock()

	flags := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
	// NC_AUTH_NOFLAGS=1：一个位都不设（PhoenixBuilder 的 keepalive 就是这么发的）。
	// 之前设了 ClientAckServerData，如果服务端并没有待确认的数据，
	// 这个位本身就可能被判成非法。先按 PB 的"干净包"试。
	if os.Getenv("NC_AUTH_NOFLAGS") == "" {
		flags.Set(packet.InputFlagClientAckServerData)
	}
	pk := &packet.PlayerAuthInput{
		Pitch:            pitch,
		Yaw:              yaw,
		Position:         mgl32.Vec3{float32(x), float32(y), float32(z)},
		MoveVector:       mgl32.Vec2{},
		HeadYaw:          yaw,
		InputData:        flags,
		InputMode:        packet.InputModeMouse,
		PlayMode:         packet.PlayModeScreen,
		InteractionModel: imode(),
		InteractPitch:    pitch,
		InteractYaw:      yaw,
		Tick:             tick,
		CameraOrientation: mgl32.Vec3{
			float32(-math.Sin(float64(yaw)*math.Pi/180) * math.Cos(float64(pitch)*math.Pi/180)),
			float32(-math.Sin(float64(pitch) * math.Pi / 180)),
			float32(math.Cos(float64(yaw)*math.Pi/180) * math.Cos(float64(pitch)*math.Pi/180)),
		},
	}
	if interact != nil {
		flags.Set(packet.InputFlagPerformItemInteraction)
		pk.InputData = flags
		pk.ItemInteractionData = *interact
	}
	return c.writeOut(pk)
}

// sendBlockActionTick 用 PlayerAuthInput.BlockActions 发一次方块交互。
//
// 官方客户端把「右键方块」放在 PlayerAuthInput 的 BlockActions 里（配 InputFlagPerformBlockActions），
// 而不是单独发 PlayerAction / InventoryTransaction。我们之前两种都发了，服务端零响应，
// 所以补上这条官方形状再试。
func (c *Conn) sendBlockActionTick(action int32, pos protocol.BlockPos, face int32) error {
	x, y, z := c.Position()
	st := c.state()
	st.aimMu.Lock()
	yaw, pitch := st.yaw, st.pitch
	st.tick++
	tick := st.tick
	st.aimMu.Unlock()

	flags := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
	flags.Set(packet.InputFlagClientAckServerData)
	flags.Set(packet.InputFlagPerformBlockActions)

	pk := &packet.PlayerAuthInput{
		Pitch:            pitch,
		Yaw:              yaw,
		Position:         mgl32.Vec3{float32(x), float32(y), float32(z)},
		MoveVector:       mgl32.Vec2{},
		HeadYaw:          yaw,
		InputData:        flags,
		InputMode:        packet.InputModeMouse,
		PlayMode:         packet.PlayModeScreen,
		InteractionModel: imode(),
		InteractPitch:    pitch,
		InteractYaw:      yaw,
		Tick:             tick,
		BlockActions: []protocol.PlayerBlockAction{{
			Action:   action,
			BlockPos: pos,
			Face:     face,
		}},
	}
	return c.writeOut(pk)
}

// imode 交互模型。默认 Touch；NC_IMODE=crosshair/classic 可切换，
// 服务端可能会按输入模式校验交互是否合法。
func imode() uint32 {
	switch os.Getenv("NC_IMODE") {
	case "crosshair":
		return packet.InteractionModelCrosshair
	case "classic":
		return packet.InteractionModelClassic
	}
	return packet.InteractionModelTouch
}

// nextAuthTick 取下一个单调递增的 AuthInput tick（服务端会校验单调性）
func (c *Conn) nextAuthTick() uint64 {
	st := c.state()
	st.aimMu.Lock()
	st.tick++
	t := st.tick
	st.aimMu.Unlock()
	return t
}

// SendAuthTickOnce 对外暴露一次完整 AuthInput（排障用）
func (c *Conn) SendAuthTickOnce() error { return c.sendAuthTick(nil) }

// SendMinimalAuthInput 完全照 Fatalder 的最小写法发一条 PlayerAuthInput：
// 只填 InputData(=InputFlagStartFlying) + Position + Tick，其余全零。
func (c *Conn) SendMinimalAuthInput() error {
	x, y, z := c.Position()
	flags := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
	flags.Set(packet.InputFlagStartFlying)
	return c.writeOut(&packet.PlayerAuthInput{
		InputData: flags,
		Position:  mgl32.Vec3{float32(x), float32(y), float32(z)},
		Tick:      c.nextAuthTick(),
	})
}

// SendMovePlayerOnce 用 MovePlayer（客户端权威移动）上报一次位置。
// 用来判断服务端到底要 PlayerAuthInput 还是 MovePlayer：发错的那一种会被 reason=180。
func (c *Conn) SendMovePlayerOnce() error {
	x, y, z := c.Position()
	gd := c.inner.GameData()
	return c.writeOut(&packet.MovePlayer{
		EntityRuntimeID: gd.EntityRuntimeID,
		Position:        mgl32.Vec3{float32(x), float32(y), float32(z)},
		Pitch:           0,
		Yaw:             0,
		HeadYaw:         0,
		Mode:            packet.MoveModeNormal,
		OnGround:        true,
		Tick:            c.nextAuthTick(),
	})
}

// SendMovePlayerAt 用 MovePlayer 把「我在这个位置」告诉服务端（客户端权威移动）。
func (c *Conn) SendMovePlayerAt(x, y, z float64) error {
	gd := c.inner.GameData()
	return c.writeOut(&packet.MovePlayer{
		EntityRuntimeID: gd.EntityRuntimeID,
		Position:        mgl32.Vec3{float32(x), float32(y), float32(z)},
		Pitch:           0,
		Yaw:             0,
		HeadYaw:         0,
		Mode:            packet.MoveModeNormal,
		OnGround:        false,
		Tick:            c.nextAuthTick(),
	})
}

// SendAuthAt 把自己「走」到指定坐标：先设本地坐标，再发一次 PlayerAuthInput。
// 用途：验证服务端到底认不认 AuthInput 里的位置（之后用 /tp @s ~ ~ ~ 问它我们在哪）。
func (c *Conn) SendAuthAt(x, y, z, yaw, pitch float64) error {
	c.SetPosition(x, y, z)
	return c.sendAuthTick(nil)
}
