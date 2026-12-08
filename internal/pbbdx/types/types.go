// Package types 是 PhoenixBuilder 命令解析用到的最小结构体集合。
//
// 原样摘取自 fastbuilder/types（只保留 BDX 命令包引用到的部分）。
package types

// Position 方块坐标
type Position struct {
	X, Y, Z int
}

// CommandBlockData 命令方块数据
type CommandBlockData struct {
	Mode               uint32
	Command            string
	CustomName         string
	LastOutput         string
	TickDelay          int32
	ExecuteOnFirstTick bool
	TrackOutput        bool
	Conditional        bool
	NeedsRedstone      bool
}

// ChestSlot 容器里的一个物品
type ChestSlot struct {
	Name   string
	Count  uint8
	Damage uint16
	Slot   uint8
}

// ChestData 容器内容
type ChestData []ChestSlot

// ConstBlock 常量方块
type ConstBlock struct {
	Name string
	Data uint16
}

// Block 方块
type Block struct {
	Name *string
	Data uint16
}

// Module 一个导入单元
type Module struct {
	Block            *Block
	Point            Position
	CommandBlockData *CommandBlockData
	ChestData        ChestData
}
