// signcheck -- 重连后读回告示牌内容，验证文字是否真的写进服务器
//
// 原理：进服时服务端会把已加载区块连同方块实体（BlockActorData 包）发下来，
// 里面就带告示牌的 FrontText/BackText。抓这些包就知道文字写没写上。
//
// 用法：
//   signcheck --addr <地址> --key-file ... --chain-file ... --name ... --sid ... [--seconds 15]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"nc/internal/auth"
	"nc/internal/dial"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func main() {
	fs := flag.NewFlagSet("signcheck", flag.ExitOnError)
	addr := fs.String("addr", "", "服务器地址")
	keyFile := fs.String("key-file", "client_key.pem", "私钥")
	chainFile := fs.String("chain-file", "chain.json", "登录链")
	name := fs.String("name", "", "显示名")
	seconds := fs.Int("seconds", 15, "抓包秒数")
	expect := fs.String("expect", "", "期望在区块载荷里出现的文字（逗号分隔）")
	tx := fs.Int("x", 0, "先传送到的 X")
	ty := fs.Int("y", 0, "先传送到的 Y")
	tz := fs.Int("z", 0, "先传送到的 Z")
	timeout := fs.Duration("timeout", 60*time.Second, "登录超时")
	fs.Parse(os.Args[1:])

	key, err := auth.LoadKey(*keyFile)
	if err != nil {
		fmt.Println("读私钥失败:", err)
		return
	}
	raw, err := os.ReadFile(*chainFile)
	if err != nil {
		fmt.Println("读链失败:", err)
		return
	}
	chainJSON := strings.TrimSpace(string(raw))
	var ch struct {
		Chain []string `json:"chain"`
	}
	if err := json.Unmarshal(raw, &ch); err != nil || len(ch.Chain) == 0 {
		fmt.Println("链格式不对:", err)
		return
	}
	idData, err := auth.ParseIdentity(ch.Chain[len(ch.Chain)-1])
	if err != nil {
		fmt.Println("解析身份失败:", err)
		return
	}
	if *name != "" {
		idData.DisplayName = *name
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	logf := func(f string, a ...any) {}
	conn, err := dial.Dial(ctx, dial.Options{
		Address: *addr, Identity: idData, ClientKey: key, ChainData: chainJSON,
		Timeout: *timeout, AutoHeartbeat: true, UID: idData.UID,
		ForceSpawnInit: true, SkipMCPCheck: true,
		PlayDelay: 0, PacketDelay: 200 * time.Millisecond, Logf: logf,
	})
	if err != nil {
		fmt.Println("连接失败:", err)
		return
	}
	defer conn.Close()

	// 必须先到目标区域，区块加载后服务端才会下发方块实体
	if err := conn.SendCommand(fmt.Sprintf("tp %d %d %d", *tx, *ty, *tz)); err != nil {
		fmt.Println("传送失败:", err)
	} else {
		fmt.Printf("已传送到 (%d,%d,%d)，等区块加载...\n", *tx, *ty, *tz)
	}
	time.Sleep(2 * time.Second)

	fmt.Printf("已进服，抓 %d 秒方块实体数据...\n", *seconds)
	signs := 0
	chunks := 0
	var payload []byte
	deadline := time.Now().Add(time.Duration(*seconds) * time.Second)
	for time.Now().Before(deadline) {
		pk, err := conn.ReadPacket()
		if err != nil {
			fmt.Println("读包结束:", err)
			break
		}
		if lc, ok := pk.(*packet.LevelChunk); ok {
			payload = append(payload, lc.RawPayload...)
			chunks++
			continue
		}
		bad, ok := pk.(*packet.BlockActorData)
		if !ok {
			continue
		}
		m := bad.NBTData
		kind, _ := m["id"].(string)
		text := signText(m)
		if text == "" && kind != "Sign" {
			continue
		}
		signs++
		if signs <= 12 {
			disp := strings.ReplaceAll(text, "\n", " | ")
			if len(disp) > 70 {
				disp = disp[:70] + "..."
			}
			fmt.Printf("  (%d,%d,%d) %-8s %s\n", bad.Position.X(), bad.Position.Y(), bad.Position.Z(), kind, disp)
		}
	}
	fmt.Printf("\n共收到 %d 个区块、%d 个 BlockActorData\n", chunks, signs)

	// 区块载荷尾部就是方块实体（含告示牌文字），直接在里面找期望字符串
	if *expect != "" {
		fmt.Printf("区块载荷合计 %d 字节\n", len(payload))
		for _, want := range strings.Split(*expect, ",") {
			want = strings.TrimSpace(want)
			if want == "" {
				continue
			}
			if strings.Contains(string(payload), want) {
				fmt.Printf("  载荷里找到 %q\n", want)
			} else {
				fmt.Printf("  载荷里没有 %q\n", want)
			}
		}
	}
}

// signText 取告示牌文字（新格式 FrontText，旧格式 Text）
func signText(m map[string]any) string {
	if f, ok := m["FrontText"].(map[string]any); ok {
		if t, ok := f["Text"].(string); ok && t != "" {
			return t
		}
	}
	if t, ok := m["Text"].(string); ok {
		return t
	}
	return ""
}
