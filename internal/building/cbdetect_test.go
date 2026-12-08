package building

import "testing"

// TestHasCommandBlockCommands 判断「带命令的命令方块」检测是否正确
func TestHasCommandBlockCommands(t *testing.T) {
	// (1) 内联 CB.Command 有命令
	v1 := &Volume{NBT: []BlockNBT{{Kind: "command_block", CB: &CommandBlockNBT{Command: "say hi"}}}}
	if !v1.HasCommandBlockCommands() {
		t.Error("内联命令应判定为 true")
	}

	// (2) 内联 CB.Command 为空
	v2 := &Volume{NBT: []BlockNBT{{Kind: "command_block", CB: &CommandBlockNBT{Command: "  "}}}}
	if v2.HasCommandBlockCommands() {
		t.Error("空命令应判定为 false")
	}

	// (3) 原始 NBT：Command 字段值非空
	raw := append([]byte{0x08, 0x00, 0x07}, []byte("Command")...)
	raw = append(raw, 0x05, 0x00, 's', 'a', 'y', ' ')
	v3 := &Volume{NBT: []BlockNBT{{Kind: "command_block", Raw: raw}}}
	if !v3.HasCommandBlockCommands() {
		t.Error("NBT 里的非空命令应判定为 true")
	}

	// (4) 原始 NBT：Command 字段为空串
	raw2 := append([]byte{0x08, 0x00, 0x07}, []byte("Command")...)
	raw2 = append(raw2, 0x00, 0x00)
	v4 := &Volume{NBT: []BlockNBT{{Kind: "command_block", Raw: raw2}}}
	if v4.HasCommandBlockCommands() {
		t.Error("NBT 里的空命令应判定为 false")
	}

	// (5) 只有箱子没有命令方块
	v5 := &Volume{NBT: []BlockNBT{{Kind: "container"}}}
	if v5.HasCommandBlockCommands() {
		t.Error("没有命令方块时应判定为 false")
	}
}
