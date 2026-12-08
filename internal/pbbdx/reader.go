// Package pbbdx 是 PhoenixBuilder 5.9.3 的 BDX 导入实现（移植版）。
//
// 为什么要移植：PhoenixBuilder 的 BDX 导入是**按文件顺序**逐条下发方块，
// 而"支撑方块先于附着方块"的顺序是写字工具录制时自然形成的，
// 所以拉杆/告示牌这类附着方块不会掉。我们之前的实现是按体积重排，顺序被打乱。
//
// 目录结构：
//
//	pbbdx/command   逐条命令解析（从 fastbuilder/bdump/command 原样移植）
//	pbbdx/types     命令解析用到的几个结构体（从 fastbuilder/types 摘取）
//	pbbdx/reader.go BDX 读取主循环（对应 fastbuilder/builder/bdump.go 的 BDump）
package pbbdx

import (
	"fmt"
	"io"
	"os"

	"nc/internal/pbbdx/command"
	"nc/internal/pbbdx/types"

	"github.com/andybalholm/brotli"
)

// Job 一条要下发的方块/方块实体
type Job struct {
	Pos      types.Position
	Name     string
	Data     uint16
	NBT      map[string]any // 方块实体 NBT（告示牌/容器），或命令方块数据
	CmdBlock *types.CommandBlockData
	Chest    types.ChestData
	Runtime  uint32 // PlaceRuntimeBlock* 系列带的运行时 ID，非 0 时用它
}

// Stats 解析统计
type Stats struct {
	Total     int // 总命令数
	Placed    int // 放置方块数
	WithNBT   int // 带 NBT 的
	WithCB    int // 命令方块数据
	WithChest int
	Offsets   int // 位移命令数
	Pool      int // 字符串池大小
}

// Read 按顺序读出 BDX 里的所有 Job。
//
// origin 是导入原点，会加到文件里的坐标上。
// emit 每读到一条就回调一次（保持文件顺序）。
func Read(path string, origin types.Position, emit func(Job) error) (*Stats, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开失败: %w", err)
	}
	defer f.Close()

	head := make([]byte, 3)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, fmt.Errorf("读文件头失败: %w", err)
	}
	if string(head) != "BD@" {
		return nil, fmt.Errorf("不是 BDX 文件（头部 %q）", string(head))
	}

	// 跳过签名验证（只做数据解析）
	if _, err := f.Seek(3, io.SeekStart); err != nil {
		return nil, err
	}
	br := brotli.NewReader(f)

	inner := make([]byte, 4)
	if _, err := io.ReadFull(br, inner); err != nil {
		return nil, fmt.Errorf("读内层头失败: %w", err)
	}
	if string(inner) != "BDX\x00" {
		return nil, fmt.Errorf("内层头不对: %q", string(inner))
	}
	// 作者名（0 结尾）
	if err := readZeroTerminated(br); err != nil {
		return nil, fmt.Errorf("读作者名失败: %w", err)
	}

	st := &Stats{}
	pos := [3]int{0, 0, 0}
	var pool []string

	for {
		cmd, err := command.ReadCommand(br)
		if err != nil {
			if err == io.EOF {
				break
			}
			return st, fmt.Errorf("读命令失败（第 %d 条）: %w", st.Total+1, err)
		}
		st.Total++
		if _, ok := cmd.(*command.Terminate); ok {
			break
		}

		// emit 一个方块作业
		emitAt := func(name string, data uint16, nbt map[string]any, cb *types.CommandBlockData, chest types.ChestData, rt uint32) error {
			j := Job{
				Pos:      types.Position{X: pos[0] + origin.X, Y: pos[1] + origin.Y, Z: pos[2] + origin.Z},
				Name:     name,
				Data:     data,
				NBT:      nbt,
				CmdBlock: cb,
				Chest:    chest,
				Runtime:  rt,
			}
			st.Placed++
			if nbt != nil {
				st.WithNBT++
			}
			if cb != nil {
				st.WithCB++
			}
			if chest != nil {
				st.WithChest++
			}
			return emit(j)
		}

		switch c := cmd.(type) {
		// ---- 字符串池 ----
		case *command.CreateConstantString:
			s := c.ConstantString
			if isBlockStates(s) {
				if formatted, err := formatBlockStates(s); err == nil {
					s = formatted
				}
			}
			pool = append(pool, s)
			st.Pool++

		// ---- 光标移动 ----
		case *command.AddXValue:
			pos[0]++
			st.Offsets++
		case *command.SubtractXValue:
			pos[0]--
			st.Offsets++
		case *command.AddYValue:
			pos[1]++
			st.Offsets++
		case *command.SubtractYValue:
			pos[1]--
			st.Offsets++
		case *command.AddZValue:
			pos[2]++
			st.Offsets++
		case *command.SubtractZValue:
			pos[2]--
			st.Offsets++
		case *command.AddZValue0:
			pos[2]++
			st.Offsets++
		case *command.AddInt16XValue:
			pos[0] += int(c.Value)
			st.Offsets++
		case *command.AddInt16YValue:
			pos[1] += int(c.Value)
			st.Offsets++
		case *command.AddInt16ZValue:
			pos[2] += int(c.Value)
			st.Offsets++
		case *command.AddInt16ZValue0:
			pos[2] += int(c.Value)
			st.Offsets++
		case *command.AddInt32XValue:
			pos[0] += int(c.Value)
			st.Offsets++
		case *command.AddInt32YValue:
			pos[1] += int(c.Value)
			st.Offsets++
		case *command.AddInt32ZValue:
			pos[2] += int(c.Value)
			st.Offsets++
		case *command.AddInt32ZValue0:
			pos[2] += int(c.Value)
			st.Offsets++
		case *command.NoOperation:
			// 什么都不做

		// ---- 放置 ----
		case *command.PlaceBlock:
			name, err := poolAt(pool, int(c.BlockConstantStringID))
			if err != nil {
				return st, err
			}
			if err := emitAt(name, c.BlockData, nil, nil, nil, 0); err != nil {
				return st, err
			}
		case *command.PlaceBlockWithCommandBlockData:
			name, err := poolAt(pool, int(c.BlockConstantStringID))
			if err != nil {
				return st, err
			}
			if err := emitAt(name, c.BlockData, nil, c.CommandBlockData, nil, 0); err != nil {
				return st, err
			}
		case *command.PlaceCommandBlockWithCommandBlockData:
			if err := emitAt("command_block", c.BlockData, nil, c.CommandBlockData, nil, 0); err != nil {
				return st, err
			}
		case *command.PlaceBlockWithChestData:
			name, err := poolAt(pool, int(c.BlockConstantStringID))
			if err != nil {
				return st, err
			}
			if err := emitAt(name, c.BlockData, nil, nil, c.ChestSlots, 0); err != nil {
				return st, err
			}
		case *command.PlaceBlockWithNBTData:
			name, err := poolAt(pool, int(c.BlockConstantStringID))
			if err != nil {
				return st, err
			}
			// 这条命令把状态串单独存一份，优先用它拼出完整方块名
			if states, sErr := poolAt(pool, int(c.BlockStatesConstantStringID)); sErr == nil && isBlockStates(states) {
				if formatted, fErr := formatBlockStates(states); fErr == nil {
					name = name + " " + formatted
				}
			}
			if err := emitAt(name, 0, c.BlockNBT, nil, nil, 0); err != nil {
				return st, err
			}
		case *command.PlaceRuntimeBlock:
			if err := emitAt("", 0, nil, nil, nil, uint32(c.BlockRuntimeID)); err != nil {
				return st, err
			}
		case *command.PlaceRuntimeBlockWithCommandBlockData:
			if err := emitAt("", 0, nil, c.CommandBlockData, nil, uint32(c.BlockRuntimeID)); err != nil {
				return st, err
			}
		case *command.PlaceRuntimeBlockWithChestData:
			if err := emitAt("", 0, nil, nil, c.ChestSlots, uint32(c.BlockRuntimeID)); err != nil {
				return st, err
			}
		case *command.PlaceRuntimeBlockWithChestDataAndUint32RuntimeID:
			if err := emitAt("", 0, nil, nil, c.ChestSlots, c.BlockRuntimeID); err != nil {
				return st, err
			}
		case *command.PlaceRuntimeBlockWithCommandBlockDataAndUint32RuntimeID:
			if err := emitAt("", 0, nil, c.CommandBlockData, nil, c.BlockRuntimeID); err != nil {
				return st, err
			}

		// ---- 单独的命令方块数据 ----
		case *command.SetCommandBlockData:
			j := Job{
				Pos:      types.Position{X: pos[0] + origin.X, Y: pos[1] + origin.Y, Z: pos[2] + origin.Z},
				CmdBlock: c.CommandBlockData,
				Name:     "",
			}
			st.WithCB++
			if err := emit(j); err != nil {
				return st, err
			}

		default:
			// 未知命令类型：跳过（保持和参考实现一致的宽容度）
		}
	}
	return st, nil
}

// poolAt 取字符串池里的方块名
func poolAt(pool []string, idx int) (string, error) {
	if idx < 0 || idx >= len(pool) {
		return "", fmt.Errorf("方块 ID %d 超出字符串池（大小 %d）", idx, len(pool))
	}
	return pool[idx], nil
}

// readZeroTerminated 读 0 结尾字符串并丢弃
func readZeroTerminated(r io.Reader) error {
	buf := make([]byte, 1)
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		if buf[0] == 0 {
			return nil
		}
	}
}
