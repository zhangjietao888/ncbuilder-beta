package packet

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"os"
)

const PlayerAuthInputBitsetSize = 65

const (
	InputFlagAscend = iota
	InputFlagDescend
	InputFlagNorthJump
	InputFlagJumpDown
	InputFlagSprintDown
	InputFlagChangeHeight
	InputFlagJumping
	InputFlagAutoJumpingInWater
	InputFlagSneaking
	InputFlagSneakDown
	InputFlagUp
	InputFlagDown
	InputFlagLeft
	InputFlagRight
	InputFlagUpLeft
	InputFlagUpRight
	InputFlagWantUp
	InputFlagWantDown
	InputFlagWantDownSlow
	InputFlagWantUpSlow
	InputFlagSprinting
	InputFlagAscendBlock
	InputFlagDescendBlock
	InputFlagSneakToggleDown
	InputFlagPersistSneak
	InputFlagStartSprinting
	InputFlagStopSprinting
	InputFlagStartSneaking
	InputFlagStopSneaking
	InputFlagStartSwimming
	InputFlagStopSwimming
	InputFlagStartJumping
	InputFlagStartGliding
	InputFlagStopGliding
	InputFlagPerformItemInteraction
	InputFlagPerformBlockActions
	InputFlagPerformItemStackRequest
	InputFlagHandledTeleport
	InputFlagEmoting
	InputFlagMissedSwing
	InputFlagStartCrawling
	InputFlagStopCrawling
	InputFlagStartFlying
	InputFlagStopFlying
	InputFlagClientAckServerData
	InputFlagClientPredictedVehicle
	InputFlagPaddlingLeft
	InputFlagPaddlingRight
	InputFlagBlockBreakingDelayEnabled
	InputFlagHorizontalCollision
	InputFlagVerticalCollision
	InputFlagDownLeft
	InputFlagDownRight
	InputFlagStartUsingItem
	InputFlagCameraRelativeMovementEnabled
	InputFlagRotControlledByMoveDirection
	InputFlagStartSpinAttack
	InputFlagStopSpinAttack
	InputFlagIsHotbarTouchOnly
	InputFlagJumpReleasedRaw
	InputFlagJumpPressedRaw
	InputFlagJumpCurrentRaw
	InputFlagSneakReleasedRaw
	InputFlagSneakPressedRaw
	InputFlagSneakCurrentRaw
)

const (
	InputModeMouse = iota + 1
	InputModeTouch
	InputModeGamePad
)

const (
	PlayModeNormal = iota
	PlayModeTeaser
	PlayModeScreen
	_
	_
	_
	_
	PlayModeExitLevel
	_
	PlayModeNumModes
)

const (
	InteractionModelTouch = iota
	InteractionModelCrosshair
	InteractionModelClassic
)

// PlayerAuthInput is sent by the client to allow for server authoritative movement. It is used to synchronise
// the player input with the position server-side.
// The client sends this packet when the ServerAuthoritativeMovementMode field in the StartGame packet is set
// to true, instead of the MovePlayer packet. The client will send this packet once every tick.
type PlayerAuthInput struct {
	// Pitch and Yaw hold the rotation that the player reports it has.
	Pitch, Yaw float32
	// Position holds the position that the player reports it has.
	Position mgl32.Vec3
	// MoveVector is a Vec2 that specifies the direction in which the player moved, as a combination of X/Z
	// values which are created using the WASD/controller stick state.
	MoveVector mgl32.Vec2
	// HeadYaw is the horizontal rotation of the head that the player reports it has.
	HeadYaw float32
	// InputData is a combination of bit flags that together specify the way the player moved last tick. It
	// is a combination of the flags above.
	InputData protocol.Bitset
	// InputMode specifies the way that the client inputs data to the screen. It is one of the constants that
	// may be found above.
	InputMode uint32
	// PlayMode specifies the way that the player is playing. The values it holds, which are rather random,
	// may be found above.
	PlayMode uint32
	// InteractionModel is a constant representing the interaction model the player is using. It is one of the
	// constants that may be found above.
	InteractionModel uint32
	// InteractPitch and interactYaw is the rotation the player is looking that they intend to use for
	// interactions. This is only different to Pitch and Yaw in cases such as VR or when custom cameras
	// being used.
	InteractPitch, InteractYaw float32
	// Tick is the server tick at which the packet was sent. It is used in relation to
	// CorrectPlayerMovePrediction.
	Tick uint64
	// Delta was the delta between the old and the new position. There isn't any practical use for this field
	// as it can be calculated by the server itself.
	Delta mgl32.Vec3
	// ItemInteractionData is the transaction data if the InputData includes an item interaction.
	ItemInteractionData protocol.UseItemTransactionData
	// ItemStackRequest is sent by the client to change an item in their inventory.
	ItemStackRequest protocol.ItemStackRequest
	// BlockActions is a slice of block actions that the client has interacted with.
	BlockActions []protocol.PlayerBlockAction
	// VehicleRotation is the rotation of the vehicle that the player is in, if any.
	VehicleRotation mgl32.Vec2
	// ClientPredictedVehicle is the unique ID of the vehicle that the client predicts the player to be in.
	ClientPredictedVehicle int64
	// AnalogueMoveVector is a Vec2 that specifies the direction in which the player moved, as a combination
	// of X/Z values which are created using an analogue input.
	AnalogueMoveVector mgl32.Vec2
	// CameraOrientation is the vector that represents the camera's forward direction which can be used to
	// transform movement to be camera relative.
	CameraOrientation mgl32.Vec3
	// NetEase 私有字段（与 PhoenixBuilder / Fatalder 的实现保持一致）
	Unknown1 float32
	Unknown2 float32
	Unknown3 bool
	Unknown4 bool
	Unknown5 bool
	Unknown6 bool
	Unknown7 float32

	// RawMoveVector is the value of MoveVector before it is affected by input permissions, sneaking/fly
	// speeds and isn't normalised for analogue inputs.
	RawMoveVector mgl32.Vec2
}

// ID ...
func (pk *PlayerAuthInput) ID() uint32 {
	return IDPlayerAuthInput
}

func (pk *PlayerAuthInput) Marshal(io protocol.IO) {
	// V6：完全照抄 PhoenixBuilder（pb-final）的序列化顺序 -- 标准 gophertunnel 布局。
	// 依据：PB 的 IDPlayerAuthInput 同样是 144，且它用的是标准布局、能在网易服正常跑。
	// 我们之前那套"NetEase 私有布局"（varuint64 InputData + 6 个私有字段）大概率是错的，
	// 这正是"发 1 个 AuthInput 就断链"的根因。
	if os.Getenv("NC_AUTH_V6") != "" {
		pk.marshalV6(io)
		return
	}
	if os.Getenv("NC_AUTH_V5") != "" {
		pk.marshalV5(io)
		return
	}
	if os.Getenv("NC_AUTH_V4") != "" {
		pk.marshalV4(io)
		return
	}
	if os.Getenv("NC_AUTH_V3") != "" {
		pk.marshalV3(io)
		return
	}
	if os.Getenv("NC_AUTH_V2") != "" {
		pk.marshalV2(io)
		return
	}
	// 网易版布局（对齐 PhoenixBuilder / Fatalder）：
	//   . InputData 是 **varuint64**，不是定长 bitset
	//   . 没有 InteractPitch/InteractYaw
	//   . Delta 之后多一个 Bool
	//   . 结尾是 6 个网易私有字段，而不是 CameraOrientation/RawMoveVector
	io.Float32(&pk.Pitch)
	io.Float32(&pk.Yaw)
	// +0x30 mRot：客户端 _read 的第一个字段（Pitch/Yaw 两个 float）
	rot := mgl32.Vec2{pk.Pitch, pk.Yaw}
	io.Vec2(&rot)
	io.Vec3(&pk.Position)
	io.Vec2(&pk.MoveVector)
	io.Float32(&pk.HeadYaw)
	input := pk.InputData.Uint64()
	io.Varuint64(&input)
	// 解码时把线上的 varuint64 放回结构体，供抓包分析器读取实际 flags。
	decodedInput := protocol.NewBitset(64)
	for bit := 0; bit < 64; bit++ {
		if input&(uint64(1)<<uint(bit)) != 0 {
			decodedInput.Set(bit)
		}
	}
	pk.InputData = decodedInput
	io.Varuint32(&pk.InputMode)
	io.Varuint32(&pk.PlayMode)
	io.Varuint32(&pk.InteractionModel)
	io.Varuint64(&pk.Tick)
	io.Vec3(&pk.Delta)

	io.Bool(&pk.Unknown3)

	if pk.InputData.Load(InputFlagPerformItemInteraction) {
		io.PlayerInventoryAction(&pk.ItemInteractionData)
	}

	if pk.InputData.Load(InputFlagPerformItemStackRequest) {
		protocol.Single(io, &pk.ItemStackRequest)
	}

	if pk.InputData.Load(InputFlagPerformBlockActions) {
		protocol.SliceVarint32Length(io, &pk.BlockActions)
	}

	if pk.InputData.Load(InputFlagClientPredictedVehicle) {
		io.Vec2(&pk.VehicleRotation)
		io.Varint64(&pk.ClientPredictedVehicle)
	}

	io.Vec2(&pk.AnalogueMoveVector)

	io.Bool(&pk.Unknown5)
	io.Float32(&pk.Unknown1)
	io.Float32(&pk.Unknown2)
	io.Bool(&pk.Unknown4)
	io.Bool(&pk.Unknown6)
	io.ByteFloat(&pk.Unknown7)
}

// marshalV2 按 898 客户端 _read 的字段顺序序列化（见 .probe/image 分析）：
//
//	+0x38 mPos(Vec3) -> +0x74 mMove(Vec2) -> +0x44 mYHeadRot(float32)
//	-> int32 x3 (+0xa8/0xac/0xb0) -> +0x7c mInteractRotation(Vec2)
//	-> +0xb8 varuint32 -> +0x48 mPosDelta(Vec3) -> +0x64 mVehicleRot(Vec2)
//	-> +0x6c mAnalogMoveVector(Vec2) -> +0x84 Vec3 -> +0x90 mRawMoveVector(Vec2)
//	-> +0x58 Vec2
func (pk *PlayerAuthInput) marshalV2(io protocol.IO) {
	// +0x30 mRot：客户端 _read 的第一个字段（Pitch/Yaw 两个 float）
	rot := mgl32.Vec2{pk.Pitch, pk.Yaw}
	io.Vec2(&rot)
	io.Vec3(&pk.Position)
	io.Vec2(&pk.MoveVector)
	io.Float32(&pk.HeadYaw)
	var i1, i2, i3 uint32
	io.Varuint32(&i1)
	io.Varuint32(&i2)
	io.Varuint32(&i3)
	io.Vec2(&pk.AnalogueMoveVector)
	// +0xb8 是「条件块」（ItemUseTransaction）：仅当 InputData 的
	// PerformItemInteraction 位置位时才出现。我们现在不发交互，整块跳过。
	io.Vec3(&pk.Delta)
	io.Vec2(&pk.VehicleRotation)
	io.Vec2(&pk.AnalogueMoveVector)
	io.Vec3(&pk.CameraOrientation)
	io.Vec2(&pk.RawMoveVector)
	io.Vec2(&pk.VehicleRotation)
}

// marshalV3 依据「客户端内存实测」的线上顺序（转视角对照实验得出）：
//
//	+0  mPos   (3 float)   位置
//	+12 yaw    (float)     转视角会变
//	+16 pitch  (float)     转视角会变
//	+28 tick   (递增)      每帧 +1
func (pk *PlayerAuthInput) marshalV3(io protocol.IO) {
	io.Vec3(&pk.Position)
	io.Float32(&pk.Yaw)
	io.Float32(&pk.Pitch)
	io.Vec2(&pk.MoveVector)
	io.Float32(&pk.HeadYaw)
	tick := uint64(pk.Tick)
	io.Varuint64(&tick)
	io.Varuint32(&pk.InputMode)
	io.Varuint32(&pk.PlayMode)
	io.Varuint32(&pk.InteractionModel)
	io.Vec3(&pk.Delta)
	io.Bool(&pk.Unknown3)
}

// marshalV5 在 V4 基础上补两个关键字段：InputData（用于确认服务端的传送）
// 与 Tick。依据：断链前服务端给我们发了 234 条 MovePlayer，客户端必须在
// AuthInput 里确认（InputFlagClientAckServerData），否则约 0.7 秒后被断开。
//
//	NC_AUTH_V5_ACK=1  -> InputData 置 ClientAckServerData 位
//	NC_AUTH_V5_ACK 缺省 -> InputData 全 0（对照组）
func (pk *PlayerAuthInput) marshalV5(io protocol.IO) {
	io.Vec3(&pk.Position)
	io.Float32(&pk.Pitch)
	io.Float32(&pk.Yaw)

	var input uint64
	if os.Getenv("NC_AUTH_V5_ACK") != "" {
		flags := protocol.NewBitset(PlayerAuthInputBitsetSize)
		flags.Set(InputFlagClientAckServerData)
		input = flags.Uint64()
	}
	io.Varuint64(&input)
	io.Varuint64(&pk.Tick)
}

// marshalV4 极简版：只有「位置(12) + 朝向(8)」= 20 字节。
//
// 依据：客户端 sendto 实测帧长 35/32/36/24/16 -> 去掉 RakNet 头(8) 后
// 加密负载 27/24/28/16/8，AES 块对齐后明文约 11~20 字节。
// 我们的完整布局是 79 字节，多出 4 倍 -- 多发的内容会让服务端错位解析。
//
// NC_AUTH_V4_ROT=yp 可把朝向顺序换成 (Yaw, Pitch)。
func (pk *PlayerAuthInput) marshalV4(io protocol.IO) {
	io.Vec3(&pk.Position)
	if os.Getenv("NC_AUTH_V4_ROT") == "yp" {
		io.Float32(&pk.Yaw)
		io.Float32(&pk.Pitch)
		return
	}
	io.Float32(&pk.Pitch)
	io.Float32(&pk.Yaw)
}

// marshalV6 标准 gophertunnel 布局（与 PhoenixBuilder pb-final 逐行一致）
func (pk *PlayerAuthInput) marshalV6(io protocol.IO) {
	io.Float32(&pk.Pitch)
	io.Float32(&pk.Yaw)
	io.Vec3(&pk.Position)
	io.Vec2(&pk.MoveVector)
	io.Float32(&pk.HeadYaw)
	io.Bitset(&pk.InputData, PlayerAuthInputBitsetSize)
	io.Varuint32(&pk.InputMode)
	io.Varuint32(&pk.PlayMode)
	io.Varuint32(&pk.InteractionModel)
	io.Float32(&pk.InteractPitch)
	io.Float32(&pk.InteractYaw)
	io.Varuint64(&pk.Tick)
	io.Vec3(&pk.Delta)

	if pk.InputData.Load(InputFlagPerformItemInteraction) {
		io.PlayerInventoryAction(&pk.ItemInteractionData)
	}
	if pk.InputData.Load(InputFlagPerformItemStackRequest) {
		protocol.Single(io, &pk.ItemStackRequest)
	}
	if pk.InputData.Load(InputFlagPerformBlockActions) {
		protocol.SliceVarint32Length(io, &pk.BlockActions)
	}
	if pk.InputData.Load(InputFlagClientPredictedVehicle) {
		io.Vec2(&pk.VehicleRotation)
		io.Varint64(&pk.ClientPredictedVehicle)
	}
	io.Vec2(&pk.AnalogueMoveVector)
	// 官方客户端（1.21.130）尾部额外字段，按 mc_bedrock.bin rec1 的 106 字节 payload 对齐：
	//   65..72 AnalogueMoveVector(8)
	//   73     bool false
	//   74..85 CameraOrientation(12)
	//   86..93 RawMoveVector(8)
	//   94     bool false
	//   95..98 float32 重复 Pitch
	//   99..102 float32 重复 Yaw
	//   103..105 bool,true,false
	var neteaseZero0 bool
	io.Bool(&neteaseZero0)
	io.Vec3(&pk.CameraOrientation)
	io.Vec2(&pk.RawMoveVector)
	var neteaseZero1 bool
	io.Bool(&neteaseZero1)
	io.Float32(&pk.Pitch)
	io.Float32(&pk.Yaw)
	var neteaseB2, neteaseB3, neteaseB4 bool
	neteaseB3 = true
	io.Bool(&neteaseB2)
	io.Bool(&neteaseB3)
	io.Bool(&neteaseB4)
}
