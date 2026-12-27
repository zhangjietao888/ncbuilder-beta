// Package dial 把「连上租赁服」这一步收成一个函数。
//
// 协议栈用 gophertunnel（业界事实标准，PhoenixBuilder / 各类工具都基于它）。
// 我们只负责三件事：
//
//  1. 把身份数据填进去（离线自签链 + 网易需要的 extraData）
//  2. 关掉资源包下载（机器人不需要贴图，下载会卡几十秒）
//  3. 连上之后把 GameData 交出来
//
// 为什么用「离线自签链」
// --------------------
// gophertunnel 的 Dialer 在没有 TokenSource/XBLClient 时会走 login.EncodeOffline：
// 用客户端自己的 P-384 密钥签一条两截链。租赁服只验签名不问来源，
// 所以这条链能通过 -- 前提是 extraData 里的字段对得上（见 auth 包）。
package dial

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"log/slog"

	"github.com/sandertv/go-raknet"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"nc/internal/auth"
	"nc/internal/netease"
	"nc/internal/netx"
)

// Options 拨号参数
type Options struct {
	// Address RakNet 地址（IP:端口）
	Address string
	// Identity 身份（来自 auth 包）
	Identity *auth.IdentityData
	// Timeout 连接超时
	Timeout time.Duration
	// ClientKey 连接使用的私钥；链必须是用它（的公钥）签的。
	ClientKey *ecdsa.PrivateKey
	// AutoHeartbeat 自动回网易心跳（默认开启；不回会被踢）
	AutoHeartbeat bool
	// DisableAutoHeartbeat 显式关闭自动心跳（排查用）
	DisableAutoHeartbeat bool
	// Trace 打开报文追踪（每条包打一行 id 与长度）
	Trace bool
	// DumpPath 把所有报文完整写进文件（方向 id 长度 hex），用于离线分析
	DumpPath string
	// ChainData 直接使用这段登录链（来自验证服务器）。
	// 为空时走离线自签（链里没有 netease_sid，网易租赁服会忽略这种链）。
	ChainData string
	// BotComponent 网易 bot 组件（FunAuth/Bunker 登录拿到的 outfit_info），会写进 SyncUsingMod
	BotComponent map[string]int64
	// UID 网易数字 uid（进服序列里要报给服务端）
	UID int64
	// ChunkRadius 出生时请求的区块半径（0 -> 16）
	ChunkRadius int32
	// SpawnTimeout 等 PlayStatus=PlayerSpawn 的超时（0 -> 15s）
	SpawnTimeout time.Duration
	// LegacyCommandRequest 用标准 CommandRequest（仅官方服务器；租赁服会断）
	LegacyCommandRequest bool
	// ForceSpawnInit 没等到 PlayStatus=3 也发 SetLocalPlayerAsInitialised
	ForceSpawnInit bool
	// Authd 验证服务器地址，例如 http://127.0.0.1:2334（留空则不接）
	Authd string
	// NoChallengeReply 不应答任何挑战（A/B 对照用）
	NoChallengeReply bool
	// SkipNearBlockNBT 写 NBT 方块前不传送到它附近（默认会传）
	SkipNearBlockNBT bool
	// AutoSubChunk 收到 LevelChunk 时主动发 SubChunkRequest 拉取子区块
	AutoSubChunk bool
	// JSONRaw NeteaseJson 只发 JSON 字节（不带 varint 长度）
	JSONRaw bool
	// KeepLoginUID 强制发送 LOGIN_UID（默认不发：实测该包会让服务端断开）
	KeepLoginUID bool
	// NoLoginUID 不发 NeteaseJson 的 LOGIN_UID
	NoLoginUID bool
	// JoinSteps 只发前 N 条进服消息（0=全发）
	JoinSteps int
	// NoUIInit 不发 PlayerUiInit
	NoUIInit bool
	// UIVariant PlayerUiInit 载荷变体（0=不发，1=裸字符串，2=map RuntimeID，3=数字，4=map playerId）
	UIVariant int
	// VipModule PlayerUiInit 的 module 名（默认 vipEventSystem）
	VipModule string
	// StagedJoin 逐条发送进服消息并在每条之后自检连接状态
	StagedJoin bool
	// SkipChunkRequest 不发送 RequestChunkRadius（网易租赁服上发了会断线）
	SkipChunkRequest bool
	// SkipMCPCheck 省略 ClientLoadAddonsFinishedFromGac（跳过 MCP 校验）
	SkipMCPCheck bool
	// SkipJoinSequence 不发送登录后的那串 PyRpc / 不做出生握手（排查用）
	SkipJoinSequence bool
	// NeteaseJSONPacketID NeteaseJson 的 packet id；0 表示不发。
	// 默认取 netease.NeteaseJSONPacketID（203，来自 neo-omega-kernel 的 id 表）。
	NeteaseJSONPacketID uint32
	// PacketDelay 上行包之间的最小间隔（握手阶段用，模拟真实客户端）。
	// 设为 0 表示不节流（会很快，容易被服务端当异常客户端踢）。
	PacketDelay time.Duration
	// PlayDelay 进游戏后把间隔降到这个值（命令下发另有 --rate 限速）
	PlayDelay time.Duration
	// RakNetProtocol RakNet 握手协议版本。
	// 网易租赁服 = 8，官方 Bedrock = 11。0 表示用默认值（8）。
	RakNetProtocol byte
	// PyRPCPacketID 网易 PyRpc 通道的 packet id。
	// 0 表示未知（此时握手包不会发出去，只报告跳过）--
	// 这个 id 属于服务端私有协议，必须实测确认，不能猜。
	PyRPCPacketID uint32
	// FullPackets 补齐「官方客户端会发、我们以前没发」的包（见 fulljoin.go）：
	// NetworkStackLatency 回包，以及 FullRiskyPackets 打开时的 PlayerAuthInput / MovePlayer。
	//
	// nil 视为开启。置 false 可一键退回旧行为
	// （只发 gophertunnel 自带序列 + 网易 PyRpc 进服序列）。
	FullPackets *bool
	// FullRiskyPackets 连「主动上报位置」的包也发（PlayerAuthInput / MovePlayer）。
	// 默认关闭：网易租赁服走自己的移动通道，多发需要先实测确认不会被踢。
	FullRiskyPackets bool
	// Tap 收到服务端下行包时回调（原始载荷，不含包头），供代理转发用。
	Tap func(packetID uint32, payload []byte)
	// S2CHook 解码后的下行包回调（登录阶段也会触发），代理用它完整转发 S2C。
	S2CHook func(pk packet.Packet)
	// Logf 日志回调（可为 nil）
	Logf func(format string, args ...any)
}

// Bool 取一个 *bool，方便写 dial.Options{FullPackets: dial.Bool(false)}。
func Bool(b bool) *bool { return &b }

// fullEnabled 解析 Options.FullPackets 的三态：nil（未设置）= 开启。
func fullEnabled(opt Options) bool {
	return opt.FullPackets == nil || *opt.FullPackets
}

// Conn 是对 gophertunnel 连接的薄封装
type Conn struct {
	inner *minecraft.Conn
	Logf  func(format string, args ...any)
	// sink 发包出口。nil 表示走 inner（生产路径）；单元测试里换成记录器，
	// 这样「点击 -> OpenSign -> BlockActorData」这种多步链路可以离线断言发包顺序。
	sink packetWriter
	// done 连接关闭信号。Close 时关闭，让心跳循环、子区块发送循环退出。
	// 没有它的话：hbCh/scCh 永远不会关闭，这两个循环会一直阻塞在 channel 上，
	// 每次重连泄漏一组 goroutine 并一直持有旧 Conn（实测 RSS 随重连次数上涨）。
	done      chan struct{}
	closeOnce sync.Once
	// stateMu/st 交互与朝向状态（懒创建，见 events.go / aim.go）。
	// 每连接一份，多机器人并存时互不干扰。
	stateMu sync.Mutex
	st      *connState
	// botComponent 网易 bot 组件（来自 Bunker 登录）
	botComponent map[string]int64
	// pyrpcID 见 Options.PyRPCPacketID
	pyrpcID uint32
	// legacyCommand 用旧的标准 CommandRequest 通道（仅官方服务器）
	legacyCommand bool
	// echoDumped 调试用：已打印的命令回执条数
	echoDumped int
	// inv 背包快照（登录阶段由 legacy InventoryTransaction 推下来）
	inv *invTracker
	// nbtSent 已写入的 NBT 方块数
	nbtSent atomic.Int64
	// nbtDegradedActors / nbtDegradedItems：实际走 replaceitem 回退时，
	// 被丢弃复杂 tag 的方块实体数及其中的物品数（会话累计）。
	nbtDegradedActors atomic.Int64
	nbtDegradedItems  atomic.Int64
	// nbtCommandStaged：按安全策略强制成“需红石、不首tick”的命令方块数。
	nbtCommandStaged atomic.Int64
	// nbtUnconfirmed：仅确认写包返回、尚未经服务器读回验证的 BlockActorData 数。
	nbtUnconfirmed atomic.Int64
	// nearNBT 写 NBT 前是否先传送到方块附近
	nearNBT bool
	// cmdFail 服务端回报 executeResult=false 的条数（命令失败）
	cmdFail atomic.Int64
	// cmdEcho 服务端回来的命令回执条数
	cmdEcho atomic.Int64
	// auxFail 只统计确实无害的辅助无操作（清理不存在的 ncbuild、空场景清掉落物）
	auxFail atomic.Int64
	// lastRecv 最后一次收到服务端包的时间（纳秒），用来判断"假死"
	lastRecv atomic.Int64

	// dead 连接已断（收到 Disconnect 或写失败）；由 Dial 里创建并共享给收包回调
	dead *atomic.Bool

	// opKnown/opState 从 PermissionStateInit 得到的 OP 权限状态
	opKnown atomic.Bool
	opState atomic.Bool

	// CmdOutput 收到命令输出时的回调（REPL 里发 /list 之类要显示服务端返回）
	cmdOutMu  sync.RWMutex
	CmdOutput func(cmd, msg string)

	// cmdByUUID 记录最近发出的 AI 命令（uuid -> 命令原文），
	// 失败回执里带 uuid，用它把失败的命令反查出来
	cmdByUUID sync.Map
	cmdSeq    int64

	// aiCmdSent 已发送的 AI 命令计数
	aiCmdSent int64
	// forceSpawnInit 没等到 PlayStatus=3 也发 SetLocalPlayerAsInitialised
	forceSpawnInit bool
	// NoChallengeReply 不应答任何挑战（A/B 用）
	NoChallengeReply bool
	// authd 验证服务器地址（算挑战答案用）；空表示不接
	authd string
	// uid 网易数字 uid
	uid int64
	// jsonRaw NeteaseJson 不带 varint 长度前缀
	jsonRaw bool
	// noLoginUID 不发 LOGIN_UID
	noLoginUID bool
	// joinSteps 只发前 N 条进服消息（0=全发，二分定位用）
	joinSteps int
	// uiVariant PlayerUiInit 载荷变体（0=不发）
	uiVariant int
	// vipModule PlayerUiInit 的 module 名
	vipModule string
	// stagedJoin 逐条进服消息自检（定位是哪条把连接弄断的）
	stagedJoin bool
	// skipChunkRequest 不发 RequestChunkRadius（网易租赁服上会断线）
	skipChunkRequest bool
	// jsonID NeteaseJson 的 packet id（0 = 不发）
	jsonID uint32
	// hbSent / hbRecv 心跳计数（观察会话是否还活着）
	hbSent atomic.Int64
	hbRecv atomic.Int64
	// pos 机器人的「已知位置」。
	//
	// 注意这是客户端侧的记忆：出生点从 GameData 拿，之后每次 /tp 成功就更新成
	// 目标点。没有接 MovePlayer 回读，所以玩家自己走动后这里会偏 --
	// 导入场景只靠 /tp 定位，够用。
	posMu sync.Mutex
	pos   [3]float64
	// displayName / xuid 聊天发言用（登录后由 SetChatIdentity 设置）
	displayName string
	xuid        string
	// full / fullRisky 见 Options.FullPackets / Options.FullRiskyPackets
	full      bool
	fullRisky bool
	// fullOnce 让 fullSpawnPackets 只跑一次（SpawnAndJoin 与 run 两处都会调）
	fullOnce sync.Once
	// spawned 是否确认出生（收到 PlayStatus=3，或 --force-spawn-init）
	spawned atomic.Bool
	// authTick PlayerAuthInput 的 tick 计数（官方每 tick +1，我们按秒 +1）
	authTick atomic.Uint64
	// nlEcho 已回出去的 NetworkStackLatency 条数（排障用）
	nlEcho atomic.Int64
	// grab 抓方块用的注册表（运行时 ID -> 方块名）与子区块回调
	grab *grabState
}

// GameData 服务器返回的入场数据（位置、世界名等）
func (c *Conn) GameData() minecraft.GameData {
	return c.inner.GameData()
}

// Inner 暴露底层连接（需要发原始包时用）
func (c *Conn) Inner() *minecraft.Conn { return c.inner }

// Close 断开
// Latency 当前链路 RTT（自适应调速的反馈信号）
func (c *Conn) Latency() time.Duration { return c.inner.Latency() }

func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		if c.done != nil {
			close(c.done)
		}
	})
	if c.inner != nil {
		return c.inner.Close()
	}
	return nil
}

// WritePacket 发一个包
//
// 出口统一走 writeOut：生产环境就是 inner.WritePacket；单元测试里换成记录器。
func (c *Conn) WritePacket(pk packet.Packet) error { return c.writeOut(pk) }

// SendHandshake 发一个进服握手包（走网易私有 PyRpc 通道）。
//
// 为什么可能发不出去：PyRpc 的 packet id 属于服务端私有协议，标准实现里没有。
// 没配置 id 时这里**明确返回错误**而不是猜一个 -- 猜错会直接被踢，
// 比不发更难排查。
// Heartbeat 返回 (已发, 已收)
func (c *Conn) Heartbeat() (sent, recv int64) { return c.hbSent.Load(), c.hbRecv.Load() }

// NetworkStackLatencyEchoes 已回出去的 NetworkStackLatency 条数。
//
// 官方客户端会逐条回服务端的这个探针；数字一直是 0 说明服务端没发、
// 或者 Options.FullPackets 被关掉了 -- 排障时先看这个值。
func (c *Conn) NetworkStackLatencyEchoes() int64 { return c.nlEcho.Load() }

// Position 返回已知位置
func (c *Conn) Position() (x, y, z float64) {
	c.posMu.Lock()
	defer c.posMu.Unlock()
	return c.pos[0], c.pos[1], c.pos[2]
}

// SetPosition 手动更新已知位置（传送后调用）
func (c *Conn) SetPosition(x, y, z float64) {
	c.posMu.Lock()
	defer c.posMu.Unlock()
	c.pos = [3]float64{x, y, z}
}

// SendCommand 下发一条命令（不带前导斜杠）。
//
// 走 CommandRequest，Origin 用 CommandOriginPlayer -- 对权限判定等同于
// 玩家自己在聊天框里敲命令，所以要求这个账号有 op / 建造权限。
// SendCommand 执行一条命令。
//
// 默认走网易 AI 命令通道（ModEventC2S / aiCommand / ExecuteCommandEvent）：
// 标准 CommandRequest 在租赁服上会被直接断开，实测第一条 fill 就掉线。
// 需要旧行为时用 SendCommandRequest。
func (c *Conn) SendCommand(cmd string) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	if c.legacyCommand {
		return c.SendCommandRequest(cmd)
	}
	return c.SendAICommand(cmd)
}

// SendCommandRequest 发标准 Bedrock 的 CommandRequest（官方服务器用，网易租赁服会断）
func (c *Conn) SendCommandRequest(cmd string) error {
	pk := &packet.CommandRequest{
		CommandLine: cmd,
		CommandOrigin: protocol.CommandOrigin{
			Origin:    protocol.CommandOriginPlayer,
			UUID:      uuid.New(),
			RequestID: "",
		},
		Internal: false,
		Version:  "",
	}
	return c.inner.WritePacket(pk)
}

// heartbeatLoop 处理网易自定义通道（ID 200）。
//
// 服务端周期性发 S2CHeartBeat，必须回 C2SHeartBeat，否则过一会儿就被踢：
//
//	Disconnect(reason=110, message="netease.report.kick.hint")
//
// 其它消息（ModEventS2C 等）只记录，不需要回复。
func (c *Conn) heartbeatLoop(ch <-chan []byte) {
	for {
		var payload []byte
		select {
		case p, ok := <-ch:
			if !ok {
				return
			}
			payload = p
		case <-c.done:
			return
		}
		c.lastRecv.Store(time.Now().UnixNano())
		f, err := netease.DecodeFrame(payload)
		if err != nil {
			c.Logf("[netease] 自定义消息解析失败: %v", err)
			continue
		}
		// 命令回执类事件数量极大（每条命令一条），只计数不打印，
		// 否则日志 IO 和字符串处理会把吞吐吃掉。
		if os.Getenv("NC_LOG_ALL") != "" {
			c.Logf("[all] %s", netease.Snapshot(f.Body))
		}
		if netease.IsCommandEcho(f.Body) {
			c.cmdEcho.Add(1)
			// 按 uuid 投递给等待者（REPL 的 /命令 用）
			{
				e := cmdEchoEvent{
					UUID: netease.CommandUUID(f.Body),
					Cmd:  netease.CommandName(f.Body),
				}
				if msg, ok := netease.CommandMessage(f.Body); ok {
					e.Msg, e.HasMsg = msg, true
				}
				if ok, found := netease.CommandResult(f.Body); found {
					e.OK, e.HasResult = ok, true
				}
				dispatchEcho(e)
			}
			c.cmdOutMu.RLock()
			cmdOut := c.CmdOutput
			c.cmdOutMu.RUnlock()
			if cmdOut != nil {
				if msg, ok := netease.CommandMessage(f.Body); ok {
					cmdOut(netease.CommandName(f.Body), msg)
				}
			}
			// 回执到了就把 uuid -> 命令 的登记删掉：这条已经用不上了，
			// 留着只会在长会话里越堆越多（实测 4 小时挂机内存爬 30->112MB）。
			if u := netease.CommandUUID(f.Body); u != "" {
				okResult, found := netease.CommandResult(f.Body)
				// NC_LOG_CMDFAIL=1：把失败回执的原文与对应命令直接打到 stderr。
				// 两个分支都要打 -- 原来「UUID 对不上」那条只计数不打印，
				// 而导入时大量命令走的正是那条，所以日志里一条 [fail] 都看不到。
				dbgFail := os.Getenv("NC_LOG_CMDFAIL") != ""
				if cmd, hit := c.cmdByUUID.LoadAndDelete(u); hit {
					if found && !okResult {
						// 清掉落物的 kill 例外：场景里没有掉落物时
						// "kill @e[type=item]" 必然回 executeResult=false
						// （选择器匹配不到实体），但这不是导入失败。
						// 之前它被算进失败数，一份干净的建筑也显示「失败 3 条」。
						if cs, _ := cmd.(string); isAuxFailCmd(cs) {
							c.auxFail.Add(1)
						} else {
							c.cmdFail.Add(1)
						}
						c.Logf("[fail] %v", cmd)
						if dbgFail {
							fmt.Fprintf(os.Stderr, "[cmdfail] uuid=%s cmd=%v raw=%s\n",
								u, cmd, netease.Brief(f.Body))
						}
					}
				} else if found && !okResult {
					c.cmdFail.Add(1)
					if dbgFail {
						fmt.Fprintf(os.Stderr, "[cmdfail-nohit] uuid=%s raw=%s\n",
							u, netease.Brief(f.Body))
					}
				}
			}
			if os.Getenv("NC_LOG_ECHO") != "" && c.echoDumped < 3 {
				c.echoDumped++
				c.Logf("[echo] %v", netease.Snapshot(f.Body))
			}
			continue
		}
		if brief := netease.Brief(f.Body); !strings.Contains(brief, "vipEventSystem") {
			c.Logf("[netease] 收到 %s%s", netease.Describe(f), brief)
		}
		if os.Getenv("NC_LOG_MODEVENT_FULL") != "" {
			c.Logf("[modfull] header=%d body=%#v", f.Header, f.Body)
		}

		// 服务端推的权限表里就有 op，直接用它判断，不用发探针命令
		if perms, ok := netease.PermissionState(f.Body); ok {
			if v, has := perms["op"]; has {
				c.opState.Store(v)
				c.opKnown.Store(true)
				c.Logf("[perm] 服务端授权 op=%v", v)
			}
		}

		// 挑战应答。服务端会发 GetStartType / GetMCPCheckNum，不回就等着被断。
		if reply, name, need := netease.ChallengeReply(f.Body); need {
			payload, err := netease.EncodePyRpc(reply)
			if err != nil {
				c.Logf("[挑战] %s 应答编码失败: %v", name, err)
			} else if err := c.inner.WritePacket(&rawPacket{
				id: uint32(netease.PyRpcPacketID), payload: payload,
			}); err != nil {
				c.Logf("[挑战] %s 应答发送失败: %v", name, err)
			} else {
				c.Logf("[挑战] 已回 %s（%d 字节）", "SetStartType/HeartBeat", len(payload))
			}
		} else if name == netease.CmdGetMCPCheckNum {
			if first, second, ok := netease.ParseMCPChallenge(f.Body); ok {
				c.Logf("[挑战] GetMCPCheckNum first=%q second=%q（需要验证服务器算答案）", first, second)
				if c.authd != "" {
					if ans, err := c.fetchCheckNum(first, second); err != nil {
						c.Logf("[挑战] 取答案失败: %v", err)
					} else {
						payload, _ := netease.EncodePyRpc(netease.SetMCPCheckNumValue(ans))
						if err := c.inner.WritePacket(&rawPacket{
							id: uint32(netease.PyRpcPacketID), payload: payload,
						}); err == nil {
							c.Logf("[挑战] 已回 SetMCPCheckNum")
						}
					}
				}
			}
		}

		reply, isHB, err := netease.HeartbeatReply(payload)
		if err != nil {
			c.Logf("[netease] 生成心跳回包失败: %v", err)
			continue
		}
		if !isHB {
			continue
		}
		c.hbRecv.Add(1)
		if err := c.inner.WritePacket(&rawPacket{id: netease.CustomPacketID, payload: reply}); err != nil {
			c.Logf("[netease] 心跳回包发送失败: %v", err)
			continue
		}
		c.hbSent.Add(1)
		if t, ok := netease.HeartbeatT(payload); ok {
			c.Logf("[netease] 已回心跳 t=%d", t)
		} else {
			c.Logf("[netease] 已回心跳")
		}
	}
}

// rawPacket 发送「裸载荷」包（不带长度前缀）。
//
// packet.Unknown 的 Marshal 会写 varint 长度再写内容，而网易自定义通道的
// 载荷前面只有一个 varint 头（不是长度），所以不能用它回包。
func (c *Conn) SendHandshake(name string, payload []byte) error {
	if c.pyrpcID == 0 {
		return fmt.Errorf("未配置 PyRPC packet id（配置项 netease.pyrpc_packet_id），跳过 %s", name)
	}
	return c.inner.WritePacket(&packet.Unknown{PacketID: c.pyrpcID, Payload: payload})
}

// ReadPacket 读一个包
func (c *Conn) ReadPacket() (packet.Packet, error) { return c.inner.ReadPacket() }

// run 执行一次拨号
//
// 注意 Dialer 的几个开关：
//   - DownloadResourcePack 返回 false：不下载资源包
//   - EnableClientCache=false：不要 blob 缓存，避免服务端塞大包
//   - DisconnectOnUnknownPackets=false：租赁服有自定义包，不能一见未知就断
func run(ctx context.Context, opt Options) (*Conn, error) {
	// 连接是否已断（收包回调和 Conn 共用）
	deadFlag := new(atomic.Bool)

	logf := opt.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var dump *os.File
	if opt.DumpPath != "" {
		f, err := os.Create(opt.DumpPath)
		if err != nil {
			return nil, fmt.Errorf("创建 dump 文件失败: %w", err)
		}
		dump = f
		defer dump.Close()
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 30 * time.Second
	}
	if !opt.AutoHeartbeat && !opt.DisableAutoHeartbeat {
		opt.AutoHeartbeat = true
	}
	if opt.Identity == nil {
		return nil, fmt.Errorf("缺少身份数据")
	}
	// 先校验地址：底层库对非法地址会 panic，提前拦下来报得更清楚
	if _, _, err := SplitAddr(opt.Address); err != nil {
		return nil, err
	}
	// RakNet 协议版本：网易租赁服是 8，官方是 11。版本不符服务端会直接回
	// IncompatibleProtocolVersion，报 "mismatched protocol: client ... server ..."。
	proto := opt.RakNetProtocol
	if proto == 0 {
		proto = 8
	}
	raknet.SetProtocolVersion(proto)

	hbCh := make(chan []byte, 16)
	scCh := make(chan *packet.SubChunkRequest, 256)
	// nlCh 收 S2C NetworkStackLatency 的时间戳，由 fullPacketLoop 逐条回包（Options.FullPackets）
	var nlCh chan int64
	if fullEnabled(opt) {
		nlCh = make(chan int64, 64)
	}
	tracker := newInvTracker()
	// 抓方块用的注册表：StartGame 的 Blocks 与 ItemRegistry 的 Items 都在这里登记，
	// GrabRegion 解码网络子区块时用它把运行时 ID 还原成方块名。
	grab := newGrabState()
	// selfBox 让 PacketHook 拿到 Conn -- 钩子要在 Dial 之前注册，那时 c 还不存在。
	// 交互类下行包（OpenSign / ContainerOpen / ItemStackResponse）必须走**解码后**的
	// 钩子：OpenSign 的位置是 varint 编码的 UBlockPos，按固定 4 字节小端解会永远对不上。
	selfBox := &atomic.Pointer[Conn]{}

	var errLog *slog.Logger
	if opt.Trace {
		// 打开底层日志：解码失败、未知包这类错误平时是静默的，
		// 排查「连不上但没报错」时必须看得到。
		errLog = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}

	noChallengeReply := opt.NoChallengeReply
	var rawLoginConn []byte
	if p := os.Getenv("NC_RAW_LOGIN_FILE"); p != "" {
		rawLoginConn, _ = os.ReadFile(p)
	}
	d := minecraft.Dialer{
		ErrorLog:             errLog,
		RawConnectionRequest: rawLoginConn,
		IdentityData: login.IdentityData{
			DisplayName: opt.Identity.DisplayName,
			Identity:    opt.Identity.Identity,
			XUID:        opt.Identity.XUID,
			TitleID:     opt.Identity.TitleID,
		},
		// ClientData 必须填全：以前只填了 4 个字段，其余是零值
		// （DeviceModel 空、DeviceID 空、CurrentInputMode 0、UIProfile 0...），
		// 这些零值会让服务端看到一个"不像真客户端"的登录包。
		// 下面的取值来自真实客户端抓包（HAR 里的 device_info）。
		ClientData: login.ClientData{
			// 与当前 authentication-v2 的 Android 登录链保持一致；纯 Win 链需要先走通 Windows auth2。
			DeviceOS:         protocol.DeviceAndroid,
			GameVersion:      protocol.CurrentVersion,
			LanguageCode:     "zh_CN",
			GrowthLevel:      1,
			DeviceModel:      clientDeviceModel(),
			DeviceID:         clientDeviceID(),
			ClientRandomID:   clientRandomID(),
			CurrentInputMode: 1, // 1 = 触屏/移动端
			DefaultInputMode: 1,
			UIProfile:        0, // 0 = Classic（网易手机端默认）
			GUIScale:         0,
			PlatformOnlineID: opt.Identity.XUID,
			ThirdPartyName:   opt.Identity.DisplayName,
			ServerAddress:    opt.Address,
			// 以下取自已抓到的官方 1.21.130 Windows 客户端 clientData（47 字段里的客户端特征）。
			ArmSize:                          "wide",
			GraphicsMode:                     1,
			MaxViewDistance:                  96,
			MemoryTier:                       4,
			PlatformType:                     0,
			PremiumSkin:                      true,
			TrustedSkin:                      true,
			OverrideSkin:                     false,
			CompatibleWithClientSideChunkGen: true,
			IsEditorMode:                     false,
			IsReconnect:                      false,
			SkinData:                         defaultSkinData(),
			SkinGeometry:                     defaultSkinGeometry(),
			SkinGeometryVersion:              "MS4yLjU=",
			SkinResourcePatch:                defaultSkinResourcePatch(),
			SkinImageWidth:                   64,
			SkinImageHeight:                  64,
			SkinID:                           "047303f0-db40-4c17-b637-b0da33b3c6c5.047303f0-db40-4c17-b637-b0da33b3c6c5",
			SkinIID:                          "4685159469031337971",
			CapeID:                           "4685159469031337971",
			SelfSignedID:                     "78c6f0ed-4367-3ce1-b274-64bc854296ef",
			SkinColour:                       "#0",
			BloomData:                        "",
		},
		ClientKey:   opt.ClientKey,
		ChainData:   opt.ChainData,
		PacketDelay: opt.PacketDelay,
		// 登录阶段就要能应答挑战：服务端在 StartGame 之前就会发 PyRpc，
		// 不回就 3 秒 EOF（实测）。钩子在 conn 的读循环里被调用。
		ChallengeHook: func(mc *minecraft.Conn, packetID uint32, payload []byte) {
			if noChallengeReply {
				return
			}
			frame, err := netease.DecodeFrame(payload)
			if err != nil {
				return
			}
			reply, name, need := netease.ChallengeReply(frame.Body)
			if !need {
				if name != "" {
					logf("[挑战] 收到 %s（登录阶段，无需回包）", name)
				}
				return
			}
			out, err := netease.EncodePyRpc(reply)
			if err != nil {
				logf("[挑战] %s 应答编码失败: %v", name, err)
				return
			}
			// 在读循环里直接写可能和写缓冲区互锁，放到 goroutine 里
			go func() {
				if err := mc.WritePacket(&rawPacket{
					id: uint32(netease.PyRpcPacketID), payload: out,
				}); err != nil {
					logf("[挑战] %s 应答发送失败: %v", name, err)
					return
				}
				logf("[挑战] 登录阶段已回 %s（%d 字节）", name, len(out))
			}()
		},
		PacketHook: func(pk packet.Packet) {
			if opt.S2CHook != nil {
				opt.S2CHook(pk)
			}
			if tracker != nil {
				tracker.handle(pk)
			}
			// 注册表（方块表 / 物品表）与子区块：抓方块要用
			grab.handle(pk)
			// 交互类下行包：OpenSign / ContainerOpen / ItemStackResponse / 窗口槽位。
			// 这些包会被库自己消费（我们 ReadPacket 看不到），只能在钩子里接。
			if self := selfBox.Load(); self != nil {
				self.dispatchInbound(pk)
			}
			if opt.AutoSubChunk {
				if lc, ok := pk.(*packet.LevelChunk); ok {
					req := buildSubChunkRequest(lc)
					select {
					case scCh <- req:
					default:
					}
				}
			}
		},
		PacketFunc: func(h packet.Header, payload []byte, src, dst net.Addr) {
			if dump != nil {
				dir := "c2s"
				if src != nil && src.String() == opt.Address {
					dir = "s2c"
				}
				fmt.Fprintf(dump, "%s %d %d %x\n", dir, h.PacketID, len(payload), payload)
			}
			// 录制 S2C 原始包（NC_RECORD=<文件>）：供 replay 服务端重放给官方客户端。
			if recPath := os.Getenv("NC_RECORD"); recPath != "" && src != nil && src.String() == opt.Address {
				if f, err := os.OpenFile(recPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
					var rh [8]byte
					binary.LittleEndian.PutUint32(rh[0:], h.PacketID)
					binary.LittleEndian.PutUint32(rh[4:], uint32(len(payload)))
					_, _ = f.Write(rh[:])
					_, _ = f.Write(payload)
					_ = f.Close()
				}
			}
			// 排障：按包 ID 各存一份原始载荷（NC_DUMP_PACKETS=<目录>）
			if dp := os.Getenv("NC_DUMP_PACKETS"); dp != "" && src != nil && src.String() == opt.Address {
				dumpPacketOnce(dp, h.PacketID, payload)
			}
			// 网易自定义通道（ID 200）：把原始载荷交给心跳处理。
			// 注意位置 -- 必须在 !Trace 的提前返回**之前**，
			// 否则只有开了 --trace 才会回心跳（曾经踩过这个坑，表现为
			// 「挂着不掉线但心跳一直 0/0」，其实是根本没入队）。
			//
			// 读路径上 PacketFunc 的参数是 (RemoteAddr, LocalAddr)，
			// 所以 src 等于对端地址就是下行；这里不做方向过滤，
			// 由消息名（S2CHeartBeat）判断，避免方向判断出错时静默失效。
			// 只处理**入站**的私有包。
			//
			// PacketFunc 对读和写都会回调：我们自己发出去的 AI 命令也会被当成
			// 「收到」再解码+打印一遍。高频率下发时这一步开销极大
			// （每条命令一次 msgpack 解码 + 一行日志），是吞吐上不去的元凶之一。
			// 方向判断：src 等于对端地址 = 入站。
			// 方块实体缓存：服务端只在「区块首次发给这个连接」时推 BlockActorData，
			// 而那通常是刚进服那几秒 -- 等用户敲 export 时早就过去了。
			// 这里挂在 PacketFunc 上，从连接建立起就存一份（导出时直接用）。
			if src != nil && src.String() == opt.Address {
				if opt.Tap != nil {
					opt.Tap(h.PacketID, append([]byte(nil), payload...))
				}
				// 排障：入站包清单「毫秒 包ID 长度」（NC_GRAB_RAW 开着才写）
				LogInboundPacket(h.PacketID, len(payload))
				// 排障：给 REPL 的 probe 命令用（没注册就是空转）
				tapInbound(h.PacketID, len(payload))
				cacheActorPacket(h.PacketID, payload)
				// 告示牌编辑器的授权（OpenSign）不在这里接：它的位置是 varint 编码的
				// UBlockPos，只能走 PacketHook 拿解码后的结构（见 events.go）。
			}
			// 排障：我们自己发出去的 BlockActorData 也落盘，
			// 用来和「服务端推回来的那份」对照（发了什么 / 存了什么）。
			if h.PacketID == packet.IDBlockActorData && dst != nil && dst.String() == opt.Address &&
				(src == nil || src.String() != opt.Address) {
				DumpSentActorRaw(payload)
			}
			// 调试：把入站的 BlockActorData 解出来看内容（验证告示牌/容器是否真的写进去）
			if os.Getenv("NC_LOG_ACTOR") != "" && h.PacketID == packet.IDBlockActorData &&
				src != nil && src.String() == opt.Address {
				// BlockActorData 在库里有编码没解码，手工解：位置 + 网络小端 NBT
				rd := protocol.NewReader(bytes.NewBuffer(append([]byte(nil), payload...)), 0, false)
				var pos protocol.BlockPos
				rd.BlockPos(&pos)
				var m map[string]any
				rd.NBT(&m, nbt.NetworkLittleEndian)
				{
					text := ""
					if f, ok := m["FrontText"].(map[string]any); ok {
						text, _ = f["Text"].(string)
					}
					if t, ok := m["Text"].(string); ok && text == "" {
						text = t
					}
					kind, _ := m["id"].(string)
					cmd, _ := m["Command"].(string)
					mode := ""
					if v, ok := m["LPCommandMode"]; ok {
						mode = fmt.Sprintf("%v", v)
					}
					if _, ok := m["Items"]; ok {
						logf("[actor] (%d,%d,%d) id=%s Items=%v", pos.X(), pos.Y(), pos.Z(), kind, m["Items"])
					} else {
						logf("[actor] (%d,%d,%d) id=%s mode=%s cmd=%q text=%q",
							pos.X(), pos.Y(), pos.Z(), kind, mode, cmd, text)
					}
				}
			}

			if h.PacketID == netease.CustomPacketID && src != nil && src.String() == opt.Address {
				cp := append([]byte(nil), payload...)
				select {
				case hbCh <- cp:
				default:
				}
			}
			// 官方客户端会回 NetworkStackLatency 探针：服务端 NeedsResponse=1 时必须
			// 逐条回同样的 Timestamp，否则被当成「链路卡住」（网易会标成网络异常）。
			// 和上面的自定义通道一样，这段必须在 !opt.Trace 的提前返回**之前**。
			if nlCh != nil && h.PacketID == packet.IDNetworkStackLatency &&
				src != nil && src.String() == opt.Address {
				if ts, need, ok := parseNetworkStackLatency(payload); ok && need {
					select {
					case nlCh <- ts:
					default:
					}
				}
			}
			// 服务端的拒绝都走 Disconnect，而且经常把原因放在 message 里
			// （例如 netease.report.kick.hint）。这段**不能**放在 !Trace 后面，
			// 否则不开 trace 就看不到任何断开原因 -- 之前就是被重构冲掉过一次。
			if h.PacketID == packet.IDDisconnect {
				dir := "c2s"
				if src != nil && src.String() == opt.Address {
					dir = "s2c"
				}
				reason, msg := parseDisconnect(payload)
				logf("[断开] 来自 %s  reason=%d(0x%x) message=%q  %s",
					dir, reason, reason, msg, explainReason(reason))
				logf("[断开] 原始载荷 %d 字节: %x", len(payload), payload)
				deadFlag.Store(true)
				return
			}

			if !opt.Trace {
				return
			}
			// 方向：src 是本机地址就是上行，否则下行
			// 写包：src=LocalAddr, dst=RemoteAddr；读包反过来。
			// 所以「src 等于对端地址」就是下行（s2c）。
			dir := "c2s"
			if src != nil && src.String() == opt.Address {
				dir = "s2c"
			}
			extra := ""
			if len(payload) <= 48 {
				extra = fmt.Sprintf("  hex=%x", payload)
			}
			logf("[trace] %s id=0x%02x len=%d%s", dir, h.PacketID, len(payload), extra)
		},
		// 机器人不需要贴图：一律拒绝，省掉几十秒下载与可能的卡死
		DownloadResourcePack: func(uuid.UUID, string, int, int) bool { return false },
		EnableClientCache:    false,
		// 租赁服会发自定义包；一见未知包就断会直接连不上
		DisconnectOnUnknownPackets: false,
		DisconnectOnInvalidPackets: false,
	}

	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()

	logf("拨号 %s（协议 %d）...", opt.Address, protocol.CurrentProtocol)
	start := time.Now()
	// 用自己的 Network 实现（见 raknetNoPing）。
	//
	// 两个原因：
	//  1. minecraft.RakNet{} 的 logger 字段未导出，包外构造会空指针；
	//  2. gophertunnel 的 Dial 会**先 ping 一次**做端口跟随（PingContext），
	//     而网易租赁服不回应 UnconnectedPing（反扫描），ping 会一直等到
	//     ctx 超时 -- 整个拨号就白等了，表现为 "dial udp ... i/o timeout"。
	// 用一个**自己注册**的网络 id。gophertunnel 的 Dial 会先 ping 做端口跟随，
	// 而网易租赁服不回应 UnconnectedPing，那一步会一直等到 ctx 超时。
	// 注册 "raknet-noping" 让库把 logger 交给我们（顺便解决 RakNet{} 的
	// 未导出字段问题），并让 PingContext 立刻失败跳过端口跟随。
	conn, err := d.DialContext(ctx, networkNoPing, opt.Address)
	if err != nil {
		return nil, explainDialError(err, opt.Address, time.Since(start))
	}
	gd := conn.GameData()
	logf("连上：%s  用时 %s", gd.WorldName, time.Since(start).Round(time.Millisecond))
	// 注意：**必须无条件设置**。
	// 之前写成 if opt.PlayDelay > 0 才设，结果 --play-delay 0s 时这里被跳过，
	// 握手阶段的 250ms 间隔一直生效 -- 每条命令白等 250ms，速率只剩 4/s。
	conn.SetPacketDelay(opt.PlayDelay)
	jsonID := opt.NeteaseJSONPacketID
	if jsonID == 0 && !opt.SkipJoinSequence {
		jsonID = netease.NeteaseJSONPacketID
	}
	// 优先级：KeepLoginUID > NoLoginUID > 默认（不发送）
	noUID := opt.NoLoginUID
	if opt.KeepLoginUID {
		noUID = false
	} else if !opt.SkipJoinSequence {
		noUID = true
	}
	uiVar := opt.UIVariant
	if uiVar == 0 && !opt.SkipJoinSequence && !opt.NoUIInit {
		uiVar = 1
	}
	c := &Conn{inner: conn, dead: deadFlag, Logf: logf, pyrpcID: opt.PyRPCPacketID, jsonID: jsonID, uiVariant: uiVar,
		done:             make(chan struct{}),
		skipChunkRequest: opt.SkipChunkRequest, stagedJoin: opt.StagedJoin,
		vipModule: opt.VipModule, joinSteps: opt.JoinSteps, noLoginUID: noUID,
		forceSpawnInit: opt.ForceSpawnInit, legacyCommand: opt.LegacyCommandRequest,
		jsonRaw: opt.JSONRaw, authd: opt.Authd, uid: opt.UID,
		nearNBT: !opt.SkipNearBlockNBT, inv: tracker,
		full: fullEnabled(opt), fullRisky: fullEnabled(opt) && opt.FullRiskyPackets,
		grab: grab}
	c.pos = [3]float64{
		float64(gd.PlayerPosition[0]),
		float64(gd.PlayerPosition[1]),
		float64(gd.PlayerPosition[2]),
	}
	// 把 c 交给 PacketHook：交互类下行包（OpenSign / ContainerOpen /
	// ItemStackResponse）从这里分发到等待者。**必须在这里 Store**，
	// 否则钩子永远拿到 nil，表现就是「点击发出去了但等不到 OpenSign」。
	selfBox.Store(c)
	lastConnPtr.Store(c)
	if opt.AutoHeartbeat {
		go c.heartbeatLoop(hbCh)
	}
	if nlCh != nil {
		go c.fullPacketLoop(nlCh)
	}
	go func() {
		for {
			select {
			case req, ok := <-scCh:
				if !ok {
					return
				}
				if err := c.WritePacket(req); err != nil {
					return
				}
			case <-c.done:
				return
			}
		}
	}()
	if !opt.SkipJoinSequence {
		if err := c.SpawnAndJoin(ctx, opt.UID, opt.ChunkRadius, opt.SpawnTimeout, opt.SkipMCPCheck); err != nil {
			c.Logf("[出生] 失败: %v", err)
			return nil, err
		}
	}
	// 兜底：网易租赁服上「出生完成」往往是 gophertunnel 自己判断的
	// （conn.go:1431 tryFinaliseClientConn 会自己补一条 SetLocalPlayerAsInitialised），
	// 那条 PlayStatus 会被库的 handle 消费掉，SpawnAndJoin 里的 spawned 因此一直是 false。
	// 这里再调一次（内部 sync.Once，重复调用无副作用），保证补包真的发得出去。
	c.fullSpawnPackets()

	// 登录阶段结束后，服务端下发的生活玩法包（ContainerOpen/InventoryContent/
	// InventorySlot/ItemStackResponse/InventoryTransaction 等）都只能通过
	// ReadPacket 取出；此前没有任何人消费 ReadPacket，全被积压在库里。
	// 启动后台泵，把每个包交给 dispatchInbound（其内部会喂 invTracker/窗口快照）。
	go c.inboundPump()

	return c, nil
}

// Dial 连上租赁服
//
// 外面包一层 recover：底层库在「地址不通 / 端口拒连」这类情况下会直接 panic，
// 客户端不该因为用户写错地址就崩掉 -- 转成普通错误更好排查。
// inboundPump 持续消费 ReadPacket 的返回包并分发到 dispatchInbound。
func (c *Conn) inboundPump() {
	for {
		pk, err := c.inner.ReadPacket()
		if err != nil {
			return
		}
		c.dispatchInbound(pk)
	}
}

func Dial(ctx context.Context, opt Options) (c *Conn, err error) {
	defer func() {
		if r := recover(); r != nil {
			c, err = nil, fmt.Errorf("连接 %s 时底层库 panic：%v\n  排查：地址与端口是否写对、服务器是否在线", opt.Address, r)
		}
	}()
	return run(ctx, opt)
}

// explainDialError 把底层错误翻译成「该查什么」
//
// 这些错误文案是从实际调试里攒的：同样的 EOF / timeout，原因可能完全不同。
func explainDialError(err error, addr string, elapsed time.Duration) error {
	msg := err.Error()
	var hint string
	switch {
	case strings.Contains(msg, "context deadline exceeded"), strings.Contains(msg, "i/o timeout"):
		hint = "握手超时。多半是服务端限流或该账号正在别处登录 -- 静默 10~20 分钟再试，别连续重试（会让窗口续期）"
	case strings.Contains(msg, "EOF"), strings.Contains(msg, "connection reset"):
		hint = "对端主动断开。常见于风控踢人；也可能是登录链被拒（查 uid 是否数字、netease_sid 是否 RentalGame）"
	case strings.Contains(msg, "connection refused"):
		hint = "地址没人监听：检查 IP:端口 是否写对、服务器是否在线"
	case strings.Contains(msg, "no route to host"), strings.Contains(msg, "network is unreachable"):
		hint = "网络不可达：检查本机网络/代理"
	default:
		hint = "未知错误，先确认地址与账号状态"
	}
	return fmt.Errorf("连接 %s 失败（耗时 %s）：%w\n  排查：%s",
		addr, elapsed.Round(time.Millisecond), err, hint)
}

// Probe 只做 RakNet ping，不登录。
//
// 注意：网易租赁服**不回应 UnconnectedPing**（反扫描），所以 ping 失败
// 不代表服务器不可达 -- 它可能照样接受连接。要判断可达性用 Dial。
func Probe(ctx context.Context, addr string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if _, _, err := SplitAddr(addr); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type res struct {
		pong []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- res{nil, fmt.Errorf("ping 时底层库 panic：%v（地址可能不合法）", r)}
			}
		}()
		// 同理：minecraft.RakNet{} 不能用，这里直接用底层的 go-raknet。
		pong, err := raknet.Dialer{}.PingContext(ctx, addr)
		ch <- res{pong, err}
	}()

	select {
	case <-ctx.Done():
		return "", fmt.Errorf("ping %s 超时：%w", addr, ctx.Err())
	case r := <-ch:
		if r.err != nil {
			return "", fmt.Errorf("ping %s 失败：%w", addr, r.err)
		}
		return string(r.pong), nil
	}
}

// SplitAddr 校验并拆分地址（顺手拦掉常见笔误）
func SplitAddr(addr string) (string, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("地址 %q 不是 host:port 形式：%w", addr, err)
	}
	if host == "" || port == "" {
		return "", "", fmt.Errorf("地址 %q 缺少 host 或 port", addr)
	}
	return host, port, nil
}

// -- 自定义 Network：跳过「先 ping」这一步 --------------------------
//
// gophertunnel 的 Dial 会在真正连接前调一次 PingContext 做「端口跟随」。
// 网易租赁服对 UnconnectedPing 不回包（反扫描），于是这一步会一路等到
// ctx 超时，把整个拨号时间耗光。
//
// 这里把 PingContext 直接返回错误，Dial 会跳过端口跟随、用原地址继续连。
// 连接本身走 DialContext，仍然由 go-raknet 实现（协议版本可配，默认 8）。
type raknetNoPing struct{}

func (raknetNoPing) DialContext(ctx context.Context, address string) (net.Conn, error) {
	return raknet.Dialer{}.DialContext(ctx, address)
}

// PingContext 立刻失败：告诉 Dial「端口跟随不可用」，它会用原地址继续。
func (raknetNoPing) PingContext(context.Context, string) ([]byte, error) {
	return nil, fmt.Errorf("ping disabled (NetEase servers ignore UnconnectedPing)")
}

// Listen 用不到（我们只做客户端）
func (raknetNoPing) Listen(string) (minecraft.NetworkListener, error) {
	return nil, fmt.Errorf("not implemented")
}

// networkNoPing 是我们注册给 gophertunnel 的网络 id
const networkNoPing = "raknet-noping"

func init() {
	// 工厂函数会收到一个可用的 logger -- 这就是为什么不能直接
	// minecraft.RakNet{}（它的 logger 字段未导出，包外构造是 nil）。
	minecraft.RegisterNetwork(networkNoPing, func(*slog.Logger) minecraft.Network {
		return raknetNoPing{}
	})
}

// -- Disconnect 解析 ---------------------------------------------
//
// 结构（protocol 898）：
//
//	Varint32 Reason
//	Bool     HideDisconnectionScreen
//	if !hide { String Message; String FilteredMessage }
//
// 实测被拒绝时收到的是 5 字节：f6 01 00 00 00
//
//	f6 01 -> varint 246   00 -> hide=false   00 00 -> 两个空字符串

func parseDisconnect(b []byte) (reason int32, msg string) {
	i := 0
	var v uint32
	var shift uint
	for i < len(b) {
		c := b[i]
		i++
		v |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			break
		}
		shift += 7
	}
	reason = int32(v)
	if i >= len(b) {
		return reason, ""
	}
	hide := b[i] != 0
	i++
	if hide || i >= len(b) {
		return reason, ""
	}
	// message：varint 长度 + 内容
	var ln uint32
	shift = 0
	for i < len(b) {
		c := b[i]
		i++
		ln |= uint32(c&0x7F) << shift
		if c&0x80 == 0 {
			break
		}
		shift += 7
	}
	if i+int(ln) <= len(b) {
		msg = string(b[i : i+int(ln)])
	}
	return reason, msg
}

// explainReason 给已知码加一句人话。
//
// 0..115 是官方协议里的 DisconnectFailReason（Mojang 只公开了前 9 个的语义）。
// 246 超出整张表 -- 网易自定义，没有公开文档；实测出现在「Login 刚发完」，
// 且同一时刻账号状态报「在另一处登录」，所以高度怀疑是**会话冲突/登录被拒**。
func explainReason(r int32) string {
	switch r {
	case 0:
		return "（Unknown）"
	case 8:
		return "（VersionMismatch：版本不匹配）"
	case 9:
		return "（SkinIssue：皮肤问题）"
	case 246:
		return "（网易自定义码：疑似账号会话冲突 / 登录被拒）"
	}
	if r < 0 || r > 115 {
		return "（超出官方码表，网易自定义）"
	}
	return ""
}

// rawPacket 直接按字节写载荷，不做任何长度前缀/编码。
type rawPacket struct {
	id      uint32
	payload []byte
}

func (p *rawPacket) ID() uint32 { return p.id }

func (p *rawPacket) Marshal(io protocol.IO) {
	for i := range p.payload {
		io.Uint8(&p.payload[i])
	}
}

// sendJoinSequence 登录完成后补发网易要求的 C2S 序列。
//
// 依据 OmineDev/neomega-core 的客户端实现：不补这一串，服务端会在几秒内
// 以 Disconnect(reason=180) 把连接掐掉 -- 因为它认为客户端没完成加载。
func (c *Conn) sendJoinSequence(uid int64, skipMCP bool) {
	gd := c.inner.GameData()
	cd := c.inner.ClientData()
	msgs := netease.JoinSequence(netease.JoinOptions{
		UID:            uid,
		EntityUniqueID: gd.EntityUniqueID,
		SkinID:         cd.SkinID,
		SkinItemID:     "",
		SkipMCP:        skipMCP,
		ExtraUIInit:    true,
		NoLoginUID:     c.noLoginUID,
		UIVariant:      c.uiVariant,
		VipModule:      c.vipModule,
		BotComponent:   c.botComponent,
	})
	if c.joinSteps > 0 && c.joinSteps < len(msgs) {
		c.Logf("[进服] 只发前 %d 条（共 %d 条）", c.joinSteps, len(msgs))
		msgs = msgs[:c.joinSteps]
	}
	for _, m := range msgs {
		payload, err := netease.EncodeJoinMessageEx(m, c.jsonRaw)
		if err != nil {
			c.Logf("[进服] %s 编码失败: %v", m.Name, err)
			continue
		}
		id := uint32(netease.PyRpcPacketID)
		if m.JSON != nil {
			if c.jsonID == 0 {
				c.Logf("[进服] 跳过 %s（NeteaseJson id 未配置）", m.Name)
				continue
			}
			id = c.jsonID
		}
		if err := c.inner.WritePacket(&rawPacket{id: id, payload: payload}); err != nil {
			c.Logf("[进服] %s 发送失败: %v", m.Name, err)
			return
		}
		c.Logf("[进服] 已发 %s (%d 字节)", m.Name, len(payload))

		// 逐条自检：发完等一下，再试读一次判断连接还在不在。
		// 用途是在一次登录里定位"到底哪一条消息会让服务端断开"。
		if c.stagedJoin {
			time.Sleep(2 * time.Second)
			if err := c.inner.SetReadDeadline(time.Now().Add(1500 * time.Millisecond)); err != nil {
				c.Logf("[自检] 设置读超时失败: %v", err)
			}
			_, err := c.inner.ReadPacket()
			switch {
			case err == nil:
				c.Logf("[自检] %s 之后：连接正常（还收到了包）", m.Name)
			case isTimeout(err):
				c.Logf("[自检] %s 之后：连接正常（暂无下行）", m.Name)
			default:
				c.Logf("[自检] %s 之后：连接已断 -> %v", m.Name, err)
				return
			}
			_ = c.inner.SetReadDeadline(time.Time{})
		}
	}
}

// SendAICommand 通过网易的 AI 命令通道执行一条命令。
//
// 标准 packet.CommandRequest 在租赁服上会被直接断开，必须走这条路。
func (c *Conn) SendAICommand(command string) error {
	if c.Dead() {
		return fmt.Errorf("连接已断开")
	}
	id := netease.NewUUID()
	payload, err := netease.EncodeAICommand(command, id)
	if err != nil {
		return fmt.Errorf("编码 AI 命令失败: %w", err)
	}
	// 走 writeOut 而不是直接 c.inner.WritePacket：单元测试要能记录这条命令
	// （告示牌/容器的 tp、clear、give、enchant 都在这条通道上）。
	if err := c.writeOut(&rawPacket{
		id:      uint32(netease.PyRpcPacketID),
		payload: payload,
	}); err != nil {
		c.MarkDead()
		return fmt.Errorf("发送 AI 命令失败: %w", err)
	}
	c.aiCmdSent++
	// 记下 uuid -> 命令，便于失败时打印原文。
	// 正常情况下回执一到就删；这里再兜一层上限，防止某些命令永远没有回执。
	if c.cmdSeq++; c.cmdSeq%4096 == 0 {
		c.cmdByUUID.Range(func(k, _ any) bool {
			c.cmdByUUID.Delete(k)
			return true
		})
	}
	c.cmdByUUID.Store(id, command)
	return nil
}

// IdleFor 多久没收到服务端的包了
func (c *Conn) IdleFor() time.Duration {
	t := c.lastRecv.Load()
	if t == 0 {
		return 0
	}
	return time.Since(time.Unix(0, t))
}

// Dead 连接是否已断
func (c *Conn) Dead() bool { return c.dead != nil && c.dead.Load() }

// MarkDead 手动标记断开（重连前用）
func (c *Conn) MarkDead() {
	if c.dead != nil {
		c.dead.Store(true)
	}
}

// HasOP 返回 (是否有 OP, 是否已从服务端拿到权限表)
func (c *Conn) HasOP() (bool, bool) {
	if !c.opKnown.Load() {
		return false, false
	}
	return c.opState.Load(), true
}

// SetCmdOutput 注册命令输出回调
func (c *Conn) SetCmdOutput(fn func(cmd, msg string)) {
	c.cmdOutMu.Lock()
	c.CmdOutput = fn
	c.cmdOutMu.Unlock()
}

// CmdFail 服务端回报 executeResult=false 的命令条数
func (c *Conn) CmdFail() int64 { return c.cmdFail.Load() }

// CmdAuxFail 辅助维护命令无对象可操作的失败数
func (c *Conn) CmdAuxFail() int64 { return c.auxFail.Load() }

// CmdEcho 服务端回来的命令回执条数
func (c *Conn) CmdEcho() int64 { return c.cmdEcho.Load() }

// AICmdCount 已发送的 AI 命令条数
func (c *Conn) AICmdCount() int64 { return c.aiCmdSent }

// SpawnAndJoin 完成 Bedrock 的出生握手 + 网易的进服序列。
//
// 依据两份参考实现：
//
//	PhoenixBuilder（DreamOneX 分支）minecraft/conn.go:
//	  handleStartGame         -> WritePacket(RequestChunkRadius{chunkRadius})
//	  PlayStatus=PlayerSpawn  -> WritePacket(SetLocalPlayerAsInitialised{EntityRuntimeID})
//
//	neo-omega-kernel neomega-core .../access_helper/steps.go:
//	  Login 返回后立即发 ClientCacheStatus / NeteaseJson / 5 条 PyRpc
//	  （其中 ClientLoadAddonsFinishedFromGac 源码注释为"唯一必需"）
//
// 两样都缺的时候，服务端会在几秒后以 Disconnect(reason=180) 掐断连接。
func (c *Conn) SpawnAndJoin(ctx context.Context, uid int64, chunkRadius int32, timeout time.Duration, skipMCP bool) error {
	if chunkRadius <= 0 {
		chunkRadius = 16
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	gd := c.inner.GameData()

	// (1) 先把网易那一串发掉。
	//
	// 顺序很关键：PhoenixBuilder 的生产实现（fastbuilder/core/core.go）是
	// dial 一返回就立刻发 ClientCacheStatus / LOGIN_UID / SyncUsingMod / ... ，
	// 再由库自己走 RequestChunkRadius -> 等出生 -> SetLocalPlayerAsInitialised。
	// 反过来先发 RequestChunkRadius 再等出生，服务端会在半路直接关连接
	// （实测：没有 Disconnect，只有 use of closed network connection）。
	c.sendJoinSequence(uid, skipMCP)

	// (2) 请求区块半径（网易租赁服上这一包可能不被接受，实测发出去就断线）
	if !c.skipChunkRequest {
		// MaxChunkRadius 不能留 0：官方客户端这里填的是自己的上限，
		// 留 0 服务端可能直接忽略该请求（实测：永远收不到 ChunkRadiusUpdated）。
		if err := c.inner.WritePacket(&packet.RequestChunkRadius{
			ChunkRadius:    chunkRadius,
			MaxChunkRadius: uint8(chunkRadius),
		}); err != nil {
			return fmt.Errorf("发送 RequestChunkRadius 失败: %w", err)
		}
		c.Logf("[出生] 已发 RequestChunkRadius(%d)", chunkRadius)
	} else {
		c.Logf("[出生] 跳过 RequestChunkRadius（--no-chunk-request）")
	}

	// (2) 等 PlayStatus=PlayerSpawn（3）
	//
	// forceSpawnInit 时不等 PlayStatus：实测这条租赁服从不发 3，
	// 空等满 15 秒才往下走（进服总耗时因此多出 15s）。
	// 反正后面无条件发 SetLocalPlayerAsInitialised，等这个状态没有意义。
	if c.forceSpawnInit {
		timeout = 800 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	spawned := false
	for time.Now().Before(deadline) {
		pk, err := c.inner.ReadPacket()
		if err != nil {
			return fmt.Errorf("等出生状态时读包失败: %w", err)
		}
		if ps, ok := pk.(*packet.PlayStatus); ok {
			switch ps.Status {
			case packet.PlayStatusPlayerSpawn:
				spawned = true
			case packet.PlayStatusLoginFailedClient, packet.PlayStatusLoginFailedServer,
				packet.PlayStatusLoginFailedServerFull:
				return fmt.Errorf("服务端拒绝登录（PlayStatus=%d）", ps.Status)
			}
		}
		if spawned {
			break
		}
	}
	if !spawned {
		// 不致命：有些服务端不发 PlayStatus=3，或者区块半径流程不同。
		// 记一条警告继续，别把已经建立的连接白扔掉。
		c.Logf("[出生] 警告：%s 内没等到 PlayStatus=3", timeout)
		if !c.forceSpawnInit {
			return nil
		}
		c.Logf("[出生] --force-spawn-init：无条件发 SetLocalPlayerAsInitialised")
	}
	c.spawned.Store(true)

	// (3) 告诉服务端"我已就位"
	if err := c.inner.WritePacket(&packet.SetLocalPlayerAsInitialised{
		EntityRuntimeID: gd.EntityRuntimeID,
	}); err != nil {
		return fmt.Errorf("发送 SetLocalPlayerAsInitialised 失败: %w", err)
	}
	c.Logf("[出生] 已发 SetLocalPlayerAsInitialised(runtime=%d)", gd.EntityRuntimeID)

	// (4) 官方客户端在这之后还会发 PlayerAuthInput / MovePlayer（见 fulljoin.go）
	c.fullSpawnPackets()

	return nil
}

// isTimeout 判断读取错误是不是"超时"（连接还活着，只是暂时没数据）
func isTimeout(err error) bool {
	type timeout interface{ Timeout() bool }
	var t timeout
	if errors.As(err, &t) {
		return t.Timeout()
	}
	return false
}

// fetchCheckNum 把挑战题目发给验证服务器，换回答案。
//
// 题目是 json([first, second, botUID])；答案是一个 JSON 数组。
func (c *Conn) fetchCheckNum(first, second string) (any, error) {
	body, err := json.Marshal([]any{first, second, c.uid})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, c.authd+"/api/phoenix/transfer_check_num",
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := netx.Client(10 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	// 兼容两种返回：{"success":true,"value":"[...]"} 和直接返回数组
	var wrap struct {
		Success bool   `json:"success"`
		Value   string `json:"value"`
	}
	if err := json.Unmarshal(raw, &wrap); err == nil && wrap.Value != "" {
		var arr any
		if err := json.Unmarshal([]byte(wrap.Value), &arr); err == nil && arr != nil {
			return arr, nil
		}
		return wrap.Value, nil
	}
	var arr any
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("答案不是 JSON: %w (%.80s)", err, raw)
	}
	return arr, nil
}

// buildSubChunkRequest 为一个区块生成子区块请求（覆盖 -64..320 共 24 个子区块）
func buildSubChunkRequest(lc *packet.LevelChunk) *packet.SubChunkRequest {
	req := &packet.SubChunkRequest{
		Dimension: lc.Dimension,
		Position:  protocol.SubChunkPos{lc.Position.X(), 0, lc.Position.Z()},
	}
	for y := int32(-4); y < 20; y++ {
		req.Offsets = append(req.Offsets, protocol.SubChunkOffset{0, int8(y), 0})
	}
	return req
}

// MovementInfo 移动模式信息（排障用）
type MovementInfo struct {
	MovementType                     uint32
	RewindHistorySize                int32
	ServerAuthoritativeBlockBreaking bool
}

// GameDataInfo 返回 StartGame 里的移动相关设置
func (c *Conn) GameDataInfo() MovementInfo {
	gd := c.inner.GameData()
	return MovementInfo{
		MovementType:                     0,
		RewindHistorySize:                gd.PlayerMovementSettings.RewindHistorySize,
		ServerAuthoritativeBlockBreaking: gd.PlayerMovementSettings.ServerAuthoritativeBlockBreaking,
	}
}

// Position3 返回当前位置三元组（日志用）
func (c *Conn) Position3() (float64, float64, float64) {
	x, y, z := c.Position()
	return x, y, z
}

// -- ClientData 的取值辅助 --------------------------------------------
// 默认值取自真实客户端抓包（2026-12-05 HAR 的 device_info）。
// 想换设备画像时用环境变量覆盖，不必改代码。

func clientDeviceModel() string {
	if v := os.Getenv("NC_DEVICE_MODEL"); v != "" {
		return v
	}
	return "MI 9T"
}

func clientDeviceID() string {
	if v := os.Getenv("NC_DEVICE_ID"); v != "" {
		return v
	}
	return "49d1d81550bd9e362" // 与抓包里的 device_id 一致
}

var (
	randomIDOnce sync.Once
	randomIDVal  int64
)

// clientRandomID 客户端随机 ID：真实客户端每个会话固定，重启会变。
func clientRandomID() int64 {
	if v := os.Getenv("NC_CLIENT_RANDOM_ID"); v != "" {
		if n, e := strconv.ParseInt(v, 10, 64); e == nil {
			return n
		}
	}
	randomIDOnce.Do(func() {
		var b [8]byte
		if _, err := rand.Read(b[:]); err == nil {
			randomIDVal = int64(binary.LittleEndian.Uint64(b[:]) & 0x7FFFFFFFFFFFFFFF)
		}
		if randomIDVal == 0 {
			randomIDVal = time.Now().UnixNano() & 0x7FFFFFFFFFFFFFFF
		}
	})
	return randomIDVal
}

//go:embed skin_default.txt
var skinDefaultDataB64 string

//go:embed skin_official_data.txt
var skinOfficialDataB64 string

//go:embed skin_official_geometry.txt
var skinOfficialGeometryB64 string

//go:embed skin_official_patch.txt
var skinOfficialPatchB64 string

// defaultSkinData 返回内置的 64x64 皮肤纹理（base64，见 skin_default.txt）。
//
// 这里必须用 go:embed：之前是运行时按相对路径读 internal/dial/skin_default.txt，
// 只有从源码根目录运行时才读得到，发布出去的二进制（任意工作目录）拿到的都是空串，
// 等于内置皮肤其实没生效。编进二进制后与工作目录无关。
func defaultSkinData() string {
	return strings.TrimSpace(skinOfficialDataB64)
}

// defaultSkinGeometry / defaultSkinResourcePatch 来自官方 1.21.130 客户端 Login(1)
// clientData 抓包；原 gophertunnel 默认值为空，服务端看到的皮肤特征不完整。
func defaultSkinGeometry() string {
	return strings.TrimSpace(skinOfficialGeometryB64)
}

func defaultSkinResourcePatch() string {
	return strings.TrimSpace(skinOfficialPatchB64)
}

// isNoopFailCmd 判断「失败是预期内的」命令，不该计入失败数。
//
// 目前只有清理掉落物这一条：kill @e[type=item] 在没有掉落物时
// 选择器匹配不到实体，服务端返回 executeResult=false，属于正常现象。
func isAuxFailCmd(cmd string) bool {
	c := strings.TrimSpace(cmd)
	if strings.HasPrefix(c, "/") {
		c = c[1:]
	}
	// 只有“删除已经不存在的 ncbuild”才是无害无操作。
	// tickingarea add ... ncbuild 返回 false 表示常加载区没有创建成功，
	// 后续方块可能全部发到未加载区块，绝不能归入无害辅助失败。
	if strings.HasPrefix(c, "tickingarea remove ncbuild") {
		return true
	}
	if !strings.HasPrefix(c, "kill ") {
		return false
	}
	return strings.Contains(c, "@e[type=item]") || strings.Contains(c, "type=item")
}
