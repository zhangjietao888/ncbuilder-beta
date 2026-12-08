package dial

// BlockRuntimeIDOf 查方块（含状态）的运行时 ID，0 表示查不到
func BlockRuntimeIDOf(name string, states map[string]any) uint32 {
	return blockRuntimeID(containerTarget{Name: name, States: states})
}
