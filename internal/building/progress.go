package building

// 建筑文件解析/读取的进度回调。
//
// 大文件解析（.schematic 解压、.mcworld 解 zip+LevelDB）动辄几十秒到几分钟，
// 期间终端没有任何反馈，用户以为卡死了。这里提供一个统一钩子：
// 读取层每读若干字节回调一次 (已读, 总量)，由 cmd/a 画成单行进度条。
//
// 约定：
//   - beginParseProgress(total) 在每次解析前调用，total <= 0 表示未知（不显示进度）
//   - 读取路径用 wrapProgress(r) 包一层，内部计数并节流回调
//   - 回调只在主 goroutine 同步解析时发生，不做跨任务复用

import (
	"io"
	"sync/atomic"
	"time"
)

// ParseProgress 解析进度回调（cmd/a 启动时设置；nil 表示不统计）。
var ParseProgress func(done, total int64)

var (
	parseDone  atomic.Int64
	parseTotal atomic.Int64
	lastReport atomic.Int64 // unix 毫秒
)

// beginParseProgress 开始一次解析进度统计。
func beginParseProgress(total int64) {
	parseDone.Store(0)
	parseTotal.Store(total)
	lastReport.Store(0)
}

// reportParseProgress 累加并节流回调（100ms）。
func reportParseProgress(n int) {
	parseDone.Add(int64(n))
	f := ParseProgress
	if f == nil {
		return
	}
	total := parseTotal.Load()
	if total <= 0 {
		return
	}
	now := time.Now().UnixMilli()
	if now-lastReport.Load() < 100 {
		return
	}
	lastReport.Store(now)
	f(parseDone.Load(), total)
}

// wrapProgress 给 reader 套上进度计数。
func wrapProgress(r io.Reader) io.Reader {
	if ParseProgress == nil {
		return r
	}
	return &progressReader{r: r}
}

type progressReader struct {
	r io.Reader
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		reportParseProgress(n)
	}
	return n, err
}
