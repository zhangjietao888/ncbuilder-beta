package packet

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"sync"
	"time"
)

// 网易中国版的压缩：整条连接是一个**连续的 deflate 流**，而不是每批独立压缩。
//
// 发送方向要保持一个长期存活的 flate.Writer：写一批、sync-flush 一批，不 Close
// （Close 会写终止块，服务端后续批次就解不动了）。
//
// 接收方向同样要保持一个长期存活的 flate.Reader。这里踩过两个坑：
//
//	坑 1（内存泄漏）：把收到的所有字节 append 到一个 buf，每批从头重新 NewReader 解一遍。
//	     buf 只增不减，且每次都重解全部历史 -> 内存持续上涨 + O(n²) 变慢。
//	坑 2（死锁）：改用 io.Pipe 喂数据。io.Pipe 的 Write 会阻塞到读端消费完，
//	     而 flate reader 并不保证吃掉全部输入 -> 写端永久阻塞，拨号卡死。
//
// 现在的做法：用条件变量维护一个可增长的数据源，flate reader 常驻一个 goroutine，
// 解出来的数据攒在 out，取走的部分定期裁掉。

// EncodeCompression 返回 0xff：标记「批次里不写算法 id」。
func (neteaseCompression) EncodeCompression() uint16 { return 0xff }

// neteaseOut 维护发送方向那条连续 deflate 流。
var neteaseOut = struct {
	mu  sync.Mutex
	buf *bytes.Buffer
	w   *flate.Writer
}{}

func (neteaseCompression) Compress(decompressed []byte) ([]byte, error) {
	neteaseOut.mu.Lock()
	defer neteaseOut.mu.Unlock()

	if neteaseOut.w == nil {
		neteaseOut.buf = &bytes.Buffer{}
		w, err := flate.NewWriter(neteaseOut.buf, 6)
		if err != nil {
			return nil, fmt.Errorf("new flate writer: %w", err)
		}
		neteaseOut.w = w
	}
	// 每批前清空输出缓冲，但**复用同一个 writer**，保证流是连续的
	neteaseOut.buf.Reset()
	if _, err := neteaseOut.w.Write(decompressed); err != nil {
		return nil, fmt.Errorf("compress netease: %w", err)
	}
	// 只 Flush（sync-flush），不 Close
	if err := neteaseOut.w.Flush(); err != nil {
		return nil, fmt.Errorf("flush netease: %w", err)
	}
	out := make([]byte, neteaseOut.buf.Len())
	copy(out, neteaseOut.buf.Bytes())
	return out, nil
}

// neSource 是喂给常驻 flate.Reader 的可增长数据源。
//
// 没有数据时阻塞在读端（条件变量），而不是返回 EOF -- 因为这是个连续流，
// 下一批数据随时会到。
type neSource struct {
	mu     sync.Mutex
	cv     *sync.Cond
	data   []byte
	off    int
	closed bool
}

func newNESource() *neSource {
	s := &neSource{}
	s.cv = sync.NewCond(&s.mu)
	return s
}

func (s *neSource) push(b []byte) {
	s.mu.Lock()
	s.data = append(s.data, b...)
	// 已消费的前缀攒够 1MB 就裁掉，避免无限增长
	if s.off > 1<<20 {
		s.data = append([]byte(nil), s.data[s.off:]...)
		s.off = 0
	}
	s.mu.Unlock()
	s.cv.Broadcast()
}

func (s *neSource) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.off >= len(s.data) && !s.closed {
		s.cv.Wait()
	}
	if s.off >= len(s.data) {
		return 0, io.EOF
	}
	n := copy(p, s.data[s.off:])
	s.off += n
	return n, nil
}

// neInStream 接收方向的常驻解压流
type neInStream struct {
	once   sync.Once
	src    *neSource
	mu     sync.Mutex
	cv     *sync.Cond
	out    []byte // 累积解压结果（已取走的前缀会被裁掉）
	read   int    // out 里已返回给调用方的偏移
	err    error
}

var neteaseIn = &neInStream{}

func (s *neInStream) start() {
	s.once.Do(func() {
		s.src = newNESource()
		s.cv = sync.NewCond(&s.mu)
		go func() {
			r := flate.NewReader(s.src)
			defer r.Close()
			buf := make([]byte, 64<<10)
			for {
				n, err := r.Read(buf)
				if n > 0 {
					s.mu.Lock()
					s.out = append(s.out, buf[:n]...)
					s.mu.Unlock()
					s.cv.Broadcast()
				}
				if err != nil {
					if err != io.EOF && err != io.ErrUnexpectedEOF {
						s.mu.Lock()
						s.err = err
						s.mu.Unlock()
					}
					return
				}
			}
		}()
	})
}

// Decompress 把一段新的压缩字节喂进流，取回这次新解出来的数据。
//
// 没有新数据时返回空切片（正常现象：deflate 可能要多几个批次才吐数据），
// 不返回错误，避免上层误判成「不是 deflate」。
func (neteaseCompression) Decompress(compressed []byte, limit int) ([]byte, error) {
	s := neteaseIn
	s.start()

	s.mu.Lock()
	before := len(s.out)
	errBefore := s.err
	s.mu.Unlock()
	if errBefore != nil {
		return compressed, nil
	}

	s.src.push(compressed)

	// 等解压 goroutine 把这一批吐完。
	//
	// 不能「一有新数据就返回」--那可能只拿到半个批次，上层拆包会截断，
	// 表现就是握手卡死。判据改成：输出**停止增长**（静默 30ms）才算这一批结束，
	// 总上限 600ms 兜底。
	hardDeadline := time.Now().Add(600 * time.Millisecond)
	quietSince := time.Now()
	last := before
	s.mu.Lock()
	for s.err == nil {
		cur := len(s.out)
		if cur != last {
			last = cur
			quietSince = time.Now()
		} else if cur > before && time.Since(quietSince) > 30*time.Millisecond {
			break
		}
		if time.Now().After(hardDeadline) {
			break
		}
		s.mu.Unlock()
		time.Sleep(time.Millisecond)
		s.mu.Lock()
	}
	if s.read > len(s.out) {
		s.read = len(s.out)
	}
	newPart := s.out[s.read:]
	s.read = len(s.out)
	// 已返回过的前缀攒够就裁掉
	if s.read > 1<<20 {
		s.out = append([]byte(nil), s.out[s.read:]...)
		s.read = 0
	}
	s.mu.Unlock()

	out := make([]byte, len(newPart))
	copy(out, newPart)
	return out, nil
}
