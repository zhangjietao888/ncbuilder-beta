package netease

// 登录完成后必须补发的一串 NetEase 消息。
//
// 来源（两份实现交叉验证）：
//
//	PhoenixBuilder 主线  fastbuilder/core/core.go  EstablishConnectionAndInitEnv
//	neo-omega-kernel    access_helper/steps.go
//
// PhoenixBuilder 的 py_rpc.Marshal 就是 `[]any{Name(), MakeGo(), nil}`。
//
// 完整序列：
//
//	NeteaseJson(203)  {"eventName":"LOGIN_UID","resid":"","uid":"<uid>"}
//	PyRpc  ["SyncUsingMod", [<modUUIDs>, <SkinID>, <SkinItemID>, true, <botComponent>], nil]
//	PyRpc  ["SyncVipSkinUUID", [nil], nil]
//	PyRpc  ["ClientLoadAddonsFinishedFromGac", [], nil]        <- 触发 MCP 校验，可省略
//	PyRpc  ["ModEventC2S", ["Minecraft","preset","GetLoadedInstances",{"playerId":"<uid>"}], nil]
//	PyRpc  ["arenaGamePlayerFinishLoad", [], nil]
//	PyRpc  ["ModEventC2S", ["Minecraft","vipEventSystem","PlayerUiInit","<uid>"], nil]
//
// 少发的结果实测是进服几秒后 Disconnect(reason=180)。

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// JoinOptions 进服序列的可选项
type JoinOptions struct {
	// BotComponent 网易 bot 组件（FunAuth/Bunker 登录结果里的 outfit_info）
	BotComponent map[string]int64
	// UID 网易数字 uid（LOGIN_UID / GetLoadedInstances / PlayerUiInit 都要）
	UID int64
	// EntityUniqueID StartGame 里的玩家唯一 ID（这三个事件传的都是它）
	EntityUniqueID int64
	// SkinID / SkinItemID 客户端皮肤信息，SyncUsingMod 里要带；可为空
	SkinID     string
	SkinItemID string
	// SkipMCP 省略 ClientLoadAddonsFinishedFromGac。
	// 这一包触发服务端的 MCP（附加内容）校验，跳过它服务端按"无 mod 客户端"处理。
	SkipMCP bool
	// ExtraUIInit 是否额外发 ClientInitUIFinishedEventFromGac。
	// PhoenixBuilder 不发，neomega 发；默认跟随 PhoenixBuilder（不发）。
	ExtraUIInit bool
	// NoLoginUID 不发 NeteaseJson 的 LOGIN_UID（排查 203 是否是问题包）
	NoLoginUID bool
	// UIVariant PlayerUiInit 的载荷形态（实测这条会把连接弄断，逐个试）：
	//   0 = 不发
	//   1 = 裸字符串 uid（PhoenixBuilder 的写法，当前默认）
	//   2 = map{"RuntimeID": uid}
	//   3 = 数字 uid
	//   4 = map{"playerId": uid}
	UIVariant int
	// VipModule PlayerUiInit 的 module 名（大小写可能是坑）
	VipModule string
	// AuthServer 第三方验证服务器地址（如 NV1）。
	// 对照 ToolDelta 的接入点启动参数：-auth-server <url>。
	// 服务端据此确认「这个会话归属于该租赁服」后，才会放行交互类包
	// （ClickBlock / PlayerAuthInput / MovePlayer）。空 = 不发送。
	AuthServer string
	// FbToken 验证服务器发放的 token（对应 -T <token>）。
	FbToken string
}

// JoinMessage 一条要发的进服消息
type JoinMessage struct {
	// Name 便于日志
	Name string
	// Value msgpack 值（PyRpc 用）
	Value any
	// JSON 非空表示这条走 NeteaseJson 包而不是 PyRpc
	JSON []byte
}

// JoinSequence 按 PhoenixBuilder 的顺序生成整串。
func JoinSequence(opt JoinOptions) []JoinMessage {
	uid := strconv.FormatInt(opt.EntityUniqueID, 10)
	uidNum := strconv.FormatInt(opt.UID, 10)

	var msgs []JoinMessage
	// 验证服务字段：只有同时给了地址和 token 才发。
	// 位置放在 LOGIN_UID 之前 -- 归属权核验应发生在其它 UI/初始化事件之前，
	// 与 ToolDelta 接入点「先带 -auth-server/-T 启动，再做登录序列」的顺序一致。
	if opt.AuthServer != "" && opt.FbToken != "" {
		msgs = append(msgs, JoinMessage{
			Name: "SyncAuthServer",
			Value: []any{"SyncAuthServer", []any{
				opt.AuthServer, opt.FbToken,
			}, nil},
		})
	}
	if !opt.NoLoginUID {
		msgs = append(msgs, JoinMessage{
			Name: "LOGIN_UID",
			JSON: []byte(`{"eventName":"LOGIN_UID","resid":"","uid":"` + uidNum + `"}`),
		})
	}
	msgs = append(msgs,
		JoinMessage{
			// [modUUIDs, SkinID, SkinItemID, true, botComponent]
			// 我们没有 mod 列表和 bot 组件，用空数组/空表，第四个字段固定 true
			Name: "SyncUsingMod",
			Value: []any{"SyncUsingMod", []any{
				[]any{}, opt.SkinID, opt.SkinItemID, true, botComponentAny(opt.BotComponent),
			}, nil},
		},
		JoinMessage{
			Name:  "SyncVipSkinUUID",
			Value: []any{"SyncVipSkinUUID", []any{nil}, nil},
		},
	)

	if !opt.SkipMCP {
		msgs = append(msgs, JoinMessage{
			Name:  "ClientLoadAddonsFinishedFromGac",
			Value: []any{"ClientLoadAddonsFinishedFromGac", []any{}, nil},
		})
	}

	msgs = append(msgs,
		JoinMessage{
			Name: "GetLoadedInstances",
			Value: []any{"ModEventC2S", []any{
				"Minecraft", "preset", "GetLoadedInstances",
				map[string]any{"playerId": uid},
			}, nil},
		},
		JoinMessage{
			Name:  "arenaGamePlayerFinishLoad",
			Value: []any{"arenaGamePlayerFinishLoad", []any{}, nil},
		},
	)

	if opt.UIVariant != 0 {
		module := opt.VipModule
		if module == "" {
			module = "vipEventSystem"
		}
		var data any
		switch opt.UIVariant {
		case 2:
			data = map[string]any{"RuntimeID": uid}
		case 3:
			data = opt.UID
		case 4:
			data = map[string]any{"playerId": uid}
		default:
			data = uid // 裸字符串
		}
		msgs = append(msgs, JoinMessage{
			Name: "PlayerUiInit",
			Value: []any{"ModEventC2S", []any{
				"Minecraft", module, "PlayerUiInit", data,
			}, nil},
		})
	}

	if opt.ExtraUIInit {
		msgs = append(msgs,
			JoinMessage{
				Name:  "ClientInitUIFinishedEventFromGac",
				Value: []any{[]byte("ClientInitUIFinishedEventFromGac"), []any{}, nil},
			},
			// 官方 1.21.130 抓包在 UI 初始化完成后紧接发 RequestOnePlayerUid，
			// 参数为 EntityUniqueID 的十进制字节串（本地单人/租赁服常见 -4294967295）。
			JoinMessage{
				Name:  "RequestOnePlayerUid",
				Value: []any{[]byte("RequestOnePlayerUid"), []any{[]byte(uid)}, nil},
			},
		)
		// 官方客户端在 PlayerUiInit/ClientInitUIFinished/RequestOnePlayerUid 之后
		// 还会同步注册并回调一组 UI 模块（抓包 spawn_c2s.bin record 27-57）。
		// 格式：["r", [id, "Minecraft:模块:事件"], nil] 为订阅，
		//       ["c", [id, payload], nil] 为客户端回调。
		uiR := func(id int, name string) JoinMessage {
			return JoinMessage{Name: "ui_r_" + strconv.Itoa(id), Value: []any{[]byte("r"), []any{id, []byte(name)}, nil}}
		}
		uiC := func(id int, payload any) JoinMessage {
			return JoinMessage{Name: "ui_c_" + strconv.Itoa(id), Value: []any{[]byte("c"), []any{id, payload}, nil}}
		}
		uidB := []byte(uid)
		msgs = append(msgs,
			uiR(7, "Minecraft:pet:has_create_minimap_ui_event"),
			uiC(7, map[string]any{"playerId": uidB, "is_pc": true}),
			uiR(8, "Minecraft:pet:pet_skill_friend_player_join_world_finished"),
			uiC(8, map[string]any{}),
			uiR(9, "Minecraft:pet:request_get_current_gamemode_event"),
			uiC(9, map[string]any{"playerId": uidB}),
			uiR(10, "Minecraft:pet:request_update_convinient_state_from_client"),
			uiC(10, map[string]any{"playerId": uidB, "value": true, "key": 4}),
			uiR(11, "Minecraft:aiCommand:RequestCheatEnableEvent"),
			uiC(11, map[string]any{"playerId": uidB}),
			uiR(12, "Minecraft:achievement:PopWindwoInitFinished"),
			uiC(12, uidB),
			uiR(13, "Minecraft:ping:OnPing"),
			uiC(13, map[string]any{"t": float64(time.Now().UnixMilli()) / 1000.0}),
			uiR(14, "Minecraft:game:UpdateNetworkCondition"),
			uiC(14, map[string]any{"start": time.Now().UnixMilli()}),
			// vipEventSystem 初始状态回调（抓包 c[0..3]）
			uiC(0, map[string]any{"playerId": uidB, "uuid": []byte("047303f0-db40-4c17-b637-b0da33b3c6c5"), "settings": map[any]any{1: true, 2: true}}),
			uiC(1, map[string]any{"item": 0, "eid": uidB}),
			uiC(2, map[string]any{"data": map[any]any{1: true, 2: true, 3: true, 4: true, 5: true, 7: true}, "pid": uidB, "uuid": []byte("047303f0-db40-4c17-b637-b0da33b3c6c5")}),
			uiC(3, map[string]any{"curSkin": 0, "pid": uidB}),
			uiR(15, "Minecraft:pet:reset_minimap_visible_event"),
			uiC(15, map[string]any{"playerId": uidB, "state": false}),
			uiC(4, map[string]any{"moving": false, "eid": uidB}),
		)
	}
	return msgs
}

// EncodeJoinMessage 把一条消息编成最终载荷
func EncodeJoinMessage(m JoinMessage) ([]byte, error) {
	return EncodeJoinMessageEx(m, false)
}

// EncodeJoinMessageEx 同上，但可以关掉 NeteaseJson 的长度前缀。
//
// 需要这个开关是因为实测两种写法服务端反应不同：
//
//	rawPrefix=true  -> varint 长度 + JSON（io.ByteSlice 的官方写法）
//	rawPrefix=false -> 只有 JSON 字节
func EncodeJoinMessageEx(m JoinMessage, rawNoPrefix bool) ([]byte, error) {
	if m.JSON != nil {
		if rawNoPrefix {
			return append([]byte(nil), m.JSON...), nil
		}
		out := appendVaruint(nil, uint32(len(m.JSON)))
		return append(out, m.JSON...), nil
	}
	return EncodePyRpc(m.Value)
}

// IsCommandEcho 判断是不是命令回执类事件（数量极大，日志要跳过）。
//
// 两种形态都要认：
//
//	["AfterExecuteCommandEvent", [...], nil]                     直接是回执
//	["ModEventS2C", ["Minecraft","aiCommand","AfterExecute...",{}], nil]   嵌在 ModEvent 里
func IsCommandEcho(value any) bool {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return false
	}
	name, _ := msgString(arr[0])
	if isEchoName(name) {
		return true
	}
	if name != "ModEventS2C" {
		return false
	}
	inner, ok := arr[1].([]any)
	if !ok || len(inner) < 3 {
		return false
	}
	event, _ := msgString(inner[2])
	return isEchoName(event)
}

func isEchoName(n string) bool {
	switch n {
	case "AfterExecuteCommandEvent", "ExecuteCommandOutputEvent":
		return true
	}
	return false
}

// Snapshot 把事件体转成可读文本（调试用）：字节数组转字符串，递归展开
func Snapshot(v any) any {
	switch t := v.(type) {
	case []byte:
		return string(t)
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = Snapshot(x)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = Snapshot(x)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[fmt.Sprintf("%v", Snapshot(k))] = Snapshot(x)
		}
		return out
	}
	return v
}

// CommandResult 从 AfterExecuteCommandEvent 里取出执行结果。
//
// 结构（实测）：
//
//	["ModEventS2C" ["Minecraft" "aiCommand" "AfterExecuteCommandEvent"
//	               {"executeResult": true, "uuid": "..."}] nil]
//
// 返回 (是否成功, 是否找到结果字段)
func CommandResult(value any) (success bool, found bool) {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return false, false
	}
	inner, ok := arr[1].([]any)
	if !ok || len(inner) < 4 {
		return false, false
	}
	name, _ := msgString(inner[2])
	if name != "AfterExecuteCommandEvent" {
		return false, false
	}
	m, ok := inner[3].(map[string]any)
	if !ok {
		// 有些解码结果是 map[any]any
		if m2, ok2 := inner[3].(map[any]any); ok2 {
			if v, ok3 := m2["executeResult"]; ok3 {
				return toBool(v), true
			}
		}
		return false, false
	}
	if v, ok3 := m["executeResult"]; ok3 {
		return toBool(v), true
	}
	return false, false
}

// toBool 把解码出来的布尔值统一成 bool（可能是 bool 或字符串）
func toBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true"
	case []byte:
		return string(t) == "true"
	}
	return false
}

// CommandUUID 从 AfterExecuteCommandEvent 里取出请求 uuid
func CommandUUID(value any) string {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return ""
	}
	inner, ok := arr[1].([]any)
	if !ok || len(inner) < 4 {
		return ""
	}
	if name, _ := msgString(inner[2]); name != "AfterExecuteCommandEvent" {
		return ""
	}
	if m, ok := inner[3].(map[string]any); ok {
		if v, ok := m["uuid"]; ok {
			if s, ok := msgString(v); ok {
				return s
			}
		}
	}
	return ""
}

// CommandMessage 从 ExecuteCommandOutputEvent 里取出命令输出文本
//
// 形如：
//
//	[ModEventS2C [Minecraft aiCommand ExecuteCommandOutputEvent
//	   map[cmd:list generate_type:3 msg:命令输出：... uuid:...]]]
//
// 只保留 msg 里「命令输出：」之后的部分。
func CommandMessage(value any) (string, bool) {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return "", false
	}
	inner, ok := arr[1].([]any)
	if !ok || len(inner) < 4 {
		return "", false
	}
	name, _ := msgString(inner[2])
	if name != "ExecuteCommandOutputEvent" {
		return "", false
	}
	m, ok := inner[3].(map[string]any)
	if !ok {
		return "", false
	}
	raw, ok := msgString(m["msg"])
	if !ok {
		return "", false
	}
	const p = "命令输出："
	if strings.HasPrefix(raw, p) {
		raw = raw[len(p):]
	}
	return raw, true
}

// CommandName 取出这条回执对应的命令原文
func CommandName(value any) string {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return ""
	}
	inner, ok := arr[1].([]any)
	if !ok || len(inner) < 4 {
		return ""
	}
	if m, ok := inner[3].(map[string]any); ok {
		if s, ok := msgString(m["cmd"]); ok {
			return s
		}
	}
	return ""
}

// PermissionState 从 aiPartnerCommand PermissionStateInit 里取出权限表
//
// 形如：
//
//	[ModEventS2C [Minecraft aiPartnerCommand PermissionStateInit
//	   map[permission:map[attackmobs:true ... op:true]]]]
//
// 返回值里的 op 就是「机器人有没有 OP 权限」。
func PermissionState(value any) (map[string]bool, bool) {
	arr, ok := value.([]any)
	if !ok || len(arr) < 2 {
		return nil, false
	}
	inner, ok := arr[1].([]any)
	if !ok || len(inner) < 4 {
		return nil, false
	}
	if name, _ := msgString(inner[2]); name != "PermissionStateInit" {
		return nil, false
	}
	outer, ok := inner[3].(map[string]any)
	if !ok {
		return nil, false
	}
	perm, ok := outer["permission"].(map[string]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]bool, len(perm))
	for k, v := range perm {
		out[k] = toBool(v)
	}
	return out, true
}

// botComponentAny 把 bot 组件转成 msgpack 能编码的结构（空表也行）
func botComponentAny(m map[string]int64) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
