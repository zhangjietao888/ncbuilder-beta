package dial

// 带方块实体数据（NBT）的方块写入。
//
// 两种包：
//
//	命令方块  -> packet.CommandBlockUpdate（Mode / Command / TickDelay / 条件 / 需红石 / 追踪输出）
//	告示牌、容器等 -> packet.BlockActorData（Position + 解码后的 NBT map）
//
// 参考 PhoenixBuilder 的 fastbuilder/bdump/nbt_assigner：它在写命令方块前会先把机器人
// 传送到该方块位置，这里也照做（距离远才传，省传送次数）。

import (
	"fmt"
	"os"
	"strings"
	"time"

	"nc/internal/building"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// SendBlockNBT 把一个带 NBT 的方块写进世界。worldX/Y/Z 是绝对坐标。
func (c *Conn) SendBlockNBT(nb building.BlockNBT, worldX, worldY, worldZ int) error {
	pos := protocol.BlockPos{int32(worldX), int32(worldY), int32(worldZ)}
	// 排障：看清每个 NBT 方块走到哪条分支（NC_LOG_NBT=1）
	if os.Getenv("NC_LOG_NBT") != "" {
		c.logf("[nbt] (%d,%d,%d) kind=%q name=%q raw=%d items=%d",
			worldX, worldY, worldZ, nb.Kind, nb.Name, len(nb.Raw), len(nb.Items))
	}

	// 先确保机器人在附近（参考实现也是先 tp）
	if c.nearNBT {
		px, py, pz := c.Position()
		dx, dy, dz := px-float64(worldX), py-float64(worldY), pz-float64(worldZ)
		if dx*dx+dy*dy+dz*dz > 12*12 {
			if err := c.SendCommand(fmt.Sprintf("tp %d %d %d", worldX, worldY, worldZ)); err != nil {
				return fmt.Errorf("传送到 NBT 方块失败: %w", err)
			}
			c.SetPosition(float64(worldX), float64(worldY), float64(worldZ))
		}
	}

	// 26/27 号指令直接给了结构，不用解 NBT
	if nb.CB != nil {
		// 对照开关：把命令方块数据改成走 BlockActorData。
		//
		// CommandBlockUpdate 是标准 Bedrock 包，实测在这条租赁服上
		// 客户端侧计数正常、服务端不落地（导出回来只剩 id/x/y/z 空壳）。
		if os.Getenv("NC_CB_BLOCKACTORDATA") != "" {
			m := commandBlockActorNBT(nb.CB, worldX, worldY, worldZ)
			if err := c.WritePacket(&packet.BlockActorData{
				Position: pos,
				NBTData:  toEncodable(m).(map[string]any),
			}); err != nil {
				return fmt.Errorf("发送命令方块 BlockActorData 失败: %w", err)
			}
			c.nbtUnconfirmed.Add(1)
			c.nbtSent.Add(1)
			return nil
		}
		// 按 proloader 的 staging 做法：写命令方块内容时一律先设成
		// 「需要红石」「不首 tick 执行（auto=0 / ExecuteOnFirstTick=0）」，
		// 避免源里 auto=1 的指令（/kill @e… 之类）在导入后立刻执行。
		// 用户要启用时在游戏里自己接红石/改设置即可。
		pk := &packet.CommandBlockUpdate{
			Block:              true,
			Position:           pos,
			Mode:               nb.CB.Mode,
			NeedsRedstone:      true,
			Conditional:        nb.CB.Conditional,
			Command:            nb.CB.Command,
			LastOutput:         nb.CB.LastOutput,
			Name:               nb.CB.CustomName,
			ShouldTrackOutput:  nb.CB.TrackOutput,
			TickDelay:          uint32(nb.CB.TickDelay),
			ExecuteOnFirstTick: false,
		}
		if err := c.WritePacket(pk); err != nil {
			return fmt.Errorf("发送 CommandBlockUpdate（26/27）失败: %w", err)
		}
		c.nbtCommandStaged.Add(1)
		c.nbtSent.Add(1)
		return nil
	}

	// 37/38/40 号指令：容器物品列表（只有 Name/Count/Data/Slot，没有改名/附魔）
	//
	// 按 proloader 的做法：用 replaceitem block ... slot.container ... 逐槽写入。
	// 之前这里发 BlockActorData(id+Items)，在这个租赁服上不落库——导出验证过
	// 箱子是空的（NBT 全炸）。replaceitem 走服务端正常的物品放置逻辑。
	// 注意：replaceitem 的物品名要带命名空间（与 setblock/fill/give 相反）。
	if len(nb.Items) > 0 {
		for _, it := range nb.Items {
			name := strings.TrimSpace(it.Name)
			if name == "" || it.Count <= 0 || strings.HasSuffix(name, ":air") || name == "air" {
				continue
			}
			if !strings.Contains(name, ":") {
				name = "minecraft:" + name
			}
			cmd := fmt.Sprintf("replaceitem block %d %d %d slot.container %d %s %d %d",
				worldX, worldY, worldZ, it.Slot, name, it.Count, it.Data)
			if os.Getenv("NC_LOG_ITEMWRITE") != "" {
				c.logf("[写物品] %s", cmd)
			}
			if err := c.SendCommand(cmd); err != nil {
				return fmt.Errorf("写容器物品失败: %w", err)
			}
			c.nbtSent.Add(1)
			time.Sleep(4 * time.Millisecond)
		}
		return nil
	}

	// 解析小端 NBT
	var m map[string]any
	if err := nbt.UnmarshalEncoding(nb.Raw, &m, nbt.LittleEndian); err != nil {
		return fmt.Errorf("解析 NBT 失败: %w", err)
	}

	// 容器（箱子/桶/潜影盒）内容怎么写
	// --------------------------------
	// 首选「官方客户端链路」（containerfill.go）：
	//   give 取物 ->（有附魔）/enchant ->（有自定义名）铁砧改名 ->
	//   ItemStackRequest Place 到容器槽 -> ContainerClose
	// 只有这条路能把物品的改名 / 附魔（NBT）真正落地。
	//
	// 回退：`replaceitem block ... slot.container ...`（PhoenixBuilder 的老做法），
	// 只能写「物品名 + 数量 + 数据值」，改名和附魔会丢。
	// 开关：NC_LEGACY_CONTAINER=1 强制走回退。
	if nb.Kind == "container" || isContainerName(nb.Name) {
		// 实验开关：整份 NBT（含 Items 里每件的 tag：改名/附魔）直接走 BlockActorData。
		if os.Getenv("NC_CONTAINER_NBT") != "" {
			m["x"] = int32(worldX)
			m["y"] = int32(worldY)
			m["z"] = int32(worldZ)
			if _, ok := m["id"]; !ok {
				m["id"] = nbtID(nb.Name)
			}
			if err := c.WritePacket(&packet.BlockActorData{
				Position: pos,
				NBTData:  toEncodable(m).(map[string]any),
			}); err != nil {
				return fmt.Errorf("发送容器 BlockActorData 失败: %w", err)
			}
			c.nbtUnconfirmed.Add(1)
			c.nbtSent.Add(1)
			return nil
		}

		items := nb.Items
		if len(items) == 0 {
			items = itemsFromNBT(m)
		}
		if os.Getenv("NC_LOG_NBT") != "" {
			_, isAny := m["Items"].([]any)
			c.logf("[nbt-c] (%d,%d,%d) items=%d ItemsIsAny=%v keys=%d",
				worldX, worldY, worldZ, len(items), isAny, len(m))
		}
		base := nb.Name
		if i := strings.Index(base, "["); i >= 0 {
			base = base[:i]
		}
		if base == "minecraft:ender_chest" {
			return nil // 末影箱是每人一份的，写不进去
		}
		if os.Getenv("NC_LEGACY_CONTAINER") == "" {
			citems := containerItemsFromNBT(m, items)
			if len(citems) > 0 {
				// 默认走 replaceitem：FillContainer 需要真实点击开容器，
				// 而当前服务端对点击不响应（还会把连接搞断），导入会被卡死。
				// 想试正规链路时设 NC_CONTAINER_LEGIT=1。
				if os.Getenv("NC_CONTAINER_LEGIT") == "" {
					// 走下面的 replaceitem 分支
				} else if err := c.FillContainer(pos, nb.Name, citems); err != nil {
					c.logf("[容器] 正规链路失败，改回 replaceitem：(%d,%d,%d) %s：%v",
						worldX, worldY, worldZ, nb.Name, err)
				} else {
					c.nbtSent.Add(1)
					return nil
				}
			}
		}
		// 到这里确定实际写入通道是纯 replaceitem（包含实验通道失败后的回退）。
		// 只统计真正被丢弃的复杂物品 tag，避免把成功走 FillContainer 的容器算成降级。
		fidelity := InspectContainerNBT(m)
		if fidelity.Lossy() {
			c.nbtDegradedActors.Add(1)
			c.nbtDegradedItems.Add(int64(fidelity.Tagged))
			c.logf("[NBT降级] (%d,%d,%d) %s", worldX, worldY, worldZ, fidelity.DegradationNotice())
		}
		for _, it := range items {
			name := strings.TrimSpace(it.Name)
			if name == "" || it.Count <= 0 || strings.HasSuffix(name, ":air") || name == "air" {
				continue
			}
			if !strings.Contains(name, ":") {
				name = "minecraft:" + name
			}
			// 酿造台的槽位是 0..4（三瓶 + 原料 + 燃料），服务端按原样接受。
			// 曾经把 slot 4 压到 3，结果燃料覆盖掉了原料 -- 别再做这个映射。
			cmd := fmt.Sprintf("replaceitem block %d %d %d slot.container %d %s %d %d",
				worldX, worldY, worldZ, it.Slot, name, it.Count, it.Data)
			if os.Getenv("NC_LOG_ITEMWRITE") != "" {
				c.logf("[写物品] %s", cmd)
			}
			if err := c.SendCommand(cmd); err != nil {
				return fmt.Errorf("写容器物品失败: %w", err)
			}
			c.nbtSent.Add(1)
		}
		return nil // 空容器：方块本身已经放好，直接返回
	}

	if nb.Kind == "command_block" {
		// 注意：nb.Name 现在带方块状态（minecraft:chain_command_block["facing_direction"=2]），
		// 直接 switch nb.Name 会匹配不到，导致所有命令方块都变成脉冲模式。
		// 必须先按 '[' 截掉状态部分。
		baseName := nb.Name
		if i := strings.Index(baseName, "["); i >= 0 {
			baseName = baseName[:i]
		}
		mode := uint32(packet.CommandBlockImpulse)
		switch baseName {
		case "minecraft:repeating_command_block":
			mode = packet.CommandBlockRepeating
		case "minecraft:chain_command_block":
			mode = packet.CommandBlockChain
		}
		cmd := str(m["Command"])
		conditional := num(m["conditionalMode"]) != 0
		if _, ok := m["conditionalMode"]; !ok {
			// 历史网络抓包/部分导出使用 LPCondionalMode 旧键。
			conditional = num(m["LPCondionalMode"]) != 0
		}
		// 默认安全 staging：需要红石、不首tick执行。
		explicitExact := os.Getenv("NC_CB_EXACT") == "1"
		needsRedstone, executeFirst := commandBlockPolicy(m, explicitExact)
		pk := &packet.CommandBlockUpdate{
			Block:    true,
			Position: pos,
			Mode:     mode,
			// 按 proloader 的 staging 做法：不照搬源的 auto / ExecuteOnFirstTick，
			// 一律先设成「需要红石」「不首 tick 执行」，避免导入即自动执行源指令。
			NeedsRedstone:      needsRedstone,
			Conditional:        conditional,
			Command:            cmd,
			LastOutput:         str(m["LastOutput"]),
			Name:               str(m["CustomName"]),
			ShouldTrackOutput:  num(m["TrackOutput"]) != 0,
			TickDelay:          uint32(num(m["TickDelay"])),
			ExecuteOnFirstTick: executeFirst,
		}
		if err := c.WritePacket(pk); err != nil {
			return fmt.Errorf("发送 CommandBlockUpdate 失败: %w", err)
		}
		if !explicitExact {
			c.nbtCommandStaged.Add(1)
		}
		c.nbtSent.Add(1)
		return nil
	}

	// 告示牌：旧格式（单个 Text 字符串）要转成 1.20+ 的 FrontText/BackText，
	// 而且**必须先把方块清掉再放**，否则服务端不会把 NBT 注入到已经存在的告示牌上
	// （PhoenixBuilder 的注释：不这么做的话 NBT 数据会注入失败）。
	// gophertunnel 的 NBT 编码器只认 uint8（解码却给 int8），必须统一归一化，
	// 否则 HideGlow 这类字节字段会在发包时 panic。
	m = toEncodable(m).(map[string]any)

	if nb.Kind == "sign" || strings.Contains(nb.Name, "sign") {
		if os.Getenv("NC_SIGN_LEGACY") == "" {
			upgradeSignNBT(m)
		}
		// 关键：源 NBT 里的 x/y/z 是源文件的坐标，必须改写成目标世界坐标，
		// 否则服务端会认为这条 BlockActorData 与目标方块不匹配而整条丢弃（表现为文字全丢）。
		m["x"] = int32(worldX)
		m["y"] = int32(worldY)
		m["z"] = int32(worldZ)
		if _, ok := m["id"]; !ok {
			m["id"] = signEntityID(nb.Name)
		}
		if _, ok := m["isMovable"]; !ok {
			m["isMovable"] = uint8(1)
		}

		if err := c.SendCommand(fmt.Sprintf("setblock %d %d %d air", worldX, worldY, worldZ)); err != nil {
			return fmt.Errorf("清空告示牌位置失败: %w", err)
		}
		time.Sleep(120 * time.Millisecond)
		if err := c.SendCommand(fmt.Sprintf("setblock %d %d %d %s", worldX, worldY, worldZ, cmdBlockArg(nb.Name))); err != nil {
			return fmt.Errorf("重新放置告示牌失败: %w", err)
		}
		time.Sleep(120 * time.Millisecond)
	}

	// 告示牌：必须走「点击 -> OpenSign -> BlockActorData」的正规流程，
	// 凭空发 BlockActorData 会被服务端当成作弊丢掉（文字永远为空）。
	// 回退开关：NC_LEGACY_SIGN=1 时仍按老办法直接发。
	if nb.Kind == "sign" || strings.Contains(nb.Name, "sign") {
		payload := toEncodable(m).(map[string]any)
		if os.Getenv("NC_LEGACY_SIGN") == "" {
			front, back := sideText(payload, true), sideText(payload, false)
			if front == "" && back == "" {
				// 没文字的告示牌：方块已经 setblock 放好了，不用再点开编辑器。
				// （凭空发 BlockActorData 也会被服务端丢掉）
				c.nbtSent.Add(1)
				return nil
			}
			// PB 姿势（默认开）：先把告示牌「亲手放上去」，再注入 NBT。
			// 凭空发 BlockActorData 服务端会丢 Text（745 条载荷取证过）。
			// 关掉用 NC_SIGN_PB=0。
			if os.Getenv("NC_SIGN_PB") != "0" {
				if perr := c.WriteSignPB(pos, payload, nb.Name); perr != nil {
					c.logf("[告示牌] PB 姿势失败，回退直接发 BlockActorData：(%d,%d,%d) %v", worldX, worldY, worldZ, perr)
				} else {
					c.nbtSent.Add(1)
					return nil
				}
			}
			// 默认直接发 BlockActorData：正规链路要点击开编辑器，
			// 而当前服务端对 PlayerAction/点击回 reason=180 把连接掐掉，
			// 整份导入会被卡死。要试正规链路时设 NC_SIGN_LEGIT=1。
			if os.Getenv("NC_SIGN_LEGIT") == "" {
				// 直接落到下面的「退回老办法」
			} else if err := c.WriteSign(pos, front, back, payload); err != nil {
				c.logf("[告示牌] 正规链路失败，改回直接发 BlockActorData：(%d,%d,%d) %q/%q：%v",
					worldX, worldY, worldZ, front, back, err)
			} else {
				c.nbtSent.Add(1)
				return nil
			}
		}
		// 退回老办法：直接发，至少不丢方块
		if werr := c.WritePacket(&packet.BlockActorData{Position: pos, NBTData: payload}); werr != nil {
			return fmt.Errorf("写告示牌失败: %w", werr)
		}
		c.nbtUnconfirmed.Add(1)
		c.nbtSent.Add(1)
		return nil
	}

	// 其它（容器 / 其它方块实体）
	if err := c.WritePacket(&packet.BlockActorData{
		Position: pos,
		NBTData:  toEncodable(m).(map[string]any),
	}); err != nil {
		return fmt.Errorf("发送 BlockActorData 失败: %w", err)
	}
	c.nbtUnconfirmed.Add(1)
	c.nbtSent.Add(1)
	return nil
}

// commandBlockPolicy maps only the two activation fields. Conditional mode,
// command text, delay and output tracking are separate fields and must never be
// folded into Auto. exact is explicit opt-in; false keeps safe staging.
func commandBlockPolicy(m map[string]any, exact bool) (needsRedstone, executeFirst bool) {
	if !exact {
		return true, false
	}
	needsRedstone = true
	if v, ok := m["auto"]; ok {
		needsRedstone = num(v) == 0
	} else if v, ok := m["Auto"]; ok {
		needsRedstone = num(v) == 0
	}
	return needsRedstone, num(m["ExecuteOnFirstTick"]) != 0
}

// signEntityID 方块名 -> 告示牌方块实体的 id 字段
func signEntityID(blockName string) string {
	base := blockName
	if i := strings.Index(base, "["); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "minecraft:hanging_sign", "minecraft:wall_hanging_sign",
		"minecraft:crimson_hanging_sign", "minecraft:warped_hanging_sign",
		"minecraft:bamboo_hanging_sign", "minecraft:cherry_hanging_sign",
		"minecraft:mangrove_hanging_sign", "minecraft:pale_oak_hanging_sign":
		return "HangingSign"
	}
	return "Sign"
}

// cmdBlockArg 方块名 + 状态 -> 命令参数（名字与方括号之间必须留空格）
func cmdBlockArg(name string) string {
	if i := strings.IndexByte(name, '['); i > 0 {
		return name[:i] + " " + name[i:]
	}
	return name
}

// NBTSent 已写入的 NBT 方块数
func (c *Conn) NBTSent() int64 { return c.nbtSent.Load() }

// NBTDegradedActors 返回当前连接中实际降级为纯 replaceitem 且丢弃了物品 tag 的容器数。
func (c *Conn) NBTDegradedActors() int64 { return c.nbtDegradedActors.Load() }

// NBTDegradedItems 返回上述降级中受影响（带非空 tag）的物品条目数。
func (c *Conn) NBTDegradedItems() int64 { return c.nbtDegradedItems.Load() }

// NBTCommandStaged 返回被改成“需红石、不首 tick”的命令方块数。
func (c *Conn) NBTCommandStaged() int64 { return c.nbtCommandStaged.Load() }

// NBTUnconfirmed 返回只确认写包成功、未经读回验证的 BlockActorData 总数。
func (c *Conn) NBTUnconfirmed() int64 { return c.nbtUnconfirmed.Load() }

// nbtID 方块名 -> 方块实体 id（Bedrock 的 NBT id 字段，首字母大写）
func nbtID(blockName string) string {
	n := strings.TrimPrefix(blockName, "minecraft:")
	switch n {
	case "chest":
		return "Chest"
	case "trapped_chest":
		return "Chest"
	case "barrel":
		return "Barrel"
	case "hopper":
		return "Hopper"
	case "dispenser":
		return "Dispenser"
	case "dropper":
		return "Dropper"
	case "command_block", "chain_command_block", "repeating_command_block":
		// Bedrock 里三种命令方块的方块实体 id 都是 CommandBlock。
		// 之前落到默认分支会拼成 "Command_block"，服务端不认。
		return "CommandBlock"
	case "structure_block":
		return "StructureBlock"
	case "jigsaw_block", "jigsaw":
		return "JigsawBlock"
	case "end_portal":
		return "EndPortal"
	case "noteblock", "note_block":
		return "Music"
	case "flower_pot":
		return "FlowerPot"
	case "skull", "skeleton_skull", "wither_skeleton_skull":
		return "Skull"
	}
	return strings.ToUpper(n[:1]) + n[1:]
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int64 {
	switch t := v.(type) {
	case int8:
		return int64(t)
	case uint8:
		return int64(t)
	case int16:
		return int64(t)
	case uint16:
		return int64(t)
	case int32:
		return int64(t)
	case uint32:
		return int64(t)
	case int64:
		return t
	case uint64:
		return int64(t)
	}
	return 0
}

// upgradeSignNBT 把 BDX 里的旧告示牌 NBT（单个 Text 字符串 + SignTextColor）
// 转成 1.17+ / 1.20+ 的 FrontText / BackText 复合结构。
//
// 旧结构：
//
//	id = "Sign"，Text = "第一行\n第二行\n..."，SignTextColor = int32
//
// 新结构：
//
//	FrontText = {Text, SignTextColor, IgnoreLighting, HideGlow, PersistFormatting, TextOwner}
//	BackText  = 同上（没有内容时给空 Text）
func upgradeSignNBT(m map[string]any) {
	if _, ok := m["FrontText"]; ok {
		return // 已经是新格式
	}
	text, _ := m["Text"].(string)
	pick := func(key string, def any) any {
		if v, ok := m[key]; ok {
			return v
		}
		return def
	}
	front := map[string]any{
		"Text":              text,
		"SignTextColor":     pick("SignTextColor", int32(-16777216)),
		"IgnoreLighting":    pick("IgnoreLighting", int8(0)),
		"HideGlow":          int8(0),
		"PersistFormatting": pick("PersistFormatting", int8(1)),
		"TextOwner":         pick("TextOwner", ""),
	}
	back := map[string]any{
		"Text":              "",
		"SignTextColor":     int32(-16777216),
		"IgnoreLighting":    int8(0),
		"HideGlow":          int8(0),
		"PersistFormatting": int8(1),
		"TextOwner":         "",
	}
	m["FrontText"] = front
	m["BackText"] = back
	// 旧的顶层字段留着无妨，但清掉更干净
	delete(m, "Text")
	delete(m, "SignTextColor")
	delete(m, "TextIgnoreLegacyBugResolved")
}

// toEncodable 把解码出来的 NBT map 归一化成 gophertunnel 能编码的类型。
//
// 关键差异：解码给 int8（TAG_Byte），编码只接受 uint8 -- 不转换就会 panic：
//
//	nbt: value type int8 (HideGlow) cannot be translated to an NBT tag
func toEncodable(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = toEncodable(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = toEncodable(val)
		}
		return out
	case []map[string]any:
		// 40 号指令（容器物品列表）拼出来的 Items 就是 []map[string]any，
		// 里面 Count / Slot 是 int8。原来的 switch 没覆盖这种切片类型，
		// 直接透传给了 NBT 编码器：
		//   panic: nbt: value type int8 (Slot) cannot be translated to an NBT tag
		// 这里展开成 []any 并逐个递归，让 int8 走下面的 uint8 分支。
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = toEncodable(val)
		}
		return out
	case int8:
		return uint8(t)
	}
	return v
}

// isContainerName 判断方块名是不是容器
func isContainerName(name string) bool {
	base := name
	if i := strings.Index(base, "["); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimPrefix(base, "minecraft:")
	switch base {
	case "chest", "trapped_chest", "barrel", "hopper", "dispenser", "dropper",
		"shulker_box", "undyed_shulker_box", "white_shulker_box",
		"ender_chest", "brewing_stand", "furnace", "lit_furnace", "blast_furnace",
		"lit_blast_furnace", "smoker", "lit_smoker", "campfire":
		return true
	}
	return strings.Contains(base, "shulker_box")
}

// itemsFromNBT 从 NBT 的 Items 列表里取物品（BDX 里箱子内容是完整 NBT）
func itemsFromNBT(m map[string]any) []building.ChestItem {
	raw, ok := m["Items"].([]any)
	if !ok {
		return nil
	}
	out := make([]building.ChestItem, 0, len(raw))
	for _, v := range raw {
		entry, ok := v.(map[string]any)
		if !ok {
			continue
		}
		it := building.ChestItem{
			Name:  str(entry["Name"]),
			Count: int(num(entry["Count"])),
			Data:  int(num(entry["Damage"])),
			Slot:  int(num(entry["Slot"])),
		}
		if it.Count == 0 {
			it.Count = 1
		}
		out = append(out, it)
	}
	return out
}

// containerItemsFromNBT 取容器物品，并解析每件 tag 里的改名 / 附魔。
//
// 实测样本（Standard_Attack_Sample5.mcworld）里的形状：
//
//	{Name:"minecraft:shield", Count:1, Damage:0, Slot:3,
//	 WasPickedUp:0, Block:{...},
//	 tag:{display:{Name:"§b某名字"}, ench:[{id:26,lvl:1}], base:..., Patterns:[...]}}
//
// 注意：tag 里不一定有 display（5636 件里有一部分只有 Lore），
// 也可能根本没有 display.Name -- 那种就按「不改名」处理。
func containerItemsFromNBT(m map[string]any, fallback []building.ChestItem) []ContainerItem {
	raw, _ := m["Items"].([]any)
	if len(raw) == 0 {
		// 没有完整 NBT（例如 BDX 的 40 号指令）：只能用名字/数量/数据值
		out := make([]ContainerItem, 0, len(fallback))
		for _, it := range fallback {
			out = append(out, ContainerItem{
				Name: it.Name, Count: it.Count, Data: it.Data, Slot: it.Slot,
			})
		}
		return out
	}
	out := make([]ContainerItem, 0, len(raw))
	for _, v := range raw {
		entry, ok := v.(map[string]any)
		if !ok {
			continue
		}
		name := strings.TrimSpace(str(entry["Name"]))
		if name == "" || strings.HasSuffix(name, ":air") || name == "air" {
			continue
		}
		it := ContainerItem{
			Name:  name,
			Count: int(num(entry["Count"])),
			Data:  int(num(entry["Damage"])),
			Slot:  int(num(entry["Slot"])),
		}
		if it.Count == 0 {
			it.Count = 1
		}
		if tag, ok := entry["tag"].(map[string]any); ok {
			if disp, ok := tag["display"].(map[string]any); ok {
				it.CustomName = str(disp["Name"])
			}
			if ench, ok := tag["ench"].([]any); ok && len(ench) > 0 {
				it.Enchants = map[string]int{}
				for _, e := range ench {
					em, ok := e.(map[string]any)
					if !ok {
						continue
					}
					id := num(em["id"])
					lvl := num(em["lvl"])
					if lvl <= 0 {
						continue
					}
					// 键用数字 ID：与 /enchant 接受的是同一套编号
					it.Enchants[fmt.Sprintf("%d", id)] = int(lvl)
				}
				if len(it.Enchants) == 0 {
					it.Enchants = nil
				}
			}
		}
		out = append(out, it)
	}
	return out
}

// commandBlockActorNBT 把 BDX 26/27 号指令给的命令方块数据拼成方块实体 NBT。
//
// Bedrock 的命令方块方块实体字段：
//
//	id            固定 "CommandBlock"
//	Command       命令文本
//	CustomName    自定义名
//	LastOutput    上次输出
//	TrackOutput   是否记录输出（byte）
//	conditionalMode 是否条件执行（byte）
//	auto          是否不需要红石（byte）—— 和 CommandBlockNBT.NeedsRedstone 相反
//	powered       是否被红石激活
//	conditionMet  条件是否满足
func commandBlockActorNBT(cb *building.CommandBlockNBT, x, y, z int) map[string]any {
	auto := byte(0)
	if !cb.NeedsRedstone {
		auto = 1
	}
	cond := byte(0)
	if cb.Conditional {
		cond = 1
	}
	track := byte(0)
	if cb.TrackOutput {
		track = 1
	}
	return map[string]any{
		"id":               "CommandBlock",
		"Command":          cb.Command,
		"CustomName":       cb.CustomName,
		"LastOutput":       cb.LastOutput,
		"LastOutputParams": []any{},
		"SuccessCount":     int32(0),
		"TrackOutput":      track,
		"conditionalMode":  cond,
		"auto":             auto,
		"powered":          byte(0),
		"conditionMet":     byte(0),
		"x":                int32(x),
		"y":                int32(y),
		"z":                int32(z),
		"isMovable":        byte(1),
	}
}
