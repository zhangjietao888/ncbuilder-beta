package auth

import "os"

// writeFile 测试用：写一个小文件
func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}
