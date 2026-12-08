package dial

// SyncUsingMod 第五字段（botComponent / outfit_info）的实验开关。
//
// 背景：实测我们进服时该字段是空表（[net] [进服] bot 组件元素数=0），
// 而 bunker.go 的原注释写着「botComponent 是空表时，服务端对方块交互
// （打开告示牌编辑器 / 开容器）不作响应」。为了做单变量实验，这里允许用
// 环境变量塞一个自造组件：
//
//	NC_BOT_COMPONENT="head=0,body=0,legs=0,feet=0"
//	NC_BOT_COMPONENT="1"   -> 视为 head=1 的简写
//
// 只用于排障，正常运行时不会命中。

import (
	"os"
	"strconv"
	"strings"
)

// botComponentOverride 解析 NC_BOT_COMPONENT；未设置时返回 nil 表示"沿用原值"。
func botComponentOverride() map[string]int64 {
	v := strings.TrimSpace(os.Getenv("NC_BOT_COMPONENT"))
	if v == "" {
		return nil
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return map[string]int64{"head": n}
	}
	out := map[string]int64{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, val := part, "0"
		if i := strings.IndexByte(part, '='); i > 0 {
			k, val = part[:i], part[i+1:]
		}
		n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil {
			n = 0
		}
		out[strings.TrimSpace(k)] = n
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
