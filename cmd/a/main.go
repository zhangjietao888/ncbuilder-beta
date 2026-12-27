// a -- 网易我的世界（基岩版）机器人客户端。
//
// 用法：
//
//	a                     交互引导：登录 -> 选服务器 -> 输服号 ->（有密码才输）-> 进服
//	a -c 10000000         直接指定服号，其余照常引导
//
// 进服后先等 10 秒再执行 gamerule 与 gamemode，之后进入命令行（不再做 OP 检测）：
//
//	load <文件> set <x> <y> <z>    导入（自动识别 bdx/schematic/mcstructure/mcworld/litematic/nbt）
//	status                          当前状态
//	help                            帮助
//	quit                            退出
package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nc/internal/auth"
	"nc/internal/building"
	"nc/internal/dial"
	"nc/internal/importer"
	"nc/internal/naccount"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// 进服后延迟多久再动服务器（等世界加载稳定）。
// 原来 30 秒太保守，实测 10 秒足够；NC_JOIN_DELAY_MS 可临时调整。
var afterJoinDelay = joinDelayFromEnv()

func joinDelayFromEnv() time.Duration {
	if v := os.Getenv("NC_JOIN_DELAY_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 10 * time.Second
}

// 游戏内进度刷新间隔
const notifyInterval = 3 * time.Second

func main() {
	initConsole()

	// 建筑解析进度（.schematic 解压 / .mcworld 解 zip 等）：单行进度条，
	// 与导入/导出进度共用同一行（uibar 仲裁）。
	building.ParseProgress = func(done, total int64) {
		if os.Getenv("NC_VERBOSE_PARSE") == "" {
			return
		}
		if total <= 0 || done <= 0 {
			return
		}
		// 先画满 100%，再收尾。
		//
		// 原来 done >= total 时直接 uiRelease，进度条永远停在 99% 然后消失 ——
		// 用户看到的是「解析建筑 99%」一闪而过，像是没跑完。
		if done >= total {
			uiRenderForce("parse", "  解析建筑 100%%（%s / %s）", humanSize(done), humanSize(total))
			uiRelease("parse")
			return
		}
		pct := float64(done) * 100 / float64(total)
		if pct > 100 {
			pct = 100
		}
		uiRender("parse", "  解析建筑 %3.0f%%（%s / %s）", pct, humanSize(done), humanSize(total))
	}
	fs := flag.NewFlagSet("a", flag.ExitOnError)
	serverCode := fs.String("c", "", "租赁服号（8 位数字）")
	serverPass := fs.String("p", "", "租赁服密码（没密码就不用给）")
	account := fs.String("u", "", "账号（手机号或邮箱）")
	password := fs.String("P", "", "账号密码")
	displayName := fs.String("name", "", "机器人显示名")
	notifyTarget := fs.String("notify", "@a", "游戏内进度发给谁（@a / 玩家名）")
	noNotify := fs.Bool("no-notify", false, "不在游戏内显示进度")
	retryMaxFlag := fs.Int("retry-max", 4, "风控/限流时最多重试几次")
	retryWaitFlag := fs.Duration("retry-wait", 0, "每次重试前等待多久（0=按错误建议，默认 3 分钟）")
	addrFlag := fs.String("addr", "", "强制指定服务器地址 host:port（跳过 world-enter）")
	bunkerFlag := fs.String("bunker", "", "用 Bunker（FunAuth）登录，例如 http://127.0.0.1:2334")
	bunkerUser := fs.String("bunker-user", "", "Bunker 登录用户名（可空，用 cookie）")
	bunkerPass := fs.String("bunker-pass", "", "Bunker 登录密码（可空）")
	bunkerTokenFile := fs.String("bunker-token", "", "Bunker 登录用的 cookie 文件（NC_DUMP_SAUTH 导出的 sauth_json）")
	notifyFormat := fs.String("notify-format", DefaultNotifyFormat,
		"游戏内进度文案模板，占位符：{percent} 进度、{speed} 速度")
	noSubChunk := fs.Bool("no-subchunk", false, "不发子区块请求（A/B 排查用）")
	rateFlag := fs.Float64("rate", 0, "导入命令速率（条/秒）；0 = 用内置自适应调速")
	noAdaptive := fs.Bool("no-adaptive", false, "关掉自适应调速，固定用 -rate 的速率")
	feedbackFlag := fs.Bool("feedback", false, "进服时把 gamerule sendcommandfeedback 设为 true（交互命令要回执时用）；默认 false 常驻")
	noFeedbackFlag := fs.Bool("no-feedback", false, "进服时关闭 sendcommandfeedback（默认行为，保留兼容）")
	var loadList multiFlag
	fs.Var(&loadList, "load", "进服后直接导入，格式：<文件>@<x>,<y>,<z>（可重复）")
	uidFlag := fs.String("uid", "", "已有账号的数字 uid（配合 -token 可直接进服）")
	tokenFlag := fs.String("token", "", "已有账号的 user-token")
	reloginFlag := fs.Bool("relogin", false, "忽略已保存凭据，重新登录（换账号用）")
	memStats := fs.Duration("memstats", 0, "每这么久打印一次内存统计（排障用，0=不打印）")
	fullPackets := fs.Bool("full-packets", true, "补齐官方客户端会发的包（NetworkStackLatency 回包等）")
	fullRisky := fs.Bool("full-risky", false, "连 PlayerAuthInput / MovePlayer 也发（实测会让租赁服断线，默认关；调通后再开）")
	resolveOnly := fs.Bool("resolve-only", false, "只跑 A 角色：登录->检索->换链->打印地址后退出")
	botsFlag := fs.Int("bots", 0, "B 机器人数量（A 解析地址后直接 dial 入服，不走 world-enter）")
	botsSerial := fs.Bool("bots-serial", false, "串行启动 B（排查用）")
	multiBot := fs.Bool("multibot", false, "多机器人测试模式（配合 -bots / -resolve-only）")
	// -v 和 -version 等价。Go 的 flag 不支持一个变量绑两个名字，
	// 所以先声明一个 bool 再注册两次。
	var versionFlag bool
	fs.BoolVar(&versionFlag, "version", false, "打印版本号、构建时间和平台并退出")
	fs.BoolVar(&versionFlag, "v", false, "同 -version")
	autoResumeFlag := fs.Bool("auto-resume", false, "连上后自动续导上次未完成的任务（默认关：只提示，输入 reload1 才续）")
	noPrefillFlag := fs.Bool("no-prefill", false, "导入时不执行整片 stone→air 预清空（等价于命令内 --prefill=off）")
	devFlag := fs.Bool("dev", false, "开发者诊断：把导入/导出异常持续写入日志文件")
	devLogDirFlag := fs.String("log-dir", "", "开发者日志目录（设置后启用异常日志；默认用户配置目录下的 nc/logs）")
	devLogFileFlag := fs.String("log-file", "", "指定开发者日志文件路径（设置后启用异常日志）")
	fs.Usage = usage
	fs.Parse(os.Args[1:])
	if versionFlag {
		fmt.Printf("nc %s\n", BuildInfo())
		return
	}
	if err := initDevLog(*devFlag, *devLogDirFlag, *devLogFileFlag); err != nil {
		fmt.Printf("  [dev] 异常日志启用失败：%v\n", err)
	} else {
		defer devLogClose()
	}
	devLogf("START", "version=%s build=%s pid=%d", Version, BuildTime, os.Getpid())

	app := &App{
		serverCode:      strings.TrimSpace(*serverCode),
		serverPass:      *serverPass,
		account:         strings.TrimSpace(*account),
		password:        *password,
		displayName:     *displayName,
		notifyTarget:    *notifyTarget,
		noNotify:        *noNotify,
		retryMax:        *retryMaxFlag,
		retryWait:       *retryWaitFlag,
		addrOverride:    strings.TrimSpace(*addrFlag),
		rateOverride:    *rateFlag,
		noAdaptive:      *noAdaptive,
		bunkerURL:       strings.TrimSpace(*bunkerFlag),
		bunkerUser:      strings.TrimSpace(*bunkerUser),
		bunkerPass:      *bunkerPass,
		bunkerTokenFile: *bunkerTokenFile,
		noSubChunk:      *noSubChunk,
		notifyFormat:    *notifyFormat,
		feedback:        *feedbackFlag && !*noFeedbackFlag,
		autoResume:      *autoResumeFlag,
		prefillOff:      *noPrefillFlag,
		fullPackets:     *fullPackets,
		memStats:        *memStats,
		fullRisky:       *fullRisky,
		loads:           loadList,
		relogin:         *reloginFlag,
		resolveOnly:     *resolveOnly,
		multiBotMode:    *multiBot,
		bots:            *botsFlag,
		botsSerial:      *botsSerial,
		uidOverride:     strings.TrimSpace(*uidFlag),
		tokenOverride:   strings.TrimSpace(*tokenFlag),
		in:              bufio.NewReader(os.Stdin),
		tickingPerJob:   true, // 一个任务一个常加载区域（建->导->删）
	}
	if err := app.Run(); err != nil {
		fmt.Println()
		fmt.Println("  " + err.Error())
		// 直接退出会让窗口瞬间消失（看起来像闪退），这里等一下让用户看清原因
		fmt.Print("\n  按回车退出...")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(1)
	}
}

// usage 打帮助
func usage() {
	prog := progName()
	fmt.Println(prog + ` -- 我的世界机器人客户端

用法:
  ` + prog + `                      交互引导进服（手机号 / 邮箱）
  ` + prog + ` -c <服号>            直接指定租赁服
  ` + prog + ` -v                   看版本、构建时间、目标平台

参数:
  -c <服号>      租赁服号（8 位数字）
  -p <密码>      租赁服密码（没密码可省略）
  -u <账号>      账号（手机号/邮箱）
  -P <密码>      账号密码
  -name <名字>   机器人显示名
  -notify <谁>   游戏内进度发送目标，默认 @a
  -no-notify     关闭游戏内进度
  -v, -version   打印版本号 / 构建时间 / 目标平台并退出
  -h, -help      这份帮助

进服后可用命令:
  load <文件> set <x> <y> <z>   导入建筑（bdx / schem / schematic / mcworld）
  export <名> <x1 y1 z1> <x2 y2 z2> [目录]
                                把服务端一块区域导出成 .mcworld
  stop                          中止当前导入/导出，机器人仍在游戏内
  status                        连接状态、位置、回执统计、导入进度
  pos                           只打印当前位置
  restart                       用上次的账号和服务器重新进服
  reload <x y z>                补导 16³ 区域
  reload <x1 y1 z1 x2 y2 z2>    补导一块范围
  reload1                       续导上一份任务（读断点接下去）
  test                          导入内嵌的标准测试建筑
  help                          这份帮助
  quit                          退出

也可以直接输入 MC 命令（以 / 开头），例如 /list、/gamerule sendcommandfeedback`)
}

// App 程序状态
type App struct {
	serverCode   string
	serverPass   string
	account      string
	password     string
	displayName  string
	notifyTarget string
	noNotify     bool

	retryMax       int
	noSubChunk     bool
	notifyFormat   string
	loads          []string
	loadingFile    string
	prog           *progress // 整份导入共用的进度条
	speed          *speedTracker
	last           *lastImport
	inTile         bool // 正在分段导入（片内不重复打汇总）
	tickingPerJob  bool
	tickingAdded   int
	tickingRemoved int
	feedback       bool
	// feedbackVerified 已经确认 sendcommandfeedback 打开且能收到回执
	feedbackVerified bool
	// memStats 内存统计打印间隔（0=不打）
	memStats time.Duration
	// autoMode 自动重连中：任何交互式提问都要跳过，改用缓存/内置账号
	autoMode bool
	// quiet 导入/导出进行中：除了那一条进度条，其它输出一律不打
	quiet bool
	// eof 输入流已结束（管道喂完）：REPL 直接退出，避免空转刷屏
	eof bool
	// busy 导入进行中（看门狗不动连接，导入自己有检测）
	busy atomic.Bool
	// posMu/lastPos/hasPos 记录我们自己 tp 过的坐标（test 的 ~ 基准）
	// learnedCap 服务端实测能接受的导入速度上限（0 = 未知）
	learnedCap float64
	posMu      sync.Mutex
	lastPos    [3]float64
	hasPos     bool
	// quitting 正在退出
	quitting     atomic.Bool
	fullPackets  bool
	fullRisky    bool
	relogin      bool
	resolveOnly  bool // 多机器人：只解析地址
	multiBotMode bool // 多机器人测试模式
	bots         int  // 起几个 B
	botsSerial   bool // 串行起 B
	nameFromFlag bool
	retryWait    time.Duration

	addrOverride string
	// rateOverride 导入命令速率（0 = 自适应）
	rateOverride float64
	noAdaptive   bool
	// bunkerURL 用 Bunker（FunAuth）登录；设置后走它的 /api/phoenix/login
	bunkerURL  string
	bunkerUser string
	bunkerPass string
	// bunkerTokenFile cookie 文件（sauth_json）
	bunkerTokenFile string
	// bunkerBotComponent 登录拿到的 bot 组件（写进 SyncUsingMod）
	bunkerBotComponent map[string]int64

	uidOverride   string
	tokenOverride string

	cred *naccount.Credential
	key  *ecdsa.PrivateKey
	conn *dial.Conn
	in   *bufio.Reader

	// reuseLast 启动时选择了"使用上次设置"
	reuseLast bool
	// pendingResume 连上服后要自动续导的断点（reuseLast 时填）
	pendingResume *importCheckpoint
	// resumePending 导入是被异常断开（连接层）打断的，等重连后自动续导。
	// 只有这个标记为真，看门狗重连后才会自动执行 reload1；
	// 单纯残留一份没导完的断点不会触发。
	resumePending atomic.Bool

	// reconnectMu 串行化重连：看门狗、restart 命令、导入重试可能在几乎同一时刻
	// 各调一次 reconnect()，两个连接会同时建立，后赋值的覆盖前一个 -> 泄漏一条会话。
	reconnectMu sync.Mutex
	// autoResume 连上后是否自动续导上次任务（默认 false，只有 -auto-resume 会开）
	autoResume bool
	// prefillOff 导入时跳过每片 stone→air 预清空。命令内 --prefill=off 或启动 -no-prefill 设置。
	prefillOff bool
	// resumeConfirmed 启动时用户在「是否继续这个任务？」里明确选了 y。
	//
	// 和 autoResume 的区别：autoResume 是命令行开关（无条件续导），
	// resumeConfirmed 是"这一次用户自己说要续"。以前只检查 autoResume，
	// 结果启动时选了 y 也不续 —— pendingResume 被下面的分支直接清掉了。
	resumeConfirmed bool
}

// Run 主流程
func (a *App) Run() error {
	banner()

	// 多机器人测试模式：先走 A/B 分流，不进正常导入流程
	if a.multiBotMode || a.resolveOnly || a.bots > 0 {
		if err := a.ensureServer(); err != nil {
			return err
		}
		return a.runMultiBot(a.resolveOnly, a.bots, a.botsSerial)
	}

	// 先登录，再问上次的服务器。
	//
	// 顺序很重要：登录之后才知道"上次"是谁的凭据，
	// 否则会先念出一串上一个账号的服号和任务，看着像别人的数据。
	if err := a.ensureLogin(); err != nil {
		return err
	}

	// 登录完成后再问：要不要沿用上次的服务器与导入任务
	a.askReuseLast()

	if err := a.ensureServer(); err != nil {
		return err
	}
	if err := a.join(); err != nil {
		if isAuthError(err) && a.uidOverride == "" {
			fmt.Println()
			fmt.Println("  一键登录失效（token 过期），尝试自动重新登录")
			// 第 1 层：邮箱账号用保存的账号密码静默重登
			if a.cred != nil && a.cred.Method == string(naccount.MethodEmail) &&
				a.cred.Account != "" && a.cred.Password != "" {
				if lerr := a.loginWithSavedPassword(); lerr == nil {
					if jerr := a.join(); jerr == nil {
						goto joined
					}
				} else {
					fmt.Printf("  自动登录失败：%v\n", lerr)
				}
			}
			// 第 2 层：回到登录引导
			fmt.Println("  自动登录不可用，回到登录菜单")
			a.cred = nil
			a.relogin = true
			if lerr := a.ensureLogin(); lerr != nil {
				return lerr
			}
			if err2 := a.ensureServer(); err2 != nil {
				return err2
			}
			if jerr := a.join(); jerr != nil {
				return jerr
			}
		} else if isPasswordError(err) {
			// 密码错：允许当场重输，最多 3 次。
			//
			// 原来直接 return，主程序打一句「按回车退出」就结束了 ——
			// 用户输错一次就得重开程序（一路回车撞上有密码的服尤其常见）。
			recovered := false
			for attempt := 1; attempt <= 3; attempt++ {
				if !a.promptServerPasswordAgain(attempt) {
					break
				}
				if jerr := a.join(); jerr == nil {
					recovered = true
					break
				} else if !isPasswordError(jerr) {
					return jerr
				}
			}
			if !recovered {
				return err
			}
		} else if isReloginError(err) {
			// 保存的密码重登失败（安全验证没通过 / 密码不对等）：
			// loginWithSavedPassword 里已经提示并试过了，这里不再自动重试。
			// 回到登录菜单，可以改用手机号短信验证码登录。
			fmt.Println()
			fmt.Println("  保存的账号密码重登失败，回到登录菜单（可改用手机号短信登录）")
			a.cred = nil
			a.relogin = true
			if lerr := a.ensureLogin(); lerr != nil {
				return lerr
			}
			if err2 := a.ensureServer(); err2 != nil {
				return err2
			}
			if jerr := a.join(); jerr != nil {
				return jerr
			}
		} else {
			return err
		}
	}
joined:
	defer a.close()
	// 命令通道刚进服时可能还没打通（实测前几分钟回执为 0），
	// 这里先等它可用，避免前几个导入静默失败
	// 命令行给了 -load 就直接跑，跑完退出
	if len(a.loads) > 0 {
		for _, item := range a.loads {
			path, origin, size := parseLoadSpec(item)
			var err error
			if size[0] > 0 && size[1] > 0 && size[2] > 0 {
				err = a.runLoadRegion(path, origin, size)
			} else {
				err = a.runLoad1(path, origin, false)
			}
			if err != nil {
				fmt.Println("  " + err.Error())
			}
		}
		return nil
	}

	a.startMemStats()
	a.startWatchdog()
	// 仅恢复“看门狗确认批量执行中被服务器静默断开”的落盘在途批次。
	// 用户 stop、正常完成、单栋导入、普通退出都没有该原因标记，不会自动开始。
	batchRecovered := a.restoreSilentInterruptedBatch()
	if batchRecovered {
		// 恢复队列已接管当前栋，不再让旧的单栋启动续导同时启动第二份任务。
		a.pendingResume = nil
		a.resumeConfirmed = false
	}
	// 启动时选了"使用上次设置"：默认**不**自动续导（手滑进来就被导入很烦），
	// 只提示有断点；要自动续导请加 -auto-resume。
	// 续导的两个来源：
	//   -auto-resume           命令行开关，无条件续导
	//   启动时答了 y           用户这一次明确说要继续（resumeConfirmed）
	//
	// 以前这里只认 autoResume，于是启动时选了 y 也会被清掉，
	// 只打印一句「需要继续时输入 reload1」—— 用户明明答过 y，却什么都没发生。
	if a.pendingResume != nil && !a.autoResume && !a.resumeConfirmed {
		fmt.Println()
		fmt.Println("  检测到上次未完成的导入任务（断点已保存）。")
		fmt.Println("    需要继续时输入 reload1；不想续导可忽略，本次不会自动导入。")
		a.pendingResume = nil
	}
	if !batchRecovered && a.pendingResume != nil && a.resumeConfirmed && !a.autoResume {
		fmt.Println()
		fmt.Println("  (启动时已确认) 自动续导上次的导入任务...")
	}
	if !batchRecovered && a.pendingResume != nil {
		fmt.Println()
		fmt.Println("  (-auto-resume) 自动续导上次的导入任务...")
		// 同样放后台：同步跑会把主线程和看门狗一起占住，只有导入结束才回到 REPL。
		a.startImport("上次任务续导", func() error {
			if err := a.cmdReload1(nil); err != nil {
				fmt.Println("  自动续导失败：" + err.Error())
				fmt.Println("     （可以手动输入 reload1 再试一次）")
				return err
			}
			return nil
		})
	}
	a.repl()
	return nil
}

// ---- 登录 ----

// ensureLogin 保证本地有可用的 uid + token
//
// 流程：
//  1. 先问用哪种方式登录（手机号 / 邮箱）
//  2. 该方式有保存过的凭据，再问「是否用上次的」（账号打码显示）
//  3. 都没有就走完整登录
func (a *App) ensureLogin() error {
	// 启动时已经选了"使用上次设置"：凭据直接用存好的，不再重复问
	if a.reuseLast && a.cred != nil {
		dumpToken(a.cred)
		return nil
	}
	if a.uidOverride != "" && a.tokenOverride != "" {
		if a.cred == nil {
			a.cred = naccount.LoadCredential()
		}
		if a.cred == nil {
			a.cred = &naccount.Credential{Method: "manual"}
		}
		a.cred.UID = a.uidOverride
		a.cred.Token = a.tokenOverride
		fmt.Printf("  使用命令行给出的凭据：uid = %s\n", a.uidOverride)
		dumpToken(a.cred)
		return nil
	}

	// (1) 先问要不要用上次登录的账号（手机号/邮箱都一样）
	saved := naccount.LoadCredential()
	if saved != nil && saved.UID != "" && saved.Token != "" && !a.relogin {
		label := naccount.MethodLabel(saved.Method)
		fmt.Printf("  使用上次登录账号（%s %s）？（y/n，回车 = y）：",
			label, naccount.MaskAccount(saved.Account))
		switch strings.ToLower(strings.TrimSpace(a.ask())) {
		case "", "y", "yes":
			a.cred = saved
			if a.displayName == "" {
				a.displayName = saved.DisplayName
			}
			dumpToken(a.cred)
			return nil
		}
		fmt.Println("  OK，重新登录")
		fmt.Println()
	}

	// (2) 重新登录：先选方式
	method := a.pickMethod()

	return a.loginWith(method)
}

// credLabel 凭据的一行描述
func (a *App) credLabel() string {
	switch a.cred.Method {
	case string(naccount.MethodGuest):
		return "游客"
	case string(naccount.MethodPhone):
		return "手机号 " + a.cred.Account
	case string(naccount.MethodEmail):
		return "邮箱 " + a.cred.Account
	}
	return a.cred.Account
}

// ---- 选服务器 ----

// ensureServer 保证有服号与密码
func (a *App) ensureServer() error {
	// 服号必须是 8 位数字。
	//
	// 原来不做校验，用户在这里误输邮箱，会直接拿邮箱去检索租赁服，
	// 报「没找到租赁服 xxx@xxx.com」，然后进 15 秒 × 4 次的重试循环、
	// 白等一分钟。格式错应该当场重问。
	if a.serverCode == "" {
		for attempt := 0; attempt < 5; attempt++ {
			fmt.Print("  租赁服号（8 位数字）：")
			code := strings.TrimSpace(a.ask())
			if code == "" {
				return fmt.Errorf("没有服号")
			}
			if isServerCode(code) {
				a.serverCode = code
				break
			}
			fmt.Printf("  「%s」不是 8 位数字，重输（直接回车退出）\n", code)
		}
		if a.serverCode == "" {
			return fmt.Errorf("服号格式不对（要求 8 位数字）")
		}
	} else if !isServerCode(a.serverCode) {
		return fmt.Errorf("服号 %q 不是 8 位数字（-c 参数要求纯数字）", a.serverCode)
	}
	// 密码：命令行 -p 给了就不问；缓存里有也不问；都没有才提示。
	//
	// 之前这里无条件询问，导致 `-p 350035` 传进来还会再被问一次，
	// 直接回车就把命令行给的密码覆盖成空 -- 服务器设了密码时会一直进不去。
	if a.serverPass == "" {
		cached := naccount.CachedServerPassword(a.serverCode)
		if cached != "" && isReplCommandWord(cached) {
			// 曾出现过缓存被写成 "quit"：密码提示读到了喂进来的 REPL 命令。
			// 之后每次启动都用这个错密码进服，报密码错误。这里直接忽略。
			fmt.Printf("  忽略异常的缓存密码 %q（像命令词，不是密码），请重新输入\n", cached)
			cached = ""
		}
		if cached != "" {
			// 记住的密码也要给用户一个明确的选择，不能默默拿来用
			fmt.Printf("  使用上次记住的租赁服密码（%s）？（y/n，回车 = y）：", strings.Repeat("*", len(cached)))
			ans := strings.ToLower(strings.TrimSpace(a.ask()))
			switch ans {
			case "", "y", "yes":
				a.serverPass = cached
				fmt.Println("  OK：使用记住的服务器密码")
			default:
				fmt.Print("  租赁服密码（没密码直接回车）：")
				a.serverPass = a.ask()
				if isReplCommandWord(a.serverPass) {
					fmt.Printf("  「%s」是命令词，不当密码用\n", a.serverPass)
					a.serverPass = ""
				}
			}
		} else {
			fmt.Print("  租赁服密码（没密码直接回车）：")
			a.serverPass = a.ask()
			if isReplCommandWord(a.serverPass) {
				fmt.Printf("  「%s」是命令词，不当密码用\n", a.serverPass)
				a.serverPass = ""
			}
		}
	}
	// 记住这次用的密码，下次不再问
	if a.serverPass != "" {
		a.rememberServerPassword(a.serverPass)
	}
	return nil
}

// isReplCommandWord 判断输入是不是显然的 REPL 命令词而不是租赁服密码。
func isReplCommandWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "quit", "exit", "stop", "status", "help", "load", "reload", "reload1", "sleep", "pos", "anvilmint", "batch":
		return true
	}
	return false
}

// rememberServerPassword 记住租赁服密码：写盘，同时更新内存里的凭据副本。
//
// 只调用 naccount.SaveServerPassword 不够：它从磁盘重新读一份凭据改完写回，
// 而 a.cred 是启动时加载的另一份对象；后面 connect() 收尾又会
// SaveCredential(a.cred)，把刚存进去的新密码覆盖回旧值。
// 所以内存这份也要同步。
func (a *App) rememberServerPassword(pw string) {
	a.serverPass = pw
	if a.cred != nil {
		a.cred.ServerPassword = pw
		a.cred.ServerPasswordFor = a.serverCode
	}
	naccount.SaveServerPassword(a.serverCode, pw)
}

// promptServerPasswordAgain 进服被拒时重新问一次密码。
//
// 服务端返回「进服被拒: 密码错误」时，原来直接打「按回车退出」就结束了 ——
// 用户输错一次就得重开程序。现在允许当场重输，最多 3 次。
func (a *App) promptServerPasswordAgain(attempt int) bool {
	fmt.Printf("\n  密码不对（第 %d/3 次）。重新输入租赁服密码（直接回车放弃）：", attempt)
	pw := a.ask()
	if pw == "" {
		return false
	}
	if isReplCommandWord(pw) {
		fmt.Printf("  「%s」是命令词，不当密码用\n", pw)
		return false
	}
	a.rememberServerPassword(pw)
	return true
}

// ---- 进服 ----

// join 换链 -> 连服 -> 等 10 秒 -> gamerule + gamemode
func (a *App) join() error {
	var conn *dial.Conn
	var err error
	_ = a.retryPolicy().Do(context.Background(), func() error {
		conn, err = a.connect()
		return err
	})
	if err != nil {
		return err
	}
	a.conn = conn

	// (3) GameStart 上报（link 通道）
	//
	// 依据 FunAuth（github.com/yeah-god/FunAuth）：租赁服登录完成后要构造一份
	// GameStartPayload，注释写明「在 Minecraft 连接建立后再发送」。
	// 我们以前完全没有这一步，怀疑这就是服务端不把连接当正常玩家的原因。
	// 开关：NC_NO_GAMESTART=1 关闭（对照实验用）。
	if os.Getenv("NC_NO_GAMESTART") == "" && a.cred != nil && a.cred.UID != "" {
		// GameStart 只是「上报在线状态」的旁路请求，慢的时候会白等几秒。
		// 连接已经建立，这里放到后台发，绝不阻塞进服。
		cred := *a.cred
		gp := naccount.GameStartPayload(cred.ServerID, a.serverCode, "", "", 1)
		go func() {
			out, gerr := naccount.LinkSendGameStart(cred.UID, cred.Token, "GameStart", gp, 0)
			if gerr != nil {
				fmt.Printf("  GameStart 上报失败（不影响连接）：%v\n", gerr)
			} else if os.Getenv("NC_LOG_GAMESTART") != "" {
				fmt.Printf("  GameStart 已上报：%s\n", truncStr(out, 120))
			} else {
				fmt.Println("  GameStart 已上报")
			}
		}()
	}

	fmt.Printf("\n  已进服（机器人名字：%s），等待 %d 秒让世界加载稳定...\n",
		a.displayName, int(afterJoinDelay.Seconds()))
	// 说明清楚：这段时间里敲的命令会被缓冲，等提示符出来才执行。
	// 不说的话用户会以为自己敲的东西丢了，或者以为已经开始导入了。
	fmt.Println("  这段时间输入的命令会先排队，等命令通道就绪后按顺序执行")
	waitWithDots(afterJoinDelay)

	// 设置聊天身份（对话入口要用）
	a.conn.SetChatIdentity(a.displayName, "")

	// (2) 先等命令通道打通，否则下面几条命令会被服务端丢掉
	a.waitChannelReady()

	// (3) 进服后立刻确认连接还活着：实测会出现「刚打印已进服，其实已经断了」。
	if a.conn == nil || a.conn.Dead() {
		return fmt.Errorf("进服后连接已断（服务端拒绝或网络中断），请重试")
	}

	// (4) 初始化命令（保留 gamerule + gamemode；不做 OP 检测，进入后直接可用）
	fmt.Println("  执行初始化命令...")
	// 交互命令（/list、/testforblock...）要拿到文本回执，必须 feedback=true；
	// 导入时会临时关掉（见 importVolume 开头），导完再打开。
	fb := "false"
	if a.feedback {
		fb = "true"
	}
	beforeFail, beforeEcho := a.conn.CmdFail(), a.conn.CmdEcho()
	if fb == "true" {
		if !a.ensureFeedbackOn() {
			fmt.Println("  sendcommandfeedback 打开后仍收不到回执（服务端可能限流）")
		}
		_ = a.conn.SendCommand("gamemode 1")
		time.Sleep(300 * time.Millisecond)
	} else {
		for _, cmd := range []string{
			"gamerule sendcommandfeedback false",
			"gamemode 1",
		} {
			_ = a.conn.SendCommand(cmd)
			time.Sleep(400 * time.Millisecond)
		}
	}
	failN := a.conn.CmdFail() - beforeFail
	echoN := a.conn.CmdEcho() - beforeEcho
	switch {
	case failN > 0:
		fmt.Printf("  初始化命令有 %d 条失败（权限可能不足）\n", failN)
	case echoN > 0:
		fmt.Printf("  初始化命令已执行（回执 %d 条：gamerule + gamemode 1）\n", echoN)
	default:
		if a.feedback {
			fmt.Println("  初始化命令已发出，但服务端没有回执")
		} else {
			fmt.Println("  初始化命令已发出（feedback 关闭，无回执属正常）")
		}
	}
	fmt.Println()
	return nil
}

// connect 换链并连上服务器
func (a *App) connect() (*dial.Conn, error) {
	key, err := a.ensureKey()
	if err != nil {
		return nil, err
	}
	pub, err := auth.PublicKeyB64(key)
	if err != nil {
		return nil, fmt.Errorf("导出公钥失败：%w", err)
	}

	if a.cred == nil {
		return nil, fmt.Errorf("没有登录凭据（需要重新登录）")
	}
	uid := a.cred.UID
	token := a.cred.Token

	// 检索前先确认 token 还有效：失效就直接用账号密码重登。
	// 否则后面的检索重试只是在同一张废 token 上空转 4 次（"请先登录"）。
	if uid != "" && token != "" && a.cred.Password != "" {
		if naccount.RealDisplayName(uid, token) == "" {
			fmt.Println("  上次的登录态已失效，改用账号密码重新登录...")
			if lerr := a.loginWithSavedPassword(); lerr != nil {
				fmt.Printf("  账号密码重登失败：%v\n", lerr)
				// 重登失败说明旧 token 已经不能用了，不要拿它继续检索：
				// 那样只会得到「请先登录」，再触发一次注定失败的重登。
				// 用 reloginError 包装（Unwrap 保留 *APIError 的分类）：
				// 外层重试策略能识别风控并停下，Run 能据此回到登录菜单。
				return nil, &reloginError{err: fmt.Errorf("账号密码重登失败：%w", lerr)}
			} else {
				uid, token = a.cred.UID, a.cred.Token
			}
		}
	}

	fmt.Printf("  检索租赁服 %s ...\n", a.serverCode)
	ent, err := naccount.SearchServer(a.serverCode, uid, token)
	if err != nil && strings.Contains(err.Error(), "请先登录") && a.cred.Password != "" {
		fmt.Println("  检索被拒（请先登录），改用账号密码重新登录后重试...")
		if lerr := a.loginWithSavedPassword(); lerr == nil {
			uid, token = a.cred.UID, a.cred.Token
			ent, err = naccount.SearchServer(a.serverCode, uid, token)
		} else {
			fmt.Printf("  账号密码重登失败：%v\n", lerr)
			return nil, &reloginError{err: fmt.Errorf("需要重新登录：%w", lerr)}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("检索租赁服失败：%w", err)
	}
	serverID := ent.EntityID
	name := ent.Name
	// 机器人名取账号昵称，不能拿服务器名顶替
	if real := naccount.RealDisplayName(uid, token); real != "" {
		a.displayName = real
	} else if a.displayName == "" {
		a.displayName = "机器人" + uid[max(0, len(uid)-4):]
	}
	_ = name
	fmt.Printf("  服号 %s -> server_id %s\n", a.serverCode, serverID)
	fmt.Printf("  机器人名字：%s\n", a.displayName)

	// 换链：接口限流时允许复用上次缓存的链与地址
	var chain, full string
	chain, full, err = a.acquireChain(uid, token, pub, serverID)
	if err != nil {
		return nil, err
	}

	// 存一份，下次可直接复用；但 -uid/-token 是临时覆盖，不写回文件，
	// 否则会把账号 A 的 uid 写到账号 B 的凭据里
	if a.uidOverride == "" {
		defer func() {}()
	}
	a.cred.ChainJSON = chain
	a.cred.Address = full
	a.cred.ServerID = serverID
	a.cred.ServerCode = a.serverCode
	if a.uidOverride == "" { // 不把临时覆盖的凭据写回文件
		_ = naccount.SaveCredential(a.cred)
	}

	var uidNum int64
	fmt.Sscanf(uid, "%d", &uidNum)

	// 从链里解出身份（dial 需要）
	tID := time.Now()
	identity, ierr := identityFromChain(chain, a.displayName)
	if ierr != nil {
		return nil, ierr
	}
	fmt.Printf("  · %-26s %6d ms\n", "解析登录链身份", time.Since(tID).Milliseconds())

	if savePath := os.Getenv("NC_SAVE_CHAIN"); savePath != "" {
		keyDER, kerr := x509.MarshalPKCS8PrivateKey(key)
		if kerr == nil {
			payload := map[string]any{
				"chain": chain, "address": full, "uid": uidNum,
				"display_name": a.displayName,
				"identity": map[string]any{
					"DisplayName": identity.DisplayName, "Identity": identity.Identity,
					"XUID": identity.XUID, "TitleID": identity.TitleID,
				},
				"key_pem": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
			}
			if b, jerr := json.MarshalIndent(payload, "", "  "); jerr == nil {
				_ = os.WriteFile(savePath, b, 0o600)
				fmt.Printf("  已保存登录链到 %s\n", savePath)
				if os.Getenv("NC_SAVE_CHAIN_ONLY") != "" {
					fmt.Println("  （只取链，不连服务器）")
					os.Exit(0)
				}
			}
		}
	}
	fmt.Println("  正在连接服务器...")
	tDial := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := dial.Dial(ctx, dial.Options{
		Address: full, Identity: identity, ClientKey: key,
		ChainData: chain, Timeout: 60 * time.Second,
		BotComponent:  a.bunkerBotComponent,
		AutoHeartbeat: true, UID: uidNum,
		ForceSpawnInit: true, SkipMCPCheck: true,
		AutoSubChunk: !a.noSubChunk, PlayDelay: 0,
		FullPackets: dial.Bool(a.fullPackets), FullRiskyPackets: a.fullRisky,
		PacketDelay: 150 * time.Millisecond,
		Trace:       os.Getenv("NC_TRACE") != "",
		DumpPath:    os.Getenv("NC_DUMP"),
		Logf: func(f string, args ...any) {
			// 失败命令：tickingarea 的非致命失败一律不打；
			// 其它失败只在 -feedback 调试时显示，避免打断进度条
			if strings.HasPrefix(f, "[fail]") {
				msg := fmt.Sprintf(f, args...)
				if strings.Contains(msg, "tickingarea") {
					return
				}
				// 失败样本落盘：设 NC_LOG_FAIL=<文件> 就能事后看是哪几条命令
				// 被服务端拒了。原先只在 -feedback 时打到终端，导入期间又被
				// quiet 吞掉，结果日志只剩「失败 126 条」这种数字，无从下手。
				if fp := os.Getenv("NC_LOG_FAIL"); fp != "" {
					if fh, err := os.OpenFile(fp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
						fmt.Fprintln(fh, msg)
						fh.Close()
					}
				}
				// 导入/导出期间绝不打印失败行：会插进进度条里刷屏
				if a.quiet {
					return
				}
				if a.feedback {
					fmt.Print("  " + msg + "\n")
				}
				return
			}
			if os.Getenv("NC_LOG_NET") != "" {
				fmt.Print("  [net] " + fmt.Sprintf(f, args...) + "\n")
			}
		},
	})
	if err != nil {
		return nil, fmt.Errorf("连接失败：%w", err)
	}
	fmt.Printf("  · %-26s %6d ms\n", "连接服务器(握手)", time.Since(tDial).Milliseconds())
	return conn, nil
}

// ensureKey 保证本地有客户端私钥
func (a *App) ensureKey() (*ecdsa.PrivateKey, error) {
	if a.key != nil {
		return a.key, nil
	}
	path := naccount.KeyPath()
	if k, err := auth.LoadKey(path); err == nil {
		a.key = k
		return k, nil
	}
	k, err := auth.GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("生成私钥失败：%w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = auth.SaveKey(path, k)
	}
	a.key = k
	return k, nil
}

// close 关闭连接
func (a *App) close() {
	if a.conn != nil {
		_ = a.conn.Close()
	}
}

// ---- 命令行 ----

// info 只在非静默时打印。导入/导出期间 quiet=true，
// 终端上只保留那一行动态进度条，避免刷屏和打断进度行。
func (a *App) info(format string, args ...any) {
	if a.quiet {
		return
	}
	fmt.Printf(format, args...)
}

// startMemStats 定期打印内存与协程统计（-memstats 1m 之类）。
//
// 为什么要它：4 小时挂机实测 RSS 从 30MB 爬到 112MB，
// 光看 RSS 分不清是 Go 堆、还是协程/缓存泄漏，必须看 HeapAlloc 与 Goroutine 数。
func (a *App) startMemStats() {
	if a.memStats <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(a.memStats)
		defer t.Stop()
		start := time.Now()
		for range t.C {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			fmt.Printf("[mem] %v  HeapAlloc=%.1fMB HeapInuse=%.1fMB Sys=%.1fMB Objects=%d GC=%d Goroutines=%d\n",
				time.Since(start).Round(time.Second),
				float64(m.HeapAlloc)/(1<<20), float64(m.HeapInuse)/(1<<20),
				float64(m.Sys)/(1<<20), m.HeapObjects, m.NumGC, runtime.NumGoroutine())
		}
	}()
}

// startWatchdog 交互模式下的连接看门狗。
//
// 背景：挂机时连接被服务端悄悄断掉（socket 没了），REPL 仍在读 stdin，
// 进程活着但实际早离线 -- 实测挂了 100 分钟后 CPU 完全静止才发现。
// 这里每 20 秒查一次：连接标记死掉，或 150 秒没收到任何包，就重连。
// 导入期间不插手（导入自己有 dead/idle 检测和断点续传）。
func (a *App) startWatchdog() {
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		lastKa := time.Now()
		for range t.C {
			if a.quitting.Load() {
				continue
			}
			// 空闲保活：服务端对「不动的客户端」大概 15~20 分钟就会静默断开，
			// 每 5 分钟发一条无害命令，让会话保持活跃（不用发 PlayerAuthInput，
			// 那个在租赁服上会直接掉线）。
			if !a.busy.Load() && time.Since(lastKa) >= 5*time.Minute {
				if c := a.conn; c != nil && !c.Dead() {
					_ = c.SendCommand("list")
					lastKa = time.Now()
				}
			}
			// 导入期间也要查静默：导入时命令一条接一条发，
			// 静默超过 60 秒基本可以断定已经被服务端踢了。
			// 原来这里直接 continue，导致「机器人早已不在服里、nc 却毫无反应」--
			// 因为服务端静默断开时 Dead() 不会变 true，只有 IdleFor() 能看出来。
			if a.busy.Load() {
				c := a.conn
				if c == nil {
					continue
				}
				if idle := c.IdleFor(); idle > 30*time.Second && !c.Dead() {
					fmt.Printf("\a\n  ==============================================\n")
					fmt.Printf("  导入期间连接静默 %v -- 判定已被踢下线\n", idle.Round(time.Second))
					fmt.Printf("     标记断开，让导入退出并保存断点，随后自动重连续导\n")
					fmt.Printf("  ==============================================\n")
					c.MarkDead()
					if markBatchSilentDisconnect() {
						fmt.Println("  [批量恢复] 已记录：批量执行中因服务器静默断开；重连成功后将自动续导当前栋。")
					}
				}
				continue
			}
			c := a.conn
			if c == nil {
				continue
			}
			dead := c.Dead()
			idle := c.IdleFor()
			if !dead && idle < 60*time.Second {
				continue
			}
			// 导入/导出任务正在进行（例如断线后的退避重试阶段，busy 已经置回 false，
			// 但任务还活着）：重连交给任务自己的重试逻辑，看门狗不要抢。
			// 两边各连一次会在几秒内连续握手两次，服务端直接限流（握手 60s 超时），
			// 恢复反而更慢。
			if importRunning() {
				// busy 可能在任务间极短空档或重试收尾时暂时为 false，但批量仍在执行。
				// 只有连接尚未标记 dead、却已静默超时，才补记为“服务器静默断开”。
				if !dead && idle >= 60*time.Second && markBatchSilentDisconnect() {
					fmt.Println("  [批量恢复] 已记录：批量执行中因服务器静默断开；重连成功后将自动续导当前栋。")
				}
				continue
			}
			fmt.Printf("\a\n  ==============================================\n")
			fmt.Printf("  连接已断（dead=%v 静默 %v），开始重连...\n", dead, idle.Round(time.Second))
			fmt.Printf("  ==============================================\n")
			if err := a.reconnect(); err != nil {
				fmt.Printf("  重连失败：%v\n", err)
				fmt.Println("  进程继续运行；可输入 reconnect 再试，或 quit 退出")
				time.Sleep(60 * time.Second)
				continue
			}
			fmt.Println("  已重连，可以继续操作")
			// 只有当导入任务是被异常断开打断的，才自动续导；
			// 仅仅是残留一份没导完的断点不触发（那是用户自己没继续）。
			autoResumed := false
			if a.resumePending.Load() && shouldAutoResume(true, loadCheckpoint(), a.serverCode) && !a.busy.Load() {
				a.resumePending.Store(false)
				fmt.Println("  (restart) 导入任务被异常断开，自动续导...")
				// 必须放后台：cmdReload1 会一直跑到导入结束（可能几十分钟），
				// 同步执行会把看门狗堵住 -- 导入期间就没人检测「静默踢线」了，
				// 机器人对着已断的会话空发一路，看起来像在导、实际全丢。
				if !a.startImport("自动续导", func() error {
					if err := a.cmdReload1(nil); err != nil {
						fmt.Printf("  自动续导失败：%v\n", err)
						fmt.Println("     可以手动输入 reload1 再试")
						return err
					}
					return nil
				}) {
					// 旧任务还没完全退出（beginTask 失败）：保留标记，下一轮看门狗再试
					a.resumePending.Store(true)
				} else {
					autoResumed = true
				}
			}
			// reconnect 和后续日志是在看门狗 goroutine 里打印的，不经过 REPL 的
			// 下一轮循环；如果此时空闲，必须主动补回 nc>。否则输入光标会停在
			// “已重连，可以继续操作”下一行，命令能用但界面像卡死一样没有提示符。
			// 有导入接管时由任务自己的完成/停止路径负责提示符，不能重复打印。
			if !autoResumed && !a.busy.Load() && !importRunning() {
				uiPrompt("  \x1b[32mnc>\x1b[0m ")
			}
		}
	}()
}

// repl 交互命令循环
func (a *App) repl() {
	// 启动只给最短提示，完整列表看 help。
	//
	// 原来这里印 5 行，和 help 的内容互相矛盾（help 多了 restart/reload1，
	// 两边都没写 stop）。现在只留一句指向 help，避免两处不同步。
	fmt.Println("  输入 \x1b[36mhelp\x1b[0m 看全部命令；以 / 开头的行会当成游戏命令直接发出去")
	fmt.Println()
	for {
		if a.eof {
			// 输入流已结束：直接退出，绝不空转（空转会在 EOF 上无限打提示符，几秒写出 GB 级日志）
			fmt.Println()
			return
		}
		uiPrompt("  \x1b[32mnc>\x1b[0m ")
		line := strings.TrimSpace(a.ask())
		uiPromptDone()
		if a.eof {
			fmt.Println()
			return
		}
		if line == "" {
			continue
		}
		fields := splitArgs(line)
		if len(fields) == 0 {
			continue
		}
		// 直接输入 MC 命令：发出去并显示服务端返回
		if strings.HasPrefix(line, "/") {
			// 用户 MC 命令要能看到服务端回执：只在执行这类命令时临时
			// 打开 gamerule sendcommandfeedback，做完恢复 false。
			a.withServerFeedback(func() {
				a.runMCCommand(strings.TrimPrefix(line, "/"))
			})
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "quit", "exit", "q":
			a.quitting.Store(true)
			fmt.Println("  再见")
			return
		case "help", "?":
			replHelp()
		case "status":
			a.printStatus()
		case "openctr":
			// openctr <x> <y> <z> [方块名]
			// 实测「点击能不能打开容器」--返回窗口 ID 就说明能，
			// 这是改名/附魔正规链路（铁砧 + ItemStackRequest）的前提。
			a.cmdOpenContainer(fields[1:])
		case "signvar":
			a.cmdSignVar(fields[1:])
		case "signprism":
			a.cmdSignPrism(fields[1:])
		case "simdead":
			// 排障用：把当前连接标记成已断开，验证导入的重连逻辑
			a.conn.MarkDead()
			fmt.Println("  已把连接标记为断开（下次导入会自动重连）")
		case "reload", "补导":
			if importRunning() || a.busy.Load() {
				fmt.Println("  有导入任务正在进行，先 stop 再补导")
				break
			}
			if err := a.runReload(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "restart":
			// restart —— 用上次的服务器和账号重新进服，一个词就够
			if err := a.cmdRestart(); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "reconnect":
			// 手动重连（排障用）。导入进行中由任务自己负责重连，
			// 这里强行插一脚会把任务正在用的会话掐掉。
			if importRunning() || a.busy.Load() {
				fmt.Println("  有导入任务正在进行，先 stop 再手动重连")
				break
			}
			if err := a.reconnect(); err != nil {
				fmt.Println("  重连失败:", err)
			}
		case "say":
			// 用聊天入口发一句话（以 / 开头时相当于尝试用聊天执行命令）
			if len(fields) >= 2 {
				raw := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
				if err := a.conn.Say(raw); err != nil {
					fmt.Println("  发言失败:", err)
				} else {
					fmt.Printf("  已发言：%s\n", raw)
					time.Sleep(1500 * time.Millisecond)
				}
			}
		case "cmd":
			// 直接发一条命令，打印回执情况（排障用）
			if len(fields) >= 2 {
				raw := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
				before, bf := a.conn.CmdEcho(), a.conn.CmdFail()
				if err := a.conn.SendCommand(raw); err != nil {
					fmt.Println("  发送失败:", err)
				} else {
					time.Sleep(1200 * time.Millisecond)
					fmt.Printf("  已发送：%s  回执 +%d  失败 +%d\n",
						raw, a.conn.CmdEcho()-before, a.conn.CmdFail()-bf)
				}
			}
		case "load":
			// 旧 load/16x8x16 实验算法已删除；唯一公开入口 load 调用标准导入实现
			// （内部函数保留历史名 cmdLoad1/runLoad1）。load1 公开别名已移除。
			args := append([]string(nil), fields[1:]...)
			a.startImport("load1 "+strings.Join(args, " "), func() error { return a.cmdLoad1(args) })
		case "stop", "停止":
			// 中止正在进行的导入；机器人仍在游戏内，连接不受影响
			a.stopImport()
		case "reload1", "续导":
			// 读磁盘断点，把上一份任务接着导完（不重头来）。
			// 和 load 一样放后台：否则 REPL 被占住（stop 打不进去），
			// 也挡不住另一个后台导入同时跑（两份任务会互相覆盖断点）。
			args := append([]string(nil), fields[1:]...)
			a.startImport("reload1 "+strings.Join(args, " "), func() error { return a.cmdReload1(args) })
		case "structpush":
			if err := a.cmdStructPush(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "movep":
			for i := 0; i < 3; i++ {
				if err := a.conn.SendMovePlayerOnce(); err != nil {
					fmt.Println("  " + err.Error())
					break
				}
				time.Sleep(120 * time.Millisecond)
			}
			fmt.Println("  已发 3 次 MovePlayer")
		case "tickmin":
			// 完全照 Fatalder 的最小 AuthInput 发两条
			for i := 0; i < 2; i++ {
				if err := a.conn.SendMinimalAuthInput(); err != nil {
					fmt.Println("  " + err.Error())
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
			fmt.Println("  已发 2 次最小 AuthInput")
		case "tick":
			// 单独发一次完整 PlayerAuthInput，用来判断它本身会不会被踢
			for i := 0; i < 3; i++ {
				if err := a.conn.SendAuthTickOnce(); err != nil {
					fmt.Println("  " + err.Error())
					break
				}
				time.Sleep(120 * time.Millisecond)
			}
			fmt.Println("  已发 3 次 AuthInput")
		case "moveloop":
			// 对照实验：按同样的频率发 MovePlayer（不是 AuthInput），
			// 用来区分「断链是 AuthInput 内容问题」还是「高频发包本身有问题」。
			{
				rounds := 40
				if len(fields) > 1 {
					if v, err := strconv.Atoi(fields[1]); err == nil && v > 0 {
						rounds = v
					}
				}
				x, y, z := a.conn.Position()
				fmt.Printf("  原地发 MovePlayer：%.2f %.2f %.2f，共 %d 次\n", x, y, z, rounds)
				failAt := 0
				for i := 0; i < rounds; i++ {
					if err := a.conn.SendMoveLoopOnce(); err != nil {
						failAt = i + 1
						fmt.Printf("  第 %d 次失败：%s\n", i+1, err.Error())
						break
					}
					time.Sleep(dial.AuthLoopInterval())
				}
				if failAt == 0 {
					fmt.Printf("  %d 次全部发出\n", rounds)
				}
				time.Sleep(2 * time.Second)
				msg4, ok4, _, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout())
				if ok4 {
					fmt.Println("  连接存活：" + msg4)
				} else {
					fmt.Println("  连接已断（无回执）")
				}
			}
		case "aievent":
			// 探测 AI 伙伴支持哪些事件：aievent <module> <event> [k=v ...]
			if len(fields) < 3 {
				fmt.Println("  用法: aievent <module> <event> [k=v ...]   例如 aievent aiCommand PlaceBlockEvent")
				break
			}
			payload := map[string]any{}
			for _, kv := range fields[3:] {
				if i := strings.IndexByte(kv, '='); i > 0 {
					payload[kv[:i]] = kv[i+1:]
				}
			}
			if err := a.conn.SendAIEvent(fields[1], fields[2], payload); err != nil {
				fmt.Println("  发送失败: " + err.Error())
			} else {
				fmt.Printf("  已发 ModEventC2S module=%s event=%s payload=%v\n", fields[1], fields[2], payload)
				time.Sleep(3 * time.Second)
				msg5, ok5, _, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout())
				if ok5 {
					fmt.Println("  连接存活：" + msg5)
				} else {
					fmt.Println("  连接已断（无回执）")
				}
			}
		case "signopen":
			// 正确姿势：贴近告示牌 -> 空手 -> 点告示牌本体 -> 等 OpenSign -> 写文本
			if err := a.cmdSignOpen(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "pbsign":
			// 复刻 PB 的告示牌写入流程（手持告示牌 + 点击垫底方块 -> 再注入 NBT）
			if err := a.cmdPBSign(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "cbprobe":
			// cbprobe <x> <y> <z> [命令文本]
			// 复现 v5.6 的命令方块写入流程，区分「包不可用」和「批量导入缺前提」
			a.cmdCBProbe(fields[1:])
		case "testitem":
			// 验证容器方块实体 NBT 能否写带 NBT 的物品（改名/附魔）
			if err := a.cmdTestItem(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "testsignhere":
			// 在机器人脚下摆告示牌并写文字（验证导入通道能否写告示牌）
			if err := a.cmdTestSignHere(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "gamestart", "开局上报":
			if a.cred == nil || a.cred.UID == "" {
				fmt.Println("  还没登录")
			} else {
				gp := naccount.GameStartPayload(a.cred.ServerID, a.serverCode, "", "", 1)
				for _, mth := range []string{"GameStart", "game_start", "StartGame", "GameStarted"} {
					out, err := naccount.LinkSendGameStart(a.cred.UID, a.cred.Token, mth, gp, 0)
					if err != nil {
						fmt.Printf("  %-12s %v\n", mth, err)
						continue
					}
					s := out
					if len(s) > 200 {
						s = s[:200]
					}
					fmt.Printf("  %-12s %s\n", mth, s)
				}
			}
		case "anticheat", "反作弊探测":
			if a.cred == nil || a.cred.UID == "" {
				fmt.Println("  还没登录（先登录再试）")
			} else {
				st, resp, err := naccount.AnticheatProbe(a.cred.UID, a.cred.Token, nil)
				if err != nil {
					fmt.Println("  " + err.Error())
				} else {
					fmt.Printf("  HTTP %d  响应 %d hex 字符\n", st, len(resp))
					if len(resp) > 300 {
						fmt.Println("    前 300: " + resp[:300])
					} else {
						fmt.Println("    " + resp)
					}
				}
			}
		case "signab", "告示牌实验":
			if err := a.cmdSignAB(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "testsign":
			// 验证导入通道能否写告示牌文字：testsign <x> <y> <z> <文字>
			if err := a.cmdTestSign(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "aiexec":
			// 用 aiCommand/ExecuteCommandEvent 发一条命令（绕过标准 CommandRequest）
			//
			//  必须用原始行文本，不能用 splitArgs 的结果：
			// splitArgs 会把引号吃掉，导致带 JSON 的命令（replaceitem 的组件、
			// 带空格的自定义名）发出去时变成 {minecraft:custom_name:名字} -- 服务端直接判语法错。
			// 实测：文件里 4 个双引号，经 splitArgs 后剩 0 个。
			cmd := strings.TrimSpace(strings.TrimPrefix(line, "aiexec"))
			if cmd == "" {
				fmt.Println("  用法: aiexec <命令原文（可含引号）>")
				break
			}
			if err := a.conn.SendAICommandRaw(cmd); err != nil {
				fmt.Println("  发送失败: " + err.Error())
			} else {
				fmt.Println("  已发 aiCommand/ExecuteCommandEvent: " + cmd)
			}
		case "authloop":
			// 原地不动、纯按 20Hz 发 AuthInput，用来区分「格式问题」还是「时序问题」。
			{
				rounds := 40
				if len(fields) > 1 {
					if v, err := strconv.Atoi(fields[1]); err == nil && v > 0 {
						rounds = v
					}
				}
				x, y, z := a.conn.Position()
				a.conn.SeedAuthTick(dial.AuthTickStartValue())
				fmt.Printf("  原地发 AuthInput：%.2f %.2f %.2f，共 %d 次（20Hz）\n", x, y, z, rounds)
				failAt := 0
				for i := 0; i < rounds; i++ {
					if err := a.conn.SendAuthAt(x, y, z, 0, 0); err != nil {
						failAt = i + 1
						fmt.Printf("  第 %d 次发送失败：%s\n", i+1, err.Error())
						break
					}
					time.Sleep(dial.AuthLoopInterval())
				}
				if failAt == 0 {
					fmt.Printf("  %d 次全部发出\n", rounds)
				}
				time.Sleep(2 * time.Second)
				msg3, ok3, _, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout())
				if ok3 {
					fmt.Println("  连接存活：" + msg3)
				} else {
					fmt.Println("  连接已断（无回执）")
				}
			}
		case "authhere":
			// 可用 NC_AUTH_POS="x y z" 指定坐标：
			// 用途是把「服务端拽我们回去的那个坐标」原样发回去，
			// 验证「AuthInput 被杀是因为坐标与服务端不一致」这个假设。
			if v := strings.TrimSpace(os.Getenv("NC_AUTH_POS")); v != "" {
				parts := strings.Fields(strings.ReplaceAll(v, ",", " "))
				if len(parts) == 3 {
					px, e1 := strconv.ParseFloat(parts[0], 64)
					py, e2 := strconv.ParseFloat(parts[1], 64)
					pz, e3 := strconv.ParseFloat(parts[2], 64)
					if e1 == nil && e2 == nil && e3 == nil {
						fmt.Printf("  按服务端坐标发 AuthInput：%.2f %.2f %.2f\n", px, py, pz)
						if err := a.conn.SendAuthAt(px, py, pz, 0, 0); err != nil {
							fmt.Println("  发送失败:", err)
						} else {
							fmt.Println("  已发出")
						}
						time.Sleep(2 * time.Second)
						msgS, okS, _, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout())
						if okS {
							fmt.Println("  连接存活：" + msgS)
						} else {
							fmt.Println("  连接已断（无回执）")
						}
						break
					}
				}
			}
			// 不再依赖 /tp 回执（这服经常不回），直接用自己的坐标发 AuthInput。
			x, y, z := a.conn.Position()
			fmt.Printf("  按本地坐标发 AuthInput：%.2f %.2f %.2f\n", x, y, z)
			if err := a.conn.SendAuthAt(x, y, z, 0, 0); err != nil {
				fmt.Println("  " + err.Error())
				break
			}
			time.Sleep(3 * time.Second)
			msg2, ok2, _, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout())
			if ok2 {
				fmt.Println("  发完 AuthInput 后连接还活着：" + msg2)
			} else {
				fmt.Println("  发完 AuthInput 后没回执（大概率已断链）")
			}
		case "authpos":
			if len(fields) < 4 {
				fmt.Println("  用法：authpos <x> <y> <z>  （发一次 PlayerAuthInput 到该坐标，随后用 /tp @s ~ ~ ~ 问服务端我们在哪）")
				break
			}
			var pf [3]float64
			for i := 0; i < 3; i++ {
				if v, err := strconv.ParseFloat(fields[i+1], 64); err == nil {
					pf[i] = v
				}
			}
			if err := a.conn.SendAuthAt(pf[0], pf[1], pf[2], 0, 0); err != nil {
				fmt.Println("  " + err.Error())
				break
			}
			fmt.Printf("  已发 AuthInput @ %.1f %.1f %.1f\n", pf[0], pf[1], pf[2])
			time.Sleep(time.Second)
			if msg, ok, _, _ := a.conn.SendCommandResult("tp @a ~ ~ ~", dial.CmdTimeout()); ok {
				fmt.Println("  服务端认为我们在：" + msg)
			} else {
				fmt.Println("  （/tp @s ~ ~ ~ 没有回执）")
			}
		case "tpwait":
			if len(fields) < 4 {
				fmt.Println("  用法：tpwait <x> <y> <z> [超时秒]")
				break
			}
			var tf [3]float64
			for i := 0; i < 3; i++ {
				if v, err := strconv.ParseFloat(fields[i+1], 64); err == nil {
					tf[i] = v
				}
			}
			to := 90
			if len(fields) >= 5 {
				if n, err := strconv.Atoi(fields[4]); err == nil && n > 0 {
					to = n
				}
			}
			if err := a.conn.MoveNear(tf[0], tf[1], tf[2], time.Duration(to)*time.Second); err != nil {
				fmt.Println("  " + err.Error())
			} else {
				x, y, z := a.conn.Position()
				fmt.Printf("  已到位 %.1f %.1f %.1f\n", x, y, z)
			}
		case "rtid":
			if len(fields) < 2 {
				fmt.Println("  用法：rtid <方块名> [key=value ...]")
				break
			}
			name := fields[1]
			if !strings.Contains(name, ":") {
				name = "minecraft:" + name
			}
			states := map[string]any{}
			for _, kv := range fields[2:] {
				if i := strings.IndexByte(kv, '='); i > 0 {
					k := kv[:i]
					v := kv[i+1:]
					if n, err := strconv.Atoi(v); err == nil {
						states[k] = int32(n)
					} else if v == "true" || v == "false" {
						states[k] = v == "true"
					} else {
						states[k] = v
					}
				}
			}
			fmt.Printf("  %s %v -> runtimeID=%d\n", name, states, dial.BlockRuntimeIDOf(name, states))
		case "pushsign":
			if err := a.cmdPushSign(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "signpb":
			if err := a.cmdSignPB(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "fixitems":
			if err := a.cmdFixItems(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "sleep":
			sec := 30
			if len(fields) >= 2 {
				if n, err := strconv.Atoi(fields[1]); err == nil && n > 0 {
					sec = n
				}
			}
			fmt.Printf("  等 %d 秒...\n", sec)
			time.Sleep(time.Duration(sec) * time.Second)
		case "waitready":
			if err := a.cmdWaitReady(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "clear":
			if err := a.cmdClear(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "inv":
			for _, l := range a.conn.InvDump() {
				fmt.Println("  " + l)
			}
		case "moveinfo":
			gd := a.conn.GameDataInfo()
			fmt.Printf("  MovementType=%d RewindHistorySize=%d ServerAuthBlockBreaking=%v\n",
				gd.MovementType, gd.RewindHistorySize, gd.ServerAuthoritativeBlockBreaking)
		case "pos":
			x, y, z := a.conn.Position()
			fmt.Printf("  位置 %.2f %.2f %.2f\n", x, y, z)
		case "structget":
			if err := a.cmdStructGet(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "export":
			// 把服务端一块区域导出成 .mcworld
			// 放后台：大区域要几分钟，期间 REPL 仍可输 stop 中止
			if err := validateExportArgs(fields[1:]); err != nil {
				devLogf("EXPORT", "INVALID_ARGS args=%q err=%v", strings.Join(fields[1:], " "), err)
				fmt.Println("  " + err.Error())
				break
			}
			a.startExport("export "+strings.Join(fields[1:], " "), func() error {
				return a.cmdExport(fields[1:])
			})
		case "setenv":
			// 实验用：动态设置环境变量（点击姿势 A/B 不用重开进程）
			if len(fields) < 2 {
				fmt.Println("  用法: setenv KEY [VALUE]（VALUE 省略 = 清空）")
				break
			}
			val := ""
			if len(fields) > 2 {
				val = strings.Join(fields[2:], " ")
			}
			if val == "" {
				os.Unsetenv(fields[1])
			} else {
				os.Setenv(fields[1], val)
			}
			fmt.Printf("  env %s=%q\n", fields[1], val)
		case "actordump":
			_ = a.cmdActorDump(fields[1:])
		case "actorwatch":
			_ = a.cmdActorWatch(fields[1:])
		case "aicmd":
			// 实验用：把命令通过「AI 命令通道」发送（导入/导出用的就是这条通道）
			raw := strings.TrimSpace(line[len("aicmd"):])
			if raw == "" {
				fmt.Println("  用法: aicmd <完整命令，不带开头的 />")
				break
			}
			if err := a.conn.SendAICommand(raw); err != nil {
				fmt.Println("  发送失败: " + err.Error())
			} else {
				fmt.Println("  已通过 AI 命令通道发送")
			}
		case "itemprobe":
			// 探测命令通道对物品 NBT/组件语法的支持（附魔/改名实验用）
			_ = a.cmdItemProbe(fields[1:])
		case "ctest":
			if err := a.cmdCTest(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "anvilmint":
			if err := a.cmdAnvilMint(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "batch":
			if err := a.cmdBatch(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		case "probe":
			// 排障：点一个方块，打印服务端回了哪些包（判定 OpenSign 通不通）
			if err := a.cmdProbe(fields[1:]); err != nil {
				fmt.Println("  " + err.Error())
			}
		default:
			fmt.Println("  不认识的命令，输入 help 看帮助")
		}
	}
}

// replHelp 命令帮助
func replHelp() {
	fmt.Println(`  load <文件> set <x> <y> <z> [速度] [--prefill=on|off]
        导入建筑到指定坐标。文件格式自动识别：
          .bdx / .schematic / .schem / .mcstructure / .mcworld / .litematic
        --prefill=off 或 --no-prefill：跳过每片 stone→air 预清空（默认开启）
        例：load 地铁.bdx set 6000 0 6000
  export <文件名> <x1> <y1> <z1> <x2> <y2> <z2> [保存目录]
      把服务端一块区域导出成 .mcworld（坐标顺序写反了会自动纠正）
      不给目录就存到程序所在目录
      例：export 我的建筑 0 64 0 63 127 63
          export 我的建筑 0 64 0 63 127 63 D:\备份
  status    显示连接与导入状态
  restart   用上次的服务器和账号重新进服，一个词就够
    reload1   续导上一份任务（读断点，从上次停下的片/区块接着导，不重头来）
    batch     实验：打开批量导入对话框，逐行排队，同一连接按顺序导入
    help      这份帮助
  quit      退出`)
}

// printStatus 打印状态
func (a *App) printStatus() {
	if a.conn == nil {
		fmt.Println("  未连接")
		return
	}
	x, y, z := a.conn.Position()
	fmt.Printf("  服号 %s  地址 %s\n", a.serverCode, a.cred.Address)
	// 连接状态：掉线时 Dead/idle 是最直接的判据
	state := "正常"
	if a.conn.Dead() {
		state = "已断开（Dead）"
	} else if idle := a.conn.IdleFor(); idle > 30*time.Second {
		state = fmt.Sprintf("静默 %v（超过 60 秒会被判定掉线）", idle.Round(time.Second))
	}
	fmt.Printf("  连接 %s\n", state)
	// 回执/失败只统计本次连接（重连后清零），这样多轮导入不会互相污染
	fmt.Printf("  位置 %.1f %.1f %.1f  回执 %d 条  失败 %d 条（本次连接）\n",
		x, y, z, a.conn.CmdEcho(), a.conn.CmdFail())
	if n := a.conn.CmdAuxFail(); n > 0 {
		fmt.Printf("  辅助命令无对象可操作 %d 条（tickingarea/清理掉落物，不计建筑放置失败）\n", n)
	}
	if a.busy.Load() {
		fmt.Println("  导入进行中")
	}
	if running, total, done, ok, fail, pending := batchSnapshot(); running || pending > 0 {
		fmt.Printf("  批量导入：运行=%v，已完成 %d/%d，成功 %d，异常 %d，待执行 %d\n", running, done, total, ok, fail, pending)
	}
	// 断点与进度文件位置。
	// 用户想清理续导进度、或者确认「任务到底记没记住」时要知道文件在哪。
	if cp := loadCheckpoint(); cp != nil {
		fmt.Printf("  断点 %s  第 %d/%d 片  方式 %s\n",
			filepath.Base(cp.File), cp.Tile-1, cp.Tiles, algoLabel(cp.Algo))
	}
	if p := tileProgressPath(); p != "" {
		fmt.Printf("  进度文件 %s\n", p)
	}
}

// cmdLoad 解析并执行导入
//
// 支持这些写法（路径带不带引号都行，坐标一律取最后三个数字）：
//
//	load C:\Program Files\Netease\GameViewer\Download\时光齿轮之战.schematic 350000 0 350000
//	load "C:\Program Files\...\x.schematic" 350000 0 350000
//	load x.bdx set 700 120 700
func (a *App) cmdLoad(args []string) error {
	// Deprecated 未使用的旧包装；公开入口只保留 load，直接调用 cmdLoad1。
	// 保留函数仅为避免外部历史调用编译失败，不属于帮助或命令路由。
	return a.cmdLoad1(args)
}

// ---- 输入 ----

// inputBOM 管道喂输入时可能带的 BOM
const inputBOM = "\ufeff"

// ask 读一行。输入流结束（管道读完/EOF）时置 a.eof 并返回空串，
// 由 REPL 判断退出 -- 否则会在 EOF 上无限打印提示符，几秒钟就能写出几 GB 日志。
func (a *App) ask() string {
	line, err := a.in.ReadString('\n')
	if err != nil {
		if line == "" {
			a.eof = true
		}
		return strings.TrimSpace(line)
	}
	return strings.TrimRight(strings.TrimPrefix(line, inputBOM), "\r\n")
}

// askPassword 读密码（Windows 下不做隐藏，保持简单可靠）
func (a *App) askPassword() string {
	return a.ask()
}

// waitWithDots 等待并打点
func waitWithDots(d time.Duration) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	deadline := time.Now().Add(d)
	for now := range t.C {
		left := int(deadline.Sub(now).Seconds())
		if left <= 0 {
			break
		}
		fmt.Printf("\r  等待中... %2d 秒", left)
	}
	fmt.Print("\r                          \r")
}

// 让 runtime 不被判为未使用（保留给后续跨平台隐藏密码用）
var _ = runtime.GOOS
var _ = json.Marshal

// acquireChain 取登录链与地址；失败时给出复用上次缓存的选项
func (a *App) acquireChain(uid, token, pub, serverID string) (string, string, error) {
	// Bunker（FunAuth）登录：能拿到 chain + bot 组件，服务端才认这类会话的方块交互
	if a.bunkerURL != "" {
		fmt.Printf("  走 Bunker 登录：%s\n", a.bunkerURL)
		bc := naccount.NewBunkerClient(a.bunkerURL)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		sess, err := bc.NewSession(ctx)
		if err != nil {
			return "", "", fmt.Errorf("Bunker 取会话失败：%w", err)
		}
		fbToken := ""
		if a.bunkerTokenFile != "" {
			if b, rerr := os.ReadFile(a.bunkerTokenFile); rerr == nil {
				fbToken = strings.TrimSpace(string(b))
			}
		}
		resp, err := bc.Login(ctx, sess, naccount.BunkerLoginRequest{
			UserName:        a.bunkerUser,
			Password:        a.bunkerPass,
			FBToken:         fbToken,
			ServerCode:      serverID,
			ServerPassword:  a.serverPass,
			ClientPublicKey: pub,
		})
		if err != nil {
			return "", "", fmt.Errorf("Bunker 登录失败：%w", err)
		}
		a.bunkerBotComponent = resp.BotComponentInt64()
		fmt.Printf("  Bunker 登录成功，bot 组件 %d 个，地址 %s\n", len(a.bunkerBotComponent), resp.RentalServerIP)
		addr := resp.RentalServerIP
		if a.addrOverride != "" {
			addr = a.addrOverride
		}
		return resp.ChainInfo, addr, nil
	}

	// 节点列表提前并发拉取（和取地址同时进行），避免 link 握手前多等一个 HTTP RTT。
	naccount.PrefetchLinkHosts()
	// 每一步都打印耗时，方便定位到底慢在哪一段。
	prevHook := naccount.StepHook
	naccount.StepHook = func(e naccount.StepEvent) {
		note := ""
		if e.Note != "" {
			note = "  " + e.Note
		}
		fmt.Printf("  · %-26s %6d ms%s\n", e.Name, e.Dur.Milliseconds(), note)
	}
	defer func() { naccount.StepHook = prevHook }()

	// 「换链」和「取地址」是两个独立的 HTTP 请求，串行做等于白等一个 RTT。
	// 先并发发起取地址，再去换链，最后统一收结果（失败时结果丢弃即可）。
	type enterResult struct {
		host string
		err  error
	}
	enterCh := make(chan enterResult, 1)
	if a.addrOverride == "" {
		go func() {
			addr, aerr := naccount.EnterServer(serverID, uid, token, a.serverPass)
			if aerr != nil {
				enterCh <- enterResult{err: aerr}
				return
			}
			enterCh <- enterResult{host: fmt.Sprintf("%s:%d", addr.Host, addr.Port)}
		}()
	}

	fmt.Println("  正在获取登录链...")
	chain, err := naccount.Chain(uid, token, pub, a.displayName, serverID)
	if err == nil {
		if a.addrOverride != "" {
			fmt.Printf("  （用 -addr 覆盖：%s）\n", a.addrOverride)
			return chain, a.addrOverride, nil
		}
		fmt.Println("  正在获取服务器地址...")
		er := <-enterCh
		if er.err != nil {
			return "", "", fmt.Errorf("取地址失败：%w", er.err)
		}
		fmt.Printf("  地址 %s\n", er.host)
		return chain, er.host, nil
	}

	// 换链失败：能复用缓存就复用
	cachedChain := a.cred.ChainJSON
	cachedAddr := a.cred.Address
	if cachedChain != "" && cachedAddr != "" && a.cred.ServerID == serverID {
		fmt.Printf("  换链失败（%v）\n", err)
		fmt.Printf("  上次的链与地址还在：%s\n", cachedAddr)
		if a.autoMode {
			// 自动重连里绝不能问人：问了就会把用户的下一行输入吃掉，
			// 表现为「不认识的命令」+ 连接一直起不来。
			fmt.Println("  自动重连：直接复用缓存的链（不询问）")
			return cachedChain, cachedAddr, nil
		}
		fmt.Print("  直接复用？（Y/n）：")
		ans := strings.ToLower(strings.TrimSpace(a.ask()))
		if ans == "" || ans == "y" || ans == "yes" {
			fmt.Println("  使用缓存的链")
			return cachedChain, cachedAddr, nil
		}
	}
	return "", "", fmt.Errorf("换链失败：%w（可稍后重试；也可能是接口限流）", err)
}

// identityFromChain 从登录链里取出最后一段的身份信息
func identityFromChain(chainJSON, displayName string) (*auth.IdentityData, error) {
	var ch struct {
		Chain []string `json:"chain"`
	}
	if err := json.Unmarshal([]byte(chainJSON), &ch); err != nil {
		return nil, fmt.Errorf("链格式不对：%w", err)
	}
	if len(ch.Chain) == 0 {
		return nil, fmt.Errorf("链是空的")
	}
	id, err := auth.ParseIdentity(ch.Chain[len(ch.Chain)-1])
	if err != nil {
		return nil, fmt.Errorf("链里的身份解析失败：%w", err)
	}
	if displayName != "" {
		id.DisplayName = displayName
	}
	return id, nil
}

// randomBotName 生成游客机器人名：ncbot + 3 位随机字母或数字
func randomBotName() string {
	const charset = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "ncbot000"
	}
	for i := range b {
		b[i] = charset[int(b[i])%len(charset)]
	}
	return "ncbot" + string(b)
}

// askRealName 引导用户输入自己的实名信息并校验
//
// 只保存在本机（%APPDATA%\a\cred.json），用于注册时上报；
// 号码本身不打印，只显示打码后的样子。
func (a *App) askRealName() error {
	// 已经录过就直接用
	if a.cred != nil && a.cred.RealNameName != "" && a.cred.RealNameID != "" {
		fmt.Printf("  使用已录入的实名：%s（%s）\n",
			naccount.MaskName(a.cred.RealNameName), naccount.MaskID(a.cred.RealNameID))
		return nil
	}
	fmt.Println("  网易要求实名认证，请输入你自己的实名信息：")
	fmt.Print("  真实姓名：")
	name := strings.TrimSpace(a.ask())
	if name == "" {
		return fmt.Errorf("姓名为空，无法注册")
	}
	for attempt := 0; attempt < 3; attempt++ {
		fmt.Print("  身份证号（仅本机保存）：")
		id := strings.TrimSpace(a.ask())
		if err := naccount.ValidateIDCard(id); err != nil {
			fmt.Printf("  %v，请重新输入\n", err)
			continue
		}
		if a.cred == nil {
			a.cred = &naccount.Credential{}
		}
		a.cred.RealNameName = name
		a.cred.RealNameID = strings.ToUpper(id)
		fmt.Printf("  已录入实名：%s（%s）\n",
			naccount.MaskName(name), naccount.MaskID(strings.ToUpper(id)))
		return nil
	}
	return fmt.Errorf("身份证号校验没通过")
}

// isChinaMobile 简单的中国大陆手机号格式校验
func isChinaMobile(s string) bool {
	if len(s) != 11 || s[0] != '1' {
		return false
	}
	if s[1] < '3' || s[1] > '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// bindPhone 引导绑定手机号（发码 -> 输码 -> 提交）
func (a *App) bindPhone(acc *naccount.Accounts) error {
	fmt.Print("  手机号：")
	mobile := strings.TrimSpace(a.ask())
	if !isChinaMobile(mobile) {
		return fmt.Errorf("手机号格式不对")
	}
	ok, msg, err := naccount.SendBindSMS(acc, mobile)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s", msg)
	}
	fmt.Println("  验证码已发送")
	fmt.Print("  短信验证码：")
	code := strings.TrimSpace(a.ask())
	return naccount.BindPhone(acc, mobile, code)
}

// retryPolicy 重试策略：把等待过程打到终端
func (a *App) retryPolicy() naccount.RetryPolicy {
	p := naccount.DefaultRetryPolicy()
	if a.retryMax > 0 {
		p.MaxAttempts = a.retryMax
	}
	if a.retryWait > 0 {
		p.Wait = a.retryWait
	}
	p.OnRetry = func(attempt int, err *naccount.APIError, wait time.Duration) {
		fmt.Println()
		fmt.Printf("  第 %d 次失败：%s\n", attempt, err.FriendlyMessage())
		hint := ""
		if runtime.GOOS == "windows" {
			hint = "，Ctrl+C 可中断"
		}
		fmt.Printf("  将等待 %s 后自动重试（最多 %d 次%s）\n",
			humanWait(wait), p.MaxAttempts, hint)
	}
	p.OnTick = func(left time.Duration) {
		if left <= 0 {
			fmt.Printf("\r  重试中...%-30s\n", "")
			return
		}
		fmt.Printf("\r  等待重试... %s   ", humanWait(left))
	}
	return p
}

// humanWait 时长格式化
func humanWait(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	return fmt.Sprintf("%d 分 %d 秒", int(d/time.Minute), int((d%time.Minute)/time.Second))
}

// promptAction 遇到「需要用户去做点什么」的反馈时，把要做的动作摆在终端上，
// 用户完成后按回车，程序再继续。
func (a *App) promptAction(title string, steps []string, tips string) {
	fmt.Println()
	fmt.Println("  +- 需要你操作 --------------------------------")
	fmt.Printf("  | %s\n", title)
	for _, l := range steps {
		fmt.Printf("  |   %s\n", l)
	}
	if tips != "" {
		fmt.Printf("  | 说明：%s\n", tips)
	}
	fmt.Println("  +--------------------------------------------")
	fmt.Print("  做完后直接按回车继续（输入 q 放弃）：")
	if strings.ToLower(strings.TrimSpace(a.ask())) == "q" {
		fmt.Println("  已放弃")
		os.Exit(0)
	}
	fmt.Println()
}

// waitChannelReady 等命令通道可用
//
// 实测：刚进服后 1~2 分钟内发出的命令服务端不回执，导入会静默失败。
// 判断方式：发一条无害的 gamerule，看是否收到回执或失败计数变化
// （不依赖服务端权限表，也不做 OP 检测）。
func (a *App) waitChannelReady() {
	fmt.Println("  等待命令通道就绪...")
	deadline := time.Now().Add(4 * time.Minute)
	for time.Now().Before(deadline) {
		beforeFail, beforeEcho := a.conn.CmdFail(), a.conn.CmdEcho()
		_ = a.conn.SendCommand("gamerule sendcommandfeedback false")
		time.Sleep(1500 * time.Millisecond)
		if a.conn.CmdFail() > beforeFail || a.conn.CmdEcho() > beforeEcho {
			fmt.Println("  命令通道已就绪")
			return
		}
	}
	fmt.Println("  4 分钟没等到命令回执，继续执行（导入可能不生效）")
}

// multiFlag 支持重复出现的字符串参数
type multiFlag []string

// String 实现 flag.Value
func (m *multiFlag) String() string { return strings.Join(*m, ", ") }

// Set 实现 flag.Value
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// parseLoadSpec 解析 "<文件>@x,y,z" 或 "<文件>@x,y,z,w,h,l"
//
// 后一种表示只导入文件里的 wxhxl 一块（超大建筑分段导入）。
func parseLoadSpec(spec string) (string, [3]int, [3]int) {
	var origin, size [3]int
	path := spec
	if i := strings.LastIndex(spec, "@"); i > 0 {
		path = spec[:i]
		parts := strings.Split(spec[i+1:], ",")
		nums := make([]int, 0, 6)
		for _, part := range parts {
			var v int
			if c, _ := fmt.Sscanf(strings.TrimSpace(part), "%d", &v); c == 1 {
				nums = append(nums, v)
			}
		}
		if len(nums) >= 3 {
			origin = [3]int{nums[0], nums[1], nums[2]}
		}
		if len(nums) >= 6 {
			size = [3]int{nums[3], nums[4], nums[5]}
		}
	}
	return path, origin, size
}

// runLoad 是已下线的旧版分片导入实现，当前没有调用者。
// 保留源码仅供历史对照，不要把它当成 load / -load 的现行实现；
// 现行入口是 cmdLoad1/runLoad1，启动直接导入 -load 也走 cmdLoad1。
// 自动分段导入的片大小（XxYxZ）。
//
// 一切导入都切片进行：单片 128x64x128 = 1,048,576 格，
// 索引数组只有 4MB，大文件也不会把内存打爆。
const (
	tileW = 128
	tileH = 64
	tileL = 128
)

func (a *App) runLoad(path string, origin [3]int) error {
	// 导入全程静默：终端只允许那一条进度条
	prevQuiet := a.quiet
	a.quiet = true
	defer func() { a.quiet = prevQuiet }()
	a.loadingFile = path
	// 先探一下尺寸（.schematic/.schem 只读不建索引）
	if info, err := building.OpenStat(path); err == nil && info.Width > 0 {
		total := int64(info.Width) * int64(info.Height) * int64(info.Length)
		if total > int64(tileW)*int64(tileH)*int64(tileL) {
			// 整份文件只建一个进度条，总量用统计出来的非空气方块数
			totalBlocks := int64(info.StatBlocks)
			if totalBlocks <= 0 {
				totalBlocks = total
			}
			prog := newProgress(totalBlocks, time.Now(), a.conn, a.notifyTarget, a.noNotify, a.notifyFormat, a.speed)
			a.prog = prog
			defer func() {
				// 进度条的 total 是「解析出的非空气方块数」，而 advance 只统计
				// 真正发出去的格数。两者天然不等（依附型方块分阶段、空气格不计、
				// 有些片整片跳过），所以进度条会卡在 80~90% 然后被清掉，
				// 看起来像"没解析完"。收尾时顶到 total，百分比才反映实际情况。
				prog.setDone(prog.total)
				prog.stop()
				a.prog = nil
			}()
			return a.runLoadTiled(path, origin, info)
		}
	}

	a.info("  解析 %s ...\n", filepath.Base(path))
	v, err := building.OpenWithHint(path)
	if err != nil {
		return fmt.Errorf("解析失败：%w", err)
	}
	fmt.Printf("  %s\n", v.Describe())
	// 整份文件一个进度条
	prog := newProgress(v.Blocks(), time.Now(), a.conn, a.notifyTarget, a.noNotify, a.notifyFormat, a.speed)
	a.prog = prog
	defer func() {
		prog.setDone(prog.total)
		prog.stop()
		a.prog = nil
	}()
	return a.importVolume(v, origin)
}

// runLoadTiled 把大文件切成若干片，逐片解析 + 逐片导入
func (a *App) runLoadTiled(path string, origin [3]int, info *building.Volume) error {
	// 整个导入期间静默：终端只留那条动态进度条
	prevQuiet := a.quiet
	a.quiet = true
	defer func() { a.quiet = prevQuiet }()

	a.inTile = true
	defer func() { a.inTile = false }()
	tileStart := time.Now()

	// 只解析一次：分段时每片都重新解压 1.5GB，时间全浪费在解压上。
	// 大 .schematic 走流式源：解压到临时文件后按片读，内存不随文件增长。
	a.info("  解析 %s ...\n", filepath.Base(path))
	src, serr := building.OpenTileSourceWithHint(path)
	if serr != nil {
		return fmt.Errorf("解析失败：%w", serr)
	}
	if c, ok := src.(interface{ Close() error }); ok {
		defer c.Close()
	}
	w, h, l := src.Size()
	nx := (w + tileW - 1) / tileW
	ny := (h + tileH - 1) / tileH
	nz := (l + tileL - 1) / tileL
	pieces := nx * ny * nz
	nonAir, totalCells := src.Stat()
	a.info("  %dx%dx%d（非空气 %d / %d 格）\n", w, h, l, nonAir, totalCells)
	if a.last == nil {
		a.last = &lastImport{}
	}
	if prev, ok := a.last.src.(interface{ Close() error }); ok && a.last.src != nil && a.last.src != src {
		_ = prev.Close()
	}
	a.last.src = src
	a.last.file = path
	a.info("  自动分段：-> %dx%dx%d 片，共 %d 片，每片 %dx%dx%d\n",
		nx, ny, nz, pieces, tileW, tileH, tileL)
	if a.prog != nil {
		a.prog.total = int64(nonAir)
	}

	absPath := filepath.Clean(path)
	doneTiles := loadTileProgress(absPath)
	// 写一份 importCheckpoint。
	//
	// 以前旧算法只写 loadTileProgress（片计数器），不写 checkpoint，
	// 于是「导入被异常关闭 -> 重开程序」时 startup 读不到断点，
	// 连"是否继续这个任务"都不会问。现在两个都写，startup 才认得出。
	saveCheckpoint(importCheckpoint{
		File:   absPath,
		Origin: origin,
		Tile:   doneTiles + 1,
		Algo:   "load",
		Tiles:  pieces,
	})
	if doneTiles >= pieces && pieces > 0 {
		fmt.Printf("  这份文件上次已经全部导完（%d/%d 片）\n", doneTiles, pieces)
		fmt.Printf("    要重新导一遍，先删掉 %s 里对应的记录，或换个落点\n",
			tileProgressPath())
		return nil
	}
	if doneTiles > 0 {
		a.info("  (restart) 上次已导完 %d/%d 片，从第 %d 片继续\n", doneTiles, pieces, doneTiles+1)
		// 进度条按已完成片数先顶到位，否则会一直显示 0%
		if a.prog != nil && pieces > 0 {
			done := int64(float64(a.prog.total) * float64(doneTiles) / float64(pieces))
			a.prog.setDone(done)
		}
	}

	idx := 0
	for ty := 0; ty < h; ty += tileH {
		for tz := 0; tz < l; tz += tileL {
			for tx := 0; tx < w; tx += tileW {
				// 用户按了 stop：立刻保存进度退出，别把剩下的片空跑一遍
				// （原来每片都会走到 importer 再返回 errCancelled，逐片打印失败，
				//   大文件要拖好几分钟才停）。
				if importCancelled() {
					saveTileProgress(absPath, idx-1)
					a.info("\n  已按 stop 中止；进度已保存\n")
					return errCancelled
				}
				idx++
				tw := min(tileW, w-tx)
				th := min(tileH, h-ty)
				tl := min(tileL, l-tz)
				// 不再打印分片头：用户只要总进度
				v, err := src.Region(building.Region{
					X0: tx, Y0: ty, Z0: tz, W: tw, H: th, L: tl,
				})
				if err != nil {
					fmt.Printf("  这一片解析失败，跳过：%v\n", err)
					continue
				}
				org := [3]int{origin[0] + tx, origin[1] + ty, origin[2] + tz}
				if idx <= doneTiles {
					continue // 上次已经导完这一片
				}
				if err := a.importVolume(v, org); err != nil {
					// 用户中止：直接结束，别当成"这一片失败"继续下一片
					if isCancelled(err) {
						saveTileProgress(absPath, idx-1)
						a.info("\n  已按 stop 中止；进度已保存\n")
						return errCancelled
					}
					// 空片（全空气）不算失败，记进度往下走
					if strings.Contains(err.Error(), "没有可导入的方块") {
						saveTileProgress(absPath, idx)
						continue
					}
					// 登录/凭据/连接类错误：先自己把会话拉回来，拉回来就重导这一片；
					// 拉不回来才中止（已完成片数已落盘，重跑会接着补）。
					if fatalImportError(err) {
						fmt.Printf("  掉线：%v\n  尝试自动恢复...\n", err)
						if rerr := a.reconnect(); rerr != nil {
							fmt.Printf("  导入中止：%v\n", rerr)
							return fmt.Errorf("导入中止（断点已保存，重新运行会接着补）：%w", err)
						}
						fmt.Println("  已重新进服，重导这一片...")
						if err2 := a.importVolume(v, org); err2 != nil {
							if fatalImportError(err2) {
								fmt.Printf("  导入中止：%v\n", err2)
								return fmt.Errorf("导入中止（断点已保存，重新运行会接着补）：%w", err2)
							}
							fmt.Printf("  这一片导入失败，跳过：%v\n", err2)
							continue
						}
					} else {
						fmt.Printf("  这一片导入失败，跳过：%v\n", err)
						continue
					}
				}
				saveTileProgress(absPath, idx)
			}
		}
	}
	saveTileProgress(absPath, pieces) // 标记为全部完成，下次重跑能认出来
	fmt.Print("\n")
	fmt.Printf("\n  整份导入完成，共 %d 片，用时 %.1f 秒\n", pieces, time.Since(tileStart).Seconds())
	if a.tickingPerJob {
		fmt.Printf("     常加载区域：建 %d 个 / 删 %d 个（始终不超过 1 个）\n",
			a.tickingAdded, a.tickingRemoved)
	}
	return nil
}

// importVolume 把已解析好的 Volume 导进去
func (a *App) importVolume(v *building.Volume, origin [3]int) error {
	// 单片导入也静默（runLoadTiled 已置位，这里兜底 reload/补导 的调用）
	prevQuiet := a.quiet
	a.quiet = true
	defer func() { a.quiet = prevQuiet }()
	a.busy.Store(true)
	defer a.busy.Store(false)

	// 导入期间每 30 秒清一次掉落物（与 load1 同一套行为）。
	stopClean := a.startItemCleaner()
	defer stopClean()

	// 切块是 16x16 的，如果起点不是 16 的倍数，每个任务就会跨两个区块，
	// 对应的 fill 也会跨区块 -- 实测跨区块的 fill 会被服务端拒绝。
	// 这里把 XZ 起点对齐到 16 的倍数（最多挪 15 格），并如实打印。
	snapped := [3]int{origin[0] &^ 15, origin[1], origin[2] &^ 15}
	if snapped[0] != origin[0] || snapped[2] != origin[2] {
		a.info("  起点对齐到区块：%d %d %d -> %d %d %d\n",
			origin[0], origin[1], origin[2], snapped[0], snapped[1], snapped[2])
	}
	origin = snapped

	// 世界 Y 范围是 -64 ~ 320；超出的方块服务端会直接拒绝，
	// 这里提前算清楚并告诉用户，避免"导完发现少了一半"
	worldMinY, worldMaxY := -64, 320
	minY, maxY := origin[1], origin[1]+v.Height-1
	if maxY > worldMaxY || minY < worldMinY {
		out := 0
		if minY < worldMinY {
			a.info("  建筑底部 y=%d 低于世界下限 %d\n", minY, worldMinY)
		}
		if maxY > worldMaxY {
			a.info("  建筑顶部 y=%d 超过世界上限 %d（高 %d 格，世界只有 %d 格）\n",
				maxY, worldMaxY, v.Height, worldMaxY-worldMinY+1)
			a.info("    超出部分会被服务端拒绝；建议把它拆成几段分别导入，或换一份高度正常的文件\n")
			out = 1
		}
		_ = out
	}

	// 注：sendcommandfeedback 常驻（进服时设定一次），导入/导出过程不再切换。
	// 需要回执的交互命令单独临时打开 gamerule，见 withServerFeedback。

	// 建筑里有「带命令的命令方块」时，先把输出和运行都关掉：
	// 否则一导进去成百上千个命令方块会立刻开跑，卡服还会改世界。
	//
	// 注：早期怀疑「放置前关 commandblocksenabled 会让 setblock 被拒」，
	// 实测证伪 -- 真正的失败原因是**同一坐标重复导入**（方块已存在时
	// executeResult 返回 false，方块本身没丢）。所以这里保持原顺序。
	hasCB := v.HasCommandBlockCommands()
	if hasCB {
		a.info("  检测到带命令的命令方块，正在关闭命令方块...\n")
		_ = a.conn.SendCommand("gamerule commandblockoutput false")
		time.Sleep(150 * time.Millisecond)
		_ = a.conn.SendCommand("gamerule commandblocksenabled false")
		time.Sleep(150 * time.Millisecond)
		a.info("  命令方块输出已关闭，命令方块运行已关闭\n")
	}

	cfg := building.PlanConfig{Origin: origin, SkipEmpty: true}
	// 任务粒度只放大 Y，不动 XZ：一个任务 = 一次传送 + 一次等区块加载，
	// 而 Y 方向拉高并不会跨更多区块（区块是 16x16 柱），所以把整列合成一个任务
	// 只减少传送次数、不增加丢方块的风险。16x20 的旧粒度在稀疏建筑上平均只有
	// ~300 方块/任务，传送开销比下发命令还贵，实测被压到 800 块/秒。
	// NC_JOB=16x20 可退回旧粒度。
	// 粒度 16x20：XZ 一个区块宽、Y 20 格。
	//
	// 试过放大到 32x64，结果更慢（243 -> 28 块/秒）：单个任务里的
	// fill 命令太长，服务端处理不过来，表现为进度卡住、速度递减。
	// 保持 16x20，提速靠「去掉每条命令后的固定 sleep」而不是放大任务。
	cfg.Target, cfg.YStep = 16, 20
	if v := os.Getenv("NC_JOB"); v != "" {
		var w, h int
		if _, err := fmt.Sscanf(v, "%dx%d", &w, &h); err == nil && w > 0 && h > 0 {
			cfg.Target, cfg.YStep = w, h
		}
	}
	jobs := building.PlanImport(v, cfg, nil)
	stat := building.SummarizeJobs(jobs)
	a.info("  共 %d 个任务 / %d 个方块\n", stat.Jobs, stat.Blocks)
	if stat.Blocks == 0 {
		return fmt.Errorf("没有可导入的方块")
	}

	start := time.Now()
	// 记下来源，供 reload/补导 使用
	if a.last == nil {
		a.last = &lastImport{}
	}
	a.last.vol = v
	a.last.origin = origin
	if a.last.file == "" {
		a.last.file = a.loadingFile
	}
	// 速度统计（多路计数器）
	if a.speed == nil {
		a.speed = newSpeedTracker()
	}

	// 进度条由 runLoad 统一下发（整份文件一个），这里只可能补一个
	prog := a.prog
	if prog == nil {
		prog = newProgress(v.Blocks(), start, a.conn, a.notifyTarget, a.noNotify, a.notifyFormat, a.speed)
		defer prog.stop()
	}

	// 断点：同一文件 + 同一落点才复用
	cp := loadCheckpoint()
	if cp == nil || !cp.matches(a.loadingFile, origin, [3]int{}) {
		cp = &importCheckpoint{File: a.loadingFile}
	} else if cp.Job > 0 {
		a.info("  (restart) 发现上次断点：已完成 %d/%d 个任务，继续补导\n", cp.Job, len(jobs))
	}
	// 标记算法与服务器：reload1 续导时据此选回旧算法，并校验是不是同一个服
	cp.Algo = "load"
	cp.Server = a.serverCode

	hook := func(j building.Job) {
		prog.onEvent(importer.Event{Kind: importer.EventJob, Cells: int(j.Blocks), Total: len(jobs)})
		if a.speed != nil {
			a.speed.AddCommand(int(j.Blocks))
		}
	}

	if err := a.runJobsWithResume(v, jobs, origin, [3]int{}, 1, cp, hook); err != nil {
		if a.prog == nil {
			prog.finish()
		}
		return fmt.Errorf("导入中断（断点已保存，下次启动会接着补）：%w", err)
	}
	if a.prog == nil {
		prog.finish()
	}
	clearCheckpoint()

	st := time.Since(start).Seconds()
	// 分段导入时每片都打一行会刷屏，只在顶层（非分段）打
	if !a.inTile {
		fmt.Print("\n")
		// 导入完再把命令方块运行关掉（放置前关会导致 setblock 被拒）
		if hasCB {
			_ = a.conn.SendCommand("gamerule commandblocksenabled false")
			time.Sleep(150 * time.Millisecond)
			a.info("  命令方块运行已关闭（不影响已放置的方块）\n")
		}

		q0 := a.quiet
		a.quiet = false
		defer func() { a.quiet = q0 }()
		fmt.Printf("\n  导入完成，用时 %.1f 秒，回执 %d 条 / 失败 %d 条，NBT 写入 %d 个\n",
			st, a.conn.CmdEcho(), a.conn.CmdFail(), v.NBTCount())
	}
	if a.tickingPerJob && !a.inTile {
		fmt.Printf("     常加载区域：建 %d 个 / 删 %d 个（始终不超过 1 个）\n",
			a.tickingAdded, a.tickingRemoved)
	}
	return nil
}

// reloginError 标记「保存的密码重登失败」。
//
// connect() 里 token 过期后会用保存的密码重登；失败时返回这个类型，
// 外层据此回到登录菜单（可以改用手机号短信登录），而不是直接退出。
// Unwrap 保留底层的 *naccount.APIError —— 风控等错误分类不会丢，
// 外层的重试策略仍然能识别并停下。
type reloginError struct{ err error }

func (e *reloginError) Error() string { return e.err.Error() }
func (e *reloginError) Unwrap() error { return e.err }

func isReloginError(err error) bool {
	var re *reloginError
	return errors.As(err, &re)
}

// isAuthError 判断错误是不是「登录凭证失效」
func isAuthError(err error) bool {
	if err == nil {
		return false
	}
	t := err.Error()
	for _, k := range []string{"请先登录", "token", "登录失效", "未登录", "401"} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

// pickMethod 询问用哪种方式登录
func (a *App) pickMethod() naccount.Method {
	fmt.Println("  请选择登录方式：")
	fmt.Println("    1) 手机号（短信验证码登录）")
	fmt.Println("    2) 邮箱（账号密码登录）")
	fmt.Print("  输入序号（回车 = 2 邮箱）：")
	switch strings.TrimSpace(a.ask()) {
	case "1":
		return naccount.MethodPhone
	case "2", "":
		return naccount.MethodEmail
	}
	fmt.Println("  没有这个选项，按邮箱登录处理")
	return naccount.MethodEmail
}

// loginWith 用指定方式完成登录，并把凭据加密保存下来
func (a *App) loginWith(method naccount.Method) error {
	// 换了账号，旧的显示名不能沿用（除非命令行显式给了 -name）
	if !a.nameFromFlag {
		a.displayName = ""
	}

	cred := &naccount.Credential{Method: string(method)}
	if old := naccount.LoadCredential(); old != nil {
		cred.ServerCode = old.ServerCode
	}
	var acc *naccount.Accounts
	var err error

	switch method {
	case naccount.MethodGuest:
		return fmt.Errorf("游客注册已停用，请用手机号或邮箱登录")

	case naccount.MethodPhone:
		mobile := a.account
		if mobile == "" {
			fmt.Print("  手机号：")
			mobile = strings.TrimSpace(a.ask())
		}
		if !isChinaMobile(mobile) {
			return fmt.Errorf("手机号格式不对（应为 1 开头的 11 位数字）")
		}

		fmt.Println("  正在发送验证码...")
		var smsRes *naccount.SMSResult
		serr := a.retryPolicy().Do(context.Background(), func() error {
			var e error
			smsRes, e = naccount.SendSMS(mobile)
			return e
		})
		if serr != nil {
			return fmt.Errorf("发送验证码失败：%w", serr)
		}

		var sacc *naccount.Accounts
		if smsRes.NeedUpstream {
			a.promptAction("网易要求用你的手机发送一条短信（免费额度已用完）", []string{
				"收件人：" + smsRes.UpstreamNumber,
				"内容：" + smsRes.UpstreamContent,
				"用 " + mobile + " 这台手机发送",
			}, smsRes.Tips)
			fmt.Println("  正在验证你刚发的短信...")
			sacc, _, serr = naccount.LoginWithSMS(mobile, "")
			if serr != nil {
				return fmt.Errorf("上行短信验证失败：%w", serr)
			}
		} else {
			fmt.Println("  验证码已发送")
			fmt.Print("  请输入短信验证码：")
			code := strings.TrimSpace(a.ask())
			fmt.Println("  正在校验...")
			sacc, _, serr = naccount.LoginWithSMS(mobile, code)
			if serr != nil {
				return fmt.Errorf("验证码登录失败：%w", serr)
			}
		}
		acc = sacc
		cred.Account = mobile

	default: // 邮箱
		acct := a.account
		if acct == "" {
			fmt.Print("  邮箱：")
			acct = strings.TrimSpace(a.ask())
		}
		pwd := a.password
		if pwd == "" {
			fmt.Print("  密码（输入时不显示）：")
			pwd = a.askPassword()
		}
		if acct == "" || pwd == "" {
			return fmt.Errorf("账号或密码为空")
		}
		cred.Account = acct
		cred.Password = pwd // 随凭据一起加密保存，断线重登用
		fmt.Println("  正在登录...")
		acc, err = a.loginPasswordPrompted(acct, pwd)
	}

	if err != nil {
		return fmt.Errorf("登录失败：%w", err)
	}

	fmt.Println("  正在换取网易通行证...")
	uid, token, err := naccount.Exchange(acc)
	if err != nil {
		return fmt.Errorf("换取通行证失败：%w", err)
	}
	cred.UID = uid
	cred.Token = token
	cred.SDKUID = acc.SDKUID
	cred.MpayToken = acc.MpayToken
	cred.DeviceID = acc.DeviceID
	cred.UDID = acc.UDID

	// 名字优先用该账号在网易的真实昵称
	if a.displayName == "" {
		if real := naccount.RealDisplayName(uid, token); real != "" {
			a.displayName = real
		} else {
			a.displayName = "机器人" + uid[max(0, len(uid)-4):]
		}
	}
	cred.DisplayName = a.displayName

	if err := naccount.SaveCredential(cred); err != nil {
		fmt.Printf("  凭据保存失败（不影响本次使用）：%v\n", err)
	}
	a.cred = cred
	fmt.Printf("  登录成功，uid = %s，机器人名字 = %s\n\n", uid, a.displayName)
	return nil
}

// splitArgs 按空格切分，但保留引号里的内容（路径带空格时必需）
func splitArgs(line string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	var quote rune
	for _, r := range line {
		switch {
		case inQuote:
			if r == quote {
				inQuote = false
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			inQuote = true
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// banner 启动画面
// banner 见 banner.go

// runMCCommand 把一条 MC 命令发给服务端，并把服务端返回的内容打印出来
//
// 服务端的输出通过 dial 的 CmdOutput 回调（ExecuteCommandOutputEvent）送回来。
// waitCommandMsg 发一条命令并等服务端回文本（超时就返回 false）
func (a *App) waitCommandMsg(cmd string, timeout time.Duration) (string, bool) {
	ch := make(chan string, 32)
	a.conn.SetCmdOutput(func(_cmd, msg string) {
		select {
		case ch <- msg:
		default:
		}
	})
	defer a.conn.SetCmdOutput(nil)
	if err := a.conn.SendCommand(cmd); err != nil {
		return "", false
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case msg := <-ch:
			if strings.TrimSpace(msg) != "" {
				return msg, true
			}
		case <-deadline.C:
			return "", false
		}
	}
}

// ensureFeedbackOn 确保 sendcommandfeedback 真的生效（发一条查询命令确认有回执）
//
// 坑：`gamerule sendcommandfeedback true` 自己发出去时 feedback 还是关的，
// 服务端处理它之后才生效。所以必须发一条查询命令，真收到文本才算打开。
func (a *App) ensureFeedbackOn() bool {
	for i := 0; i < 3; i++ {
		_ = a.conn.SendCommand("gamerule sendcommandfeedback true")
		time.Sleep(300 * time.Millisecond)
		if msg, _, _, _ := a.conn.SendCommandResult("gamerule sendcommandfeedback", dial.CmdTimeout()); strings.TrimSpace(msg) != "" {
			time.Sleep(250 * time.Millisecond) // 排空，别让这条的回执被下一条命令认领
			return true
		}
	}
	return false
}

// withServerFeedback 执行「需要服务端回执」的操作：
// 临时把 gamerule sendcommandfeedback 打开，结束后恢复 false。
//
// 全程只改这一条 gamerule，不动其它设置；gamerule 本身是常驻的，
// 只有这类需要回执的场景才短暂切换。
func (a *App) withServerFeedback(fn func()) {
	if a.conn == nil || a.conn.Dead() {
		fn()
		return
	}
	if a.feedback {
		fn()
		return
	}
	_ = a.conn.SendCommand("gamerule sendcommandfeedback true")
	time.Sleep(150 * time.Millisecond)
	defer func() {
		_ = a.conn.SendCommand("gamerule sendcommandfeedback false")
		time.Sleep(100 * time.Millisecond)
	}()
	fn()
}

// runMCCommand 发一条 MC 命令并把服务端的真实回执打出来。
//
// 回执按 uuid 精确匹配（dial.SendCommandResult），不会和别的命令串台。
func (a *App) runMCCommand(cmd string) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	if a.conn == nil || a.conn.Dead() {
		fmt.Println("  连接已断开")
		return
	}

	// 记录我们自己发过的 tp 目标坐标，作为 `test ~` 的基准
	a.noteTP(cmd)

	isFeedbackCmd := strings.HasPrefix(cmd, "gamerule sendcommandfeedback")
	// 交互命令要有文本回执，先确认真打开了（发一条查询验证收到回复）
	if !isFeedbackCmd && !a.feedbackVerified {
		if a.ensureFeedbackOn() {
			a.feedbackVerified = true
		} else {
			fmt.Println("  sendcommandfeedback 没确认成功，回执可能只有 executeResult")
		}
	}

	msg, ok, hasResult, elapsed := a.conn.SendCommandResult(cmd, dial.CmdTimeout())
	trimmed := strings.TrimSpace(msg)
	switch {
	case trimmed != "":
		for _, ln := range strings.Split(trimmed, "\n") {
			if ln = strings.TrimSpace(ln); ln != "" {
				fmt.Println("  " + ln)
			}
		}
	case hasResult && !ok:
		fmt.Println("  执行失败（executeResult=false，服务端没给文本：目标不存在 / 语法错 / 没权限）")
	case hasResult && ok:
		fmt.Println("  执行成功（服务端没返回文本）")
	default:
		fmt.Println("  （服务端没有回执；命令可能没被执行，或会话被限流）")
	}
	if elapsed > 0 {
		fmt.Printf("  （回执耗时 %d ms）\n", elapsed.Milliseconds())
	}
}

// currentNotifyFormat 返回当前使用的游戏内文案模板
func (a *App) currentNotifyFormat() string {
	if a.notifyFormat != "" {
		return a.notifyFormat
	}
	return DefaultNotifyFormat
}

// trimSet 去掉尾部可能存在的 set 关键字
func trimSet(args []string) []string {
	if len(args) > 1 && strings.EqualFold(args[len(args)-1], "set") {
		return args[:len(args)-1]
	}
	return args
}

// runLoadRegion 只导入文件里的一块（超大建筑分段导入用）
func (a *App) runLoadRegion(path string, origin, size [3]int) error {
	a.loadingFile = path
	fmt.Printf("  解析 %s（只取 %dx%dx%d 一块）...\n", filepath.Base(path), size[0], size[1], size[2])
	v, err := building.OpenRegion(path, building.Region{W: size[0], H: size[1], L: size[2]})
	if err != nil {
		return fmt.Errorf("解析失败：%w", err)
	}
	fmt.Printf("  %s\n", v.Describe())
	return a.importVolume(v, origin)
}

// importOptions 导入选项（断点续传的每个任务都用同一套）
func (a *App) importOptions() importer.Options {
	opt := importer.DefaultOptions()
	// 不设 NBTWriter 的话，命令方块/告示牌/容器的方块实体数据不会写入
	opt.NBTWriter = a.conn
	opt.Latency = a.conn.Latency
	// 分两趟：先普通方块，再放依附型方块（拉杆/告示牌...），避免掉落
	opt.TwoPhase = true
	// 传送后要等区块真正加载；500ms 太保守，稀疏建筑上光等待就吃掉一半时间。
	// 150ms 配合 32x40 的块（2x2 区块）实测够用；NC_TP_SETTLE_MS=500 可退回。
	// 传送后等区块加载。150ms 在绝大多数情况下够；原来是 300ms，
	// 每个任务都要等一次，几千个任务累起来就是几分钟。
	// 效果不够就用 NC_TP_SETTLE_MS 调回去。
	// tp 之后固定等 1 秒。
	//
	// 客户端拿不到「区块加载完」的信号，服务端也不发；以前压到 150ms 想提速，
	// 结果区块还没下发就开始 fill，远处方块被静默吞掉。宁可慢，不要丢。
	// tp 后等 2 秒。
	//
	// 实测 1 秒不够：tp 完立刻 fill，跨区块的那部分会被服务端判为
	// 「目标不存在」整条失败（同一批命令里起点成功、8 格外的终点失败）。
	// 多等 1 秒，区块下发完，fill 就稳定成功。
	// 传送高度固定 300，不变。
	//
	// 这个值是服务端行为验证过的：机器人是「AI 伙伴」实体，服务端会把它
	// 拉回原位，tp 到别的高度维持不住，区块就不加载。
	opt.TeleportY = 300
	if v := os.Getenv("NC_TP_Y"); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			opt.TeleportY = n
		}
	}
	opt.TeleportSettle = 2000 * time.Millisecond
	if ms := os.Getenv("NC_TP_SETTLE_MS"); ms != "" {
		var n int
		if _, err := fmt.Sscanf(ms, "%d", &n); err == nil && n >= 0 {
			opt.TeleportSettle = time.Duration(n) * time.Millisecond
		}
	}
	// 必须铺常加载区域。
	//
	// importer 里的注释已经写明原因：这个账号是「AI 伙伴」实体，
	// 服务端会不断把它拉回原位，tp 维持不住 -> 远处区块不加载
	// -> fill/setblock 静默失败（实测同一份 10903 块的建筑只落 8247 块，
	//   日志里「失败」却只有 32 条，因为丢方块不报错）。
	// 之前这里被改成 false（注释提到 runOneJob，但那个函数并不存在），
	// 导致 legacy 一直残废；现在恢复为 true。
	// 外层 runOneJob 已经按「一个任务一个」建常加载区（tickingPerJob=true），
	// importer 内部再来一遍会双重铺设、把租赁服名额用光。
	// 常加载区关掉。
	//
	// 实测这台服的 tickingarea 只支持 list 和 remove_all，add 一律
	// executeResult=false（四种坐标写法都试过：绝对/相对/2D/3D）。
	// 没有常加载区就只能靠 tp 让区块加载 —— 每个任务都传一次，传完等 1 秒。
	opt.TickingArea = false
	// 不是每个任务都要传送：任务在半径内就直接下发，只有跑远了才传。
	// 原来的 TeleportEveryJob=true 意味着 2304 个任务=2304 次传送 + 2304 次等待，
	// 稀疏建筑上实测被这个卡在 800 块/秒。NC_TP_EVERY_JOB=1 可退回旧行为。
	// 默认每个任务都传送一次。
	//
	// 原来设 false（半径内不传）是为了省时间，但实测会丢方块：
	// 半径 64 内的命令发出去了，对应区块却还没加载，服务端静默拒绝
	// -- 同一份 10903 块的建筑，load 缺 2929 块（27%）。
	// 改成每任务传送后：缺失 0，用时 112.8 秒 vs 105.0 秒（几乎无差）。
	// NC_TP_EVERY_JOB=0 可退回旧行为。
	opt.TeleportEveryJob = true // 默认：每任务传送，保证区块已加载
	opt.Radius = 64
	if r := os.Getenv("NC_TP_RADIUS"); r != "" {
		var n float64
		if _, err := fmt.Sscanf(r, "%f", &n); err == nil && n > 0 {
			opt.Radius = n
		}
	}
	if os.Getenv("NC_TP_EVERY_JOB") == "0" {
		opt.TeleportEveryJob = false
	}
	if os.Getenv("NC_TP_EVERY_JOB") != "" && os.Getenv("NC_TP_EVERY_JOB") != "0" {
		opt.TeleportEveryJob = true
	}
	// 默认就给 300 条/秒。
	// 原来只在 -rate>0 时才设，默认 Rate=0 等于完全不限速，
	// 命令连珠炮发出去会被服务端按 flooding 静默丢弃（丢块不报错，最难查）。
	if a.rateOverride <= 0 {
		opt.Rate = 300
		if v := os.Getenv("NC_LOAD1_MAX_CPS"); v != "" {
			var n float64
			if _, err := fmt.Sscanf(v, "%f", &n); err == nil && n > 0 {
				opt.Rate = n
			}
		}
	}
	if a.rateOverride > 0 {
		// legacy 也要限命令速率。
		//
		// 原来 Rate=0（不限速），命令连珠炮发出去，服务端按 flooding 静默丢弃，
		// 同一份 10903 块的建筑只落了 8247 块（缺 27%），而日志里「失败」只有 32 条
		// -- 丢了也不报错，这就是最难查的地方。
		// 默认 300 条/秒，与 load1 的命令速率保持一致；-rate 仍可覆盖。
		opt.Rate = a.rateOverride
		if opt.Rate <= 0 {
			if v := os.Getenv("NC_LOAD1_MAX_CPS"); v != "" {
				var n float64
				if _, err := fmt.Sscanf(v, "%f", &n); err == nil && n > 0 {
					opt.Rate = n
				}
			}
			if opt.Rate <= 0 {
				opt.Rate = 300 // legacy 默认限速 300 条/秒
			}
		}
		opt.AdaptiveRate = false
	}
	if a.noAdaptive {
		opt.AdaptiveRate = false
	}
	return opt
}

// ctx 导入用的 context
// ctx 导入用的 context。
//
// 有导入在跑时返回它的可取消 context -- 这样 `stop` 能把长导入真正停下来；
// 没有导入时退回 Background，行为与以前完全一致。
func (a *App) ctx() context.Context {
	if impCtx != nil {
		return impCtx
	}
	return context.Background()
}

// errConnLost 连接已断（用来让上层直接中止当前流程，而不是继续发命令）
var errConnLost = errors.New("连接已断开")

// stdinIsTerminal 标准输入是不是交互终端（管道/文件重定向时为 false）
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// reconnect 掉线后自动重连（凭据还在就直接连，失效会回登录）
//
// 前两层是「静默恢复」：整个过程中 a.autoMode=true，任何地方都不会弹出交互提问
// （实测过：自动重连里问一句「直接复用？（Y/n）」，用户的下一行输入会被吃掉，
//
//	接着出现「不认识的命令」，连接也一直起不来）。
//
// 只有第 3 层才恢复交互，而且当前不是终端时直接报错退出，绝不阻塞。
func (a *App) reconnect() error {
	a.reconnectMu.Lock()
	defer a.reconnectMu.Unlock()
	// 等锁期间可能已经有人把连接换好了（典型：用户刚 restart 完，看门狗排队的
	// 重连才拿到锁）。这时再走一遍 close->connect 会把刚建好的会话关掉，
	// 白掉一次线。先复核：连接健康就直接返回。
	if c := a.conn; c != nil && !c.Dead() && c.IdleFor() < 60*time.Second {
		return nil
	}
	fmt.Println("  正在重连...")

	prevAuto := a.autoMode
	a.autoMode = true
	defer func() { a.autoMode = prevAuto }()

	// 服务端踢人后有冷却（实测 60s 上下），一次不成是常态，所以按退避重试；
	// 导入进行中更要多试，否则整份导入白跑。
	backoff := []time.Duration{0, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}
	var lastErr error
	for attempt := 0; attempt < len(backoff); attempt++ {
		// 导入/续导任务在等重连时被 stop：不要再继续试，
		// 把取消错误交回上层，让它尽快结束。
		if importRunning() && importCancelled() {
			return errCancelled
		}
		if d := backoff[attempt]; d > 0 {
			fmt.Printf("  ... 等 %v 后第 %d 次重试（服务端冷却）\n", d, attempt+1)
			time.Sleep(d)
		}
		a.close()
		time.Sleep(time.Second)

		// 第 1 层：直接用现有会话重连
		if conn, err := a.connect(); err == nil {
			a.conn = conn
			a.afterReconnect()
			return nil
		} else {
			lastErr = err
			fmt.Printf("  直接重连失败：%v\n", err)
		}

		// 第 2 层：邮箱账号用保存的账号密码重新登录
		// 手机号账号没有可复用的密码（要短信验证码），只能靠上面的会话复用。
		if a.cred != nil && a.cred.Account != "" && a.cred.Password != "" && a.cred.Method != string(naccount.MethodPhone) {
			fmt.Println("  尝试用保存的邮箱账号密码重新登录...")
			if lerr := a.loginWithSavedPassword(); lerr != nil {
				lastErr = lerr
				fmt.Printf("  账号密码登录失败：%v\n", lerr)
			} else {
				fmt.Println("  账号密码登录成功，重新取链...")
				if c2, cerr := a.connect(); cerr == nil {
					a.conn = c2
					a.afterReconnect()
					return nil
				} else {
					lastErr = cerr
					fmt.Printf("  登录成功但连不上服务器：%v\n", cerr)
				}
			}
		} else if a.cred != nil && a.cred.Method == string(naccount.MethodPhone) {
			lastErr = fmt.Errorf("当前凭据是手机号账号（需要验证码），无法静默重登")
		}
	}

	// 导入进行中绝不弹交互登录：那会把整份导入挂在提示符上不动。
	if a.busy.Load() {
		return fmt.Errorf("自动恢复失败（已重试 %d 次）：%v；已完成的片存在 import_tiles.json，重新 load 同一文件会续跑", len(backoff), lastErr)
	}

	// 第 3 层：回到最初的引导，让用户重新登录
	a.autoMode = false
	if !stdinIsTerminal() {
		return fmt.Errorf("自动恢复失败（已试过换链缓存 + 账号密码重登），当前不是交互终端，无法引导登录；请手动启动 nc 重新登录")
	}
	if lastErr != nil {
		fmt.Printf("  自动恢复失败：%v\n", lastErr)
	}
	fmt.Println("  请重新登录")
	a.cred = nil
	a.relogin = true
	if lerr := a.ensureLogin(); lerr != nil {
		return lerr
	}
	if err2 := a.ensureServer(); err2 != nil {
		return err2
	}
	conn, err := a.connect()
	if err != nil {
		return err
	}
	a.conn = conn
	a.afterReconnect()
	return nil
}

// afterReconnect 重连成功后统一收尾
func (a *App) afterReconnect() {
	time.Sleep(8 * time.Second)
	if !a.feedback {
		_ = a.conn.SendCommand("gamerule sendcommandfeedback false")
	}
	fmt.Println("  已重新进服")
}

// loginPasswordPrompted 邮箱账号密码登录，带风控/安全验证处理。
//
// 首次登录（loginWith）和 token 过期后的自动重登（loginWithSavedPassword）
// 共用这一份逻辑：
//   - 会话被顶：等 2 秒重来
//   - 风控/安全验证：提示用户去官方客户端或网页完成验证，按回车后再试
//     最多 5 次；用尽后给错误加上 NoRetry 标记，外层不再静默循环。
func (a *App) loginPasswordPrompted(acct, pwd string) (*naccount.Accounts, error) {
	dev := naccount.DeviceFor(naccount.MethodEmail)
	var acc *naccount.Accounts
	var err error
	for try := 1; try <= 5; try++ {
		acc, err = naccount.LoginPassword(acct, pwd, dev)
		if err == nil {
			break
		}
		ae := naccount.AsAPIError(err)
		if ae.Kind == naccount.ErrSessionKicked {
			fmt.Printf("  %s，正在重新登录...（第 %d 次）\n", ae.Message, try)
			time.Sleep(2 * time.Second)
			continue
		}
		if ae.Kind != naccount.ErrNeedVerify && ae.Kind != naccount.ErrRiskControl {
			break
		}
		a.promptRiskVerify(ae)
	}
	if err != nil {
		ae := naccount.AsAPIError(err)
		if ae.Kind == naccount.ErrRiskControl || ae.Kind == naccount.ErrNeedVerify {
			return nil, naccount.StopRetrying(err)
		}
		return nil, err
	}
	return acc, nil
}

// promptRiskVerify 提示用户完成网易的「登录安全验证」。
//
// 2026-12-18 官方客户端抓包：密码登录命中风控时，mpay 返回 HTTP 403，
// 响应体里带 verify_url（登录安全验证页面，ticket 已嵌在 URL 里）：
//
//	{"reason":"账号存在安全风险，请进行安全验证。","code":1351,
//	 "verify_url":"https://service.mkey.163.com/mpay/page/assets/risk-reverify/?..."}
//
// 有 verify_url 就直接打印出来，用户在浏览器打开、自己完成人机验证，
// 然后回到 nc 按回车 —— 调用方会重新登录确认。
// 响应里没有 verify_url 时退回原来的说法。
func (a *App) promptRiskVerify(ae *naccount.APIError) {
	if ae == nil {
		return
	}
	if ae.VerifyURL != "" {
		fmt.Println()
		fmt.Println("  网易要求先完成登录安全验证。请在浏览器打开下面的地址：")
		fmt.Println()
		fmt.Println("    " + ae.VerifyURL)
		fmt.Println()
		a.promptAction("完成上面的安全验证后按回车继续", []string{
			"用手机或电脑浏览器打开上面的地址，按页面提示完成验证",
			"验证通过后回到这里按回车，程序会重新登录确认",
		}, ae.Message)
		return
	}
	a.promptAction("网易要求先完成安全验证", []string{
		"请在官方客户端或网页登录一次该账号，完成验证后再回来",
		"完成后按回车，程序会重新登录确认",
	}, ae.Message)
}

// loginWithSavedPassword 用凭据里保存的邮箱账号密码重新登录
func (a *App) loginWithSavedPassword() error {
	saved := a.cred
	acc, err := a.loginPasswordPrompted(saved.Account, saved.Password)
	if err != nil {
		return err
	}
	uid, token, err := naccount.Exchange(acc)
	if err != nil {
		return err
	}
	saved.UID = uid
	saved.Token = token
	saved.Method = string(naccount.MethodEmail)
	x := a.displayName
	a.cred = saved
	a.displayName = x
	if err := naccount.SaveCredential(saved); err != nil {
		fmt.Printf("  凭据保存失败：%v\n", err)
	}
	fmt.Printf("  重新登录成功，uid = %s\n", uid)
	return nil
}

// idleText 连接静默时长的可读描述
func (a *App) idleText() string {
	if a.conn == nil {
		return "无连接"
	}
	return a.conn.IdleFor().Round(time.Second).String()
}

// fatalImportError 判断这个导入错误是不是「继续跑也没意义」的那种
//
// 登录失效、没有凭据、连接断了、重连失败 -- 这些继续跑下去只会
// 对着坏连接反复重试，甚至触发空指针，所以要中止整份导入。
func fatalImportError(err error) bool {
	if err == nil {
		return false
	}
	t := err.Error()
	for _, k := range []string{
		"账号或密码为空", "没有登录凭据",
		"解析失败", "不支持的", "不支持该", "不是 .", "unknown tag",
		"文件不存在", "找不到文件", "no such file", "bad geometry", "非法尺寸",
	} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

// dumpToken 在 NC_DUMP_TOKEN=1 时把 uid/token 打到 stdout，
// 供 PB 的本地验证服务（auth/real_auth_cfg.json）复用。
func dumpToken(c *naccount.Credential) {
	if c == nil || os.Getenv("NC_DUMP_TOKEN") == "" {
		return
	}
	fmt.Printf("  [token] uid=%s token=%s name=%s\n", c.UID, c.Token, c.DisplayName)
}

// truncStr 日志截断用
func truncStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// startItemCleaner 导入期间每 30 秒清一次掉落物，返回停止函数。
//
// 大量 fill 覆盖原有方块时会掉出物品实体，越堆越多会拖慢服务端、卡 tick。
// 目前仅由已下线、无调用者的旧 runLoad 使用；标准 load 不调用本函数。
// 保留源码供历史对照，不要误以为现行导入仍在清理掉落物。
// 间隔用 NC_KILL_ITEM_INTERVAL 覆盖（测试时给 5s 方便观察）。
func (a *App) startItemCleaner() func() {
	interval := 30 * time.Second
	if v := os.Getenv("NC_KILL_ITEM_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			interval = d
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if a.conn == nil || a.conn.Dead() {
					return
				}
				_ = a.conn.SendCommand("kill @e[type=item]")
				load1Log("已执行 kill @e[type=item]（每 %v 一次）", interval)
			}
		}
	}()
	return stop
}

// cmdOpenContainer 实测点击能否打开容器。
//
// 用法：openctr <x> <y> <z> [方块名]
//
//	不带方块名默认 minecraft:chest；铁砧写 minecraft:anvil
func (a *App) cmdOpenContainer(args []string) {
	if len(args) < 3 {
		fmt.Println("  用法：openctr <x> <y> <z> [方块名]")
		return
	}
	var x, y, z int
	if _, err := fmt.Sscanf(args[0], "%d", &x); err != nil {
		fmt.Println("  x 不是数字")
		return
	}
	if _, err := fmt.Sscanf(args[1], "%d", &y); err != nil {
		fmt.Println("  y 不是数字")
		return
	}
	if _, err := fmt.Sscanf(args[2], "%d", &z); err != nil {
		fmt.Println("  z 不是数字")
		return
	}
	name := "minecraft:chest"
	if len(args) >= 4 {
		name = args[3]
		if !strings.Contains(name, ":") {
			name = "minecraft:" + name
		}
	}
	fmt.Printf("  尝试打开 (%d,%d,%d) 的 %s ...\n", x, y, z, name)
	pos := protocol.BlockPos{int32(x), int32(y), int32(z)}
	start := time.Now()
	win, err := a.conn.OpenContainerByName(pos, name)
	if err != nil {
		fmt.Printf("  打不开：%v（耗时 %v）\n", err, time.Since(start).Round(time.Millisecond))
		fmt.Println("     这说明服务端没回应点击 -- 改名/附魔的正规链路走不通")
		return
	}
	fmt.Printf("  已打开，窗口 ID = %d（耗时 %v）\n", win, time.Since(start).Round(time.Millisecond))
	fmt.Println("     说明点击有效，可以做铁砧改名 / 容器写入")
	_ = a.conn.CloseContainer(win)
}

// progName 返回当前可执行文件的名字（去掉路径和后缀）。
//
// 为什么不用写死的 "a"：这个程序编译出来的包名是 cmd/a，
// 但发布出去叫什么由使用者决定（nc、ncbuilder、随便改名）。
// 帮助信息里跟着实际名字走，才不会出现"文件名是 nc、帮助里写 a"。
func progName() string {
	if len(os.Args) == 0 {
		return "a"
	}
	base := filepath.Base(os.Args[0])
	// Windows 上带 .exe，去掉
	if ext := filepath.Ext(base); ext != "" {
		base = base[:len(base)-len(ext)]
	}
	if base == "" || base == "." {
		return "a"
	}
	return base
}

// isServerCode 服号必须是 8 位数字。
//
// 租赁服号是 8 位十进制数字，别的一律不接受 —— 用户在这里误输邮箱
// 或手机号时，早报比拿去请求服务端再失败好得多。
func isServerCode(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validateLoadArgs load 的参数校验。只查「够不够」和「坐标像不像」，
// 真正的解析留给后台任务 —— 这里的目标是不让明显错的命令进入执行态。
func validateLoadArgs(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("用法：load <文件> [set] <x> <y> <z>\n        例：load 地铁.bdx set 6000 0 6000")
	}
	n := len(args)
	// 末尾三个都是整数 → 有坐标
	if n >= 3 {
		var x, y, z int
		if _, e1 := fmt.Sscanf(args[n-3], "%d", &x); e1 == nil {
			if _, e2 := fmt.Sscanf(args[n-2], "%d", &y); e2 == nil {
				if _, e3 := fmt.Sscanf(args[n-1], "%d", &z); e3 == nil {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("用法：load <文件> set <x> <y> <z>（坐标是 3 个整数）\n        例：load 地铁.bdx set 6000 0 6000")
}

// validateExportArgs export 的参数校验。
//
// 坐标要 6 个整数（两组 xyz）。原来差一个也只报一行用法，
// 没点明「缺几个」，用户得自己数。
func validateExportArgs(args []string) error {
	const need = 6
	if len(args) < need+1 {
		return fmt.Errorf("用法：export <名> <x1 y1 z1> <x2 y2 z2> [目录]（至少要文件名 + 6 个坐标，这次给了 %d 个参数）\n        例：export 我的建筑 0 64 0 63 127 63", len(args))
	}
	// 倒数 6 个应该是坐标（可能后面跟目录，所以从前 1+6 个位置取）
	nums := 0
	for i := 1; i < len(args) && i <= need; i++ {
		var v int
		if _, err := fmt.Sscanf(args[i], "%d", &v); err == nil {
			nums++
		}
	}
	if nums < need {
		return fmt.Errorf("用法：export 的第 2~7 个参数必须是 6 个整数坐标（这次只认出 %d 个）\n        例：export 我的建筑 0 64 0 63 127 63", nums)
	}
	return nil
}

// isPasswordError 判断错误是不是「租赁服密码不对」。
//
// 服务端返回的原文是「进服被拒: 密码错误」，naccount 那层包成
// 「取地址失败：进服被拒: 密码错误」。这里只看关键字，不依赖具体措辞层级。
func isPasswordError(err error) bool {
	if err == nil {
		return false
	}
	m := err.Error()
	return strings.Contains(m, "密码错误") || strings.Contains(m, "password") && strings.Contains(m, "incorrect")
}
