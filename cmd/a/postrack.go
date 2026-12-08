package main

// 位置跟踪：为 `test ~ ~ ~` 这类相对坐标提供一个可信基准。
//
// 为什么不用协议里的位置：
//   实测 StartGame.PlayerPosition 在本仓库的 NetEase 布局下解析出来是离谱值
//   （例如 784819 301 440155），而本地 Position() 只有在被我们自己的 tp 更新过之后才可靠。
//   所以这里直接记录「我们自己发过的 /tp 目标坐标」，作为 ~ 的基准 -- 这是唯一确定可信的来源。

import (
	"fmt"
	"strconv"
	"strings"
)

// noteTP 如果这条命令是 tp（@s / 不带选择器 / ~ 相对），就把目标坐标记下来。
func (a *App) noteTP(cmd string) {
	fields := strings.Fields(cmd)
	if len(fields) < 4 || !strings.EqualFold(fields[0], "tp") {
		return
	}
	// 形如：tp @s x y z  |  tp x y z
	args := fields[1:]
	if len(args) >= 4 && strings.HasPrefix(args[0], "@") {
		args = args[1:]
	}
	if len(args) < 3 {
		return
	}
	cur := a.knownPos()
	var out [3]float64
	for i := 0; i < 3; i++ {
		p := args[i]
		if strings.HasPrefix(p, "~") {
			d := 0.0
			if rest := strings.TrimPrefix(p, "~"); rest != "" {
				if v, err := strconv.ParseFloat(rest, 64); err == nil {
					d = v
				}
			}
			out[i] = cur[i] + d
			continue
		}
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return
		}
		out[i] = v
	}
	a.posMu.Lock()
	a.lastPos = out
	a.hasPos = true
	a.posMu.Unlock()
	fmt.Printf("  （已记录位置：%.2f %.2f %.2f）\n", out[0], out[1], out[2])
}

// knownPos 当前已知位置（没有记录时返回 0）
func (a *App) knownPos() [3]float64 {
	a.posMu.Lock()
	defer a.posMu.Unlock()
	return a.lastPos
}

func (a *App) hasKnownPos() bool {
	a.posMu.Lock()
	defer a.posMu.Unlock()
	return a.hasPos
}
