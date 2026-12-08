package auth

// extraData 里 env / platform 两个字段可调：
// 这两个值会随登录链一起发给服务端，是「客户端指纹」的一部分。
// 我们原来是写死的 env="local"、platform="android"，若与服务端预期不符，
// 可能让会话被判定为非正式客户端（表现为交互包一律被拒）。
//
//	NC_CHAIN_ENV      覆盖 env（默认 local）
//	NC_CHAIN_PLATFORM 覆盖 platform（默认 android）
//	NC_CHAIN_OMIT_META=1 完全去掉这两个字段（做对照实验用）

import "os"

func extraMeta() (env string, platform string, omit bool) {
	if os.Getenv("NC_CHAIN_OMIT_META") != "" {
		return "", "", true
	}
	env = "local"
	if v := os.Getenv("NC_CHAIN_ENV"); v != "" {
		env = v
	}
	platform = "android"
	if v := os.Getenv("NC_CHAIN_PLATFORM"); v != "" {
		platform = v
	}
	return env, platform, false
}
