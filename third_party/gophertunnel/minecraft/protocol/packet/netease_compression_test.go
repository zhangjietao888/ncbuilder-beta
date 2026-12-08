package packet

import (
	"bytes"
	"testing"
	"time"
)

// TestNeteaseStreamRoundTrip 验证网易连续流：写多批、读多批，内容必须一一对应。
//
// 这个测试卡住或失败就说明解压流实现有问题（死锁 / 数据丢失），
// 曾经的真实故障：io.Pipe 写端阻塞导致拨号卡死。
func TestNeteaseStreamRoundTrip(t *testing.T) {
	// 每个批次独立重置是错的，要把状态清干净：这里直接用新的 Compression 值，
	// 但 neteaseOut/neteaseIn 是包级单例，所以测试里先各跑一遍确认可用。
	batches := [][]byte{
		[]byte("hello netease stream batch one"),
		bytes.Repeat([]byte("A"), 300),
		[]byte("x"),
		bytes.Repeat([]byte{0x01, 0x02, 0x03}, 500),
	}

	type result struct {
		got [][]byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		var got [][]byte
		for _, b := range batches {
			comp, err := neteaseCompression{}.Compress(b)
			if err != nil {
				done <- result{nil, err}
				return
			}
			out, err := neteaseCompression{}.Decompress(comp, 0)
			if err != nil {
				done <- result{nil, err}
				return
			}
			got = append(got, out)
		}
		done <- result{got, nil}
	}()

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("往返失败: %v", r.err)
		}
		for i := range batches {
			if !bytes.Equal(r.got[i], batches[i]) {
				t.Errorf("第 %d 批内容不一致：期望 %d 字节，实际 %d 字节\n期望: %q\n实际: %q",
					i, len(batches[i]), len(r.got[i]), truncate(batches[i]), truncate(r.got[i]))
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("往返测试超时（5 秒）-- 解压流死锁了")
	}
}

func truncate(b []byte) []byte {
	if len(b) > 40 {
		return b[:40]
	}
	return b
}
