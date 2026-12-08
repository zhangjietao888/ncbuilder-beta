package dial

// 进服阶段「官方客户端会发、我们以前没发」的那些包，全部集中在这个文件里。
//
// 为什么要单开一个文件
// --------------------
// 官方 Bedrock 客户端（网易租赁服用的也是同一套 Bedrock 协议，版本 1.21.130 /
// protocol 898）在 Login 之后的包序是：
//
//	RequestNetworkSettings        客户端 -> 服务端
//	Login                         客户端 -> 服务端（离线自签链 / 网易链）
//	ClientToServerHandshake       客户端 -> 服务端（服务端发了 ServerToClientHandshake 才回）
//	ClientCacheStatus             客户端 -> 服务端（PlayStatus=LoginSuccess 之后）
//	ResourcePackClientResponse(1) 客户端 -> 服务端（SendPacks，需要下载贴图包时）
//	ResourcePackClientResponse(2) 客户端 -> 服务端（AllPacksDownloaded / 我方策略=拒包）
//	ResourcePackClientResponse(3) 客户端 -> 服务端（Completed）
//	RequestChunkRadius            客户端 -> 服务端（ItemRegistry 之后）
//	SetLocalPlayerAsInitialised   客户端 -> 服务端（ChunkRadiusUpdated + PlayStatus=PlayerSpawn）
//	NetworkStackLatency（回包）    客户端 -> 服务端（服务端带 NeedsResponse 的探针，逐条回）
//	PlayerAuthInput（每 tick）     客户端 -> 服务端（服务端权威移动模式）
//	MovePlayer（非权威移动模式）    客户端 -> 服务端
//	SubChunkRequest（按需）        客户端 -> 服务端
//
// 前面 9 条 gophertunnel 自己会发（见 minecraft/dial.go:342、conn.go:927、
// conn.go:1388、conn.go:978/986/1001、conn.go:1328、conn.go:1438），
// 我们在 dial.go 里又补了网易私有的 PyRpc 进服序列。
//
// 缺的是后面这几条主动上报/回包，这个文件负责补：
//
//	NetworkStackLatency 回包   --  纯回包，风险极低 -> Options.FullPackets 控制（默认开）
//	PlayerAuthInput            --  主动上报位置，网易走自己的移动通道 -> FullRiskyPackets
//	MovePlayer 心跳            --  同上 -> FullRiskyPackets
//
// 两个开关都默认「不改变现有行为的安全性」：FullPackets 默认开（只加回包），
// FullRiskyPackets 默认关（主动上报包需要实测确认不被踢再打开）。
//
// 不发的（有明确理由，见 docs/完整包对照.md）：
//
//	TickSync        --  gophertunnel 1.53 / protocol 898 里已经没有这个包
//	                    （packet 包里没有 tick_sync.go，id.go 里也没有 IDTickSync），
//	                    官方 1.21 客户端也不再发；tick 由 PlayerAuthInput.Tick 承担。
//	PlayerSkin      --  只在玩家自己换皮肤时发，进服阶段官方不发。
//	Interact        --  只在真的交互（攻击/使用）时发，进服阶段没有交互对象。

import (
	"encoding/binary"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// fullPacketInterval 主动上报包的发送间隔。
//
// 官方是每 tick（50ms）一条 PlayerAuthInput；我们不是真客户端，没必要这么密，
// 1 秒一条足够让服务端认为「这个客户端还活着」，同时不会把带宽吃掉。
const fullPacketInterval = time.Second

// parseNetworkStackLatency 手工解 S2C 的 NetworkStackLatency 载荷。
//
// 走这条手工路的原因：PacketFunc 拿到的是**原始字节**（还没解码），
// 而库里的解码器在登录阶段不一定会把这条包交给上层，所以只能自己拆。
// 布局：int64-LE Timestamp | bool NeedsResponse（packet/network_stack_latency.go）。
func parseNetworkStackLatency(payload []byte) (ts int64, needsResponse bool, ok bool) {
	if len(payload) < 8 {
		return 0, false, false
	}
	ts = int64(binary.LittleEndian.Uint64(payload[:8]))
	if len(payload) < 9 {
		return ts, false, true
	}
	return ts, payload[8] != 0, true
}

// fullSpawnPackets 在官方包序里 SetLocalPlayerAsInitialised 之后补发主动上报包。
//
// 幂等：只会真正执行一次。两个地方会调它 --
//  1. SpawnAndJoin 里，我们自己确认出生后主动发 SetLocalPlayerAsInitialised 的那条路；
//  2. run() 里，SpawnAndJoin 正常返回之后。
//
// 为什么要两处：网易租赁服上真正把连接标成 loggedIn 的往往是 gophertunnel 自己
// （conn.go:1431 tryFinaliseClientConn -- 收到 ChunkRadiusUpdated + PlayStatus=PlayerSpawn
// 就自己补一条 SetLocalPlayerAsInitialised），而那条包会被库的 handle 消费掉，
// 我们的 ReadPacket 循环根本看不见，于是 SpawnAndJoin 里 spawned 一直是 false。
// 只挂在 1 上的话，补包在真服上永远发不出去。
func (c *Conn) fullSpawnPackets() {
	c.fullOnce.Do(func() {
		if !c.full {
			c.Logf("[完整包] 已关闭（Options.FullPackets=false），只发既有序列")
			return
		}
		if !c.spawned.Load() {
			// 备用判据：库收到 ChunkRadiusUpdated 会把 gameData.ChunkRadius 填上
			// （conn.go:1363）。有值说明服务端已经认了我们的区块半径请求，
			// 出生流程走完了一半，按「已出生」处理。
			if c.inner.ChunkRadius() > 0 {
				c.spawned.Store(true)
			}
		}
		if !c.spawned.Load() {
			c.Logf("[完整包] 没确认出生（没看到 PlayStatus=3、也没收到 ChunkRadiusUpdated），" +
				"不主动上报位置；NetworkStackLatency 回包照旧生效")
			return
		}
		if !c.fullRisky {
			c.Logf("[完整包] 回包类补包已开启（NetworkStackLatency）；" +
				"PlayerAuthInput/MovePlayer 默认关闭（Options.FullRiskyPackets=true 才发）")
			return
		}
		if err := c.sendAuthInput(); err != nil {
			c.Logf("[完整包] PlayerAuthInput 发送失败: %v", err)
		} else {
			c.Logf("[完整包] 已发 PlayerAuthInput（tick=%d）", c.authTick.Load())
		}
		if err := c.sendMovePlayer(packet.MoveModeReset); err != nil {
			c.Logf("[完整包] MovePlayer 发送失败: %v", err)
		} else {
			c.Logf("[完整包] 已发 MovePlayer(MoveModeReset)")
		}
	})
}

// sendAuthInput 发一条 PlayerAuthInput。
//
// 字段取「站着不动」的形态：位置用客户端自己记的 pos（出生点 / 最近一次 /tp 目标），
// 输入位图全 0（没有任何按键），朝向 0。官方客户端在这个状态下发的就是这个形状。
func (c *Conn) sendAuthInput() error {
	x, y, z := c.Position()
	bits := protocol.NewBitset(packet.PlayerAuthInputBitsetSize)
	pk := &packet.PlayerAuthInput{
		Pitch:             0,
		Yaw:               0,
		Position:          mgl32.Vec3{float32(x), float32(y), float32(z)},
		MoveVector:        mgl32.Vec2{},
		HeadYaw:           0,
		InputData:         bits,
		InputMode:         packet.InputModeTouch,
		PlayMode:          packet.PlayModeNormal,
		InteractionModel:  packet.InteractionModelTouch,
		InteractPitch:     0,
		InteractYaw:       0,
		Tick:              c.authTick.Add(1),
		CameraOrientation: mgl32.Vec3{0, 0, 1},
	}
	return c.inner.WritePacket(pk)
}

// sendMovePlayer 发一条 MovePlayer。
//
// mode 用 packet.MoveModeReset（2）：官方客户端进服第一条 MovePlayer 就是这个模式，
// 作用是「把我当前的位置重设一遍」，服务端收到后才会把我们的实体摆到正确位置。
func (c *Conn) sendMovePlayer(mode byte) error {
	gd := c.inner.GameData()
	x, y, z := c.Position()
	return c.inner.WritePacket(&packet.MovePlayer{
		EntityRuntimeID:       gd.EntityRuntimeID,
		Position:              mgl32.Vec3{float32(x), float32(y), float32(z)},
		Pitch:                 0,
		Yaw:                   0,
		HeadYaw:               0,
		Mode:                  mode,
		OnGround:              true,
		RiddenEntityRuntimeID: 0,
		Tick:                  c.authTick.Load(),
	})
}

// fullPacketLoop 处理「官方会发、我们要在会话里持续发」的那些包。
//
// ch 里是 PacketFunc 收到的 S2C NetworkStackLatency 时间戳（原始字节里拆出来的）。
// 服务端的探针必须逐条回，否则它认为链路卡住（网易把这种客户端标成「网络异常」）。
func (c *Conn) fullPacketLoop(ch <-chan int64) {
	ticker := time.NewTicker(fullPacketInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.inner.Context().Done():
			return
		case ts := <-ch:
			if err := c.inner.WritePacket(&packet.NetworkStackLatency{
				Timestamp: ts,
				// 官方回包把 NeedsResponse 置 false（回包不需要再被回）
				NeedsResponse: false,
			}); err != nil {
				c.Logf("[完整包] NetworkStackLatency 回包失败: %v", err)
				continue
			}
			c.nlEcho.Add(1)
		case <-ticker.C:
			if !c.fullRisky || !c.spawned.Load() {
				continue
			}
			if err := c.sendAuthInput(); err != nil {
				// 写失败通常是连接已经断了，这里不刷屏
				return
			}
			// 每 5 秒补一条 MovePlayer，模拟真客户端的移动上报
			if n := c.authTick.Load(); n%5 == 0 {
				_ = c.sendMovePlayer(packet.MoveModeNormal)
			}
		}
	}
}
