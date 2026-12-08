//go:build !windows

package naccount

// 非 Windows 平台的本地凭据加密：AES-256-GCM（密钥文件 0600）。
//
// 目的：不让凭据以明文躺在磁盘上。密钥与密文同目录，
// 强度不如 Windows 的 DPAPI，但对「随手翻文件」已经足够。

// protectLocal 加密
func protectLocal(plain []byte) ([]byte, error) { return aesProtect(plain) }

// unprotectLocal 解密
func unprotectLocal(blob []byte) ([]byte, error) { return aesUnprotect(blob) }
