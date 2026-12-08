package naccount

// 本地凭据加密的 AES 兜底实现（所有平台通用）。
//
// Windows 上优先用 DPAPI；DPAPI 不可用时退回 AES-256-GCM。
// 密文首字节标记用哪种方式：'D' = DPAPI，'A' = AES。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
)

// blobDPAPI / blobAES 密文首字节标记
const (
	blobDPAPI byte = 'D'
	blobAES   byte = 'A'
)

// aesKeyPath 返回本地密钥文件路径
func aesKeyPath() string { return filepath.Join(ConfigDir(), "cred.key") }

// loadOrCreateAESKey 读取或生成 32 字节密钥
func loadOrCreateAESKey() ([]byte, error) {
	if raw, err := os.ReadFile(aesKeyPath()); err == nil && len(raw) == 32 {
		return raw, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(aesKeyPath(), key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

// aesProtect 用 AES-256-GCM 加密
func aesProtect(plain []byte) ([]byte, error) {
	key, err := loadOrCreateAESKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := gcm.Seal(nil, nonce, plain, nil)
	return append([]byte{blobAES}, append(nonce, out...)...), nil
}

// aesUnprotect 解密 aesProtect 的产物
func aesUnprotect(blob []byte) ([]byte, error) {
	if len(blob) < 1 {
		return nil, fmt.Errorf("密文为空")
	}
	body := blob[1:]
	key, err := loadOrCreateAESKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(body) < gcm.NonceSize() {
		return nil, fmt.Errorf("密文太短")
	}
	nonce, ct := body[:gcm.NonceSize()], body[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, nil)
}
