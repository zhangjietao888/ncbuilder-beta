//go:build windows

package naccount

// Windows 本地凭据加密：优先 DPAPI（CryptProtectData，在 crypt32.dll），
// 失败就退回 AES-256-GCM。
//
// DPAPI 的好处：密钥由系统按「当前 Windows 用户」派生，别的用户或拷到别的机器都解不开。

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procLocalFree          = kernel32.NewProc("LocalFree")
)

// dataBlob 对应 Win32 的 DATA_BLOB
type dataBlob struct {
	size uint32
	data *byte
}

// newBlob 把字节切片包成 DATA_BLOB
func newBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{size: uint32(len(b)), data: &b[0]}
}

// bytes 取出 DATA_BLOB 里的内容
func (b dataBlob) bytes() []byte {
	if b.data == nil || b.size == 0 {
		return nil
	}
	out := make([]byte, b.size)
	copy(out, unsafe.Slice(b.data, b.size))
	return out
}

// dpapiProtect DPAPI 加密
func dpapiProtect(plain []byte) ([]byte, error) {
	if err := procCryptProtectData.Find(); err != nil {
		return nil, fmt.Errorf("crypt32 不可用: %w", err)
	}
	in := newBlob(plain)
	var out dataBlob
	// CRYPTPROTECT_UI_FORBIDDEN = 1，避免弹窗
	r, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		1,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("DPAPI 加密失败: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	return append([]byte{blobDPAPI}, out.bytes()...), nil
}

// dpapiUnprotect DPAPI 解密
func dpapiUnprotect(blob []byte) ([]byte, error) {
	if len(blob) < 1 {
		return nil, fmt.Errorf("密文为空")
	}
	if err := procCryptUnprotectData.Find(); err != nil {
		return nil, fmt.Errorf("crypt32 不可用: %w", err)
	}
	body := blob[1:]
	in := newBlob(body)
	var out dataBlob
	r, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		1,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("DPAPI 解密失败: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	return out.bytes(), nil
}

// protectLocal 加密：DPAPI 优先，失败退回 AES
func protectLocal(plain []byte) ([]byte, error) {
	if blob, err := dpapiProtect(plain); err == nil {
		return blob, nil
	}
	return aesProtect(plain)
}

// unprotectLocal 解密：按首字节判断用了哪种方式
func unprotectLocal(blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, fmt.Errorf("密文为空")
	}
	switch blob[0] {
	case blobDPAPI:
		return dpapiUnprotect(blob)
	case blobAES:
		return aesUnprotect(blob)
	}
	// 老格式（没有标记）：先试 DPAPI 再试 AES
	if out, err := dpapiUnprotect(append([]byte{blobDPAPI}, blob...)); err == nil {
		return out, nil
	}
	return aesUnprotect(append([]byte{blobAES}, blob...))
}
