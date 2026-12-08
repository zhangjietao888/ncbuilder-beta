package main

// 多机器人管理（一服多机器人）
//
// 两个角色的分工：
//
//	A 角色（ResolveAddress）-- 走完整登录态链路：
//	    凭据 -> SearchServer 检索服号 -> Chain 换链 -> EnterServer(world-enter)
//	    -> 拿到 host:port。只做这一件事，拿到地址就可以退出。
//	B 角色（JoinByAddress）-- 拿 A 交出来的地址 + 同一条链，直接 dial 进服，
//	    不调 world-enter，也不碰账号接口。
//
// 为什么 B 可以不 world-enter：world-enter 只是「问一下这个 server_id 现在
// 监听在哪个地址」，它不占会话、不改变服务端状态。同一 server_id 下地址对
// 所有持有合法链的连接是通用的，所以 B 直接 dial 一样的 IP:port 即可。
// 详细推导与风险见 docs/多机器人.md。
//
// 文件边界：本文件只做新增，不改动 main.go / progress.go / resume.go，
// 也不碰 internal/**。main.go 的接线（-bots N / -resolve-only）由主代理完成。

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"nc/internal/auth"
	"nc/internal/dial"
	"nc/internal/naccount"
)

const (
	// multiBotDefaultTimeout 单次拨号的默认超时（与 main.go 里 connect 保持一致）
	multiBotDefaultTimeout = 60 * time.Second
	// multiBotDefaultBase 没给名字时的机器人名前缀
	multiBotDefaultBase = "bot"
)

// multiBotLines world-enter 返回里的线路优先级
//
// 官方按运营商分组下发，默认线路优先，其次移动 / 电信 / 联通。
// 顺序本身就是策略：默认线路不健康时按这个顺序降级，不要打乱。
// alt 是同一条线路的简写字段（部分版本只给 cmcc_host 这种）。
var multiBotLines = []struct{ main, alt string }{
	{"mcserver", "mcserver"},
	{"cmcc_mcserver", "cmcc"},
	{"ctcc_mcserver", "ctcc"},
	{"cucc_mcserver", "cucc"},
}

// ServerAddress 一个可进服的地址，附带 B 角色需要的链与 server_id
type ServerAddress struct {
	// Host 服务端 IP 或域名（world-enter 下发）
	Host string
	// Port RakNet 端口
	Port int
	// ServerID 服号对应的内部 server_id（链里的 netease_sid 就是用它拼的）
	ServerID string
	// Chain 登录链 JSON（{"chain":["t1","t2"]}），必须是用本地私钥签的那条
	Chain string
}

// HostPort 拼出 dial.Options.Address 需要的 host:port
//
// 用 net.JoinHostPort 而不是 fmt.Sprintf("%s:%d")：IPv6 字面量要加方括号，
// 不然 SplitAddr 会把它拆错。
func (a *ServerAddress) HostPort() string {
	if a == nil {
		return ""
	}
	host := strings.TrimSpace(a.Host)
	if host == "" || a.Port == 0 {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(a.Port))
}

// String 日志用的简短形式：host:port（不带链）
func (a *ServerAddress) String() string {
	if a == nil {
		return "(空地址)"
	}
	if hp := a.HostPort(); hp != "" {
		return hp
	}
	return fmt.Sprintf("%s:%d（不完整）", a.Host, a.Port)
}

// Validate 地址自检：host 不能空、端口必须在 1~65535
func (a *ServerAddress) Validate() error {
	if a == nil {
		return fmt.Errorf("多机器人：地址为空")
	}
	host := strings.TrimSpace(a.Host)
	if host == "" {
		return fmt.Errorf("多机器人：地址缺少 host")
	}
	if strings.ContainsAny(host, " \t/") {
		return fmt.Errorf("多机器人：host %q 不合法（不能含空格或斜杠）", host)
	}
	return ValidateServerPort(a.Port)
}

// Clone 复制一份（StartBots 给每个 B 各自一份，避免共享指针被改）
func (a *ServerAddress) Clone() *ServerAddress {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
}

// ValidateServerPort 端口校验（纯函数，方便单独测）
func ValidateServerPort(port int) error {
	if port <= 0 || port > 65535 {
		return fmt.Errorf("多机器人：端口 %d 不在 1~65535 之间", port)
	}
	return nil
}

// PickServerAddress 从 world-enter 的 entity 里挑地址（纯函数）
//
// 回退顺序固定为：mcserver -> cmcc_mcserver -> ctcc_mcserver -> cucc_mcserver，
// 都拿不到时再看旧字段 ip / host + port。
// 只挑「host 与 port 同时有效」的那一条，避免拿到半截数据直接 dial。
func PickServerAddress(raw map[string]any) (string, int) {
	for _, line := range multiBotLines {
		for _, prefix := range []string{line.main, line.alt} {
			if prefix == "" {
				continue
			}
			host := strings.TrimSpace(multiBotStr(raw[prefix+"_host"]))
			port := multiBotInt(raw[prefix+"_port"])
			if host != "" && port != 0 {
				return host, port
			}
		}
	}
	// 兼容旧字段
	for _, key := range []string{"ip", "host"} {
		if host := strings.TrimSpace(multiBotStr(raw[key])); host != "" {
			return host, multiBotInt(raw["port"])
		}
	}
	return "", 0
}

// ParseServerAddress 把 "host:port" 解析成 ServerAddress（纯函数）
func ParseServerAddress(s, serverID, chain string) (*ServerAddress, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, fmt.Errorf("多机器人：地址为空")
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return nil, fmt.Errorf("多机器人：地址 %q 不是 host:port 形式：%w", s, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("多机器人：地址 %q 的端口不是数字：%w", s, err)
	}
	addr := &ServerAddress{Host: host, Port: port, ServerID: strings.TrimSpace(serverID), Chain: chain}
	if err := addr.Validate(); err != nil {
		return nil, err
	}
	return addr, nil
}

// ResolveAddressFromRaw 由 world-enter 的原始 entity 组装地址（纯函数）
//
// 与 naccount.EnterServer 的差别只在「调用方能把链路顺序讲清楚」，
// 并且失败时给出更具体的错，不吞掉 entity。
func ResolveAddressFromRaw(raw map[string]any, serverID, chain string) (*ServerAddress, error) {
	host, port := PickServerAddress(raw)
	if host == "" || port == 0 {
		return nil, fmt.Errorf("多机器人：进服返回里没有可用地址：%v", raw)
	}
	addr := &ServerAddress{
		Host: host, Port: port,
		ServerID: strings.TrimSpace(serverID), Chain: chain,
	}
	if err := addr.Validate(); err != nil {
		return nil, err
	}
	return addr, nil
}

// CachedAddress 从本地凭据里取出上次解析好的地址（纯函数，不联网）
//
// 用途：换链接口限流时（auth2 400 空响应要冷却 20~60 分钟）直接复用上次的
// 链与地址。serverCode 非空时要求凭据里的服号一致，避免拿 A 服的地址去连 B 服。
func CachedAddress(cred *naccount.Credential, serverCode string) *ServerAddress {
	if cred == nil {
		return nil
	}
	code := strings.TrimSpace(serverCode)
	if code != "" && cred.ServerCode != "" && cred.ServerCode != code {
		return nil
	}
	if strings.TrimSpace(cred.Address) == "" || strings.TrimSpace(cred.ChainJSON) == "" {
		return nil
	}
	addr, err := ParseServerAddress(cred.Address, cred.ServerID, cred.ChainJSON)
	if err != nil {
		return nil
	}
	return addr
}

// BotName 机器人命名：base-1、base-2 ...
//
// base 为空时用 "bot"；i 小于 1 时按 1 处理（命名不参与登录，
// 链里的 displayName 才是游戏内昵称，必须与网易存的一致）。
func BotName(base string, i int) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = multiBotDefaultBase
	}
	if i < 1 {
		i = 1
	}
	return fmt.Sprintf("%s-%d", base, i)
}

// BotNames 批量命名，n<=0 返回 nil
func BotNames(base string, n int) []string {
	if n <= 0 {
		return nil
	}
	out := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, BotName(base, i))
	}
	return out
}

// BotBaseName 取机器人名前缀：优先用身份里的游戏内昵称
func BotBaseName(opt dial.Options) string {
	if opt.Identity != nil {
		if name := strings.TrimSpace(opt.Identity.DisplayName); name != "" {
			return name
		}
	}
	return multiBotDefaultBase
}

// BuildDialOptions 把地址与调用方给的模板拼成最终 dial.Options（纯函数，不联网）
//
// 做三件事：
//  1. Address 用 addr.HostPort()（B 角色靠它跳过 world-enter）
//  2. ChainData 缺省时用 addr.Chain（同一条链）
//  3. Identity 缺省时从链里解出来（dial 缺身份会直接报错）
//
// 另外补齐几个默认值：Timeout、UID、AutoHeartbeat。
// 链是 B 角色的硬要求：没有链会走离线自签，租赁服会忽略 netease_sid。
func BuildDialOptions(addr *ServerAddress, opt dial.Options) (dial.Options, error) {
	if addr == nil {
		return opt, fmt.Errorf("多机器人：地址为空")
	}
	if err := addr.Validate(); err != nil {
		return opt, err
	}

	out := opt
	out.Address = addr.HostPort()
	if strings.TrimSpace(out.ChainData) == "" {
		out.ChainData = addr.Chain
	}
	if strings.TrimSpace(out.ChainData) == "" {
		return opt, fmt.Errorf("多机器人：没有登录链（B 角色必须带 A 的链，否则会走离线自签，租赁服会忽略）")
	}
	if out.Identity == nil {
		id, err := multiBotIdentityFromChain(out.ChainData, "")
		if err != nil {
			return opt, err
		}
		out.Identity = id
	}
	if out.UID == 0 && out.Identity != nil {
		out.UID = out.Identity.UID
	}
	if out.Timeout <= 0 {
		out.Timeout = multiBotDefaultTimeout
	}
	if !out.DisableAutoHeartbeat {
		out.AutoHeartbeat = true
	}
	return out, nil
}

// joinBotSpec 单个 B 的启动参数
//
// 多账号场景（推荐）：每个 B 用自己账号的链，覆盖 Opt.Identity / Opt.ChainData /
// Opt.ClientKey / Opt.UID，其余参数沿用模板即可。
type BotSpec struct {
	// Name 机器人标签（只用于日志前缀与命名，如 b-1）
	Name string
	// Addr 进服地址；StartBotSet 要求非空（BotSpecs 会统一填好）
	Addr *ServerAddress
	// Opt 拨号模板，可按账号覆盖
	Opt dial.Options
}

// BotSpecs 生成 n 个 B 的启动参数（纯函数）
//
// 全部指向同一个 addr（同一服、同一链）-- 这正是「一服多同样的机器人」的验证场景。
func BotSpecs(addr *ServerAddress, n int, opt dial.Options) ([]BotSpec, error) {
	if n <= 0 {
		return nil, fmt.Errorf("多机器人：数量必须大于 0，收到 %d", n)
	}
	if addr == nil {
		return nil, fmt.Errorf("多机器人：地址为空")
	}
	if err := addr.Validate(); err != nil {
		return nil, err
	}
	base := BotBaseName(opt)
	specs := make([]BotSpec, 0, n)
	for _, name := range BotNames(base, n) {
		specs = append(specs, BotSpec{Name: name, Addr: addr.Clone(), Opt: opt})
	}
	return specs, nil
}

// JoinByAddress B 角色：只拿地址（+链）直接入服，不走 world-enter
//
// 这就是「A 出地址、B 直接进」的那一步。参数拼装走 BuildDialOptions，
// 因此这里不做任何账号接口调用。
func JoinByAddress(ctx context.Context, addr *ServerAddress, opt dial.Options) (*dial.Conn, error) {
	final, err := BuildDialOptions(addr, opt)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// 注意：ctx 不在这里加超时 -- dial 内部用 final.Timeout 控制握手，
	// 而 ctx 只影响拨号阶段；这里再包一层 cancel 会在返回时把会话打掉。
	return dial.Dial(ctx, final)
}

// StartBots 启动 N 个只入服的机器人（并发拨号，互不干扰）
//
// 语义：全部用同一份地址与链。同一账号开多个连接会被网易踢（一账号一会话），
// 所以 N>1 的正式验证要用不同账号 -- 那种场景用 StartBotSet 传各自的链，
// 见 docs/多机器人.md 的「风险」一节。
//
// 返回的连接按下标对应 BotSpecs 生成的名字；部分失败时返回已建成的连接
// 与聚合错误，连接由调用方负责关闭。
func StartBots(ctx context.Context, addr *ServerAddress, n int, opt dial.Options) ([]*dial.Conn, error) {
	specs, err := BotSpecs(addr, n, opt)
	if err != nil {
		return nil, err
	}
	return StartBotSet(ctx, specs)
}

// StartBotSet 并发启动一组机器人
//
// 结果按 specs 顺序返回（与拨号完成的先后无关），失败项汇总成一个错误。
func StartBotSet(ctx context.Context, specs []BotSpec) ([]*dial.Conn, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("多机器人：没有要启动的机器人")
	}
	results := make([]botResult, len(specs))
	var wg sync.WaitGroup
	for i := range specs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conn, err := startOneBot(ctx, specs[i])
			results[i] = botResult{conn: conn, err: err}
		}(i)
	}
	wg.Wait()
	return collectBotResults(specs, results)
}

// StartBotSetSerial 串行启动（排查「一起拨号就失败」时用）
func StartBotSetSerial(ctx context.Context, specs []BotSpec) ([]*dial.Conn, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("多机器人：没有要启动的机器人")
	}
	results := make([]botResult, len(specs))
	for i := range specs {
		conn, err := startOneBot(ctx, specs[i])
		results[i] = botResult{conn: conn, err: err}
	}
	return collectBotResults(specs, results)
}

// botResult 单个机器人的拨号结果
type botResult struct {
	conn *dial.Conn
	err  error
}

// startOneBot 给一个 B 挂上日志前缀后入服
func startOneBot(ctx context.Context, spec BotSpec) (*dial.Conn, error) {
	if spec.Addr == nil {
		return nil, fmt.Errorf("没有可用地址")
	}
	opt := spec.Opt
	userLogf := opt.Logf
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = multiBotDefaultBase
	}
	opt.Logf = func(format string, args ...any) {
		if userLogf == nil {
			return
		}
		userLogf("[%s] %s", name, fmt.Sprintf(format, args...))
	}
	return JoinByAddress(ctx, spec.Addr, opt)
}

// collectBotResults 按 specs 顺序归并结果
func collectBotResults(specs []BotSpec, results []botResult) ([]*dial.Conn, error) {
	conns := make([]*dial.Conn, 0, len(results))
	var errs []error
	for i := range results {
		if results[i].err != nil {
			errs = append(errs, fmt.Errorf("%s：%w", botLabel(specs, i), results[i].err))
			continue
		}
		conns = append(conns, results[i].conn)
	}
	if len(errs) > 0 {
		return conns, errors.Join(errs...)
	}
	return conns, nil
}

// botLabel 取第 i 个机器人的显示名
func botLabel(specs []BotSpec, i int) string {
	if i >= 0 && i < len(specs) && strings.TrimSpace(specs[i].Name) != "" {
		return specs[i].Name
	}
	return BotName("", i+1)
}

// ResolveAddress A 角色：用登录态 -> 检索服号 -> 换链 -> world-enter，拿到地址
//
// 步骤与 main.go 的 connect 同源，但只做「拿地址」这一段，不 dial。
// 返回的 addr 不写盘；要落盘用 PersistResolved。
func ResolveAddress(cred *naccount.Credential, serverCode string, serverPass string) (*ServerAddress, error) {
	return ResolveAddressVerbose(cred, serverCode, serverPass, nil)
}

// ResolveAddressVerbose 带日志的 ResolveAddress（logf 可为 nil）
func ResolveAddressVerbose(cred *naccount.Credential, serverCode string, serverPass string,
	logf func(format string, args ...any)) (*ServerAddress, error) {
	log := func(format string, args ...any) {
		if logf != nil {
			logf(format, args...)
		}
	}
	if cred == nil {
		return nil, fmt.Errorf("多机器人：没有登录凭据（先登录，或从凭据文件加载）")
	}
	uid := strings.TrimSpace(cred.UID)
	token := cred.Token
	if uid == "" || token == "" {
		return nil, fmt.Errorf("多机器人：凭据里没有 uid / token，需要重新登录")
	}
	code := strings.TrimSpace(serverCode)
	if code == "" {
		code = strings.TrimSpace(cred.ServerCode)
	}
	if code == "" {
		return nil, fmt.Errorf("多机器人：没有服号（用 -c 指定 8 位租赁服号）")
	}

	key, err := multiBotKey()
	if err != nil {
		return nil, err
	}
	pub, err := auth.PublicKeyB64(key)
	if err != nil {
		return nil, fmt.Errorf("多机器人：导出公钥失败：%w", err)
	}

	log("检索租赁服 %s ...", code)
	ent, err := naccount.SearchServer(code, uid, token)
	if err != nil {
		return nil, fmt.Errorf("多机器人：检索租赁服失败：%w", err)
	}
	serverID := strings.TrimSpace(ent.EntityID)
	if serverID == "" {
		return nil, fmt.Errorf("多机器人：服号 %s 检索成功但没有 server_id", code)
	}
	log("服号 %s -> server_id %s", code, serverID)

	// 显示名必须与账号在该服的真实昵称逐字节一致（auth2 的要求）
	display := naccount.RealDisplayName(uid, token)
	if display == "" {
		display = strings.TrimSpace(cred.DisplayName)
	}
	if display == "" {
		display = "机器人" + multiBotTail(uid, 4)
	}
	log("机器人名字：%s", display)

	log("换链 ...")
	chain, err := naccount.Chain(uid, token, pub, display, serverID)
	if err != nil {
		return nil, fmt.Errorf("多机器人：换链失败：%w", err)
	}

	log("world-enter 取地址 ...")
	res, err := naccount.EnterServer(serverID, uid, token, serverPass)
	if err != nil {
		return nil, fmt.Errorf("多机器人：取地址失败：%w", err)
	}

	addr, err := ResolveAddressFromRaw(res.Raw, serverID, chain)
	if err != nil {
		// EnterServer 自己已经挑过一次；我们的顺序没挑出来就用它的结果兜底
		if res.Host != "" && res.Port != 0 {
			addr = &ServerAddress{Host: res.Host, Port: res.Port, ServerID: serverID, Chain: chain}
		}
	}
	if err := addr.Validate(); err != nil {
		return nil, fmt.Errorf("多机器人：world-enter 返回的地址不可用：%w", err)
	}
	log("地址 %s", addr)
	return addr, nil
}

// PersistResolved 把 A 解析到的地址与链写回凭据（下次可 CachedAddress 复用）
func PersistResolved(cred *naccount.Credential, addr *ServerAddress) error {
	if cred == nil {
		return fmt.Errorf("多机器人：凭据为空")
	}
	if addr == nil {
		return fmt.Errorf("多机器人：地址为空")
	}
	if err := addr.Validate(); err != nil {
		return err
	}
	cred.ServerID = addr.ServerID
	cred.ChainJSON = addr.Chain
	cred.Address = addr.HostPort()
	return naccount.SaveCredential(cred)
}

// multiBotIdentityFromChain 从链里取出最后一段的身份信息
//
// 与 main.go 的 identityFromChain 逻辑一致，但独立命名：main.go 有人同时在改，
// 不把本文件绑死在它身上（重名或签名变动都不会互相影响）。
func multiBotIdentityFromChain(chainJSON, displayName string) (*auth.IdentityData, error) {
	var ch struct {
		Chain []string `json:"chain"`
	}
	if err := json.Unmarshal([]byte(chainJSON), &ch); err != nil {
		return nil, fmt.Errorf("多机器人：链格式不对：%w", err)
	}
	if len(ch.Chain) == 0 {
		return nil, fmt.Errorf("多机器人：链是空的")
	}
	id, err := auth.ParseIdentity(ch.Chain[len(ch.Chain)-1])
	if err != nil {
		return nil, fmt.Errorf("多机器人：链里的身份解析失败：%w", err)
	}
	if strings.TrimSpace(displayName) != "" {
		id.DisplayName = displayName
	}
	return id, nil
}

// multiBotKey 取本地客户端私钥；没有就生成一份并落盘
//
// 必须持久化复用：换密钥会让之前签的链全部作废。
func multiBotKey() (*ecdsa.PrivateKey, error) {
	path := naccount.KeyPath()
	if k, err := auth.LoadKey(path); err == nil && k != nil {
		return k, nil
	}
	k, err := auth.GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("多机器人：生成私钥失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = auth.SaveKey(path, k)
	}
	return k, nil
}

// multiBotTail 取字符串末尾 n 个字符（机器人默认名用）
func multiBotTail(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// multiBotStr 任意值转字符串（json 解码后可能是 float64 / string）
func multiBotStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	}
	return ""
}

// multiBotInt 任意值转 int
func multiBotInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0
		}
		return n
	}
	return 0
}
