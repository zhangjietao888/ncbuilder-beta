package naccount

// 反作弊接口探测：/interconn/web/anticheat/get-client-file-md5
//
// 为什么加这个：对比真实客户端的 HAR 抓包发现，它在进服前会先调这个接口
// （g79mclobt 网关，content-type: application/octet-stream，请求体 65 字节），
// 而我们从来没有调过。如果服务端靠它建立"客户端指纹"，那缺了这一步就可能
// 被当成非常规客户端。
//
// 本函数只负责「走流程」：按同样的形状发一次请求，打印服务端回应。
// 请求体内容还不知道怎么生成（真实的是 13 字节明文前缀 + 52 字节密文），
// 先用占位数据看服务端是否校验内容。

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
)

// baseMCLob g79 游戏网关（与 baseGateway 不是同一个子域）
const baseMCLob = "https://g79mclobt.minecraft.cn"

// AnticheatProbe 发一次反作弊探测请求。
// body 为 nil 时用占位数据（13 字节前缀 + 52 字节随机）。
func AnticheatProbe(uid, token string, body []byte) (int, string, error) {
	first := md5Hex(token)
	path := "/interconn/web/anticheat/get-client-file-md5"

	if body == nil {
		body = make([]byte, 65)
		// 真实抓包的前 13 字节是 "gSemTVlXbPMkN"（可能是会话盐，先照抄）
		copy(body, []byte("gSemTVlXbPMkN"))
		if _, err := rand.Read(body[13:]); err != nil {
			return 0, "", err
		}
	}
	if len(body) != 65 {
		body = body[:min(65, len(body))]
	}

	hdr := tok17(first, path, string(body))
	req, err := http.NewRequest(http.MethodPost, baseMCLob+path, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("user-id", uid)
	req.Header.Set("user-token", hdr)
	req.Header.Set("content-type", "application/octet-stream")
	req.Header.Set("user-agent", userAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, hex.EncodeToString(raw), nil
}

// AnticheatBodyPreview 给日志用：把请求体打成可读形式
func AnticheatBodyPreview(body []byte) string {
	if len(body) < 20 {
		return fmt.Sprintf("% x", body)
	}
	return fmt.Sprintf("前13字节=%q 其余=%d字节", body[:13], len(body)-13)
}
