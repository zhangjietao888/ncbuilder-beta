package main

// 开发者异常日志。只有 nc -dev / -log-dir / -log-file 才启用，
// 不影响普通用户界面；日志只记录异常与任务生命周期，不记录密码或 token。
import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	devLogMu   sync.Mutex
	devLogPath string
	devLogFile *os.File
)

func initDevLog(dev bool, dir, file string) error {
	if !dev && strings.TrimSpace(dir) == "" && strings.TrimSpace(file) == "" {
		return nil
	}
	path := strings.TrimSpace(file)
	if path == "" {
		if strings.TrimSpace(dir) == "" {
			base, err := os.UserConfigDir()
			if err != nil || base == "" {
				base = "."
			}
			dir = filepath.Join(base, "nc", "logs")
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		path = filepath.Join(dir, fmt.Sprintf("nc-dev-%s-%d.log", time.Now().Format("20060102-150405"), os.Getpid()))
	} else {
		path = filepath.Clean(path)
		if d := filepath.Dir(path); d != "." {
			if err := os.MkdirAll(d, 0755); err != nil {
				return err
			}
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	devLogMu.Lock()
	devLogFile = f
	devLogPath = path
	devLogMu.Unlock()
	fmt.Printf("  [dev] 开发者异常日志：%s\n", path)
	return nil
}

// devLogf 写一行 UTF-8 日志；未启用时为零开销返回。单行写入加锁并 Sync，
// 即使随后被服务端踢下线或进程崩溃，已发生异常也尽量已落盘。
func devLogf(category, format string, args ...any) {
	devLogMu.Lock()
	f := devLogFile
	devLogMu.Unlock()
	if f == nil {
		return
	}
	msg := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ⏎ ")
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format("2006-01-02T15:04:05.000Z07:00"), category, msg)
	devLogMu.Lock()
	if devLogFile != nil {
		_, _ = devLogFile.WriteString(line)
		_ = devLogFile.Sync()
	}
	devLogMu.Unlock()
}

func devLogClose() {
	devLogMu.Lock()
	defer devLogMu.Unlock()
	if devLogFile != nil {
		_, _ = devLogFile.WriteString(time.Now().Format("2006-01-02T15:04:05.000Z07:00") + " [STOP] logger closed\n")
		_ = devLogFile.Sync()
		_ = devLogFile.Close()
		devLogFile = nil
		devLogPath = ""
	}
}

func devLogFileForTest() string {
	devLogMu.Lock()
	defer devLogMu.Unlock()
	return devLogPath
}
