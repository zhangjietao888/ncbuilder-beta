package main

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"nc/internal/building"
	"nc/internal/dial"
	"nc/internal/importer"
)

const (
	// termBarWidth 终端进度条宽度（|比较窄，所以格数多一点）
	termBarWidth = 40
	// gameBarWidth 游戏内进度条宽度（actionbar 空间有限，别太长）
	gameBarWidth = 24
	// barChar 进度条字符（实心和空心用同一个字符，靠颜色区分）
	barChar = "|"
	// DefaultNotifyFormat 默认的游戏内文案：加粗的长条 + 百分比 + 速度
	DefaultNotifyFormat = "{bar} §f§l{percent}% §b{speed} 块/秒 §7剩余 {eta}"
)

// connMover 把连接包装成 importer.Mover
type connMover struct{ conn *dial.Conn }

// Position 当前坐标
func (m *connMover) Position() (float64, float64, float64) { return m.conn.Position() }

// Teleport 传送并同步本地记录
func (m *connMover) Teleport(x, y, z int) error {
	if err := m.conn.SendCommand(fmt.Sprintf("tp %d %d %d", x, y, z)); err != nil {
		return err
	}
	m.conn.SetPosition(float64(x), float64(y), float64(z))
	return nil
}

// connSender 把连接包装成 importer.Sender
type connSender struct{ conn *dial.Conn }

// SendCommand 下发命令。
//
// 每条命令前查一次取消：一个任务动辄几千条命令，
// 只在任务边界检查的话，用户按 stop 之后还得等整块跑完才停得下来
// （实测能拖几分钟）。这里下沉到单条命令，stop 之后最多再发一条。
func (s *connSender) SendCommand(cmd string) error {
	if importCancelled() {
		return errCancelled
	}
	return s.conn.SendCommand(cmd)
}

// progress 进度显示：终端一行原地刷新 + 游戏内 actionbar
type progress struct {
	total   int64 // 总方块数
	base    int64 // 续传时的起始已完成量（算速度要减掉）
	done    int64 // 已完成方块数
	jobs    int
	jobDone int

	start time.Time
	rate  float64 // 当前速率（块/秒）

	format string // 游戏内文案模板

	spd      *speedTracker // 多路速度统计（可为 nil）
	lastFail int64         // 上次采样的失败数，用来算每秒失败增量
	conn     *dial.Conn
	target   string
	quiet    bool

	mu    sync.Mutex
	stopC chan struct{}
	once  sync.Once
}

// newProgress 建一个进度显示器并启动后台刷新
func newProgress(total int64, start time.Time, conn *dial.Conn, target string, quiet bool, format string, spd ...*speedTracker) *progress {
	if total <= 0 {
		total = 1
	}
	p := &progress{
		total: total, start: start, conn: conn, target: target, quiet: quiet, format: format,
		stopC: make(chan struct{}),
	}
	if len(spd) > 0 {
		p.spd = spd[0]
	}
	go p.loop()
	return p
}

// advance 累加已完成量（导入过程中每发完一批命令调一次）。
//
// 注意不能拿 setDone 来做这件事：setDone 是给「续导起点」用的，
// 它会把 base 和 start 重置到现在，等于每秒把速度归零、把百分比钉在起点上，
// 表现就是进度条永远 0 块/秒 + 基准百分比。
func (p *progress) advance(n int64) {
	if n <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done += n
	if p.done > p.total {
		p.done = p.total
	}
}

// setDone 把已完成量顶到某个值（分段续传时用，让进度条从正确的比例开始）
func (p *progress) setDone(done int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if done < 0 {
		done = 0
	}
	if done > p.total {
		done = p.total
	}
	p.done = done
	p.base = done
	// 速度按「本次会话」算：续传时把起点挪到现在，否则会显示上百万块/秒
	p.start = time.Now()
	p.rate = 0
}

// onEvent 收 importer 事件
func (p *progress) onEvent(e importer.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch e.Kind {
	case importer.EventJob:
		p.jobDone++
		p.jobs = e.Total
		p.done += int64(e.Cells)
		if p.done > p.total {
			p.done = p.total
		}
	case importer.EventRate:
		// 自适应调速时 e.Commands 放的是当前速率
		if e.Commands > 0 {
			p.rate = float64(e.Commands)
		}
	}
}

// loop 每秒刷新一次（终端 + 游戏内）
func (p *progress) loop() {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	nt := time.NewTicker(notifyInterval)
	defer nt.Stop()
	for {
		select {
		case <-p.stopC:
			return
		case <-tk.C:
			// 用户按了 stop：进度条自己停，不再刷新
			if importCancelled() {
				return
			}
			if p.spd != nil {
				if p.conn != nil {
					cur := p.conn.CmdFail()
					if d := cur - p.lastFail; d > 0 {
						for i := int64(0); i < d; i++ {
							p.spd.AddFail()
						}
					}
					p.lastFail = cur
				}
				p.spd.Tick()
			}
			// 速度用「已完成 / 已用时」算平均，避免抖动。
			// 必须先算再 render，否则渲染用的永远是上一秒（第一秒还是 0）的速率。
			p.mu.Lock()
			sec := time.Since(p.start).Seconds()
			if sec > 0.2 {
				p.rate = float64(p.done-p.base) / sec
			}
			p.mu.Unlock()
			p.render()
		case <-nt.C:
			p.notify()
		}
	}
}

// formatETA 把剩余秒数格式化成 d/h/min/s
//
//	90      -> 1min30s
//	3725    -> 1h2min
//	90000   -> 1d1h
func formatETA(sec float64) string {
	if sec < 0 || sec != sec { // NaN
		return "--"
	}
	t := int(sec + 0.5)
	if t < 60 {
		return fmt.Sprintf("%ds", t)
	}
	day := t / 86400
	hour := (t % 86400) / 3600
	min := (t % 3600) / 60
	secs := t % 60
	switch {
	case day > 0:
		return fmt.Sprintf("%dd%dh", day, hour)
	case hour > 0:
		return fmt.Sprintf("%dh%dmin", hour, min)
	default:
		return fmt.Sprintf("%dmin%ds", min, secs)
	}
}

// barOf 生成进度条：前 fill 个实心，后 empty 个空心
func barOf(pct float64, width int, fill, empty string) string {
	if width <= 0 {
		return ""
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	n := int(pct/100*float64(width) + 0.5)
	if n > width {
		n = width
	}
	return strings.Repeat(fill, n) + strings.Repeat(empty, width-n)
}

// gameBar 生成游戏内的长条：实心黄色、空心灰色，都加粗
func gameBar(pct float64) string {
	filled, rest := barSplit(pct, gameBarWidth, barChar, barChar)
	return "§e§l" + filled + "§7§l" + rest
}

// barSplit 返回实心段和空心段（终端上色要分开打印）
func barSplit(pct float64, width int, fill, empty string) (string, string) {
	if width <= 0 {
		return "", ""
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	n := int(pct/100*float64(width) + 0.5)
	if n > width {
		n = width
	}
	return strings.Repeat(fill, n), strings.Repeat(empty, width-n)
}

// render 终端单行刷新：长条形进度 + 百分比 + 速度，每秒覆盖同一行
func (p *progress) render() {
	p.mu.Lock()
	done, total, rate := p.done, p.total, p.rate
	p.mu.Unlock()

	pct := float64(done) / float64(total) * 100
	if pct > 100 {
		pct = 100
	}
	// 速度：优先用统计器的「最可信」值，没有就退回进度条自己的平均速率
	showRate := rate
	okRate := 0.0
	eta := "--"
	if p.spd != nil {
		snap := p.spd.Snapshot()
		if r := snap.BestRate(); r > 0 {
			showRate = r
		}
		okRate = snap.OkRate
		if sec := snap.ETA(done, total); sec > 0 {
			eta = formatETA(sec)
		}
	} else if showRate > 1 {
		eta = formatETA(float64(total-done) / showRate)
	}

	// 按终端宽度自适应长条宽度：整行超过终端列数会折行，
	// 折行之后回车只能清掉最后一行的内容，上面那截就会越堆越多
	// —— 这就是「刷屏」的真正原因。这里先算好 bar 宽度，保证整行不折行。
	const prefix = "[导入] "
	var suffix string
	if okRate > 0 && okRate != showRate {
		suffix = fmt.Sprintf(" %5.1f%%  %.0f 块/秒（成功 %.0f）  剩余 %s", pct, showRate, okRate, eta)
	} else {
		suffix = fmt.Sprintf(" %5.1f%%  %.0f 块/秒  剩余 %s", pct, showRate, eta)
	}
	limit := uiTermWidth() - 1
	if limit < 30 {
		limit = 30
	}
	barW := limit - displayWidth(prefix) - displayWidth(suffix)
	if barW > termBarWidth {
		barW = termBarWidth
	}
	if barW < 8 {
		barW = 8
	}
	filled, rest := barSplit(pct, barW, barChar, barChar)
	uiRender("load", "%s\x1b[32m%s\x1b[90m%s\x1b[0m%s", prefix, filled, rest, suffix)
}

// notify 游戏内显示长条进度 + 百分比 + 速度
func (p *progress) notify() {
	if p.quiet || p.conn == nil || p.target == "" {
		return
	}
	p.mu.Lock()
	done, total, rate := p.done, p.total, p.rate
	p.mu.Unlock()
	pct := float64(done) / float64(total) * 100
	if pct > 100 {
		pct = 100
	}
	// 文案由 -notify-format 决定，占位符：{bar} {percent} {speed}
	tpl := p.format
	if tpl == "" {
		tpl = DefaultNotifyFormat
	}
	bar := gameBar(pct)
	tpl = strings.ReplaceAll(tpl, "{bar}", bar)
	tpl = strings.ReplaceAll(tpl, "{percent}", fmt.Sprintf("%.1f", pct))
	tpl = strings.ReplaceAll(tpl, "{speed}", fmt.Sprintf("%.0f", rate))
	if p.spd != nil {
		snap := p.spd.Snapshot()
		if r := snap.BestRate(); r > 0 {
			tpl = strings.ReplaceAll(tpl, "{speed}", fmt.Sprintf("%.0f", r))
			rate = r
		}
		tpl = strings.ReplaceAll(tpl, "{ok}", fmt.Sprintf("%.0f", snap.OkRate))
	}
	eta := "--"
	if rate > 1 {
		eta = formatETA(float64(total-done) / rate)
	}
	tpl = strings.ReplaceAll(tpl, "{eta}", eta)
	// 纯文本 + § 颜色码，不包 rawtext
	_ = p.conn.SendCommand(fmt.Sprintf("title %s actionbar %s", p.target, tpl))
}

// finish 收尾：把终端那行补成完成态
func (p *progress) finish() {
	p.once.Do(func() { close(p.stopC) })
	p.mu.Lock()
	done, total := p.done, p.total
	p.mu.Unlock()
	elapsed := time.Since(p.start).Seconds()
	const prefix = "[导入] "
	suffix := fmt.Sprintf(" 100.0%%  %d/%d 块  完成，用时 %.1fs", done, total, elapsed)
	limit := uiTermWidth() - 1
	if limit < 30 {
		limit = 30
	}
	barW := limit - displayWidth(prefix) - displayWidth(suffix)
	if barW > termBarWidth {
		barW = termBarWidth
	}
	if barW < 8 {
		barW = 8
	}
	filled, _ := barSplit(100, barW, barChar, barChar)
	uiEndLine("%s\x1b[32m%s\x1b[0m%s", prefix, filled, suffix)
}

// stop 停掉后台刷新
func (p *progress) stop() {
	p.once.Do(func() { close(p.stopC) })
	// 没有走 finish（例如被 stop 中止）时也要把终端行归还，别占着不放
	uiRelease("load")
}

// jsonQuote 给命令里的文本加引号并转义（Bedrock 命令用 JSON 文本组件）
func jsonQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `{"rawtext":[{"text":"` + s + `"}]}`
}

// 保证导入相关类型被引用（适配层在别的文件里也用到）
var _ = building.Job{}
