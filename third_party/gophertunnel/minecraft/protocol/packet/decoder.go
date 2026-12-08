package packet

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"io"
)

// Decoder handles the decoding of Minecraft packets sent through an io.Reader. These packets in turn contain
// multiple compressed packets.
type Decoder struct {
	// r holds the io.Reader that packets are read from if the reader does not implement packetReader. When
	// this is the case, the buf field has a non-zero length.
	r   io.Reader
	buf []byte

	// pr holds a packetReader (and io.Reader) that packets are read from if the io.Reader passed to
	// NewDecoder implements the packetReader interface.
	pr packetReader

	decompress         bool
	compression        Compression
	maxDecompressedLen int
	encrypt            *encrypt

	checkPacketLimit bool
}

// packetReader is used to read packets immediately instead of copying them in a buffer first. This is a
// specific case made to reduce RAM usage.
type packetReader interface {
	ReadPacket() ([]byte, error)
}

// NewDecoder returns a new decoder decoding data from the io.Reader passed. One read call from the reader is
// assumed to consume an entire packet.
func NewDecoder(reader io.Reader) *Decoder {
	if pr, ok := reader.(packetReader); ok {
		return &Decoder{checkPacketLimit: true, pr: pr}
	}
	return &Decoder{
		r:                reader,
		buf:              make([]byte, 1024*1024*3),
		checkPacketLimit: true,
	}
}

// EnableEncryption enables encryption for the Decoder using the secret key bytes passed. Each packet received
// will be decrypted.
func (decoder *Decoder) EnableEncryption(keyBytes [32]byte) {
	block, _ := aes.NewCipher(keyBytes[:])
	first12 := append([]byte(nil), keyBytes[:12]...)
	stream := cipher.NewCTR(block, append(first12, 0, 0, 0, 2))
	decoder.encrypt = newEncrypt(keyBytes[:], stream)
}

// EnableCompression enables compression for the Decoder.
//
// v1.53 的签名带参：压缩算法与解压上限（0 表示不限）。
func (decoder *Decoder) EnableCompression(compression Compression, maxDecompressedLen int) {
	decoder.decompress = true
	decoder.compression = compression
	decoder.maxDecompressedLen = maxDecompressedLen
}

// DisableBatchPacketLimit disables the check that limits the number of packets allowed in a single packet
// batch. This should typically be called for Decoders decoding from a server connection.
func (decoder *Decoder) DisableBatchPacketLimit() {
	decoder.checkPacketLimit = false
}

const (
	// header is the header of compressed 'batches' from Minecraft.
	header = 0xfe
	// maximumInBatch is the maximum amount of packets that may be found in a batch.
	maximumInBatch = 812
)

// badBatchSeq 用来给 dump 出来的坏批次编号
var badBatchSeq atomic.Int64

// ForceContinuous 已不需要（连续流现在是首选）。
// 保留 ForceIndependent 作为对照：跳过连续流，只试兜底分支。
var ForceContinuous = os.Getenv("NC_FORCE_CONTINUOUS") != ""

// ForceIndependent 跳过连续流（对照实验用，设 NC_FORCE_INDEPENDENT=1）
var ForceIndependent = os.Getenv("NC_FORCE_INDEPENDENT") != ""

// DecodeDebug 打印每个批次走的是哪条解压分支（设 NC_DEBUG_DECODE=1 打开）。
//
// 用途：确认「连续 deflate 流」有没有被前面的明文分支抢走批次而错位。
var DecodeDebug = os.Getenv("NC_DEBUG_DECODE") != ""

// DumpBadBatch 是否把解码失败的原始批次写到临时目录（排查用，设 NC_DUMP_BATCH=1 打开）
var DumpBadBatch = os.Getenv("NC_DUMP_BATCH") != ""

// dumpBadBatch 把无法解析的批次原样落盘，方便事后分析
func dumpBadBatch(stage string, raw []byte) string {
	if !DumpBadBatch || len(raw) == 0 {
		return ""
	}
	n := badBatchSeq.Add(1)
	name := filepath.Join(os.TempDir(), fmt.Sprintf("nc-badbatch-%03d-%s.bin", n, stage))
	if err := os.WriteFile(name, raw, 0o644); err != nil {
		return ""
	}
	return name
}

// parseBatch 按 Bedrock 批次格式拆包：每包前面一个 varuint 长度。
//
// 拆不动就返回错误 -- 这是判断「压缩解对了没有」的依据：
// 解压出来的字节流如果真是批次，长度前缀一定能走通。
func parseBatch(data []byte) ([][]byte, error) {
	b := bytes.NewBuffer(data)
	var out [][]byte
	for b.Len() != 0 {
		var length uint32
		if err := protocol.Varuint32(b, &length); err != nil {
			return nil, fmt.Errorf("read packet length: %w (已拆 %d 包，剩余 %d 字节)", err, len(out), b.Len())
		}
		if int(length) > b.Len() {
			return nil, fmt.Errorf("packet length %d 超过剩余 %d 字节（已拆 %d 包）", length, b.Len(), len(out))
		}
		out = append(out, b.Next(int(length)))
	}
	return out, nil
}

// parseBatchStrict 在 parseBatch 之上再加一层校验：每个包的首字节必须是合法包 ID。
//
// 为什么需要：明文批次和压缩流没法从长度上区分，压缩数据被当成明文硬拆时
// 有可能「恰好」拆得开，解出的是垃圾包 -- 这些垃圾会把登录状态机搅乱
// （表现为拨号一直等不到 GameData）。
func parseBatchStrict(data []byte) ([][]byte, error) {
	pks, err := parseBatch(data)
	if err != nil {
		return nil, err
	}
	if len(pks) == 0 {
		return nil, fmt.Errorf("空批次")
	}
	for i, pk := range pks {
		if len(pk) == 0 {
			return nil, fmt.Errorf("第 %d 个包为空", i)
		}
		if pk[0] == 0 || pk[0] > 0xd6 {
			return nil, fmt.Errorf("第 %d 个包首字节 0x%02x 不是合法包 ID", i, pk[0])
		}
	}
	return pks, nil
}

// Decode 读一个批次并拆成若干包。
func (decoder *Decoder) Decode() (packets [][]byte, err error) {
	var data []byte
	if decoder.pr == nil {
		var n int
		n, err = decoder.r.Read(decoder.buf)
		data = decoder.buf[:n]
	} else {
		data, err = decoder.pr.ReadPacket()
	}
	if err != nil {
		return nil, fmt.Errorf("read batch: %w", err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	if data[0] != header {
		return nil, fmt.Errorf("decode batch: invalid header %x, expected %x", data[0], header)
	}
	data = data[1:]
	if decoder.encrypt != nil {
		decoder.encrypt.decrypt(data)
		if err := decoder.encrypt.verify(data); err != nil {
			// The packet did not have a correct checksum.
			return nil, fmt.Errorf("verify batch: %w", err)
		}
		data = data[:len(data)-8]
	}

	if decoder.decompress {
		raw := append([]byte(nil), data...)
		packets, err = decoder.decompressBatch(data)
		if err != nil {
			// 解不开不能直接杀掉连接：落盘现场，然后跳过这一批继续。
			// 之前这里直接返回错误，表现为拨号中途 "varuint32 did not terminate" 然后断开。
			name := dumpBadBatch("raw", raw)
			if name != "" {
				fmt.Fprintf(os.Stderr, "[decoder] 批次解析失败，已保存 %s（%d 字节）: %v\n", name, len(raw), err)
			}
			return nil, nil
		}
	} else {
		packets, err = parseBatch(data)
		if err != nil {
			return nil, fmt.Errorf("decode batch: %w", err)
		}
	}
	if len(packets) > maximumInBatch && decoder.checkPacketLimit {
		return nil, fmt.Errorf("decode batch: number of packets %v exceeds max=%v", len(packets), maximumInBatch)
	}
	return packets, nil
}

// decompressBatch 依次尝试几种布局，以「能不能按批次拆开」作为判定标准。
//
// 关键教训：**不要优先走有状态的连续 deflate 流**。它会记住上一批的状态，
// 一旦某个批次被别的分支抢走（比如误判成明文），流就错位，后面全部解码失败
// （实测坏批次从 47 个暴涨到 418 个，一个包都收不到）。
//
// 所以顺序是「先无状态，后状态」：
//
//	A. 官方格式：0xfe + 1字节算法id + 压缩（无状态）
//	B. 每批独立的 raw deflate（无状态）--大批次的真实形态
//	C. 明文批次（无状态）--小批次常见
//	D. 有状态的连续 deflate 流（最后兜底，会改状态）
func (decoder *Decoder) decompressBatch(data []byte) ([][]byte, error) {
	var errs []string

	// 首选：连续 deflate 流。
	//
	// 实测（NC_FORCE_CONTINUOUS=1 对照）确认：网易**整条连接就是一个 deflate 流**，
	// 每个批次只是流的一段，必须按顺序喂。之前让「独立 deflate / 明文」先试，
	// 前几批碰巧能解，但把流打断了，随后的小批次（14 字节那个）就再也解不开 --
	// 表现就是 ResourcePackStack 收不到、握手卡死。
	if !ForceIndependent {
		if decoder.compression != nil {
			out, err := decoder.compression.Decompress(data, decoder.maxDecompressedLen)
			if err == nil {
				if pks, perr := parseBatch(out); perr == nil {
					if DecodeDebug {
						fmt.Fprintf(os.Stderr, "[decoder] 批次 %d 字节 -> 连续流 出 %d 包\n", len(data), len(pks))
					}
					return pks, nil
				} else {
					errs = append(errs, "连续流拆包失败: "+perr.Error())
				}
			} else {
				errs = append(errs, "连续流解压失败: "+err.Error())
			}
		} else {
			errs = append(errs, "continuous: compression 未设置")
		}
	}

	// 以下都是兜底：给非网易服务端（比如本地测试服务器）用
	if len(data) > 1 {
		if comp, ok := CompressionByID(uint16(data[0])); ok {
			if out, err := comp.Decompress(data[1:], decoder.maxDecompressedLen); err == nil {
				if pks, perr := parseBatch(out); perr == nil {
					if DecodeDebug {
						fmt.Fprintf(os.Stderr, "[decoder] 批次 %d 字节 -> 官方格式 出 %d 包\n", len(data), len(pks))
					}
					return pks, nil
				} else {
					errs = append(errs, "官方格式拆包失败: "+perr.Error())
				}
			} else {
				errs = append(errs, "官方格式解压失败: "+err.Error())
			}
		}
	}
	if pks, err := parseBatchStrict(data); err == nil {
		if DecodeDebug {
			fmt.Fprintf(os.Stderr, "[decoder] 批次 %d 字节 -> 明文批次 出 %d 包\n", len(data), len(pks))
		}
		return pks, nil
	} else {
		errs = append(errs, "明文批次: "+err.Error())
	}
	if pks, err := parseBatch(flateDecompress(data)); err == nil {
		if DecodeDebug {
			fmt.Fprintf(os.Stderr, "[decoder] 批次 %d 字节 -> 独立deflate 出 %d 包\n", len(data), len(pks))
		}
		return pks, nil
	} else {
		errs = append(errs, "独立deflate: "+err.Error())
	}
	return nil, fmt.Errorf("%v", errs)
}

// flateDecompress 用独立的 flate reader 解一段 raw deflate。
//
// 允许「数据比流长」（有些批次后面粘着别的字节），也允许提前结束--
// 只要能解出一部分就返回，交给 parseBatch 判定合不合法。
func flateDecompress(data []byte) []byte {
	if len(data) == 0 {
		return nil
	}
	r := flate.NewReader(bytes.NewReader(data))
	defer r.Close()
	out, _ := io.ReadAll(r)
	return out
}
