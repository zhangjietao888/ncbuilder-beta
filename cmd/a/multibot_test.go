package main

// 多机器人单元测试：全部不连真实服务器
//
// 能纯函数验证的都按纯函数测：
//   . 地址回退顺序（mcserver -> cmcc -> ctcc -> cucc）
//   . 端口校验、host:port 解析、bot 命名
//   . JoinByAddress 的参数拼装（BuildDialOptions 这一步，不 dial）
// 需要链的地方用 auth.BuildChain 现场签一条（本地密码学，无网络）。
//
// 运行：go test ./cmd/a/ -run MultiBot -v

import (
	"context"
	"strings"
	"testing"
	"time"

	"nc/internal/auth"
	"nc/internal/dial"
	"nc/internal/naccount"
)

// multiBotTestChain 用本地私钥签一条可解析的链（不发任何网络请求）
func multiBotTestChain(t *testing.T, uid, displayName, serverID string) string {
	t.Helper()
	key, err := auth.GenerateKey()
	if err != nil {
		t.Fatalf("生成测试私钥失败：%v", err)
	}
	ch, err := auth.BuildChain(key, auth.Identity{UID: uid, DisplayName: displayName, ServerID: serverID})
	if err != nil {
		t.Fatalf("签测试链失败：%v", err)
	}
	js, err := ch.JSON()
	if err != nil {
		t.Fatalf("链序列化失败：%v", err)
	}
	return js
}

// multiBotTestAddr 一个假的可用地址 + 真链
func multiBotTestAddr(t *testing.T) *ServerAddress {
	t.Helper()
	return &ServerAddress{
		Host:     "10.0.0.7",
		Port:     19132,
		ServerID: "sf-123456",
		Chain:    multiBotTestChain(t, "100001", "测试机器人", "sf-123456"),
	}
}

// ---- 命名 ----

func TestMultiBotBotNames(t *testing.T) {
	cases := []struct {
		base string
		i    int
		want string
	}{
		{"b", 1, "b-1"},
		{"b", 2, "b-2"},
		{"b", 12, "b-12"},
		{"  b  ", 3, "b-3"},
		{"", 1, "bot-1"},
		{"   ", 2, "bot-2"},
		{"b", 0, "b-1"},  // i<1 按 1 处理
		{"b", -7, "b-1"}, // 负数同样按 1
		{"bot", 1, "bot-1"},
	}
	for _, c := range cases {
		if got := BotName(c.base, c.i); got != c.want {
			t.Fatalf("BotName(%q,%d) = %q，想要 %q", c.base, c.i, got, c.want)
		}
	}

	if got := BotNames("b", 0); got != nil {
		t.Fatalf("BotNames(n=0) 应为 nil，得到 %v", got)
	}
	if got := BotNames("b", -3); got != nil {
		t.Fatalf("BotNames(n<0) 应为 nil，得到 %v", got)
	}
	got := BotNames("b", 3)
	want := []string{"b-1", "b-2", "b-3"}
	if len(got) != len(want) {
		t.Fatalf("BotNames(3) 长度 %d，想要 %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("BotNames(3)[%d] = %q，想要 %q", i, got[i], want[i])
		}
	}

	// 前缀取身份里的游戏内昵称
	if name := BotBaseName(dial.Options{Identity: &auth.IdentityData{DisplayName: "小明"}}); name != "小明" {
		t.Fatalf("BotBaseName 应取身份昵称，得到 %q", name)
	}
	if name := BotBaseName(dial.Options{}); name != "bot" {
		t.Fatalf("BotBaseName 无身份时应为 bot，得到 %q", name)
	}
}

// ---- 端口与地址解析 ----

func TestMultiBotValidateServerPort(t *testing.T) {
	bad := []int{0, -1, -19132, 65536, 99999}
	for _, p := range bad {
		if err := ValidateServerPort(p); err == nil {
			t.Fatalf("端口 %d 应被拒", p)
		}
	}
	good := []int{1, 19132, 19133, 65535}
	for _, p := range good {
		if err := ValidateServerPort(p); err != nil {
			t.Fatalf("端口 %d 应通过，却报 %v", p, err)
		}
	}
}

func TestMultiBotParseServerAddress(t *testing.T) {
	addr, err := ParseServerAddress("1.2.3.4:19132", "sf-1", `{"chain":["a"]}`)
	if err != nil {
		t.Fatalf("解析正常地址失败：%v", err)
	}
	if addr.Host != "1.2.3.4" || addr.Port != 19132 {
		t.Fatalf("解析结果不对：%+v", addr)
	}
	if addr.ServerID != "sf-1" || addr.Chain != `{"chain":["a"]}` {
		t.Fatalf("server_id / 链没带上：%+v", addr)
	}
	if got := addr.HostPort(); got != "1.2.3.4:19132" {
		t.Fatalf("HostPort = %q", got)
	}
	if err := addr.Validate(); err != nil {
		t.Fatalf("合法地址校验失败：%v", err)
	}

	// IPv6 要走方括号，HostPort 才能往返
	if a6, err := ParseServerAddress("[::1]:19132", "", ""); err != nil {
		t.Fatalf("IPv6 解析失败：%v", err)
	} else if hp := a6.HostPort(); hp != "[::1]:19132" {
		t.Fatalf("IPv6 HostPort = %q，想要 [::1]:19132", hp)
	}

	for _, bad := range []string{"", "   ", "1.2.3.4", "1.2.3.4:", ":19132", "1.2.3.4:abc", "1.2.3.4:0", "1.2.3.4:70000"} {
		if a, err := ParseServerAddress(bad, "", ""); err == nil {
			t.Fatalf("地址 %q 应被拒，却解析成 %+v", bad, a)
		}
	}

	// nil / 缺字段的 Validate
	var nilAddr *ServerAddress
	if err := nilAddr.Validate(); err == nil {
		t.Fatal("nil 地址应校验失败")
	}
	if err := (&ServerAddress{Host: " ", Port: 19132}).Validate(); err == nil {
		t.Fatal("空 host 应校验失败")
	}
	if err := (&ServerAddress{Host: "1.2.3.4", Port: 0}).Validate(); err == nil {
		t.Fatal("端口 0 应校验失败")
	}
	if hp := (&ServerAddress{Host: "1.2.3.4"}).HostPort(); hp != "" {
		t.Fatalf("缺端口时 HostPort 应为空，得到 %q", hp)
	}
}

// ---- 地址回退顺序 ----

func TestMultiBotAddressFallbackOrder(t *testing.T) {
	// 四路都齐：默认线路优先
	all := map[string]any{
		"mcserver_host": "1.1.1.1", "mcserver_port": float64(10001),
		"cmcc_mcserver_host": "2.2.2.2", "cmcc_mcserver_port": float64(10002),
		"ctcc_mcserver_host": "3.3.3.3", "ctcc_mcserver_port": float64(10003),
		"cucc_mcserver_host": "4.4.4.4", "cucc_mcserver_port": float64(10004),
	}
	if h, p := PickServerAddress(all); h != "1.1.1.1" || p != 10001 {
		t.Fatalf("应取 mcserver，得到 %s:%d", h, p)
	}

	// 去掉默认线路 -> 移动
	step2 := map[string]any{
		"cmcc_mcserver_host": "2.2.2.2", "cmcc_mcserver_port": float64(10002),
		"ctcc_mcserver_host": "3.3.3.3", "ctcc_mcserver_port": float64(10003),
		"cucc_mcserver_host": "4.4.4.4", "cucc_mcserver_port": float64(10004),
	}
	if h, p := PickServerAddress(step2); h != "2.2.2.2" || p != 10002 {
		t.Fatalf("应回退到 cmcc，得到 %s:%d", h, p)
	}

	// 再去掉移动 -> 电信
	step3 := map[string]any{
		"ctcc_mcserver_host": "3.3.3.3", "ctcc_mcserver_port": float64(10003),
		"cucc_mcserver_host": "4.4.4.4", "cucc_mcserver_port": float64(10004),
	}
	if h, p := PickServerAddress(step3); h != "3.3.3.3" || p != 10003 {
		t.Fatalf("应回退到 ctcc，得到 %s:%d", h, p)
	}

	// 只剩联通
	step4 := map[string]any{
		"cucc_mcserver_host": "4.4.4.4", "cucc_mcserver_port": float64(10004),
	}
	if h, p := PickServerAddress(step4); h != "4.4.4.4" || p != 10004 {
		t.Fatalf("应回退到 cucc，得到 %s:%d", h, p)
	}

	// 默认线只有 host 没有 port：不能拿半截数据，必须继续往下退
	half := map[string]any{
		"mcserver_host":      "1.1.1.1",
		"cmcc_mcserver_host": "2.2.2.2", "cmcc_mcserver_port": "10002", // 字符串端口也要认
	}
	if h, p := PickServerAddress(half); h != "2.2.2.2" || p != 10002 {
		t.Fatalf("半截数据应跳过 mcserver，得到 %s:%d", h, p)
	}

	// 简写字段（cmcc_host 这种）也要能认
	short := map[string]any{"cmcc_host": "5.5.5.5", "cmcc_port": float64(10005)}
	if h, p := PickServerAddress(short); h != "5.5.5.5" || p != 10005 {
		t.Fatalf("简写线路字段没认出来：%s:%d", h, p)
	}

	// 旧字段兜底
	legacyIP := map[string]any{"ip": "6.6.6.6", "port": float64(10006)}
	if h, p := PickServerAddress(legacyIP); h != "6.6.6.6" || p != 10006 {
		t.Fatalf("旧字段 ip/port 没兜住：%s:%d", h, p)
	}
	legacyHost := map[string]any{"host": "7.7.7.7", "port": "10007"}
	if h, p := PickServerAddress(legacyHost); h != "7.7.7.7" || p != 10007 {
		t.Fatalf("旧字段 host/port 没兜住：%s:%d", h, p)
	}

	// 什么都没有
	if h, p := PickServerAddress(map[string]any{}); h != "" || p != 0 {
		t.Fatalf("空 entity 应返回空地址，得到 %s:%d", h, p)
	}
	if h, p := PickServerAddress(nil); h != "" || p != 0 {
		t.Fatalf("nil entity 应返回空地址，得到 %s:%d", h, p)
	}
}

func TestMultiBotResolveAddressFromRaw(t *testing.T) {
	raw := map[string]any{
		"ctcc_mcserver_host": "3.3.3.3", "ctcc_mcserver_port": float64(19132),
	}
	addr, err := ResolveAddressFromRaw(raw, "sf-9", `{"chain":["t1","t2"]}`)
	if err != nil {
		t.Fatalf("组装地址失败：%v", err)
	}
	if addr.Host != "3.3.3.3" || addr.Port != 19132 {
		t.Fatalf("地址不对：%+v", addr)
	}
	if addr.ServerID != "sf-9" || addr.Chain == "" {
		t.Fatalf("server_id / 链丢了：%+v", addr)
	}

	if _, err := ResolveAddressFromRaw(map[string]any{}, "sf-9", "x"); err == nil {
		t.Fatal("没有地址时应报错")
	}
	if _, err := ResolveAddressFromRaw(nil, "sf-9", "x"); err == nil {
		t.Fatal("nil entity 应报错")
	}
	// 有 host 没 port（旧字段路径）-> 端口 0，必须被拒
	if _, err := ResolveAddressFromRaw(map[string]any{"ip": "6.6.6.6"}, "sf-9", "x"); err == nil {
		t.Fatal("端口缺失应报错")
	}
}

// ---- 凭据缓存 ----

func TestMultiBotCachedAddress(t *testing.T) {
	chain := multiBotTestChain(t, "100001", "测试机器人", "sf-123456")
	cred := &naccount.Credential{
		ServerCode: "10000000",
		ServerID:   "sf-123456",
		Address:    "10.0.0.7:19132",
		ChainJSON:  chain,
	}

	addr := CachedAddress(cred, "10000000")
	if addr == nil {
		t.Fatal("同服号应能复用缓存")
	}
	if addr.HostPort() != "10.0.0.7:19132" || addr.ServerID != "sf-123456" || addr.Chain != chain {
		t.Fatalf("缓存复用结果不对：%+v", addr)
	}
	// serverCode 留空 = 不校验服号
	if addr := CachedAddress(cred, ""); addr == nil {
		t.Fatal("serverCode 留空时应直接复用")
	}
	// 换服号就不能复用，否则会拿 A 服的地址去连 B 服
	if addr := CachedAddress(cred, "99999999"); addr != nil {
		t.Fatalf("服号不一致不该复用：%+v", addr)
	}
	// 缺链 / 缺地址 / nil 凭据
	if addr := CachedAddress(&naccount.Credential{Address: "10.0.0.7:19132"}, ""); addr != nil {
		t.Fatal("缺链不该复用")
	}
	if addr := CachedAddress(&naccount.Credential{ChainJSON: chain}, ""); addr != nil {
		t.Fatal("缺地址不该复用")
	}
	if addr := CachedAddress(nil, ""); addr != nil {
		t.Fatal("nil 凭据应返回 nil")
	}
}

// ---- dial.Options 拼装（JoinByAddress 的核心，不联网） ----

func TestMultiBotBuildDialOptions(t *testing.T) {
	addr := multiBotTestAddr(t)

	// 空模板：地址、链、身份、UID、超时、心跳全部由函数补齐
	out, err := BuildDialOptions(addr, dial.Options{})
	if err != nil {
		t.Fatalf("拼装失败：%v", err)
	}
	if out.Address != "10.0.0.7:19132" {
		t.Fatalf("Address = %q，想要 10.0.0.7:19132（B 直连靠它跳过 world-enter）", out.Address)
	}
	if out.ChainData != addr.Chain {
		t.Fatalf("ChainData 应取 addr.Chain，得到 %q", out.ChainData)
	}
	if out.Identity == nil {
		t.Fatal("Identity 应从链里解出来，不能为空")
	}
	if out.Identity.DisplayName != "测试机器人" {
		t.Fatalf("Identity.DisplayName = %q，想要 测试机器人", out.Identity.DisplayName)
	}
	if out.Identity.UID != 100001 {
		t.Fatalf("Identity.UID = %d，想要 100001", out.Identity.UID)
	}
	if out.UID != 100001 {
		t.Fatalf("UID 应从身份补齐为 100001，得到 %d", out.UID)
	}
	if out.Identity.NetEaseSID != "sf-123456:RentalGame" {
		t.Fatalf("netease_sid = %q，想要 sf-123456:RentalGame", out.Identity.NetEaseSID)
	}
	if out.Timeout != multiBotDefaultTimeout {
		t.Fatalf("Timeout 默认应为 %v，得到 %v", multiBotDefaultTimeout, out.Timeout)
	}
	if !out.AutoHeartbeat {
		t.Fatal("AutoHeartbeat 应默认开启（不回心跳会被踢）")
	}

	// 模板里的参数必须原样保留
	key, err := auth.GenerateKey()
	if err != nil {
		t.Fatalf("生成测试私钥失败：%v", err)
	}
	// 多账号场景：模板自带另一条链（B 用自己的号），这条链必须优先于 addr.Chain
	otherChain := multiBotTestChain(t, "200002", "第二个号", "sf-123456")
	tpl := dial.Options{
		ChainData:    otherChain,
		ClientKey:    key,
		UID:          42,
		Timeout:      5 * time.Second,
		ChunkRadius:  8,
		PacketDelay:  150 * time.Millisecond,
		SkipMCPCheck: true,
	}
	out2, err := BuildDialOptions(addr, tpl)
	if err != nil {
		t.Fatalf("带模板拼装失败：%v", err)
	}
	if out2.ChainData != otherChain {
		t.Fatalf("模板给的链应优先，得到 %q", out2.ChainData)
	}
	if out2.Identity == nil || out2.Identity.DisplayName != "第二个号" {
		t.Fatalf("身份应来自模板链（第二个号），得到 %+v", out2.Identity)
	}
	if out2.ClientKey != key {
		t.Fatal("模板的 ClientKey 丢了")
	}
	if out2.UID != 42 {
		t.Fatalf("模板的 UID 应保留 42，得到 %d", out2.UID)
	}
	if out2.Timeout != 5*time.Second {
		t.Fatalf("模板的 Timeout 应保留，得到 %v", out2.Timeout)
	}
	if out2.ChunkRadius != 8 || out2.PacketDelay != 150*time.Millisecond || !out2.SkipMCPCheck {
		t.Fatalf("模板参数没原样带过去：%+v", out2)
	}
	if out2.Identity == nil {
		t.Fatal("模板没给身份时应从模板链解出来")
	}

	// 模板给了身份：不要覆盖
	id := &auth.IdentityData{UID: 7, DisplayName: "另一个号"}
	out3, err := BuildDialOptions(addr, dial.Options{Identity: id, ChainData: addr.Chain})
	if err != nil {
		t.Fatalf("带身份拼装失败：%v", err)
	}
	if out3.Identity != id {
		t.Fatal("模板里的 Identity 被覆盖了")
	}
	if out3.UID != 7 {
		t.Fatalf("UID 应取模板身份的 7，得到 %d", out3.UID)
	}

	// 显式关心跳
	out4, err := BuildDialOptions(addr, dial.Options{DisableAutoHeartbeat: true})
	if err != nil {
		t.Fatalf("拼装失败：%v", err)
	}
	if out4.AutoHeartbeat {
		t.Fatal("显式 DisableAutoHeartbeat 时不该自动打开心跳")
	}

	// 失败路径
	if _, err := BuildDialOptions(nil, dial.Options{}); err == nil {
		t.Fatal("nil 地址应报错")
	}
	if _, err := BuildDialOptions(&ServerAddress{Host: "1.2.3.4", Port: 0}, dial.Options{}); err == nil {
		t.Fatal("端口 0 应报错")
	}
	if _, err := BuildDialOptions(&ServerAddress{Host: "1.2.3.4", Port: 19132}, dial.Options{}); err == nil {
		t.Fatal("没有链应报错（B 角色必须带 A 的链）")
	}
	// 链存在但解不出身份 -> 报错而不是往下 dial
	bad := &ServerAddress{Host: "1.2.3.4", Port: 19132, Chain: "不是JSON"}
	if _, err := BuildDialOptions(bad, dial.Options{}); err == nil {
		t.Fatal("坏链应报错")
	}
}

func TestMultiBotJoinByAddressRejectsBadAddress(t *testing.T) {
	ctx := context.Background()

	// 地址无效时的报错必须发生在拨号之前（本测试不联网）
	if conn, err := JoinByAddress(ctx, nil, dial.Options{}); err == nil || conn != nil {
		t.Fatalf("nil 地址应直接报错，得到 conn=%v err=%v", conn, err)
	}
	if conn, err := JoinByAddress(ctx, &ServerAddress{Host: "", Port: 19132, Chain: "x"}, dial.Options{}); err == nil || conn != nil {
		t.Fatalf("空 host 应直接报错，得到 conn=%v err=%v", conn, err)
	}
	if conn, err := JoinByAddress(ctx, &ServerAddress{Host: "1.2.3.4", Port: 70000, Chain: "x"}, dial.Options{}); err == nil || conn != nil {
		t.Fatalf("越界端口应直接报错，得到 conn=%v err=%v", conn, err)
	}
	// 地址合法但没有链 -> 同样在 dial 之前失败
	if conn, err := JoinByAddress(ctx, &ServerAddress{Host: "1.2.3.4", Port: 19132}, dial.Options{}); err == nil || conn != nil {
		t.Fatalf("缺链应直接报错，得到 conn=%v err=%v", conn, err)
	}
}

// ---- 批量启动 ----

func TestMultiBotBotSpecs(t *testing.T) {
	addr := multiBotTestAddr(t)
	opt := dial.Options{Identity: &auth.IdentityData{UID: 1, DisplayName: "b"}}

	specs, err := BotSpecs(addr, 3, opt)
	if err != nil {
		t.Fatalf("BotSpecs 失败：%v", err)
	}
	if len(specs) != 3 {
		t.Fatalf("应生成 3 个 spec，得到 %d", len(specs))
	}
	for i, want := range []string{"b-1", "b-2", "b-3"} {
		if specs[i].Name != want {
			t.Fatalf("specs[%d].Name = %q，想要 %q", i, specs[i].Name, want)
		}
		if specs[i].Addr == nil {
			t.Fatalf("specs[%d] 没有地址", i)
		}
		if got := specs[i].Addr.HostPort(); got != "10.0.0.7:19132" {
			t.Fatalf("specs[%d] 地址 = %q", i, got)
		}
		// 每个 B 一份独立副本，互不干扰
		if specs[i].Addr == addr {
			t.Fatalf("specs[%d].Addr 与源地址共享了指针", i)
		}
		if specs[i].Opt.Identity != opt.Identity {
			t.Fatalf("specs[%d] 的模板没带上", i)
		}
	}
	// 改一个副本不影响其它
	specs[0].Addr.Port = 20000
	if specs[1].Addr.Port != 19132 {
		t.Fatal("机器人的地址副本互相串了")
	}

	if _, err := BotSpecs(addr, 0, opt); err == nil {
		t.Fatal("n=0 应报错")
	}
	if _, err := BotSpecs(nil, 1, opt); err == nil {
		t.Fatal("nil 地址应报错")
	}
	if _, err := BotSpecs(&ServerAddress{Host: "1.2.3.4", Port: 0}, 1, opt); err == nil {
		t.Fatal("非法地址应报错")
	}
}

func TestMultiBotStartBotsRejectsZero(t *testing.T) {
	addr := multiBotTestAddr(t)
	conns, err := StartBots(context.Background(), addr, 0, dial.Options{})
	if err == nil || conns != nil {
		t.Fatalf("n=0 应直接报错，得到 conns=%v err=%v", conns, err)
	}
	if !strings.Contains(err.Error(), "数量") {
		t.Fatalf("错误信息应说明数量问题，得到 %v", err)
	}
}

func TestMultiBotStartBotSetAggregatesErrors(t *testing.T) {
	// 用无效地址让每个 B 在拨号前就失败：既验证并发路径，也不联网
	badAddr := &ServerAddress{Host: "1.2.3.4", Port: 0}
	specs := []BotSpec{
		{Name: "b-1", Addr: badAddr},
		{Name: "b-2", Addr: nil},
		{Name: "b-3", Addr: badAddr},
	}
	conns, err := StartBotSet(context.Background(), specs)
	if err == nil {
		t.Fatal("全部失败时应返回错误")
	}
	if len(conns) != 0 {
		t.Fatalf("不该有成功连接，得到 %d 个", len(conns))
	}
	for _, name := range []string{"b-1", "b-2", "b-3"} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("聚合错误里缺少 %s：%v", name, err)
		}
	}

	// 串行版本行为一致
	conns, err = StartBotSetSerial(context.Background(), specs)
	if err == nil || len(conns) != 0 {
		t.Fatalf("串行启动也应报错，得到 conns=%d err=%v", len(conns), err)
	}

	if _, err := StartBotSet(context.Background(), nil); err == nil {
		t.Fatal("空 specs 应报错")
	}
	if _, err := StartBotSetSerial(context.Background(), nil); err == nil {
		t.Fatal("空 specs 应报错（串行）")
	}
}

func TestMultiBotCollectKeepsOrder(t *testing.T) {
	// 结果顺序必须与 specs 顺序一致，与完成先后无关
	c1, c2, c3 := &dial.Conn{}, &dial.Conn{}, &dial.Conn{}
	specs := []BotSpec{{Name: "b-1"}, {Name: "b-2"}, {Name: "b-3"}}
	results := []botResult{
		{conn: c1},
		{err: context.DeadlineExceeded},
		{conn: c3},
	}
	conns, err := collectBotResults(specs, results)
	if err == nil {
		t.Fatal("有失败项时应返回错误")
	}
	if !strings.Contains(err.Error(), "b-2") {
		t.Fatalf("错误里应标明失败的是 b-2：%v", err)
	}
	if len(conns) != 2 || conns[0] != c1 || conns[1] != c3 {
		t.Fatalf("成功连接顺序不对：%v", conns)
	}

	// 无失败：全部返回且不报错
	conns, err = collectBotResults(specs, []botResult{{conn: c1}, {conn: c2}, {conn: c3}})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(conns) != 3 || conns[0] != c1 || conns[1] != c2 || conns[2] != c3 {
		t.Fatalf("顺序不对：%v", conns)
	}

	// 没给名字时用 bot-N 兜底
	if label := botLabel([]BotSpec{{}}, 0); label != "bot-1" {
		t.Fatalf("无名机器人兜底命名 = %q", label)
	}
}
